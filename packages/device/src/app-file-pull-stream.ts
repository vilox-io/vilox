import {createHash} from 'node:crypto';
import {z} from 'zod';
import {strictAppFileJson} from './app-file-mutations.js';
import {AppFileByteCount,AppFilePullRequest,NativeAppFilePullBegin,NativeAppFilePullEnd,type AppFilePullOptions,type NativeAppFilePullCompletion} from './app-file-pull-contract.js';

export class AppFilePullProtocolError extends Error {}
const ownerFrame=z.object({protocol:z.literal(1),owner:z.string().min(1),pid:z.number().int().positive(),uid:z.number().int().nonnegative()}).strict();
const chunkFrame=z.object({protocol:z.literal(1),operation:z.literal('pull'),phase:z.literal('chunk'),offset:AppFileByteCount,data:z.string().min(1).max(87384)}).strict();
/** One fixed frame buffer and at most one decoded chunk. The caller must also
 * verify transport exit, root binding and native gate drainage before commit. */
export async function receiveAppFilePull(source:AsyncIterable<Uint8Array>,input:AppFilePullOptions,owner:{owner:string;uid:number;pid?:number},sink:{begin:(value:z.infer<typeof NativeAppFilePullBegin>)=>Promise<void>;write:(bytes:Buffer)=>Promise<void>},signal?:AbortSignal):Promise<NativeAppFilePullCompletion>{
 const request=AppFilePullRequest.parse(input),line=Buffer.alloc(90000),hash=createHash('sha256');let used=0,header=false,total=0n,begin:z.infer<typeof NativeAppFilePullBegin>|undefined,end:NativeAppFilePullCompletion|undefined;
 const check=()=>{if(signal?.aborted)throw new AppFilePullProtocolError('Pull stream interrupted; no complete artifact may be published');};
 async function frame(){
  check();if(end)throw new AppFilePullProtocolError('Trailing pull frame after completion');
  let value:any;try{value=strictAppFileJson(new TextDecoder('utf-8',{fatal:true}).decode(line.subarray(0,used)));}catch{throw new AppFilePullProtocolError('Pull frame is not unambiguous UTF-8 JSON');}
  if(!header){const first=ownerFrame.parse(value);if(first.owner!==owner.owner||first.uid!==owner.uid||owner.pid!==undefined&&first.pid!==owner.pid)throw new AppFilePullProtocolError('Pull native owner/UID/PID mismatch');header=true;return;}
  if(value.phase==='begin'){
   if(begin)throw new AppFilePullProtocolError('Repeated pull admission');const admitted=NativeAppFilePullBegin.parse(value);if(admitted.path!==request.path)throw new AppFilePullProtocolError('Pull path does not match request');begin=admitted;await sink.begin(admitted);check();return;
  }
  if(!begin)throw new AppFilePullProtocolError('Pull content has no admitted source');
  if(value.phase==='chunk'){
   const chunk=chunkFrame.parse(value),bytes=Buffer.from(chunk.data,'base64');if(chunk.offset!==total.toString()||bytes.length<1||bytes.length>65536||bytes.toString('base64')!==chunk.data)throw new AppFilePullProtocolError('Pull offset/chunk encoding mismatch');
   if(total+BigInt(bytes.length)>9223372036854775807n)throw new AppFilePullProtocolError('Pull byte count exceeds int64');await sink.write(bytes);check();hash.update(bytes);total+=BigInt(bytes.length);return;
  }
  const completed=NativeAppFilePullEnd.parse(value);if(completed.path!==request.path||completed.fileIdentity!==begin.fileIdentity||completed.observedSize!==begin.observedSize||completed.bytes!==total.toString()||completed.sha256!==hash.digest('hex')||completed.bytes!==begin.observedSize&&!completed.changedDuringRead)throw new AppFilePullProtocolError('Pull completion does not match admitted source and received bytes');end=completed;
 }
 for await(const raw of source){
  check();const part=Buffer.from(raw.buffer,raw.byteOffset,raw.byteLength);let offset=0;
  while(offset<part.length){const newline=part.indexOf(10,offset),stop=newline<0?part.length:newline,count=stop-offset;if(used+count>=line.length)throw new AppFilePullProtocolError('Pull frame exceeds fixed memory bound');part.copy(line,used,offset,stop);used+=count;offset=stop;
   if(newline<0)break;await frame();used=0;offset++;
  }
 }
 check();if(used||!header||!begin||!end)throw new AppFilePullProtocolError('Pull stream is incomplete; partial bytes are not a completed file');return end;
}
