import {z} from 'zod';
import {AppFilePath} from './app-files-contract.js';
import {AppFileByteCount} from './app-file-pull-contract.js';
import {strictAppFileJson} from './app-file-mutations.js';
import {AppFileSourceId,AppFilePushResult,AppFilePushRefusalCode} from './app-file-upload-contract.js';
import {ActionRejectedError} from './errors.js';

const path=AppFilePath.refine(value=>value!=='.'),id=z.string().regex(/^[a-f0-9]{32}$/),inode=z.string().regex(/^\d+:\d+:\d+$/),sha=z.string().regex(/^[a-f0-9]{64}$/);
/** Internal native request. sourcePath must be bound to an admitted device source
 * by the controller; this is not the public host-to-device upload interface. */
export const NativeAppFilePushRequest=z.object({operation:z.literal('push'),transferId:id,sourcePath:path,path,mode:z.enum(['create','replace']),publication:z.enum(['atomic','direct']),bytes:AppFileByteCount,sha256:sha,timeoutMs:z.number().int().min(100).max(600000)}).strict().refine(value=>value.sourcePath!==value.path);
export type NativeAppFilePushOptions=z.infer<typeof NativeAppFilePushRequest>;
export const NativeAppFileStreamPushRequest=z.object({operation:z.literal('push-stream'),inputPort:z.number().int().min(1).max(65535).optional(),transferId:id,sourceId:AppFileSourceId,parentIdentity:inode,path,mode:z.enum(['create','replace']),publication:z.enum(['atomic','direct']),bytes:AppFileByteCount,sha256:sha,timeoutMs:z.number().int().min(100).max(600000)}).strict();
export type NativeAppFileStreamPushOptions=z.infer<typeof NativeAppFileStreamPushRequest>;
const common={protocol:z.literal(1),operation:z.literal('push'),transferId:id};
const wireOperation=z.enum(['push','push-stream']),sourceIdentity=z.union([inode,z.string().regex(/^(stdin|tcp):source_[a-f0-9]{32}$/)]);
const writing=z.object({...common,phase:z.literal('writing'),temporaryName:z.string(),temporaryIdentity:inode,journalName:z.string(),journalIdentity:inode,parentIdentity:inode,sourceIdentity}).strict();
const staged=z.object({...common,phase:z.literal('staged'),bytes:AppFileByteCount,sha256:sha}).strict();
const publishing=z.object({...common,phase:z.literal('publishing'),publication:z.literal('direct'),targetIdentity:inode}).strict();
export const NativeAppFilePushResult=z.object({...common,path,phase:z.literal('end'),mode:z.enum(['create','replace']),publication:z.enum(['atomic','direct']),bytes:AppFileByteCount,sha256:sha,parentIdentity:inode,sourceIdentity:inode,targetIdentity:inode,journalName:z.string(),journalIdentity:inode,atomic:z.literal(false),namespaceAtomic:z.boolean(),syncConfirmed:z.literal(true),completed:z.literal(true)}).strict();
export type NativeAppFilePushCompletion=z.infer<typeof NativeAppFilePushResult>;
const ownerFrame=z.object({protocol:z.literal(1),owner:z.string().regex(/^[A-Za-z0-9_-]{1,100}$/),pid:z.number().int().positive(),uid:z.number().int().nonnegative()}).strict();
const dispatch=z.object({protocol:z.literal(1),operation:wireOperation,path,dispatched:z.literal(true)}).strict();
const refused=z.object({protocol:z.literal(1),error:AppFilePushRefusalCode}).strict();
const failed=z.object({protocol:z.literal(1),error:z.literal('MUTATION_OUTCOME_UNKNOWN'),phase:z.enum(['commit-create','commit-replace','confirm-commit','publish-direct']).optional(),errno:z.number().int().positive().max(4095).optional()}).strict();
export class AppFilePushUnknownError extends Error {
 readonly dispatched=true;
 constructor(message:string,readonly nativeFailure?:z.infer<typeof failed>){super(message);}
}
/** Only a complete, identity-validated two-frame refusal may have this type. */
export class NativeAppFilePushRejected extends ActionRejectedError {
 constructor(readonly nativeCode:z.infer<typeof refused>['error']){super('App file push refused before dispatch: '+nativeCode);}
}
export function parseAppFilePushCleanup(raw:Buffer,input:NativeAppFileStreamPushOptions,expected:{owner:string;uid:number;pid?:number},transport:{code:number|null;signal:NodeJS.Signals|null}){
 try{
  const request=NativeAppFileStreamPushRequest.parse(input);if(raw.length>16384||transport.signal!==null)throw Error('cleanup transport');
  const lines=new TextDecoder('utf-8',{fatal:true}).decode(raw).split('\n');if(lines.at(-1)!==''||![3,4].includes(lines.length))throw Error('cleanup framing');const frames=lines.slice(0,-1).map(strictAppFileJson),owner=ownerFrame.parse(frames[0]);
  if(owner.owner!==expected.owner||owner.uid!==expected.uid||expected.pid!==undefined&&owner.pid!==expected.pid||transport.code===null||!Number.isInteger(transport.code)||transport.code<0)throw Error('cleanup owner');
  if(frames.length===2)throw new NativeAppFilePushRejected(refused.parse(frames[1]).error);
  const admitted=dispatch.extend({operation:z.literal('push-cleanup')}).parse(frames[1]);if(admitted.path!==request.path)throw Error('cleanup dispatch');
  const result=z.object({protocol:z.literal(1),operation:z.literal('push-cleanup'),path,transferId:id,parentIdentity:inode,cleaned:z.literal(true)}).strict().parse(frames[2]);
  if(transport.code!==0||result.path!==request.path||result.transferId!==request.transferId||result.parentIdentity!==request.parentIdentity)throw Error('cleanup binding');return result;
 }catch(error){if(error instanceof NativeAppFilePushRejected)throw error;throw new AppFilePushUnknownError('Upload artifact cleanup is unconfirmed; original outcome retained');}
}
/** Completion proves the wire/transport contract. The caller must still verify
 * original resource drain, root and actual destination bytes before publishing
 * a durable public completion. A success frame alone is insufficient. */
export function parseAppFilePushFrames(raw:Buffer,input:NativeAppFilePushOptions|NativeAppFileStreamPushOptions,expected:{owner:string;uid:number;pid?:number;parentIdentity:string;sourceIdentity:string},transport:{code:number|null;signal:NodeJS.Signals|null}){
 try{
  const stream=input.operation==='push-stream',request=stream?NativeAppFileStreamPushRequest.parse(input):NativeAppFilePushRequest.parse(input);inode.parse(expected.parentIdentity);if(request.operation==='push-stream'){if(expected.sourceIdentity!==(request.inputPort?'tcp:':'stdin:')+request.sourceId||expected.parentIdentity!==request.parentIdentity)throw Error('stream source binding mismatch');}else inode.parse(expected.sourceIdentity);
  if(raw.length>16384)throw Error('push receipt bound');
  const lines=new TextDecoder('utf-8',{fatal:true}).decode(raw).split('\n');if(lines.at(-1)!==''||lines.length<3||lines.length>7)throw Error('incomplete push receipt');
  const frames=lines.slice(0,-1).map(strictAppFileJson),owner=ownerFrame.parse(frames[0]);
  if(owner.owner!==expected.owner||owner.uid!==expected.uid||expected.pid!==undefined&&owner.pid!==expected.pid||transport.signal!==null||transport.code===null||!Number.isInteger(transport.code)||transport.code<0)throw Error('push owner or transport mismatch');
  if(frames.length===2){const value=refused.parse(frames[1]);throw new NativeAppFilePushRejected(value.error);}
  const admitted=dispatch.parse(frames[1]);if(admitted.path!==request.path||admitted.operation!==request.operation)throw Error('push dispatch mismatch');
  // A post-dispatch diagnostic remains unknown, including an explicit errno.
  const diagnostic=failed.safeParse(frames.at(-1));if(diagnostic.success)throw new AppFilePushUnknownError('Native push outcome is unknown; no replay',diagnostic.data);
  if(transport.code!==0||frames.length!==(request.publication==='direct'?6:5))throw Error('push completion or transport exit missing');
  const operation=z.literal(request.operation),began=writing.extend({operation}).parse(frames[2]),received=staged.extend({operation}).parse(frames[3]),result=stream?AppFilePushResult.parse(frames.at(-1)):NativeAppFilePushResult.parse(frames.at(-1));
  const journal='.vela-push-'+request.transferId+'.json',temporary='.vela-push-'+request.transferId+'.part';
  if(began.transferId!==request.transferId||began.journalName!==journal||began.temporaryName!==temporary||began.parentIdentity!==expected.parentIdentity||began.sourceIdentity!==expected.sourceIdentity||began.journalIdentity===began.temporaryIdentity)throw Error('push staging binding mismatch');
  if(received.transferId!==request.transferId||received.bytes!==request.bytes||received.sha256!==request.sha256)throw Error('push staged content mismatch');
  if(result.transferId!==request.transferId||result.path!==request.path||result.mode!==request.mode||result.publication!==request.publication||result.bytes!==request.bytes||result.sha256!==request.sha256||result.parentIdentity!==began.parentIdentity||result.sourceIdentity!==began.sourceIdentity||result.journalName!==journal||result.journalIdentity!==began.journalIdentity||result.namespaceAtomic!==(request.publication==='atomic')||result.targetIdentity===result.journalIdentity)throw Error('push completion binding mismatch');
  if(request.publication==='atomic'){if(result.targetIdentity!==began.temporaryIdentity)throw Error('atomic push inode mismatch');}
  else{const direct=publishing.extend({operation}).parse(frames[4]);if(direct.transferId!==request.transferId||direct.targetIdentity!==result.targetIdentity||direct.targetIdentity===began.temporaryIdentity)throw Error('direct push publication mismatch');}
  return{pid:owner.pid,result,writing:began};
 }catch(error){
  if(error instanceof NativeAppFilePushRejected||error instanceof AppFilePushUnknownError)throw error;
  throw new AppFilePushUnknownError('Native push receipt is unconfirmed; no replay');
 }
}
