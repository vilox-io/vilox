import {DeviceSessionClient} from './sdk.js';
import {realpath,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {bytesHash} from './identity.js';
import {DeviceLock} from './lease.js';
import type {DeviceClient} from './client.js';
import type {DeviceCommand} from './command.js';
import type {DeviceSessionInfo,OperationReceipt,RuntimeSnapshot} from './runtime-contract.js';

/** Directory-scoped names never select the first connected device or a foreign session. */
export async function executeCliCommand(client:DeviceClient,command:DeviceCommand){
 const params={...command.params};
 if(command.command==='open'&&command.binding){
  const key='cli-name-'+bytesHash(Buffer.from(await realpath(command.root)+'\0'+command.binding.owner));
  const lock=new DeviceLock();await lock.acquire({file:(...parts)=>path.join(command.root,...parts)},key);
  try{
   const sessions=await client.call<Array<DeviceSessionInfo&{active:boolean}>>('sessions');
   if(sessions.some(s=>s.owner===command.binding!.owner&&s.active))throw Error(`Session ${command.binding.name} is already open in this directory; close it or choose another --session name`);
   return await client.call('open',params);
  }finally{await lock.release();}
 }
 if(command.binding){
  const sessions=await client.call<Array<DeviceSessionInfo&{active:boolean}>>('sessions');
  const candidates=sessions.filter(s=>s.owner===command.binding!.owner&&s.active);
  if(candidates.length!==1)throw Error(`Session ${command.binding.name} is ${candidates.length?'ambiguous':'not open'} in this directory; use open or an explicit --session-id`);
  params.sessionId=candidates[0]!.id;
 }
 command.params=params;
 if(command.sourceFile){const sessions=await client.call<Array<DeviceSessionInfo&{active:boolean}>>('sessions'),session=sessions.find(s=>s.id===params.sessionId&&s.active);if(!session)throw Error('Selected upload session is not active');const source=await new DeviceSessionClient(client,session).stageFile(command.sourceFile,{sourceId:params.input.sourceId});delete params.requestId;return{status:'completed',sessionId:session.id,result:source};}
 const result=await client.call(command.method!,params);
 if(command.command!=='screenshot'||result.status!=='completed')return result;
 const observation=(result as OperationReceipt).result as RuntimeSnapshot;
 if(observation.screenshotState!=='available')throw Error('No aligned screenshot was captured; no output file was written');
 const image=await client.call('image',{sessionId:params.sessionId,snapshotId:observation.id});
 const bytes=Buffer.from(image.data,'base64');
 if(image.mimeType!=='image/png'||bytes.toString('hex',0,8)!=='89504e470d0a1a0a'||bytesHash(bytes)!==image.sha256)throw Error('Screenshot evidence failed integrity verification');
 // A screenshot must not silently overwrite a baseline or earlier test evidence.
 await writeFile(command.output!,bytes,{flag:'wx',mode:0o600});
 return{...result,result:{...observation,output:command.output}};
}
