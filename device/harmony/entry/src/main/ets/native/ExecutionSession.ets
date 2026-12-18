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
  effectUncertain: boolean = false;
  cleanupAttempted: boolean = false;
  completedEffects: number = 0;
  deadline?: number;
  constructor(requestId?: string, sequence?: string) { this.requestId = requestId; this.sequence = sequence; }
}

// The only owner of native UI admission. A stop request closes admission; the
// active SDK call and its resource cleanup retain the slot until they settle.
export class ExecutionSession {
  readonly id: string;
  private active?: ExecutionTask;
  private stopping: boolean = false;
  constructor(id: string) { this.id = id; }
  status(): NativeExecutionStatus {
    const state = this.stopping ? (this.active === undefined ? 'stopped' : 'stopping') :
      this.active === undefined ? 'idle' : 'running';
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
    if (this.stopping) { throw new ExecutionAdmissionFailure('NATIVE_SESSION_STOPPING'); }
    if (this.active !== undefined) { throw new ExecutionAdmissionFailure('NATIVE_SESSION_BUSY'); }
    const task = new ExecutionTask(requestId, sequence); this.active = task; return task;
  }
  begin(command: NativeCommand): ExecutionTask {
    this.requireSession(command.sessionId);
    return this.reserve(command.requestId, command.sequence);
  }
  beginRead(id: string): ExecutionTask { this.requireSession(id); return this.reserve(); }
  check(task: ExecutionTask): void {
    if (task !== this.active || this.stopping) { throw new ExecutionStopped(); }
    if (task.deadline !== undefined && systemDateTime.getUptime(systemDateTime.TimeType.STARTUP, false) >= task.deadline) {
      throw new ExecutionAdmissionFailure('TIMEOUT');
    }
  }
  async step(task: ExecutionTask, action: () => Promise<void>): Promise<void> {
    this.check(task); task.inFlight = true;
    // A dispatched SDK promise owns this lane until it actually settles. The
    // deadline closes later admission; racing it here would abandon the wait
    // while the platform call continued, allowing a concurrent UiTest call.
    let pending: Promise<void>;
    try {
      pending = action();
    } catch (error) {
      // A synchronous throw happened before an SDK promise was returned, so
      // no dispatched effect can be inferred. The promise state is settled.
      task.inFlight = false;
      throw error as Error;
    }
    try {
      await pending;
    } catch (error) {
      // The promise settled with an error. Its effect may still have happened
      // unknown, but no SDK call remains in flight and cleanup may run.
      task.effectUncertain = true;
      throw error as Error;
    } finally {
      task.inFlight = false;
    }
    task.completedEffects++;
    this.check(task);
  }
  finish(task: ExecutionTask): void {
    if (task !== this.active) { throw new Error('native task ownership changed'); }
    this.active = undefined;
  }
  reply(command: NativeCommand, status: string, code?: string, partial?: boolean): NativeExecutionReply {
    return { requestId: command.requestId, sessionId: command.sessionId, status: status, code: code, partial: partial };
  }
}
