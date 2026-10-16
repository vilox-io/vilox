import {ZodError} from 'zod';
export interface NextAction {id:string;kind:'read_only'|'coordinate'|'user';description:string;operation?:string;requiredEvidence:string[];automatic:false}
export interface OperationError {code:string;message:string;retryable:false;details?:unknown;nextActions:NextAction[]}
const codes=new Set(['AGENT_STOPPED','ACTION_REJECTED','TARGET_CHANGED','TARGET_NOT_READY','OBSERVATION_UNAVAILABLE','ACTION_OUTCOME_UNKNOWN','HELPER_REQUEST_NOT_SENT','HELPER_CONNECTION_CLOSED','HELPER_RESPONSE_UNCONFIRMED','DEVICE_BUSY','RECOVERY_REQUIRED','TEST_INPUT_CHANGED','TEST_MODULE_UNDECLARED','UNSUPPORTED_CAPABILITY','TIMEOUT','FRAME_WAIT_TIMEOUT','FRAME_SOURCE_FAILED','CLEANUP_TIMEOUT','INVALID_INPUT','RUNTIME_CHANGED','CODE_EXECUTION_FAILED','MODEL_TRANSPORT_FAILED','MODEL_BUDGET_EXCEEDED','INVALID_MODEL_OUTPUT']);
codes.add('HARMONY_CAPTURE_STOP_UNCONFIRMED');
/** Codes describe evidence; they never grant permission to replay a mutation. */
export function errorNextActions(code:string):NextAction[]{
 const read=(id:string,description:string,operation?:string):NextAction=>({id,kind:'read_only',description,operation,requiredEvidence:[],automatic:false});
 if(code==='HARMONY_CAPTURE_STOP_UNCONFIRMED')return[
  read('inspect_original_harmony_capture','Read the original capture, native process and device lease. Host process exit and an absent forward do not prove native capture shutdown.','workspace.state'),
  {id:'review_harmony_component_recovery',kind:'coordinate',description:'Keep the device excluded. Only after an explicit owner handoff and user-approved removal of dev.vilox.helper may a departed capture use the guarded OS package-removal recovery. Unknown UI input remains blocked. Reinstall the signed helper before subsequent capture.',operation:'cleanup.harmony.helper',requiredEvidence:['departed original owner and no unknown UI input','exact lease/session/capture hash and device identity','explicit first-party component-removal confirmation'],automatic:false},
 ];
 if(code==='AGENT_STOPPED')return[read('inspect_agent_terminal','Read the typed agent_terminal receipt and unmet prerequisites or budget. Actor completion and action ACK are not business acceptance; do not replay input.','report.trace')];
 if(['HELPER_REQUEST_NOT_SENT','HELPER_CONNECTION_CLOSED','HELPER_RESPONSE_UNCONFIRMED'].includes(code))return[
  read('inspect_channel','Read connection.state for the original owner, Helper identity, generation, pending request and recovery receipts.','connection.state'),
  {id:'coordinate_channel',kind:'coordinate',description:'With the original live Android owner, explicitly reconcile one new health-only channel using its current generation and Helper identity. A lost response remains unknown; do not replay input.',operation:'connection.reconcile',requiredEvidence:['original live owner ID','current channel generation and exact Helper instance','unique recovery requestId'],automatic:false},
 ];
 if(['ACTION_OUTCOME_UNKNOWN','RECOVERY_REQUIRED','CLEANUP_TIMEOUT'].includes(code))return[
  read('inspect_receipt','Read the original request, receipt and retained cleanup state. An unknown input must not be sent again.','workspace.state'),
  {id:'coordinate_cleanup',kind:'coordinate',description:'Coordinate recovery with the original device owner; preserve leases and channels until native closure is proved.',requiredEvidence:['original request and native session identity','current ownership','supported native closure receipt'],automatic:false},
  read('inspect_android_channel','For a retained Android Helper owner, inspect its current instance, generation, request settlement and reconciliation receipts; a health-only repair is separate from final cleanup.','connection.state'),
 ];
 if(code==='DEVICE_BUSY')return[read('inspect_owner','Read current ownership; coordinate with its owner before using the device. Do not clear a lease or start a second owner.','workspace.state')];
 if(code==='RUNTIME_CHANGED')return[read('read_binding','Read the current runtime binding and refresh the client connection before any new operation.','service.info')];
 if(['TARGET_CHANGED','TARGET_NOT_READY','ACTION_REJECTED','OBSERVATION_UNAVAILABLE'].includes(code))return[read('observe_target','Read a fresh observation in the existing owned session and inspect the candidate, foreground App and coverage. Narrow an ambiguous locator; do not replay an acknowledged input.')];
 if(['FRAME_WAIT_TIMEOUT','FRAME_SOURCE_FAILED'].includes(code))return[read('inspect_preview','Read the existing preview state and producer error. A passive frame timeout does not authorize restarting its source or repeating UI input.')];
 if(code==='UNSUPPORTED_CAPABILITY')return[read('inspect_capabilities','Read the selected device capabilities and their prerequisites; do not silently switch devices or control backends.','device.operations')];
 if(['INVALID_INPUT','TEST_INPUT_CHANGED','TEST_MODULE_UNDECLARED'].includes(code))return[{id:'inspect_input',kind:'user',description:'Correct or re-freeze the input definition and its actual source binding before a new run.',requiredEvidence:['reviewed input definition and source binding'],automatic:false}];
 return[read('inspect_diagnostics','Read the operation diagnostics and original receipt. A timeout or failed response alone does not establish that a device action was never dispatched.')];
}
export function operationError(error:unknown):OperationError{
  if(error instanceof ZodError)return{code:'INVALID_INPUT',message:'Operation input failed validation',retryable:false,details:error.issues,nextActions:errorNextActions('INVALID_INPUT')};
  const nested:Array<{code?:unknown;diagnostic?:unknown}>=[],seen=new Set<unknown>();
  const visit=(item:unknown,depth=0)=>{if(!item||typeof item!=='object'||depth>8||seen.has(item))return;seen.add(item);const value=item as {code?:unknown;diagnostic?:unknown;cause?:unknown};if(typeof value.code==='string'&&codes.has(value.code))nested.push(value);if(item instanceof AggregateError)for(const child of item.errors)visit(child,depth+1);visit(value.cause,depth+1);};visit(error);
  const value=nested.find(item=>item.code==='ACTION_OUTCOME_UNKNOWN')??nested.find(item=>item.code==='HARMONY_CAPTURE_STOP_UNCONFIRMED')??nested[0]??error as {code?:unknown;message?:unknown;diagnostic?:unknown};
  const code=typeof value?.code==='string'&&codes.has(value.code)?value.code:'INTERNAL_ERROR';
  return{code,message:error instanceof Error?error.message:String(error),retryable:false,...(value?.diagnostic?{details:value.diagnostic}:{}),nextActions:errorNextActions(code)};
}
