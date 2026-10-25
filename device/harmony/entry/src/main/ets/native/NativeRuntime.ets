import util from '@ohos.util';
import { NativeCommand, NativeExecutionReply, NativeExecutionStatus, NativeSessionStopResult, NativeHello, NativeCandidate, NativeAppContext } from '../protocol/Generated';
import { ExecutionSession, ExecutionTask, ExecutionAdmissionFailure } from './ExecutionSession';
import { Bootstrap } from './Connection';
import { NativeExecutor, Capture } from './NativeExecutor';
import { UiTestBackend } from './UiTestBackend';
import { NativeObservationFailure, ObservationFailureCode, CaptureStage } from './NativeReadError';

// Owns one execution session and one SDK lane for its entire lifetime. HTTP
// connections own no mutable UI state and cannot turn EOF into cancellation.
export class NativeRuntime {
  private session: ExecutionSession;
  private executor: NativeExecutor;
  private config: Bootstrap;
  private driver: UiTestBackend;
  private opening: boolean = false;
  constructor(config: Bootstrap, driver: UiTestBackend) {
    this.config = config; this.driver = driver;
    this.session = new ExecutionSession(util.generateRandomUUID(true));
    this.executor = new NativeExecutor(this.session, config.allowedApps, driver);
  }
  hello(deviceId: string): NativeHello {
    if (deviceId !== this.config.deviceId) { throw new ExecutionAdmissionFailure('NATIVE_DEVICE_CHANGED'); }
    return { protocolVersion: '2.0.0', deviceId: deviceId, platform: 'harmony',
      session: this.session.status(), capabilities: this.executor.capabilities() };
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
      await this.executor.close();
      this.session = new ExecutionSession(util.generateRandomUUID(true));
      this.executor = new NativeExecutor(this.session, this.config.allowedApps, this.driver);
      return this.hello(this.config.deviceId);
    } catch (error) {
      // Failed cleanup cannot open admission to resources whose lifetime is
      // uncertain. Only an owned platform executor restart can replace them.
      this.session.requireRestart();
      throw error as Error;
    } finally { this.opening = false; }
  }
  async execute(command: NativeCommand): Promise<NativeExecutionReply> {
    let task: ExecutionTask;
    try { task = this.session.begin(command); }
    catch (error) {
      const code = error instanceof ExecutionAdmissionFailure ? error.code : 'NATIVE_REQUEST_INVALID';
      return this.session.reply(command, 'rejected', code);
    }
    let result: NativeExecutionReply;
    let uncertain = false;
    try { result = await this.executor.execute(command, task); }
    catch (error) {
      uncertain = task.inFlight;
      const stopped = this.session.status().state === 'stopping';
      result = this.session.reply(command, uncertain || stopped ? 'interrupted' : task.completedEffects > 0 ? 'failed' : 'rejected',
        uncertain ? 'NATIVE_SDK_COMPLETION_UNCONFIRMED' : stopped ? 'NATIVE_SESSION_STOPPING' : 'NATIVE_OPERATION_FAILED', task.completedEffects > 0);
    }
    if (!uncertain) {
      try { await this.driver.cleanup(true); }
      catch (error) {
        uncertain = true;
        result = this.session.reply(command, 'interrupted', 'NATIVE_CLEANUP_UNCONFIRMED', task.completedEffects > 0);
      }
    }
    if (this.session.status().state === 'stopping' && result.status !== 'interrupted') {
      result = this.session.reply(command, 'interrupted', 'NATIVE_SESSION_STOPPING', task.completedEffects > 0);
    }
    this.session.finish(task, uncertain);
    return result;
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
    const check = (): void => { this.session.check(task); if (current) { current(); } };
    let uncertain = false;
    let result: T | undefined;
    let failure: Object | undefined;
    try { result = await action(check); }
    catch (error) {
      failure = this.session.status().state === 'stopping' ? new NativeObservationFailure(ObservationFailureCode.SessionStopping) : error as Object;
    }
    try { await this.driver.cleanup(true); }
    catch (error) {
      uncertain = true;
      if (failure instanceof NativeObservationFailure) { failure.recordStage(CaptureStage.Cleanup, error); }
      else { failure = new NativeObservationFailure(ObservationFailureCode.CaptureFailed, CaptureStage.Cleanup, error); }
    }
    try {
      if (failure !== undefined) { throw failure as Error; }
      check(); this.executor.commitRead(); return result as T;
    } finally { this.executor.discardRead(); this.session.finish(task, uncertain); }
  }
  async observe(id: string, projection: string, current?: () => void): Promise<Capture> {
    return this.read(id, (check: () => void) => this.executor.observe(projection, check), current);
  }
  async candidate(id: string, current?: () => void): Promise<NativeCandidate> {
    return this.read(id, (check: () => void) => this.executor.candidate(check), current);
  }
  async appContext(id: string, current?: () => void): Promise<NativeAppContext> {
    const app = await this.read(id, async (check: () => void) => {
      check(); const app = await this.executor.appContext(id, check); check(); return app;
    }, current);
    return { deviceId: this.config.deviceId, sessionId: id, appContext: app };
  }
}
