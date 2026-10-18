import {DeviceOperationSchema, deviceOperation, describeSystemOperations} from '@vilox/device/integration';
import {
  recoverDevice,
  recoverNativeWda,
  recoverIosByReboot,
  recoverIosAfterManualReboot,
  recoverNetwork
} from '../recovery.js';
import {recoverHarmonyHelper, reconcileHarmonyHelperRemoval} from '../harmony-recovery.js';
import {HarmonyHelperRecoveryInputSchema} from '@vilox/device/integration';
import {doctor, DoctorInputSchema} from '../diagnostics.js';
import {id} from '../store.js';
import {helperStatus, installHelper} from '../helper-install.js';
import {prepareCertificate} from '../certificates.js';
import {z} from 'zod';
import {
  AndroidDriver,
  deviceCapabilities,
  describeActions,
  describeApplicationOperations,
  ActionRejectedError,
  DeviceSession
} from '@vilox/device/integration';
import type {Device} from '@vilox/device/protocol';
import {networkCapabilities} from '../traffic-provider.js';
import {
  platformConnectionOperation,
  PlatformConnectionInputSchema,
  adbPath,
  DeviceLock,
  persistDeviceLeaseIntent
} from '@vilox/device/integration';
import type {ServiceContext} from './context.js';
import type {InspectionService} from './inspection.js';

export class DeviceService {
  constructor(
    private readonly context: ServiceContext,
    private readonly inspection: Pick<InspectionService, 'completeCleanup'>
  ) {}

  readonly methods = [
    'cleanup.retry',
    'cleanup.ios.reboot',
    'cleanup.ios.manual-reboot',
    'cleanup.harmony.helper',
    'cleanup.harmony.helper.reconcile',
    'operation.cancel',
    'device.operations',
    'device.execute',
    'devices',
    'doctor',
    'device.wireless',
    'device.connection',
    'helper.status',
    'helper.install',
    'network.certificate'
  ] as const;

  async deviceOperation(input: unknown) {
    await this.context.assertCurrentRuntime();
    const request = DeviceOperationSchema.parse(input),
      device = (await this.context.deviceAllocator.list()).find((d) => d.id === request.deviceId);
    if (!device || !['device', 'driver_unavailable'].includes(device.status))
      throw new ActionRejectedError('Selected device is not online or authorized');
    const capability = [...describeApplicationOperations(device), ...describeSystemOperations(device)].find(
      (c) => c.operation === request.operation
    )!;
    if (capability.availability !== 'available')
      throw Object.assign(new Error('Device operation requires platform setup'), {
        code: 'UNSUPPORTED_CAPABILITY'
      });
    const operationId = id('device_operation'),
      controller = new AbortController();
    this.context.activeOperations.set(operationId, {
      kind: 'device',
      controller,
      startedAt: new Date().toISOString(),
      label: '设备操作'
    });
    let owner: DeviceSession | undefined, failure: unknown;
    try {
      owner = await DeviceSession.acquire(this.context.deviceAllocator, this.context.store, device, {
        signal: controller.signal,
        onCleanupFailure: (session) => {
          this.context.cleanupSessions.set(operationId, session);
        }
      });
      controller.signal.throwIfAborted();
      await this.context.store.event(operationId, 'device_operation_started', {
        request: request.operation === 'clipboard.write' ? {...request, text: '[WITHHELD]'} : request,
        device
      });
      const result = await owner.run(() =>
        deviceOperation(device, owner!.driver, request, controller.signal, owner!.ownership)
      );
      await this.context.store.event(operationId, 'device_operation_completed', {
        result: request.operation === 'clipboard.read' ? {text: '[WITHHELD]'} : result
      });
      return {
        operationId,
        deviceId: device.id,
        operation: request.operation,
        result,
        cancellationRequested: controller.signal.aborted
      };
    } catch (error) {
      failure = error;
      await this.context.store.event(operationId, 'device_operation_failed', {
        message: error instanceof Error ? error.message : String(error)
      });
      throw error;
    } finally {
      try {
        if (owner) await owner.close();
      } catch (error) {
        this.context.cleanupSessions.set(operationId, owner!);
        if (failure)
          throw new AggregateError(
            [failure, error],
            (failure instanceof Error ? failure.message : String(failure)) +
              '; device cleanup remains pending',
            {cause: failure}
          );
        throw error;
      } finally {
        this.context.activeOperations.delete(operationId);
      }
    }
  }

  async helperOperation(input: unknown, install: boolean) {
    await this.context.assertCurrentRuntime();
    const {deviceId} = z.object({deviceId: z.string()}).strict().parse(input),
      device = (await this.context.deviceAllocator.list()).find((candidate) => candidate.id === deviceId);
    if (!device || device.platform !== 'android' || device.status !== 'device')
      throw new ActionRejectedError('Helper operation requires an online Android device');
    const operationId = id('helper_operation'),
      controller = new AbortController();
    this.context.activeOperations.set(operationId, {
      kind: 'device',
      controller,
      startedAt: new Date().toISOString(),
      label: '设备操作'
    });
    let owner: DeviceSession | undefined, failure: unknown;
    try {
      owner = await DeviceSession.acquire(this.context.deviceAllocator, this.context.store, device, {
        signal: controller.signal,
        onCleanupFailure: (session) => {
          this.context.cleanupSessions.set(operationId, session);
        }
      });
      if (!(owner.driver instanceof AndroidDriver))
        throw new ActionRejectedError('Helper operation requires the local Android driver');
      const driver = owner.driver;
      controller.signal.throwIfAborted();
      await this.context.store.event(operationId, 'helper_operation_started', {
        deviceId,
        operation: install ? 'install' : 'status'
      });
      const result = await owner.run(() =>
        install ? installHelper(device, driver) : helperStatus(device, driver)
      );
      controller.signal.throwIfAborted();
      await this.context.store.event(operationId, 'helper_operation_completed', {ready: result.ready});
      return result;
    } catch (error) {
      failure = error;
      await this.context.store.event(operationId, 'helper_operation_failed', {
        message: error instanceof Error ? error.message : String(error)
      });
      throw error;
    } finally {
      try {
        if (owner) await owner.close();
      } catch (cleanup) {
        this.context.cleanupSessions.set(operationId, owner!);
        await this.context.store.event(operationId, 'helper_cleanup_failed', {
          deviceId,
          sessionId: owner!.id
        });
        throw Object.assign(
          new AggregateError(
            failure ? [failure, cleanup] : [cleanup],
            `Helper cleanup incomplete; retry ${operationId}`
          ),
          {code: 'RECOVERY_REQUIRED', diagnostic: {operationId, deviceId}}
        );
      } finally {
        this.context.activeOperations.delete(operationId);
      }
    }
  }

  async handle(method: string, input: unknown = {}): Promise<unknown> {
    switch (method) {
      case 'cleanup.retry': {
        const {id} = z
          .object({id: z.string().min(1)})
          .strict()
          .parse(input);
        const admission = this.context.admissionCleanup.get(id);
        if (admission) {
          await admission();
          this.context.admissionCleanup.delete(id);
          return {id, released: true};
        }
        if (
          this.context.devicePool.inventory.some(
            (reservation) => reservation.sessionId === id && reservation.cleanupPending
          )
        ) {
          await this.context.devicePool.retryCleanup(id);
          return {id, released: true};
        }
        if (await this.context.networkRuntimePool.retryCleanup(id)) {
          this.context.pendingNetworkCleanup.delete(id);
          return {id, released: true};
        }
        const network = this.context.pendingNetworkCleanup.get(id);
        if (network) {
          await network.stop();
          this.context.pendingNetworkCleanup.delete(id);
          return {id, released: true};
        }
        const session = this.context.cleanupSessions.get(id);
        if (!session)
          return id.startsWith('network_')
            ? recoverNetwork(this.context.store, id)
            : id.startsWith('session_')
              ? recoverNativeWda(this.context.store, this.context.deviceAllocator, id)
              : recoverDevice(this.context.store, this.context.deviceAllocator, id);
        await session.close();
        await this.inspection.completeCleanup(id);
        this.context.cleanupSessions.delete(id);
        await this.context.store.event(id, 'cleanup_recovered', {});
        return {id, released: true};
      }
      case 'cleanup.ios.reboot':
        return recoverIosByReboot(this.context.store, this.context.deviceAllocator, input);
      case 'cleanup.ios.manual-reboot':
        return recoverIosAfterManualReboot(this.context.store, this.context.deviceAllocator, input);
      case 'cleanup.harmony.helper': {
        await this.context.assertCurrentRuntime();
        const request = HarmonyHelperRecoveryInputSchema.parse(input),
          operationId = id('device_operation'),
          controller = new AbortController();
        this.context.activeOperations.set(operationId, {
          kind: 'device',
          controller,
          startedAt: new Date().toISOString(),
          label: 'Explicit Harmony helper removal recovery'
        });
        try {
          return {
            operationId,
            ...(await recoverHarmonyHelper(
              this.context.store,
              this.context.deviceAllocator,
              request,
              controller.signal
            ))
          };
        } finally {
          this.context.activeOperations.delete(operationId);
        }
      }
      case 'cleanup.harmony.helper.reconcile': {
        await this.context.assertCurrentRuntime();
        return reconcileHarmonyHelperRemoval(this.context.store, this.context.deviceAllocator, input);
      }
      case 'operation.cancel': {
        const {id} = z
          .object({id: z.string().min(1)})
          .strict()
          .parse(input);
        const operation = this.context.activeOperations.get(id);
        if (!operation) throw new Error('Operation is not active');
        operation.controller.abort(new Error('Operation cancelled'));
        return {id, cancellationRequested: true};
      }
      case 'device.operations': {
        const value = z.object({deviceId: z.string().optional()}).strict().parse(input);
        const devices = await this.context.deviceAllocator.list();
        return devices
          .filter((device) => !value.deviceId || device.id === value.deviceId)
          .map((device) => ({
            device,
            capabilities: {...deviceCapabilities(device), network: networkCapabilities(device)},
            operations: [...describeApplicationOperations(device), ...describeSystemOperations(device)],
            actions: describeActions(device)
          }));
      }
      case 'device.execute':
        return this.deviceOperation(input);
      case 'devices':
        return this.context.deviceAllocator.list();
      case 'doctor':
        return doctor(DoctorInputSchema.parse(input ?? {}));
      case 'device.wireless':
      case 'device.connection': {
        const value = PlatformConnectionInputSchema.parse(input),
          ports = value.platform === 'android' ? {adb: await adbPath()} : {};
        if (value.operation !== 'discover') await this.context.assertCurrentRuntime();
        if (
          value.operation === 'discover' ||
          (!value.deviceId && value.platform === 'android' && value.operation === 'pair')
        )
          return platformConnectionOperation(value, ports);
        if (!value.deviceId) throw Error('Exact stable device identity required');
        const device: Device = {
            id: value.deviceId,
            name: value.deviceId,
            platform: value.platform,
            kind: 'physical',
            status: 'device'
          },
          sessionId = id('session'),
          lock = new DeviceLock();
        await persistDeviceLeaseIntent(this.context.store, device, sessionId);
        await lock.acquire(this.context.store, value.deviceId, sessionId);
        try {
          return await platformConnectionOperation(value, ports);
        } finally {
          await lock.release();
        }
      }
      case 'helper.status':
        return this.helperOperation(input, false);
      case 'helper.install':
        return this.helperOperation(input, true);
      case 'network.certificate': {
        const value = z.object({deviceId: z.string().optional()}).strict().parse(input);
        const device = value.deviceId
          ? (await this.context.deviceAllocator.list()).find((candidate) => candidate.id === value.deviceId)
          : undefined;
        if (value.deviceId && !device) throw new Error('Unknown device');
        const worker = this.context.createNetworkWorker();
        try {
          return await prepareCertificate(this.context.store, worker, device);
        } finally {
          await worker.stop();
        }
      }
      default:
        throw new Error('Unknown devices operation ' + method);
    }
  }
}
