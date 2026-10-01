import {z} from 'zod';
import {AppFilePath} from './app-files-contract.js';
import {AppFileByteCount} from './app-file-pull-contract.js';
import {strictAppFileJson} from './app-file-mutations.js';
import {ActionRejectedError} from './errors.js';

const path=AppFilePath.refine(value=>value!=='.'),id=z.string().regex(/^[a-f0-9]{32}$/),inode=z.string().regex(/^\d+:\d+:\d+$/),sha=z.string().regex(/^[a-f0-9]{64}$/);
/** Internal native request. sourcePath must be bound to an admitted device source
 * by the controller; this is not the public host-to-device upload interface. */
export const NativeAppFilePushRequest=z.object({operation:z.literal('push'),transferId:id,sourcePath:path,path,mode:z.enum(['create','replace']),publication:z.enum(['atomic','direct']),bytes:AppFileByteCount,sha256:sha,timeoutMs:z.number().int().min(100).max(600000)}).strict().refine(value=>value.sourcePath!==value.path);
export type NativeAppFilePushOptions=z.infer<typeof NativeAppFilePushRequest>;
const common={protocol:z.literal(1),operation:z.literal('push'),transferId:id};
const writing=z.object({...common,phase:z.literal('writing'),temporaryName:z.string(),temporaryIdentity:inode,journalName:z.string(),journalIdentity:inode,parentIdentity:inode,sourceIdentity:inode}).strict();
const staged=z.object({...common,phase:z.literal('staged'),bytes:AppFileByteCount,sha256:sha}).strict();
const publishing=z.object({...common,phase:z.literal('publishing'),publication:z.literal('direct'),targetIdentity:inode}).strict();
export const NativeAppFilePushResult=z.object({...common,path,phase:z.literal('end'),mode:z.enum(['create','replace']),publication:z.enum(['atomic','direct']),bytes:AppFileByteCount,sha256:sha,parentIdentity:inode,sourceIdentity:inode,targetIdentity:inode,journalName:z.string(),journalIdentity:inode,atomic:z.literal(false),namespaceAtomic:z.boolean(),syncConfirmed:z.literal(true),completed:z.literal(true)}).strict();
export type NativeAppFilePushCompletion=z.infer<typeof NativeAppFilePushResult>;
const ownerFrame=z.object({protocol:z.literal(1),owner:z.string().regex(/^[A-Za-z0-9_-]{1,100}$/),pid:z.number().int().positive(),uid:z.number().int().nonnegative()}).strict();
const dispatch=z.object({protocol:z.literal(1),operation:z.literal('push'),path,dispatched:z.literal(true)}).strict();
const refused=z.object({protocol:z.literal(1),error:z.enum(['INVALID_INVOCATION','INVALID_REQUEST','CONTAINER_UNAVAILABLE','CONTAINER_CHANGED','GATE_UNAVAILABLE','GATE_REVOKED','PROTECTION_UNAVAILABLE','PROTECTED_TOOL_PATH','PUSH_ADMISSION_REJECTED'])}).strict();
const failed=z.object({protocol:z.literal(1),error:z.literal('MUTATION_OUTCOME_UNKNOWN'),phase:z.enum(['commit-create','commit-replace','confirm-commit','publish-direct']).optional(),errno:z.number().int().positive().max(4095).optional()}).strict();
export class AppFilePushUnknownError extends Error {
 readonly dispatched=true;
 constructor(message:string,readonly nativeFailure?:z.infer<typeof failed>){super(message);}
}
/** Only a complete, identity-validated two-frame refusal may have this type. */
export class NativeAppFilePushRejected extends ActionRejectedError {
 constructor(readonly nativeCode:z.infer<typeof refused>['error']){super('App file push refused before dispatch: '+nativeCode);}
}
/** Completion proves the wire/transport contract. The caller must still verify
 * original resource drain, root and actual destination bytes before publishing
 * a durable public completion. A success frame alone is insufficient. */
export function parseAppFilePushFrames(raw:Buffer,input:NativeAppFilePushOptions,expected:{owner:string;uid:number;pid?:number;parentIdentity:string;sourceIdentity:string},transport:{code:number|null;signal:NodeJS.Signals|null}){
 try{
  const request=NativeAppFilePushRequest.parse(input);inode.parse(expected.parentIdentity);inode.parse(expected.sourceIdentity);
  if(raw.length>16384)throw Error('push receipt bound');
  const lines=new TextDecoder('utf-8',{fatal:true}).decode(raw).split('\n');if(lines.at(-1)!==''||lines.length<3||lines.length>7)throw Error('incomplete push receipt');
  const frames=lines.slice(0,-1).map(strictAppFileJson),owner=ownerFrame.parse(frames[0]);
  if(owner.owner!==expected.owner||owner.uid!==expected.uid||expected.pid!==undefined&&owner.pid!==expected.pid||transport.signal!==null||transport.code===null||!Number.isInteger(transport.code)||transport.code<0)throw Error('push owner or transport mismatch');
  if(frames.length===2){const value=refused.parse(frames[1]);throw new NativeAppFilePushRejected(value.error);}
  const admitted=dispatch.parse(frames[1]);if(admitted.path!==request.path)throw Error('push dispatch mismatch');
  // A post-dispatch diagnostic remains unknown, including an explicit errno.
  const diagnostic=failed.safeParse(frames.at(-1));if(diagnostic.success)throw new AppFilePushUnknownError('Native push outcome is unknown; no replay',diagnostic.data);
  if(transport.code!==0||frames.length!==(request.publication==='direct'?6:5))throw Error('push completion or transport exit missing');
  const began=writing.parse(frames[2]),received=staged.parse(frames[3]),result=NativeAppFilePushResult.parse(frames.at(-1));
  const journal='.vela-push-'+request.transferId+'.json',temporary='.vela-push-'+request.transferId+'.part';
  if(began.transferId!==request.transferId||began.journalName!==journal||began.temporaryName!==temporary||began.parentIdentity!==expected.parentIdentity||began.sourceIdentity!==expected.sourceIdentity||began.journalIdentity===began.temporaryIdentity)throw Error('push staging binding mismatch');
  if(received.transferId!==request.transferId||received.bytes!==request.bytes||received.sha256!==request.sha256)throw Error('push staged content mismatch');
  if(result.transferId!==request.transferId||result.path!==request.path||result.mode!==request.mode||result.publication!==request.publication||result.bytes!==request.bytes||result.sha256!==request.sha256||result.parentIdentity!==began.parentIdentity||result.sourceIdentity!==began.sourceIdentity||result.journalName!==journal||result.journalIdentity!==began.journalIdentity||result.namespaceAtomic!==(request.publication==='atomic')||result.targetIdentity===result.journalIdentity)throw Error('push completion binding mismatch');
  if(request.publication==='atomic'){if(result.targetIdentity!==began.temporaryIdentity)throw Error('atomic push inode mismatch');}
  else{const direct=publishing.parse(frames[4]);if(direct.transferId!==request.transferId||direct.targetIdentity!==result.targetIdentity||direct.targetIdentity===began.temporaryIdentity)throw Error('direct push publication mismatch');}
  return{pid:owner.pid,result,writing:began};
 }catch(error){
  if(error instanceof NativeAppFilePushRejected||error instanceof AppFilePushUnknownError)throw error;
  throw new AppFilePushUnknownError('Native push receipt is unconfirmed; no replay');
 }
}
