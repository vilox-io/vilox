import {constants} from 'node:fs';import {open} from 'node:fs/promises';import path from 'node:path';import {createHash,randomUUID} from 'node:crypto';
import type {DeviceSessionClient} from './sdk.js';import {AppFileSourceId} from './app-file-upload-contract.js';

/** Only the caller opens an explicitly chosen host file. The service receives
 * bounded bytes, never a pathname; a changing source cannot become an upload. */
export async function stageAppFileSource(session:DeviceSessionClient,file:string,options:{sourceId?:string;signal?:AbortSignal}={}){
 const sourceId=AppFileSourceId.parse(options.sourceId??'source_'+randomUUID().replaceAll('-','')),check=()=>{if(options.signal?.aborted)throw Error('Upload source intake cancelled; inspect the retained source ID');};
 check();const fd=await open(path.resolve(file),constants.O_RDONLY|constants.O_NOFOLLOW|constants.O_NONBLOCK);try{
  const before=await fd.stat({bigint:true});if(!before.isFile()||before.size>9223372036854775807n)throw Error('Upload source must be a regular int64-sized file');
  const spec={sourceId,name:path.basename(file),bytes:before.size.toString()};check();const begun=(await session.beginFileSource(spec)).value;if(begun.state==='incomplete'||begun.state==='removed')throw Error('Original source is incomplete or removed; do not reconstruct it');
  const sum=createHash('sha256'),buffer=Buffer.alloc(65536);let offset=0n;
  while(offset<before.size){check();const count=Number(before.size-offset<BigInt(buffer.length)?before.size-offset:BigInt(buffer.length)),read=await fd.read(buffer,0,count,offset);if(!read.bytesRead)throw Error('Upload source became incomplete');const bytes=buffer.subarray(0,read.bytesRead);sum.update(bytes);const sha256=createHash('sha256').update(bytes).digest('hex');await session.writeFileSource({sourceId,offset:offset.toString(),data:bytes.toString('base64'),sha256});offset+=BigInt(bytes.length);}
  check();const after=await fd.stat({bigint:true});if(after.size!==before.size||after.mtimeNs!==before.mtimeNs||after.ctimeNs!==before.ctimeNs)throw Error('Selected host source changed during intake');
  const sealed=(await session.sealFileSource(sourceId)).value;check();if(sealed.state!=='sealed'||sealed.bytes!==before.size.toString()||sealed.sha256!==sum.digest('hex'))throw Error('Sealed host source does not match the selected file');return sealed;
 }catch(error){if(error instanceof Error)Object.assign(error,{sourceId});throw error;}finally{await fd.close();}
}
