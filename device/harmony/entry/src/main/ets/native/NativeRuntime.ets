import util from '@ohos.util';
import connection from '@ohos.net.connection';
import { abilityDelegatorRegistry } from '@kit.TestKit';
import { NativeCommand, NativeExecutionReply, NativeExecutionStatus, NativeSessionStopResult, NativeHello, NativeAppContext,
  NativeActRequest, NativeActResult, NativeDefaultHTTPProxy } from '../protocol/Generated';
import { ExecutionSession, ExecutionTask, ExecutionAdmissionFailure, ExecutionStopped } from './ExecutionSession';
import { Bootstrap } from './Connection';
import { NativeExecutor, Capture } from './NativeExecutor';
import { UiTestBackend } from './UiTestBackend';
import { NativeObservationFailure, ObservationFailureCode, CaptureStage, nativeSDKCode } from './NativeReadError';
import { actNow } from './NativeAct';
import { runtimeBootIdentity } from './RuntimeBoot';
import { EditorLayoutReader } from './EditorLayout';
import { UiTestLease, UiTestLaneTimeout } from './UiTestLane';

// Owns one execution session and one SDK lane for its entire lifetime. HTTP
// connections own no mutable UI state and cannot turn EOF into cancellation.
export class NativeRuntime {
  private session: ExecutionSession;
  private executor: NativeExecutor;
  private config: Bootstrap;
  private driver: UiTestBackend;
  private editor: EditorLayoutReader;
  private opening: boolean = false;
  private output: (message: string) => void;
  constructor(config: Bootstrap, driver: UiTestBackend, editor: EditorLayoutReader, output: (message: string) => void) {
    this.config = config; this.driver = driver;
    this.output = output;
    this.editor = editor;
    this.session = new ExecutionSession(util.generateRandomUUID(true));
    this.executor = new NativeExecutor(this.session, driver, output, this.editor);
  }
  private async qualifySDK(): Promise<void> {
    // AbilityDelegator's shell executor belongs to the original aa-test
    // observer, which can die while this HTTP server and UiTest survive.
    // Qualify that original SDK channel before admitting a new binding or
    // session; an HTTP hello alone cannot establish execution readiness.
    let result: abilityDelegatorRegistry.ShellCmdResult | undefined;
    let sdkCode: number | undefined;
    try {
      result = await abilityDelegatorRegistry.getAbilityDelegator().executeShellCommand('echo ' + this.config.preparationId, 0);
    } catch (error) { sdkCode = nativeSDKCode(error as Object); }
    const confirmed = result !== undefined && result.exitCode === 0 && result.stdResult === this.config.preparationId + '\n';
    this.output('VILOX_SDK_QUALIFICATION ' + JSON.stringify({ preparationId: this.config.preparationId,
      sessionId: this.session.id, confirmed: confirmed, exitCode: result?.exitCode, sdkCode: sdkCode }));
    if (!confirmed) {
      throw new ExecutionAdmissionFailure('HARMONY_TEST_OBSERVER_UNAVAILABLE');
    }
  }
  private async acquireLane(deadline?: number): Promise<UiTestLease> {
    try {
      return await this.driver.acquireOperation(deadline);
    } catch (error) {
      if (error instanceof UiTestLaneTimeout) { throw new ExecutionAdmissionFailure('TIMEOUT'); }
      throw error as Error;
    }
  }
  async hello(deviceId: string, verifySDK: boolean = false): Promise<NativeHello> {
    if (deviceId !== this.config.deviceId) { throw new ExecutionAdmissionFailure('NATIVE_DEVICE_CHANGED'); }
    if (verifySDK) {
      const task = this.session.beginRead(this.session.id);
      try { await this.qualifySDK(); this.session.check(task); }
      finally { this.session.finish(task); }
    }
    const result: NativeHello = { protocolVersion: '2.0.0', deviceId: deviceId, platform: 'harmony',
      session: this.session.status(), capabilities: this.executor.capabilities() };
    const boot = runtimeBootIdentity();
    if (boot !== undefined) { result.bootIdentity = boot; }
    return result;
  }
  status(id: string): NativeExecutionStatus { this.session.requireSession(id); return this.session.status(); }
  stop(id: string): NativeSessionStopResult { return this.session.stop(id); }
  async open(id: string): Promise<NativeHello> {
    this.session.requireSession(id);
    if (this.opening || this.session.status().state !== 'stopped') {
      throw new ExecutionAdmissionFailure('NATIVE_SESSION_NOT_STOPPED');
    }
    this.opening = true;
    try {
      // Keep the stopped session until its original SDK observer has
      // qualified; opening cannot repair a dead observer.
      await this.qualifySDK();
      const lease = await this.acquireLane();
      try {
        await this.executor.close();
      } finally {
        lease.release();
      }
      this.session = new ExecutionSession(util.generateRandomUUID(true));
      this.executor = new NativeExecutor(this.session, this.driver, this.output, this.editor);
      return await this.hello(this.config.deviceId);
    } finally { this.opening = false; }
  }
  private actResult(request: NativeActRequest, failure: string): NativeActResult {
    return { actionId: request.actionId, sessionId: request.sessionId, effect: 'not_applied', failure: failure,
      timing: { resolve: 0, wait: 0, act: 0, verify: 0 } };
  }
  async act(request: NativeActRequest): Promise<NativeActResult> {
    let task: ExecutionTask;
    try {
      const params: Record<string, Object> = {};
      const command: NativeCommand = { protocolVersion: request.protocolVersion, requestId: request.actionId,
        sessionId: request.sessionId, sequence: request.sequence, timeoutMs: request.timeoutMs, operation: 'act', params: params };
      task = this.session.begin(command);
      task.deadline = actNow() + request.timeoutMs;
    } catch (error) {
      const code = error instanceof ExecutionAdmissionFailure ? error.code : '';
      return this.actResult(request, code === 'NATIVE_SESSION_CHANGED' ? 'SESSION_CHANGED' : code === 'NATIVE_SESSION_BUSY' ?
        'SESSION_BUSY' : 'SESSION_STOPPING');
    }
    let lease: UiTestLease | undefined;
    let executed = false;
    // Admission settles in this finally whatever the executor or cleanup does.
    try {
      let result: NativeActResult;
      try {
        lease = await this.acquireLane(task.deadline);
        this.session.check(task);
        executed = true;
        result = await this.executor.act(request, task);
      }
      catch (error) {
        const timedOut = error instanceof ExecutionAdmissionFailure && error.code === 'TIMEOUT';
        const stopped = error instanceof ExecutionStopped || this.session.status().state === 'stopping';
        result = this.actResult(request, task.effectUncertain ? 'INJECTION_UNCONFIRMED' :
          stopped ? 'CANCELLED' : timedOut ? 'TIMEOUT' : 'INJECTION_FAILED');
        result.effect = task.effectUncertain ? 'unknown' : task.completedEffects > 0 ? 'applied' : 'not_applied';
      }
      if (executed && !task.inFlight && !task.cleanupAttempted) {
        task.cleanupAttempted = true;
        try { await this.driver.cleanupOwned(true); }
        catch (error) {
          // Cleanup uncertainty cannot erase a settled SDK input completion.
          if (result.failure === undefined) { result.failure = 'CAPTURE_FAILED'; }
        }
      }
      if (result.failure === undefined && this.session.status().state === 'stopping') { result.failure = 'CANCELLED'; }
      if (result.failure === undefined && task.deadline !== undefined && actNow() >= task.deadline) { result.failure = 'TIMEOUT'; }
      return result;
    } finally {
      try { this.session.finish(task); }
      finally { if (lease !== undefined) { lease.release(); } }
    }
  }
  async execute(command: NativeCommand): Promise<NativeExecutionReply> {
    let task: ExecutionTask;
    try {
      task = this.session.begin(command);
      task.deadline = actNow() + command.timeoutMs;
    }
    catch (error) {
      const code = error instanceof ExecutionAdmissionFailure ? error.code : 'NATIVE_REQUEST_INVALID';
      return this.session.reply(command, 'rejected', code);
    }
    let lease: UiTestLease | undefined;
    let executed = false;
    // Admission settles in this finally whatever the executor or cleanup does.
    try {
      let result: NativeExecutionReply;
      try {
        this.session.check(task);
        lease = await this.acquireLane(task.deadline);
        this.session.check(task);
        executed = true;
        result = await this.executor.execute(command, task);
      }
      catch (error) {
        const uncertain = task.effectUncertain;
        const timedOut = error instanceof ExecutionAdmissionFailure && error.code === 'TIMEOUT';
        const stopped = error instanceof ExecutionStopped || this.session.status().state === 'stopping';
        result = this.session.reply(command, uncertain || stopped ? 'interrupted' : task.completedEffects > 0 ? 'failed' : 'rejected',
          uncertain ? 'NATIVE_SDK_COMPLETION_UNCONFIRMED' : stopped ? 'NATIVE_SESSION_STOPPING' : timedOut ? 'TIMEOUT' : 'NATIVE_OPERATION_FAILED', task.completedEffects > 0);
      }
      if (executed && !task.inFlight && !task.cleanupAttempted) {
        task.cleanupAttempted = true;
        try { await this.driver.cleanupOwned(true); }
        catch (error) {
          result = this.session.reply(command, task.completedEffects > 0 ? 'failed' : 'interrupted',
            task.effectUncertain ? 'NATIVE_SDK_COMPLETION_UNCONFIRMED' : 'NATIVE_CLEANUP_UNCONFIRMED', task.completedEffects > 0);
        }
      }
      if (this.session.status().state === 'stopping' && result.status !== 'interrupted') {
        result = this.session.reply(command, 'interrupted', 'NATIVE_SESSION_STOPPING', task.completedEffects > 0);
      }
      if (result.status === 'completed' && actNow() >= task.deadline!) {
        result = this.session.reply(command, task.completedEffects > 0 ? 'failed' : 'rejected', 'TIMEOUT', task.completedEffects > 0);
      }
      return result;
    } finally {
      try { this.session.finish(task); }
      finally { if (lease !== undefined) { lease.release(); } }
    }
  }
  private async read<T>(id: string, action: (current: () => void) => Promise<T>, current?: () => void): Promise<T> {
    let task: ExecutionTask;
    try { task = this.session.beginRead(id); }
    catch (error) {
      const code = error instanceof ExecutionAdmissionFailure && error.code === 'NATIVE_SESSION_CHANGED' ?
        ObservationFailureCode.SessionChanged : error instanceof ExecutionAdmissionFailure && error.code === 'NATIVE_SESSION_BUSY' ?
        ObservationFailureCode.Busy : ObservationFailureCode.SessionStopping;
      throw new NativeObservationFailure(code);
    }
    let lease: UiTestLease | undefined;
    // Admission settles in this finally whatever the read or cleanup does.
    try {
      lease = await this.acquireLane();
      const check = (): void => { this.session.check(task); if (current) { current(); } };
      let result: T | undefined;
      let failure: Object | undefined;
      try { result = await action(check); }
      catch (error) {
        failure = this.session.status().state === 'stopping' ? new NativeObservationFailure(ObservationFailureCode.SessionStopping) : error as Object;
      }
      task.cleanupAttempted = true;
      try { await this.driver.cleanupOwned(true); }
      catch (error) {
        if (failure instanceof NativeObservationFailure) { failure.recordStage(CaptureStage.Cleanup, error); }
        else { failure = new NativeObservationFailure(ObservationFailureCode.CaptureFailed, CaptureStage.Cleanup, error); }
      }
      try {
        if (failure !== undefined) { throw failure as Error; }
        check(); this.executor.commitRead(); return result as T;
      } finally { this.executor.discardRead(); }
    } finally {
      try { this.session.finish(task); }
      finally { if (lease !== undefined) { lease.release(); } }
    }
  }
  async observe(id: string, projection: string, current?: () => void): Promise<Capture> {
    return this.read(id, (check: () => void) => this.executor.observe(projection, check), current);
  }
  async appContext(id: string, current?: () => void): Promise<NativeAppContext> {
    const app = await this.read(id, async (check: () => void) => {
      check(); const app = await this.executor.appContext(id, check); check(); return app;
    }, current);
    return { deviceId: this.config.deviceId, sessionId: id, appContext: app };
  }
  async defaultHttpProxy(id: string, current?: () => void): Promise<NativeDefaultHTTPProxy> {
    const proxy: connection.HttpProxy = await this.read(id, async (check: () => void) => {
      check();
      // The system proxy read answers from connection manager state inside the
      // session read admission: session identity and read lifetime are validated
      // for this exact instance before and after the SDK call. Only host and
      // port cross the boundary; the SDK object may carry credentials that must
      // never leave the device.
      const value: connection.HttpProxy = await connection.getDefaultHttpProxy();
      check();
      return value;
    }, current);
    return { deviceId: this.config.deviceId, sessionId: id, host: proxy.host, port: proxy.port };
  }
}
