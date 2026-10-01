import {AppFilePullRequest,AppFileTransferId,AppFilePullChunkRequest} from './app-file-pull-contract.js';
import {AppFileMutationRequest,AppFileMutationId} from './app-file-mutations.js';
import {z} from 'zod';
import {AppLogRequest} from './app-logs-contract.js';
import {AppFileRequest,AppFilePreparationOptions} from './app-files-contract.js';
import {OpenDeviceSession,SnapshotOptions,WaitCondition,BatchRequest,SemanticAction,RecoveryOptions,WebViewOperation} from './runtime-contract.js';

/** Shared wire contracts. CLI, SDK and MCP never define a second execution path. */
const identity=z.string().regex(/^[A-Za-z0-9_][A-Za-z0-9_.-]{0,159}$/);
const session={sessionId:identity};
const action=z.object({snapshotId:identity,action:SemanticAction,observeAfter:z.boolean().default(true)}).strict();
export const operationInputs={snapshot:SnapshotOptions,act:action,wait:WaitCondition,batch:BatchRequest,recover:RecoveryOptions,webview:WebViewOperation,logs:AppLogRequest,files:z.object({request:AppFileRequest}).strict(),files_prepare:AppFilePreparationOptions,files_release:z.object({}).strict(),files_mutate:z.object({request:AppFileMutationRequest}).strict(),files_pending:z.object({}).strict(),files_outcome:z.object({mutationId:AppFileMutationId}).strict(),files_ack:z.object({mutationId:AppFileMutationId,acceptUnknown:z.literal(true)}).strict(),files_pull:z.object({request:AppFilePullRequest}).strict(),files_pull_pending:z.object({}).strict(),files_pull_outcome:z.object({transferId:AppFileTransferId}).strict(),files_pull_ack:z.object({transferId:AppFileTransferId,acceptUnknown:z.literal(true)}).strict(),files_pull_chunk:AppFilePullChunkRequest,files_pull_remove:z.object({transferId:AppFileTransferId}).strict()} as const;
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
  webview:{schema:operation(WebViewOperation),description:'List or inspect a debuggable Android WebView in this session App, or click/fill with explicit targetId, expectedUrl and unique CSS selector. Inspect completeness applies only to its reported elementQuery inventory and count, not the whole DOM. Guarded mutations use the same receipt and recovery contract; never replay unknown outcomes. No arbitrary script, navigation or business verdict.',readOnly:false},
  logs:{schema:operation(AppLogRequest),description:'Read bounded recent logs for the selected App main process. Does not clear logs, launch another App, change privacy settings, prove a complete channel or prove absence. No global log fallback.',readOnly:true},
  files:{schema:operation(operationInputs.files),description:'List or read bounded files in the selected App data container. Relative paths only, binary base64/SHA256 and non-atomic observations. Android/Harmony simulators require explicit files_prepare; Harmony covers official debug EL2 base only. iOS Simulator requires Apple Silicon macOS. Unsupported adapters refuse. No implicit tool installation, arbitrary host root, user-data mutation or complete absence proof.',readOnly:true},
  files_mutate:{schema:operation(operationInputs.files_mutate),description:'Explicitly mkdir/remove in the selected simulator App data root with a persistent mutationId, explicit parents/recursive and bounded timeout. Android/Harmony require file tools prepared explicitly; iOS uses a private host gate. Protects active tools. Unknown outcomes persist across sessions and are never replayed; inspect files_pending and acknowledge only after verified resource revocation. Completion is not an atomic snapshot or a business verdict.',readOnly:false},
  files_pending:{schema:operation(operationInputs.files_pending),description:'Inspect retained unresolved App file mutation intents/outcomes without a device action. Host death, reconnect and UI recovery do not clear them. Remains available while cleanup/recovery is pending.',readOnly:true},
  files_outcome:{schema:operation(operationInputs.files_outcome),description:'Inspect one retained App mutation outcome by ID, including completion after a lost reply. No native call or replay; absence is not proof that a delayed request cannot arrive.',readOnly:true},
  files_ack:{schema:operation(operationInputs.files_ack),description:'Explicit acceptUnknown acknowledgment after confirmed revocation of the exact original native resource. May revoke/clean owned temporary tools; never changes user files, replays the mutation or claims it succeeded. Keeps the original unknown/intent outcome and unrelated recovery state.',readOnly:false},
  files_pull:{schema:operation(operationInputs.files_pull),description:'Pull a complete file from the selected simulator App into a private host artifact. Explicit transferId/path/100..600000ms budget; bounded streaming, exact bytes/SHA, normal native exit and original gate drain required. Android/Harmony need explicit file preparation. Creates retained host intent/artifact and iOS private host resources; no arbitrary host path, App write, atomic snapshot, automatic replay or business verdict.',readOnly:false},
  files_pull_pending:{schema:operation(operationInputs.files_pull_pending),description:'Inspect unresolved retained full-pull intents/outcomes without a native action, even while native cleanup/recovery is pending. Host death and reconnect do not clear uncertainty.',readOnly:true},
  files_pull_outcome:{schema:operation(operationInputs.files_pull_outcome),description:'Read one retained full-pull outcome by original transferId, including completion after a lost response. No replay or native launch; absence does not authorize a new transfer.',readOnly:true},
  files_pull_chunk:{schema:operation(operationInputs.files_pull_chunk),description:'Read up to65536 bytes of one retained completed host pull artifact at an explicit canonical int64 offset. Returns exact binary base64, next offset/eof and chunk SHA; artifact identity/content metadata rechecked. No device action, arbitrary host path or unbounded whole-file result.',readOnly:true},
  files_pull_ack:{schema:operation(operationInputs.files_pull_ack),description:'Explicit acceptUnknown acknowledgment after verified revocation of the exact original native pull resource. Original intent/unknown and recovery remain; never promotes partial bytes to success or replays the request.',readOnly:false},
  files_pull_remove:{schema:operation(operationInputs.files_pull_remove),description:'Explicitly remove exactly the retained private host artifact/part by transferId after completion or verified unknown acknowledgment. Retains the original outcome; never deletes App files, takes an arbitrary host path or reconstructs a removed artifact.',readOnly:false},
  files_prepare:{schema:operation(operationInputs.files_prepare),description:'Explicitly stage a provenance-verified native tool and revocable gate for the selected Android/Harmony simulator App. Android uses current-user run-as App code_cache; Harmony uses shell-owned device staging and verified official debug EL2 root. Creates temporary tools only; close/release cleans them. Unknown preparation retains ownership. No trust or business data preparation.',readOnly:false},
  files_release:{schema:operation(operationInputs.files_release),description:'Revoke and remove exactly owned Android/Harmony App file tools before releasing their lifecycle. No user-data deletion or recursive cleanup. Unconfirmed preparation/cleanup blocks device handoff.',readOnly:false},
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
