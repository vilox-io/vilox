import {z} from 'zod';
import {OpenDeviceSession,SnapshotOptions,WaitCondition,BatchRequest,SemanticAction,RecoveryOptions} from './runtime-contract.js';

/** Shared wire contracts. CLI, SDK and MCP never define a second execution path. */
const identity=z.string().regex(/^[A-Za-z0-9_][A-Za-z0-9_.-]{0,159}$/);
const session={sessionId:identity};
const action=z.object({snapshotId:identity,action:SemanticAction,observeAfter:z.boolean().default(true)}).strict();
export const operationInputs={snapshot:SnapshotOptions,act:action,wait:WaitCondition,batch:BatchRequest,recover:RecoveryOptions} as const;
const operation=(input:z.ZodType)=>z.object({...session,requestId:identity,input}).strict();
export const deviceOperations={
  list:{schema:z.object({}).strict(),description:'List connected devices without operating them.',readOnly:true},
  capabilities:{schema:z.object({}).strict(),description:'Read implemented capabilities and prerequisites; not a device acceptance result.',readOnly:true},
  sessions:{schema:z.object({}).strict(),description:'Read device ownership and session readiness.',readOnly:true},
  open:{schema:OpenDeviceSession,description:'Claim one explicitly selected device. Launch once and wait for a usable initial tree within startupTimeoutMs.',readOnly:false},
  snapshot:{schema:operation(SnapshotOptions),description:'Read current structured screen, optionally screenshot or delta. Refs belong to this snapshot.',readOnly:true},
  act:{schema:operation(action),description:'Dispatch one action from a current snapshot. Never retry an uncertain mutation.',readOnly:false},
  wait:{schema:operation(WaitCondition),description:'Wait for a unique target state within a deadline. Incomplete trees cannot prove absence.',readOnly:true},
  batch:{schema:operation(BatchRequest),description:'Execute a bounded plan serially. Stops on ambiguity, timeout, failed state or cancellation; records partial progress.',readOnly:false},
  recover:{schema:operation(operationInputs.recover),description:'Reconnect and observe without replaying any previous action.',readOnly:false},
  cancel:{schema:z.object(session).strict(),description:'Cancel queued work; dispatched actions cannot be undone.',readOnly:false},
  close:{schema:z.object(session).strict(),description:'Release this session only after native calls settle.',readOnly:false},
  history:{schema:z.object(session).strict(),description:'Read persisted operation receipts, including unknown outcomes.',readOnly:true},
  image:{schema:z.object({...session,snapshotId:identity}).strict(),description:'Read immutable screenshot evidence for this session and snapshot.',readOnly:true},
} as const;
export type DeviceMethod=keyof typeof deviceOperations;
/** Daemon lifecycle methods are part of the wire contract, not exposed as phone MCP tools. */
export const rpcOperations={
 info:{schema:z.object({}).strict(),description:'Negotiate API version and discover available methods.',readOnly:true},
 ...deviceOperations,
 shutdown:{schema:z.object({}).strict(),description:'Close owned sessions and stop this runtime.',readOnly:false},
} as const;
export function validateDeviceCall(method:string,params:unknown){
  if(!Object.hasOwn(deviceOperations,method))throw Error('Unknown device method: '+method);
  return deviceOperations[method as DeviceMethod].schema.parse(params) as Record<string,any>;
}
export function isOperation(method:string):method is keyof typeof operationInputs{return Object.hasOwn(operationInputs,method);}
