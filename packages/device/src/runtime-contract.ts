import {z} from 'zod';
import {ActionSchema, DeviceSchema} from './contracts.js';
import {SelectorSchema} from './locator.js';
import {WebViewAction} from './webview.js';
import type {Element, Observation, AbsenceProof} from './contracts.js';

export const runtimeProtocolVersion = 3;
/** Age check for a current action snapshot; session/target ownership is checked separately. */
export function isActionSnapshotFresh(capturedAt: string, nowMs = Date.now()): boolean {
  const age = nowMs - Date.parse(capturedAt);
  return Number.isFinite(age) && age >= -1000 && age <= 30000;
}
const identity = z.string().regex(/^[A-Za-z0-9_][A-Za-z0-9_.-]{0,159}$/);
export const OpenDeviceSession = z.object({
  deviceId: z.string().min(1).max(250),
  appId: z.string().regex(/^[A-Za-z0-9_.-]+$/),
  allowedAppIds: z.array(z.string().regex(/^[A-Za-z0-9_.-]+$/)).max(20).default([]),
  launch: z.enum(['reuse','restart','none']).default('reuse'),
  startupTimeoutMs: z.number().int().min(100).max(60000).default(10000),
  owner: z.string().trim().min(1).max(160),
}).strict();

export const SnapshotOptions = z.object({
  screenshot: z.boolean().default(false),
  compact: z.boolean().default(true),
  since: identity.optional(),
  maxElements: z.number().int().min(1).max(3000).default(500),
}).strict();

export const RecoveryOptions=z.object({timeoutMs:z.number().int().min(100).max(60000).default(10000)}).strict();
export const WebViewOperation=z.object({action:WebViewAction}).strict();

export const SemanticAction = z.discriminatedUnion('type', [
  z.object({type:z.literal('open_url'),url:z.string().max(4096).regex(/^[A-Za-z][A-Za-z0-9+.-]*:/)}).strict(),
  z.object({type:z.literal('tap'),ref:z.string().min(1)}).strict(),
  z.object({type:z.literal('long_press'),ref:z.string().min(1),durationMs:z.number().int().min(300).max(3000).default(700)}).strict(),
  z.object({type:z.literal('double_tap'),ref:z.string().min(1)}).strict(),
  z.object({type:z.literal('fill'),ref:z.string().min(1),text:z.string().max(4000),selector:SelectorSchema.optional()}).strict(),
  z.object({type:z.literal('tap_point'),x:z.number().min(0).max(1),y:z.number().min(0).max(1)}).strict(),
  z.object({type:z.literal('swipe'),fromX:z.number().min(0).max(1),fromY:z.number().min(0).max(1),toX:z.number().min(0).max(1),toY:z.number().min(0).max(1),durationMs:z.number().int().min(100).max(3000).default(300)}).strict(),
  z.object({type:z.literal('back')}).strict(),
]);

export const WaitCondition = z.object({
  selector: SelectorSchema,
  state: z.enum(['visible','absent','enabled','disabled','checked','unchecked','actionable']).default('visible'),
  timeoutMs: z.number().int().min(100).max(60000).default(10000),
  stableMs: z.number().int().min(0).max(3000).default(150),
}).strict();

export const DeviceBatchStep = z.discriminatedUnion('kind', [
  z.object({kind:z.literal('open_url'),url:z.string().max(4096).regex(/^[A-Za-z][A-Za-z0-9+.-]*:/)}).strict(),
  z.object({kind:z.literal('observe'),screenshot:z.boolean().default(false)}).strict(),
  z.object({kind:z.literal('wait'),condition:WaitCondition}).strict(),
  z.object({kind:z.literal('tap'),selector:SelectorSchema,timeoutMs:z.number().int().min(100).max(30000).default(5000)}).strict(),
  z.object({kind:z.literal('fill'),selector:SelectorSchema,text:z.string().max(4000),timeoutMs:z.number().int().min(100).max(30000).default(5000)}).strict(),
  z.object({kind:z.literal('back')}).strict(),
  z.object({kind:z.literal('swipe'),fromX:z.number().min(0).max(1),fromY:z.number().min(0).max(1),toX:z.number().min(0).max(1),toY:z.number().min(0).max(1),durationMs:z.number().int().min(100).max(3000).default(300)}).strict(),
]);
export const BatchRequest = z.object({steps:z.array(DeviceBatchStep).min(1).max(50),timeoutMs:z.number().int().min(100).max(120000).default(45000)}).strict();

export interface RuntimeElement extends Omit<Element,'nativeId'|'password'> {ref:string; password?:boolean}
export interface RuntimeSnapshot {
  absenceProof?:AbsenceProof;
  visibilityModel?:'per-node'|'ancestor-clipped';
  id:string; sessionId:string; deviceId:string; appId:string; at:string;
  width:number; height:number; rotation?:number; treeComplete:boolean; treeScope:string;
  captureStartedAt?:string;captureEndedAt?:string;deviceCapturedAtMs?:number;
  view:'compact'|'full';filteredElements:number;
  source?:string; treeError?:string; warnings:string[];
  elements:RuntimeElement[]; totalElements:number; omittedElements:number;
  screenshot?:{path:string;sha256:string;width:number;height:number};
  screenshotState:'available'|'unavailable'|'not_requested';
  delta?:{from:string;added:RuntimeElement[];changed:RuntimeElement[];removed:string[]};
  durationMs:number;
}
export interface DeviceSessionInfo {
  id:string; device:z.infer<typeof DeviceSchema>; appId:string; allowedAppIds:string[]; owner:string;
  createdAt:string; updatedAt:string; state:'opening'|'ready'|'busy'|'needs_recovery'|'closing'|'closed';
  lastSnapshotId?:string; error?:string; operation?:string;
  /** Returned on open, not stored on every session list row. */
  observation?:RuntimeSnapshot;
}
export interface OperationReceipt {
  id:string; sessionId:string; method:string; requestHash:string; startedAt:string; endedAt?:string;
  status:'started'|'completed'|'rejected'|'unknown'|'cancelled';
  dispatched?:boolean; durationMs?:number; nativeCalls?:number; result?:unknown; error?:string; errorCode?:string;
}
export interface DeviceRuntimeDependencies {
  now?:()=>number;
  sleep?:(ms:number)=>Promise<void>;
}

export class DeviceRuntimeError extends Error {
  constructor(readonly code:string,message:string,readonly dispatched=false,readonly rpcCode?:number){super(message);this.name='DeviceRuntimeError';}
}
export function toNativeAction(action:z.infer<typeof SemanticAction>,observation:Observation,element?:Element):z.infer<typeof ActionSchema> {
  const {type,...rest}=action;
  if('ref' in rest){
    if(!element)throw new DeviceRuntimeError('UNKNOWN_REF','控件引用不属于这次观察');
    const {ref,...args}=rest;
    return ActionSchema.parse({type,...args,observationId:observation.id,elementId:element.id});
  }
  return ActionSchema.parse({type,...rest,observationId:observation.id});
}
