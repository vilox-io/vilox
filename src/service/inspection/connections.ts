import {
  UnsupportedDeviceOperation,
  ActionRejectedError,
  LocalDriverRecord,
  AndroidChannelReceiptSchema
} from '@vilox/device/integration';
import {z} from 'zod';
import {ConnectionStateInputSchema, ConnectionReconcileInputSchema} from '../../connection-input.js';
import type {ServiceContext} from '../context.js';
import type {DebugSessions} from './sessions.js';

export class InspectionConnections {
  constructor(
    private readonly context: Pick<ServiceContext, 'assertCurrentRuntime' | 'cleanupSessions' | 'operationOwner' | 'store'>,
    private readonly sessions: Pick<DebugSessions, 'values' | 'debugSession'>
  ) {}

  private connectionOwner(id: string) {
    const debug = [...this.sessions.values()].find(
      (session) => session.id === id || session.owner.id === id
    );
    const owner =
      debug?.owner ??
      this.context.cleanupSessions.get(id) ??
      [...this.context.cleanupSessions.values()].find((session) => session.id === id);
    return {debug, owner};
  }

  async connectionState(input: unknown) {
    const {id} = ConnectionStateInputSchema.parse(input),
      {debug, owner} = this.connectionOwner(id);
    if (owner) {
      let record: z.infer<typeof LocalDriverRecord> | undefined;
      if (owner.device.platform === 'android')
        try {
          record = LocalDriverRecord.parse(await this.context.store.get('native-drivers', owner.id));
        } catch (error: any) {
          if (error.code !== 'ENOENT') throw error;
        }
      return {
        id,
        nativeSessionId: owner.id,
        deviceId: owner.device.id,
        liveOwner: true,
        persistence: record ? 'native-driver-journal' : 'memory_only',
        driverState: record?.state,
        uncertain: record?.uncertain,
        channel: owner.driver.connectionState?.(),
        outcomeUnknown: debug?.outcomeUnknown,
        requiresObservation: debug?.needsObservation
      };
    }
    const record = LocalDriverRecord.parse(await this.context.store.get('native-drivers', id));
    return {
      id,
      nativeSessionId: record.sessionId,
      deviceId: record.deviceId,
      liveOwner: false,
      channel: record.androidChannel,
      driverState: record.state,
      uncertain: record.uncertain,
      note: 'Durable history only. An exited owner or missing port is not native closure proof; this endpoint does not acquire a device.'
    };
  }

  async reconcileConnection(input: unknown) {
    const {id, wirelessAddress, ...request} = ConnectionReconcileInputSchema.parse(input),
      {debug, owner} = this.connectionOwner(id);
    if (!owner || owner.device.platform !== 'android' || !owner.driver.reconcileConnection)
      throw Object.assign(
        new ActionRejectedError(
          'Android reconciliation requires the original live owner; inspect connection.state and retained recovery records'
        ),
        {code: 'RECOVERY_REQUIRED'}
      );
    await this.context.assertCurrentRuntime();
    await this.context.store.event(id, 'android_channel_reconciliation_requested', {
      nativeSessionId: owner.id,
      deviceId: owner.device.id,
      serviceOwner: this.context.operationOwner(),
      ...request
    });
    // A new channel makes all old targets stale. Even a failed attempt must not
    // clear the original unknown input or reopen a failed cleanup queue.
    if (debug) debug.needsObservation = true;
    try {
      const receipt = AndroidChannelReceiptSchema.parse(
        await owner.reconcileConnection(request, wirelessAddress)
      );
      if (
        receipt.status !== 'proved' ||
        !receipt.healthRequestId ||
        !receipt.nativeQuiescent ||
        !receipt.retiredPrevious ||
        receipt.candidateCleanupPending ||
        receipt.requestId !== request.requestId ||
        receipt.expectedGeneration !== request.expectedGeneration ||
        receipt.expectedHelperInstance !== request.expectedHelperInstance ||
        receipt.generation !== request.expectedGeneration + 1
      )
        throw new Error('Android channel recovery receipt does not prove the requested binding');
      await this.context.store.event(id, 'android_channel_reconciled', {nativeSessionId: owner.id, receipt});
      return {
        id,
        nativeSessionId: owner.id,
        deviceId: owner.device.id,
        receipt,
        released: false,
        requiresObservation: true,
        outcomeUnknown: debug?.outcomeUnknown,
        businessOutcome: 'unchanged'
      };
    } catch (error) {
      await this.context.store.event(id, 'android_channel_reconciliation_failed', {
        nativeSessionId: owner.id,
        requestId: request.requestId,
        channel: owner.driver.connectionState?.()
      });
      throw error;
    }
  }

  async runHistory(input: unknown) {
    const session = this.sessions.debugSession(z.object({id: z.string()}).strict().parse(input).id);
    if (!session.driver.runHistory)
      throw new UnsupportedDeviceOperation('This platform has no Run diagnostics');
    return session.driver.runHistory();
  }
}
