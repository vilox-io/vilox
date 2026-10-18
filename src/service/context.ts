import type {
  DeviceAllocator,
  Project,
  TestProfile,
  WrightModel,
  ScreenTextProviderFactory
} from '@vilox/wright';
import type {DevicePool, DeviceSession} from '@vilox/device/integration';
import type {Store} from '../store.js';
import type {ProfileRegistry} from '../profiles.js';
import type {NetworkWorker, NetworkWorkerOptions} from '../network.js';
import type {NetworkRuntimePool} from '../network-runtime-pool.js';
import type {MockAdmissionOptions} from '../network-admission.js';

export interface ActiveOperation {
  kind: 'run' | 'batch' | 'suite' | 'exploration' | 'device' | 'planning' | 'admission';
  controller: AbortController;
  startedAt: string;
  label: string;
}

export interface ServiceOwner {
  serviceId: string;
  pid: number;
  host: string;
  workspace: string;
  startedAt: string;
  runtime: string;
}

/** References to the one owning Service. Domain composition never acquires a second owner. */
export interface ServiceContext {
  readonly store: Store;
  readonly runtimeId: string;
  readonly workspacePath: string | undefined;
  readonly deviceAllocator: DeviceAllocator;
  readonly devicePool: DevicePool;
  readonly modelFactory: (project: Project, profile: TestProfile) => WrightModel | undefined;
  readonly screenTextProviderFactory: ScreenTextProviderFactory;
  readonly profiles: ProfileRegistry;
  readonly cleanupSessions: Map<string, DeviceSession>;
  readonly pendingNetworkCleanup: Map<string, NetworkWorker>;
  readonly admissionCleanup: Map<string, () => Promise<void>>;
  readonly admissionOptions: Omit<MockAdmissionOptions, 'retain' | 'release'>;
  readonly networkRuntimePool: NetworkRuntimePool;
  readonly pendingAcquisitions: Map<string, {deviceId: string; completion: Promise<void>}>;
  readonly activeOperations: Map<string, ActiveOperation>;
  readonly pending: Set<Promise<unknown>>;
  assertOpen(): void;
  assertCurrentRuntime(): Promise<void>;
  operationOwner(): ServiceOwner;
  createNetworkWorker(runId?: string, options?: NetworkWorkerOptions): NetworkWorker;
  trackCleanup(id: string, deviceId: string, completion: Promise<void>): void;
  dispatch(method: string, input?: unknown): Promise<unknown>;
}
