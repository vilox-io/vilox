import type {DeviceOwnership,BoundDeviceOperation,ObservationOptions} from '@vilox/device/integration';
import {JsonValue,type Check,type Observation,type StepAction,type TestCase,type PlannedWebViewAction} from './contracts.js';
import {z} from 'zod';
import type {ScreenshotAssertion} from './screenshot.js';
import type {GroundedTarget} from './grounding.js';
import type {ScreenTextResult} from '@vilox/device/integration';
import type {ScreenTextReadRequest,ScreenTextLocateRequest,GroundedScreenTextTarget,ScreenTextInput} from './screen-text.js';
import type {ScreenTextConditionsRequest,ScreenTextConditionsResult} from './screen-text-conditions.js';
import type {ObservationSessionRequest,ObservationSessionResult} from './observation-session.js';

export interface ObservationQueryRequest {instruction:string;schema:Record<string,unknown>}
export const AuthoredAssertionSchema=z.object({description:z.string().min(1).max(1000),verdict:z.enum(['passed','failed','inconclusive']),actual:z.string().max(16000),expected:z.string().max(16000),reason:z.string().min(1).max(4000),soft:z.boolean()}).strict();
export type AuthoredAssertion=z.infer<typeof AuthoredAssertionSchema>;
export const TimelineQueryRequestSchema=z.object({instruction:z.string().trim().min(1).max(4000),schema:z.record(z.string(),z.unknown()),durationMs:z.number().int().min(500).max(15000).default(2500),intervalMs:z.number().int().min(50).max(5000).default(500),maxFrames:z.number().int().min(2).max(12).default(6)}).strict().refine(value=>value.durationMs>=value.intervalMs,{message:'Temporal duration must include at least one sampling interval'});
export type TimelineQueryRequest=z.infer<typeof TimelineQueryRequestSchema>;
export const RegisteredActionEventSchema=z.discriminatedUnion('phase',[
 z.object({phase:z.literal('started'),id:z.string().min(1),name:z.string().regex(/^[A-Za-z][A-Za-z0-9_.-]{0,79}$/),input:JsonValue,inputSchema:z.record(z.string(),z.unknown()),outputSchema:z.record(z.string(),z.unknown())}).strict(),
 z.object({phase:z.literal('completed'),id:z.string().min(1),result:JsonValue}).strict(),
 z.object({phase:z.literal('failed'),id:z.string().min(1),error:z.string().max(4000)}).strict(),
]);
export type RegisteredActionEvent=z.infer<typeof RegisteredActionEventSchema>;

export const AgentToolDescriptorSchema=z.object({name:z.string().regex(/^[A-Za-z][A-Za-z0-9_.-]{0,79}$/),description:z.string().trim().min(1).max(2000),effect:z.enum(['read','device','external']),parameters:z.record(z.string(),z.unknown()),result:z.record(z.string(),z.unknown())}).strict();
export const AgentToolDescriptorsSchema=z.array(AgentToolDescriptorSchema).min(1).max(32).superRefine((tools,ctx)=>{
 if(new Set(tools.map(tool=>tool.name)).size!==tools.length)ctx.addIssue({code:'custom',message:'Agent tool names must be unique'});
 if(JSON.stringify(tools).length>65536)ctx.addIssue({code:'custom',message:'Agent tool schemas exceed 64 KiB'});
});
export type AgentToolDescriptor=z.infer<typeof AgentToolDescriptorSchema>;
/** Callbacks stay in the frozen code worker; only descriptors cross into model input. */
export interface RuntimeAgentTools {definitions:AgentToolDescriptor[];invoke(name:string,input:unknown,runtime:TestRuntime):Promise<unknown>}

/** Live test semantics owned by Wright, independent of any authoring or worker adapter. */
export interface TestRuntime {
  readonly workerOwnership?:DeviceOwnership;
  readonly signal:AbortSignal;
  readonly deadline:number;
  action(title:string,action:StepAction,tools?:RuntimeAgentTools):Promise<void>;
  check(check:Omit<Check,'id'|'phase'|'afterStepId'|'sourceIds'>,options?:{soft?:boolean}):Promise<void>;
  assertValue?(assertion:AuthoredAssertion):Promise<void>;
  observe(options?:ObservationOptions&{scope?:'project'|'device'}):Promise<Observation>;
  snapshot?(request:ObservationSessionRequest):Promise<ObservationSessionResult>;
  query?(request:ObservationQueryRequest):Promise<unknown>;
  locate?(request:{instruction:string;deep?:boolean;maxModelCalls?:number}):Promise<GroundedTarget>;
  screenText?(request:ScreenTextReadRequest):Promise<ScreenTextResult>;
  screenTextConditions?(request:ScreenTextConditionsRequest):Promise<ScreenTextConditionsResult>;
  locateScreenText?(request:ScreenTextLocateRequest):Promise<GroundedScreenTextTarget>;
  screenTextInput?(request:ScreenTextInput):Promise<void>;
  watch?(request:TimelineQueryRequest):Promise<unknown>;
  loadBaseline?(file:string):Promise<{baseline:string;sha256:string}>;
  screenshot?(request:ScreenshotAssertion):Promise<void>;
  webview?(request:PlannedWebViewAction):Promise<import('@vilox/device/integration').WebViewResult>;
  registeredActionEvent?(event:RegisteredActionEvent):Promise<void>;
  deviceOperation?(request:BoundDeviceOperation):Promise<unknown>;
  attach?(name:string,attachment:{contentType:string;body:string|Uint8Array}):Promise<void>;
  event?(event:{id:string;parentId?:string;title:string;phase:'started'|'completed'|'failed';error?:string}):Promise<void>;
}
export type CodeExecutor=((testCase:TestCase,runtime:TestRuntime)=>Promise<void>)&{prepare?:(ownership:DeviceOwnership,signal:AbortSignal)=>Promise<void>};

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
