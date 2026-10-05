import type {DeviceOwnership,BoundDeviceOperation} from '@vela/device/integration';
import type {Check,Observation,StepAction,TestCase} from './contracts.js';
import {z} from 'zod';

export interface ObservationQueryRequest {instruction:string;schema:Record<string,unknown>}
export const TimelineQueryRequestSchema=z.object({instruction:z.string().trim().min(1).max(4000),schema:z.record(z.string(),z.unknown()),durationMs:z.number().int().min(500).max(15000).default(2500),intervalMs:z.number().int().min(50).max(5000).default(500),maxFrames:z.number().int().min(2).max(12).default(6)}).strict().refine(value=>value.durationMs>=value.intervalMs,{message:'Temporal duration must include at least one sampling interval'});
export type TimelineQueryRequest=z.infer<typeof TimelineQueryRequestSchema>;

/** Live test semantics owned by Wright, independent of any authoring or worker adapter. */
export interface TestRuntime {
  readonly workerOwnership?:DeviceOwnership;
  readonly signal:AbortSignal;
  readonly deadline:number;
  action(title:string,action:StepAction):Promise<void>;
  check(check:Omit<Check,'id'|'phase'|'afterStepId'|'sourceIds'>):Promise<void>;
  observe():Promise<Observation>;
  query?(request:ObservationQueryRequest):Promise<unknown>;
  watch?(request:TimelineQueryRequest):Promise<unknown>;
  deviceOperation?(request:BoundDeviceOperation):Promise<unknown>;
  attach?(name:string,attachment:{contentType:string;body:string|Uint8Array}):Promise<void>;
  event?(event:{id:string;parentId?:string;title:string;phase:'started'|'completed'|'failed';error?:string}):Promise<void>;
}
export type CodeExecutor=(testCase:TestCase,runtime:TestRuntime)=>Promise<void>;

/** Worker failure includes cleanup evidence; callers must never infer it from device cleanup. */
export class CodeExecutionError extends Error {
  constructor(message:string,readonly cleanup:'complete'|'failed'|'unknown',readonly code='CODE_EXECUTION_FAILED'){super(message);this.name='CodeExecutionError';}
}

export function withAbort<T>(task: Promise<T>, signal: AbortSignal): Promise<T> {
  return new Promise((resolve, reject) => {
    const abort = () => reject(signal.reason ?? new Error('Test cancelled'));
    signal.addEventListener('abort', abort, {once: true});
    task.then(resolve, reject).finally(() => signal.removeEventListener('abort', abort));
    if (signal.aborted) abort();
  });
}
