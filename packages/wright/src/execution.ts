import type {Check,Observation,StepAction,TestCase} from './contracts.js';

/** Live test semantics owned by Wright, independent of any authoring or worker adapter. */
export interface TestRuntime {
  readonly signal:AbortSignal;
  readonly deadline:number;
  action(title:string,action:StepAction):Promise<void>;
  check(check:Omit<Check,'id'|'phase'|'afterStepId'|'sourceIds'>):Promise<void>;
  observe():Promise<Observation>;
}
export type CodeExecutor=(testCase:TestCase,runtime:TestRuntime)=>Promise<void>;

/** Worker failure includes cleanup evidence; callers must never infer it from device cleanup. */
export class CodeExecutionError extends Error {
  constructor(message:string,readonly cleanup:'complete'|'failed'|'unknown'){super(message);this.name='CodeExecutionError';}
}

export function withAbort<T>(task: Promise<T>, signal: AbortSignal): Promise<T> {
  return new Promise((resolve, reject) => {
    const abort = () => reject(signal.reason ?? new Error('Test cancelled'));
    signal.addEventListener('abort', abort, {once: true});
    task.then(resolve, reject).finally(() => signal.removeEventListener('abort', abort));
    if (signal.aborted) abort();
  });
}
