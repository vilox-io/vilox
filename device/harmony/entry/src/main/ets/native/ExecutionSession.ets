import { NativeCommand, NativeExecutionReply, NativeExecutionStatus, NativeSessionStopResult } from '../protocol/Generated';
import systemDateTime from '@ohos.systemDateTime';

export class ExecutionStopped extends Error {
  constructor() { super('native session stopping'); }
}
export class ExecutionAdmissionFailure extends Error {
  readonly code: string;
  constructor(code: string) { super(code); this.code = code; }
}
export class ExecutionTask {
  readonly requestId?: string;
  readonly sequence?: string;
  inFlight: boolean = false;
  completedEffects: number = 0;
  deadline?: number;
  resourceUncertain: boolean = false;
  constructor(requestId?: string, sequence?: string) { this.requestId = requestId; this.sequence = sequence; }
}

// The only owner of native UI admission. A stop request closes admission; the
// active SDK call and its resource cleanup retain the slot until they settle.
export class ExecutionSession {
  readonly id: string;
  private active?: ExecutionTask;
  private stopping: boolean = false;
  private restartRequired: boolean = false;
  private sequence: string = '0';
  constructor(id: string) { this.id = id; }
  status(): NativeExecutionStatus {
    const state = this.restartRequired ? 'restart_required' : this.stopping ?
      (this.active === undefined ? 'stopped' : 'stopping') : this.active === undefined ? 'idle' : 'running';
    return { sessionId: this.id, state: state, activeRequestId: this.active?.requestId };
  }
  stop(id: string): NativeSessionStopResult {
    this.requireSession(id); this.stopping = true;
    const status = this.status();
    return { sessionId: this.id, state: status.state };
  }
  requireSession(id: string): void {
    if (id !== this.id) { throw new ExecutionAdmissionFailure('NATIVE_SESSION_CHANGED'); }
  }
  private reserve(requestId?: string, sequence?: string): ExecutionTask {
    if (this.restartRequired) { throw new ExecutionAdmissionFailure('NATIVE_SESSION_RESTART_REQUIRED'); }
    if (this.stopping) { throw new ExecutionAdmissionFailure('NATIVE_SESSION_STOPPING'); }
    if (this.active !== undefined) { throw new ExecutionAdmissionFailure('NATIVE_SESSION_BUSY'); }
    const task = new ExecutionTask(requestId, sequence); this.active = task; return task;
  }
  begin(command: NativeCommand): ExecutionTask {
    this.requireSession(command.sessionId);
    const value = command.sequence;
    if (!/^[1-9][0-9]{0,18}$/.test(value) || value.length < this.sequence.length ||
        value.length === this.sequence.length && value <= this.sequence) {
      throw new ExecutionAdmissionFailure('NATIVE_SEQUENCE_REJECTED');
    }
    // Consume sequence before busy rejection: a refused request can never be
    // replayed later when the lane becomes free. No prior result is retained.
    this.sequence = value;
    return this.reserve(command.requestId, command.sequence);
  }
  beginRead(id: string): ExecutionTask { this.requireSession(id); return this.reserve(); }
  check(task: ExecutionTask): void {
    if (task !== this.active || this.stopping || this.restartRequired) { throw new ExecutionStopped(); }
    if (task.deadline !== undefined && systemDateTime.getUptime(systemDateTime.TimeType.STARTUP, false) >= task.deadline) {
      throw new ExecutionAdmissionFailure('TIMEOUT');
    }
  }
  async step(task: ExecutionTask, action: () => Promise<void>): Promise<void> {
    this.check(task); task.inFlight = true;
    // The owning task deadline bounds admission, not the underlying SDK call.
    // A lost race abandons the wait without cancelling or retrying the effect;
    // inFlight stays true because that late settlement is unobservable.
    if (task.deadline === undefined) { await action(); }
    else {
      let timer: number = -1;
      try {
        const timeout = new Promise<void>((resolve, reject): void => {
          timer = setTimeout((): void => { reject(new ExecutionAdmissionFailure('TIMEOUT')); },
            Math.max(0, task.deadline! - systemDateTime.getUptime(systemDateTime.TimeType.STARTUP, false)));
        });
        await Promise.race([action(), timeout]);
      } finally { clearTimeout(timer); }
    }
    task.inFlight = false; task.completedEffects++;
    this.check(task);
  }
  requireRestart(): void { this.restartRequired = true; this.stopping = true; }
  finish(task: ExecutionTask, uncertain: boolean = false): void {
    if (task !== this.active) { throw new Error('native task ownership changed'); }
    if (uncertain || task.inFlight) { this.restartRequired = true; this.stopping = true; }
    this.active = undefined;
  }
  reply(command: NativeCommand, status: string, code?: string, partial?: boolean): NativeExecutionReply {
    return { requestId: command.requestId, sessionId: command.sessionId, status: status, code: code, partial: partial };
  }
}
