import {z} from 'zod';
import {AppFileBudget,AppFileProcessOwner,type AppFileInputProducer} from './app-files.js';
import {strictAppFileJson} from './app-file-mutations.js';
import {parseAppFilePushFrames,AppFilePushUnknownError,type NativeAppFileStreamPushOptions} from './app-file-push-contract.js';

/** Wait for identity-validated native dispatch before reading the sealed source.
 * Refusals do not send source bytes, and both IO directions stay owned. */
export async function sendAppFilePush(host:AppFileProcessOwner,budget:AppFileBudget,file:string,args:string[],request:NativeAppFileStreamPushOptions,expected:{owner:string;uid:number;pid?:number;localProcess?:true;networkInput?:true},source:AppFileInputProducer){
 let admit!:(value:boolean)=>void;const admission=new Promise<boolean>(resolve=>{admit=resolve;}),input=new AbortController();
 const captured=await budget.read((timeout,signal)=>host.duplex(file,args,timeout,async(stdin,pid,abort)=>{
  if(expected.networkInput){
   const stop=()=>input.abort(abort.reason);abort.addEventListener('abort',stop,{once:true});if(abort.aborted)stop();void admission.then(permitted=>{if(!permitted)input.abort();});
   try{await source(stdin,pid,input.signal);}catch(error){if(!input.signal.aborted||abort.aborted)throw error;}finally{abort.removeEventListener('abort',stop);}return;
  }
  const permitted=expected.networkInput?true:await new Promise<boolean>((resolve,reject)=>{const stop=()=>{abort.removeEventListener('abort',stop);reject(new AppFilePushUnknownError('Upload input interrupted before native admission'));};abort.addEventListener('abort',stop,{once:true});if(abort.aborted)stop();else void admission.then(value=>{abort.removeEventListener('abort',stop);resolve(value);});});
  if(permitted)await source(stdin,pid,abort);
 },async(stdout,pid)=>{
  const parts:Buffer[]=[];let size=0,headerChecked=false,completeOutput=false;
  try{for await(const raw of stdout){const bytes=Buffer.from(raw);size+=bytes.length;if(size>16384)throw new AppFilePushUnknownError('Upload receipt exceeds its bound');parts.push(bytes);
   if(!headerChecked){const combined=Buffer.concat(parts),first=combined.indexOf(10),second=first<0?-1:combined.indexOf(10,first+1);if(second>=0){
    const owner=z.object({protocol:z.literal(1),owner:z.literal(expected.owner),uid:z.literal(expected.uid),pid:z.number().int().positive()}).strict().parse(strictAppFileJson(new TextDecoder('utf-8',{fatal:true}).decode(combined.subarray(0,first))));
    if(expected.pid!==undefined&&owner.pid!==expected.pid)throw new AppFilePushUnknownError('Upload owner PID mismatch');
    if(expected.localProcess&&owner.pid!==pid)throw new AppFilePushUnknownError('Upload local owner PID mismatch');
    const frame=strictAppFileJson(new TextDecoder('utf-8',{fatal:true}).decode(combined.subarray(first+1,second)));
    const dispatched=z.object({protocol:z.literal(1),operation:z.literal('push-stream'),path:z.literal(request.path),dispatched:z.literal(true)}).strict().safeParse(frame);
    headerChecked=true;admit(dispatched.success);
   }}
  }const raw=Buffer.concat(parts);
   // A complete, owned final frame can wait for input settlement. Any other
   // EOF must wake the network producer, including failure after dispatch.
   if(expected.networkInput)try{parseAppFilePushFrames(raw,request,{owner:expected.owner,uid:expected.uid,pid:expected.localProcess?pid:expected.pid,parentIdentity:request.parentIdentity,sourceIdentity:'tcp:'+request.sourceId},{code:0,signal:null});completeOutput=true;}catch{input.abort();}
   return raw;}finally{admit(false);if(expected.networkInput&&!completeOutput)input.abort();}
 },signal));
 return parseAppFilePushFrames(captured.value,request,{owner:expected.owner,uid:expected.uid,pid:expected.localProcess?captured.pid:expected.pid,parentIdentity:request.parentIdentity,sourceIdentity:(request.inputPort?'tcp:':'stdin:')+request.sourceId},{code:captured.code,signal:captured.signal});
}
