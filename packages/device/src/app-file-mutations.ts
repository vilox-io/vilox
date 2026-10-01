import {z} from 'zod';
import {AppFilePath} from './app-files-contract.js';
import {ActionRejectedError} from './errors.js';

const path=AppFilePath.refine(value=>value!=='.','Mutation cannot target the App root');
export const AppFileMutationId=z.string().regex(/^mutation_[a-f0-9]{32}$/);
const common={mutationId:AppFileMutationId,path,timeoutMs:z.number().int().min(100).max(10000)};
/** Kept separate from readonly files; modes and budget are explicit. */
export const AppFileMutationRequest=z.discriminatedUnion('operation',[
 z.object({...common,operation:z.literal('mkdir'),parents:z.boolean()}).strict(),
 z.object({...common,operation:z.literal('remove'),recursive:z.boolean()}).strict(),
]);
export type AppFileMutationOptions=z.infer<typeof AppFileMutationRequest>;
const completion={protocol:z.literal(1),path,atomic:z.literal(false),completed:z.literal(true)};
export const NativeAppFileMutationResult=z.discriminatedUnion('operation',[
 z.object({...completion,operation:z.literal('mkdir'),parents:z.boolean()}).strict(),
 z.object({...completion,operation:z.literal('remove'),recursive:z.boolean()}).strict(),
]);
export type NativeAppFileMutationCompletion=z.infer<typeof NativeAppFileMutationResult>;
export const AppFileMutationBinding=z.object({
 deviceId:z.string().min(1).max(200),appId:z.string().min(1).max(200),platform:z.enum(['android','ios','harmony']),
 containerIdentity:z.string().regex(/^\d+:\d+:\d+$/),helperSha256:z.string().regex(/^[a-f0-9]{64}$/),
 resourceId:z.string().regex(/^files_[a-f0-9]{32}$/),nativeOwner:z.string().regex(/^[A-Za-z0-9_-]{1,100}$/),uid:z.number().int().nonnegative(),
}).strict();
export type AppFileMutationOwner=z.infer<typeof AppFileMutationBinding>;
const outcome={version:z.literal(1),request:AppFileMutationRequest,requestHash:z.string().regex(/^[a-f0-9]{64}$/),binding:AppFileMutationBinding,startedAt:z.iso.datetime(),acknowledgedAt:z.iso.datetime().optional()};
export const AppFileMutationOutcome=z.discriminatedUnion('state',[
 z.object({...outcome,state:z.literal('intent')}).strict(),
 z.object({...outcome,state:z.literal('completed'),endedAt:z.iso.datetime(),result:NativeAppFileMutationResult}).strict(),
 z.object({...outcome,state:z.literal('rejected'),endedAt:z.iso.datetime(),nativeCode:z.enum(['INVALID_INVOCATION','INVALID_REQUEST','CONTAINER_UNAVAILABLE','CONTAINER_CHANGED','GATE_UNAVAILABLE','GATE_REVOKED','PROTECTION_UNAVAILABLE','PROTECTED_TOOL_PATH'])}).strict(),
 z.object({...outcome,state:z.literal('unknown'),endedAt:z.iso.datetime(),reason:z.string().min(1).max(2048)}).strict(),
]);
export type AppFileMutationOutcome=z.infer<typeof AppFileMutationOutcome>;
export class AppFileMutationUnknownError extends Error {readonly dispatched=true;}
/** Only a validated native two-frame refusal may use this type. */
export class NativeAppFileMutationRejected extends ActionRejectedError {
 constructor(readonly nativeCode:string){super('App file mutation refused before dispatch: '+nativeCode);}
}
/** JSON.parse accepts duplicate keys. A receipt must not silently select a
 * different outcome, identity or option from an ambiguous object. */
export function strictAppFileJson(text:string):unknown {
 const value=JSON.parse(text),pattern=/\s*("(?:\\["\\/bfnrt]|\\u[0-9a-fA-F]{4}|[^"\\\u0000-\u001f])*"|[{}\[\]:,]|-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?|true|false|null)/gy;
 const tokens:string[]=[];let match:RegExpExecArray|null,last=0;
 while((match=pattern.exec(text))){tokens.push(match[1]!);last=pattern.lastIndex;}
 if(text.slice(last).trim())throw Error('Invalid JSON tokens');
 let i=0;
 const parse=():void=>{
  const token=tokens[i++];
  if(token==='{'){
   const keys=new Set<string>();if(tokens[i]==='}'){i++;return;}
   for(;;){const raw=tokens[i++];if(!raw?.startsWith('"'))throw Error('Invalid object key');const key=JSON.parse(raw);if(keys.has(key))throw Error('Duplicate receipt key');keys.add(key);if(tokens[i++]!==':')throw Error('Invalid object');parse();const end=tokens[i++];if(end==='}')return;if(end!==',')throw Error('Invalid object');}
  }
  if(token==='['){if(tokens[i]===']'){i++;return;}for(;;){parse();const end=tokens[i++];if(end===']')return;if(end!==',')throw Error('Invalid array');}}
  if(token===undefined||['}',']',':',','].includes(token))throw Error('Invalid JSON value');
 };
 parse();if(i!==tokens.length)throw Error('Trailing receipt tokens');return value;
}
export function validateNativeAppFileMutation(value:unknown,request:AppFileMutationOptions){
 const result=NativeAppFileMutationResult.parse(value);
 if(result.operation!==request.operation||result.path!==request.path||
  result.operation==='mkdir'&&request.operation==='mkdir'&&result.parents!==request.parents||
  result.operation==='remove'&&request.operation==='remove'&&result.recursive!==request.recursive)
  throw new AppFileMutationUnknownError('Native mutation completion does not match its admitted request');
 return result;
}
export function parseAppFileMutationFrames(raw:Buffer,owner:string,uid:number,request:AppFileMutationOptions,localPid?:number){
 try{
  const text=new TextDecoder('utf-8',{fatal:true}).decode(raw),lines=text.split('\n');
  if(![3,4].includes(lines.length)||lines.at(-1)!=='')throw Error('incomplete frames');
  const frames=lines.slice(0,-1).map(line=>strictAppFileJson(line)) as any[],first=frames[0];
  if(!first||Object.keys(first).sort().join(',')!=='owner,pid,protocol,uid'||first.protocol!==1||first.owner!==owner||first.uid!==uid||
   !Number.isSafeInteger(first.pid)||first.pid<=0||localPid!==undefined&&first.pid!==localPid)throw Error('owner mismatch');
  if(frames.length===2){
   const failure=frames[1];
   if(!failure||Object.keys(failure).sort().join(',')!=='error,protocol'||failure.protocol!==1||
    !['INVALID_INVOCATION','INVALID_REQUEST','CONTAINER_UNAVAILABLE','CONTAINER_CHANGED','GATE_UNAVAILABLE','GATE_REVOKED','PROTECTION_UNAVAILABLE','PROTECTED_TOOL_PATH'].includes(failure.error))throw Error('unconfirmed refusal');
   throw new NativeAppFileMutationRejected(failure.error);
  }
  const dispatch=frames[1];
  if(!dispatch||Object.keys(dispatch).sort().join(',')!=='dispatched,operation,path,protocol'||dispatch.protocol!==1||dispatch.dispatched!==true||dispatch.operation!==request.operation||dispatch.path!==request.path)throw Error('dispatch mismatch');
  return{pid:first.pid as number,result:validateNativeAppFileMutation(frames[2],request)};
 }catch(error){
  if(error instanceof NativeAppFileMutationRejected||error instanceof AppFileMutationUnknownError)throw error;
  throw new AppFileMutationUnknownError('Native file mutation outcome is unconfirmed; no replay');
 }
}
