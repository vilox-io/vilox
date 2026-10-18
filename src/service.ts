import {
  LocalScreenTextProvider,
  ActionRejectedError,
  DevicePool,
  LocalDeviceAllocator,
  type DeviceAllocator,
  type DeviceSession
} from '@vilox/device/integration';
import type {Project, TestProfile, WrightModel, ScreenTextProviderFactory} from '@vilox/wright';
import {z} from 'zod';
import {hostname} from 'node:os';
import {realpath} from 'node:fs/promises';
import {Store, id} from './store.js';
import {productVersion} from './version.js';
import {RuntimeInstallGuard} from './runtime-identity.js';
import {modelProvider} from './model.js';
import {ProfileRegistry, loadInstalledProfilePlugins, type ProductProfilePlugin} from './profiles.js';
import {NetworkWorker, type NetworkWorkerOptions} from './network.js';
import {NetworkRuntimePool} from './network-runtime-pool.js';
import type {MockAdmissionOptions} from './network-admission.js';
import {
  workspaceSummary,
  workspaceSearch,
  WorkspaceRecordInputSchema,
  workspaceRecordKind
} from './workspace-summary.js';
import {recoveryStatus} from './recovery.js';
import {readWorkspaceState} from './service-state.js';
import {OperationRegistry} from './service/operations.js';
import type {ServiceContext} from './service/context.js';
import {ProjectCatalog} from './service/catalog.js';
import {ExecutionService} from './service/execution.js';
import {InspectionService} from './service/inspection.js';
import {WorkspaceHistory} from './service/history.js';
import {DeviceService} from './service/devices.js';
import {CaptureService} from './service/capture.js';
import {ReportService} from './service/reports.js';
import {readStudioPreferences, saveStudioPreferences} from './studio-preferences.js';

const SuiteOwnerSchema = z
  .object({
    serviceId: z.string().min(1),
    pid: z.number().int().positive(),
    host: z.string().min(1),
    workspace: z.string().min(1),
    startedAt: z.string().datetime(),
    runtime: z.string().regex(/^[a-f0-9]{64}$/)
  })
  .strict();

export class Service {
  private static runtimeInstallation?: Promise<{guard: RuntimeInstallGuard; identity: string}>;
  private runtimeGuard?: RuntimeInstallGuard;
  private buildId?: string;
  private installedRuntimeId?: string;
  private readonly serviceId = id('service');
  private readonly serviceStartedAt = new Date().toISOString();
  private workspacePath?: string;
  private readonly deviceAllocator: DeviceAllocator;
  private readonly devicePool: DevicePool;
  private readonly modelFactory: (project: Project, profile: TestProfile) => WrightModel | undefined;
  private readonly screenTextProviderFactory: ScreenTextProviderFactory;
  private readonly profiles = new ProfileRegistry();
  private readonly configuredPlugins: ProductProfilePlugin[] | undefined;
  private closing?: Promise<void>;
  private closed = false;
  private readonly cleanupSessions = new Map<string, DeviceSession>();
  private readonly pendingNetworkCleanup = new Map<string, NetworkWorker>();
  private readonly admissionCleanup = new Map<string, () => Promise<void>>();
  private readonly admissionOptions: Omit<MockAdmissionOptions, 'retain' | 'release'>;
  private readonly networkRuntimePool: NetworkRuntimePool;
  private readonly pendingAcquisitions = new Map<string, {deviceId: string; completion: Promise<void>}>();
  private readonly activeOperations = new Map<
    string,
    {
      kind: 'run' | 'batch' | 'suite' | 'exploration' | 'device' | 'planning' | 'admission';
      controller: AbortController;
      startedAt: string;
      label: string;
    }
  >();
  private readonly pending = new Set<Promise<unknown>>();

  private readonly operations = new OperationRegistry();
  private readonly catalog: ProjectCatalog;
  private readonly execution: ExecutionService;
  private readonly inspection: InspectionService;
  private readonly history: WorkspaceHistory;
  constructor(
    readonly store: Store,
    options: {
      deviceAllocator?: DeviceAllocator;
      modelFactory?: (project: Project, profile: TestProfile) => WrightModel | undefined;
      profilePlugins?: ProductProfilePlugin[];
      admission?: Omit<MockAdmissionOptions, 'retain' | 'release'>;
      screenTextProviderFactory?: ScreenTextProviderFactory;
    } = {}
  ) {
    this.devicePool = new DevicePool(options.deviceAllocator ?? new LocalDeviceAllocator());
    this.deviceAllocator = this.devicePool.asAllocator();
    this.modelFactory = options.modelFactory ?? modelProvider;
    this.screenTextProviderFactory =
      options.screenTextProviderFactory ??
      ((ownership) => {
        if (typeof ownership.retainProcess !== 'function')
          throw new ActionRejectedError('Screen text requires the current session process retention');
        return new LocalScreenTextProvider({
          ownership: {...ownership, retainProcess: ownership.retainProcess}
        });
      });
    this.configuredPlugins = options.profilePlugins;
    this.admissionOptions = options.admission ?? {};
    this.networkRuntimePool = new NetworkRuntimePool(this.store, (runId, workerOptions) =>
      this.createNetworkWorker(runId, workerOptions)
    );
    const service = this;
    const context: ServiceContext = {
      store: this.store,
      get runtimeId() {
        if (!service.buildId) throw new Error('Service runtime was not initialized');
        return service.buildId;
      },
      get workspacePath() {
        return service.workspacePath;
      },
      get deviceAllocator() {
        return service.deviceAllocator;
      },
      get devicePool() {
        return service.devicePool;
      },
      get modelFactory() {
        return service.modelFactory;
      },
      get screenTextProviderFactory() {
        return service.screenTextProviderFactory;
      },
      get profiles() {
        return service.profiles;
      },
      get cleanupSessions() {
        return service.cleanupSessions;
      },
      get pendingNetworkCleanup() {
        return service.pendingNetworkCleanup;
      },
      get admissionCleanup() {
        return service.admissionCleanup;
      },
      get admissionOptions() {
        return service.admissionOptions;
      },
      get networkRuntimePool() {
        return service.networkRuntimePool;
      },
      get pendingAcquisitions() {
        return service.pendingAcquisitions;
      },
      get activeOperations() {
        return service.activeOperations;
      },
      get pending() {
        return service.pending;
      },
      assertOpen: () => this.assertOpen(),
      assertCurrentRuntime: () => this.assertCurrentRuntime(),
      operationOwner: () => this.operationOwner(),
      createNetworkWorker: (runId, options) => this.createNetworkWorker(runId, options),
      trackCleanup: (id, deviceId, completion) => this.trackCleanup(id, deviceId, completion),
      dispatch: (method, input) => this.dispatch(method, input)
    };
    this.catalog = new ProjectCatalog(context);
    this.execution = new ExecutionService(context, this.catalog);
    this.inspection = new InspectionService(context, (input) => this.execution.executeSuite(input));
    this.history = new WorkspaceHistory(context);
    const domains = [
      this.catalog,
      this.execution,
      this.inspection,
      this.history,
      new DeviceService(context, this.inspection),
      new CaptureService(context, this.catalog),
      new ReportService(context)
    ];
    for (const domain of domains)
      this.operations.register(domain.constructor.name, domain.methods, (method, input) =>
        domain.handle(method, input)
      );
    this.operations.register(
      'Workspace',
      [
        'service.info',
        'service.operations',
        'workspace.state',
        'workspace.overview',
        'workspace.record',
        'workspace.search',
        'workspace.preferences.get',
        'workspace.preferences.save',
        'profile.list',
        'run.status'
      ],
      (method, input) => this.workspaceOperation(method, input)
    );
  }

  async init() {
    await this.store.init();
    this.workspacePath = await realpath(this.store.root);
    const installation = await (Service.runtimeInstallation ??= RuntimeInstallGuard.capture());
    this.runtimeGuard = installation.guard;
    this.buildId = installation.identity;
    this.installedRuntimeId = installation.identity;
    for (const plugin of this.configuredPlugins ??
      (await loadInstalledProfilePlugins(this.store, () => this.createNetworkWorker())))
      this.profiles.register(plugin);
    for (const result of await this.history.suiteResults())
      if (result.ownership === 'owner_exited') {
        const {ownership: _ownership, ...saved} = result;
        await this.store.put('suite-results', result.id, {
          ...saved,
          status: 'interrupted',
          interruptedAt: new Date().toISOString(),
          interruption: {
            reason: 'The owning Vilox process exited before completing the suite',
            proof: 'owner_process_exited',
            observedAt: new Date().toISOString()
          }
        });
      }
    for (const result of await this.history.batchResults())
      if (result.ownership === 'owner_exited') {
        const {ownership: _ownership, ...saved} = result;
        await this.store.put('batch-results', result.id, {
          ...saved,
          status: 'interrupted',
          finishedAt: new Date().toISOString(),
          error: 'The owning Vilox process exited before completing the batch'
        });
      }
  }
  private operationOwner() {
    return SuiteOwnerSchema.parse({
      serviceId: this.serviceId,
      pid: process.pid,
      host: hostname(),
      workspace: this.workspacePath,
      startedAt: this.serviceStartedAt,
      runtime: this.buildId
    });
  }
  get ownerIdentity() {
    return this.operationOwner();
  }
  get info() {
    return {product: {name: 'Vilox', version: productVersion, apiVersion: 1, profiles: this.profiles.list()}};
  }
  async overview(input: unknown) {
    return {...this.info, ...(await workspaceSummary(this.store, input)), ...(await this.resourceState())};
  }
  private async assertCurrentRuntime() {
    if (!this.runtimeGuard) throw new Error('Runtime installation was not verified');
    if (this.buildId !== this.installedRuntimeId)
      throw Object.assign(new Error('Loaded runtime identity changed; reconnect the owning Service'), {
        code: 'RUNTIME_CHANGED'
      });
    await this.runtimeGuard.assert();
  }
  private assertOpen() {
    if (this.closed || this.closing) throw new Error('Vilox service is shutting down');
  }
  private createNetworkWorker(runId?: string, options: NetworkWorkerOptions = {}) {
    return new NetworkWorker(this.store, runId, {
      ...options,
      onCleanupFailure: (worker) => {
        this.pendingNetworkCleanup.set(worker.id, worker);
      },
      onClosed: (worker) => {
        this.pendingNetworkCleanup.delete(worker.id);
      }
    });
  }
  private trackCleanup(id: string, deviceId: string, completion: Promise<void>) {
    this.pendingAcquisitions.set(id, {deviceId, completion});
    this.pending.add(completion);
    const settled = () => {
      this.pending.delete(completion);
      if (this.pendingAcquisitions.get(id)?.completion === completion) this.pendingAcquisitions.delete(id);
    };
    void completion.then(settled, settled);
  }
  private async resourceState() {
    return {
      deviceReservations: this.devicePool.inventory,
      activeOperations: [...this.activeOperations].map(([id, {kind, startedAt, label, controller}]) => ({
        id,
        kind,
        startedAt,
        label,
        cancellationRequested: controller.signal.aborted
      })),
      pendingRecovery: await recoveryStatus(this.store),
      pendingCleanup: [
        ...[...this.admissionCleanup.keys()]
          .filter((id) => !this.activeOperations.has(id))
          .map((id) => ({id, deviceId: undefined, canRetry: true, phase: 'admission_cleanup'})),
        ...this.devicePool.inventory
          .filter((reservation) => reservation.cleanupPending)
          .map((reservation) => ({
            id: reservation.sessionId,
            deviceId: reservation.deviceId,
            canRetry: true,
            phase: 'pool_cleanup'
          })),
        ...[...this.pendingNetworkCleanup].map(([id]) => ({
          id,
          deviceId: undefined,
          canRetry: true,
          phase: 'network_cleanup'
        })),
        ...[...this.cleanupSessions].map(([id, session]) => ({
          id,
          deviceId: session.device.id,
          canRetry: true,
          phase: 'needs_cleanup'
        })),
        ...[...this.pendingAcquisitions]
          .filter(([id]) => !this.cleanupSessions.has(id))
          .map(([id, value]) => ({
            id,
            deviceId: value.deviceId,
            canRetry: false,
            phase: 'waiting_for_acquisition'
          }))
      ],
      debugSessions: this.inspection.listSessions()
    };
  }
  async state() {
    return readWorkspaceState({
      store: this.store,
      product: {name: 'Vilox', version: productVersion, apiVersion: 1, profiles: this.profiles.list()},
      suites: () => this.history.suiteResults(),
      batches: () => this.history.batchResults(),
      resources: () => this.resourceState()
    });
  }
  call<T = unknown>(method: string, input: unknown = {}): Promise<T> {
    this.assertOpen();
    const task = this.dispatch(method, input);
    this.pending.add(task);
    void task.then(
      () => this.pending.delete(task),
      () => this.pending.delete(task)
    );
    return task as Promise<T>;
  }
  private async dispatch(method: string, input: unknown = {}): Promise<unknown> {
    const handler = this.operations.get(method);
    if (handler) return handler(input);
    const operation = this.profiles.operation(method);
    if (operation) return operation(input);
    throw new Error(`Unknown operation ${method}`);
  }

  private async workspaceOperation(method: string, input: unknown): Promise<unknown> {
    switch (method) {
      case 'service.info':
        return this.info;
      case 'workspace.state':
        return this.state();
      case 'workspace.overview':
        return this.overview(input);
      case 'workspace.record': {
        const value = WorkspaceRecordInputSchema.parse(input);
        if (value.collection === 'suites') return (await this.history.suiteResults(value.id))[0];
        if (value.collection === 'batches') return (await this.history.batchResults(value.id))[0];
        return this.store.get(workspaceRecordKind(value.collection), value.id);
      }
      case 'profile.list':
        return this.profiles.list();
      case 'run.status':
        return this.store.list('run-status');
      case 'service.operations':
        return this.operations.describe();
      case 'workspace.search':
        return workspaceSearch(this.store, input);
      case 'workspace.preferences.get':
        return readStudioPreferences(this.store);
      case 'workspace.preferences.save':
        await this.assertCurrentRuntime();
        return saveStudioPreferences(this.store, input);
      default:
        throw new Error('Unknown workspace operation ' + method);
    }
  }

  close(): Promise<void> {
    if (this.closed) return Promise.resolve();
    if (this.closing) return this.closing;
    const closing = (async () => {
      this.devicePool.close();
      for (const {controller} of this.activeOperations.values())
        controller.abort(new Error('Service is shutting down'));
      while (this.pending.size) await Promise.allSettled([...this.pending]);
      const errors: unknown[] = [];
      try {
        await this.inspection.closeAll();
      } catch (error) {
        errors.push(error);
      }
      for (const [id, session] of this.cleanupSessions)
        try {
          await session.close();
          this.cleanupSessions.delete(id);
        } catch (error) {
          errors.push(error);
        }
      try {
        await this.networkRuntimePool.close();
      } catch (error) {
        errors.push(error);
      }
      for (const [id, worker] of this.pendingNetworkCleanup)
        try {
          await worker.stop();
          this.pendingNetworkCleanup.delete(id);
        } catch (error) {
          errors.push(error);
        }
      for (const [id, cleanup] of this.admissionCleanup)
        try {
          await cleanup();
          this.admissionCleanup.delete(id);
        } catch (error) {
          errors.push(error);
        }
      try {
        await this.devicePool.closeReservations();
      } catch (error) {
        errors.push(error);
      }
      if (errors.length) throw new AggregateError(errors, 'Service cleanup failed');
      // The caller created the Store and closes it after its own final metadata
      // and ownership teardown. Service closes only the resources it acquired.
      this.closed = true;
    })();
    this.closing = closing;
    void closing.then(
      () => {
        if (this.closing === closing) this.closing = undefined;
      },
      () => {
        if (this.closing === closing) this.closing = undefined;
      }
    );
    return closing;
  }
}
