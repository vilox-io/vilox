import {constants} from 'node:fs';
import {mkdir,open,lstat,rename} from 'node:fs/promises';
import {createHash,randomUUID} from 'node:crypto';
import path from 'node:path';
import {z} from 'zod';
import {AppFileOwnershipError,parseAppFileGateFrames} from './app-files.js';
import {AppFileMutationBinding,strictAppFileJson,type AppFileMutationOwner} from './app-file-mutations.js';

const Resource=AppFileMutationBinding.omit({nativeOwner:true});
export type AppFileResource=z.infer<typeof Resource>;
const Proof=z.object({version:z.literal(1),resource:Resource,gateIdentity:z.string().regex(/^\d+:\d+:\d+$/),
 gateTokenSha256:z.string().regex(/^[a-f0-9]{64}$/),controlOwner:z.string().regex(/^[A-Za-z0-9_-]{1,100}$/),nativePid:z.number().int().positive(),
 state:z.literal('revoked'),confirmedAt:z.iso.datetime(),wire:z.string().max(8192)}).strict();
const sha=(bytes:Buffer|string)=>createHash('sha256').update(bytes).digest('hex');
/** Retained after tool deletion. An absent process or gate is never a receipt. */
export class AppFileRevocations {
 constructor(private root:string){}
 private file(resource:AppFileResource){return path.join(this.root,sha(JSON.stringify([resource.platform,resource.deviceId,resource.appId])),resource.resourceId+'.json');}
 async record(resource:AppFileResource,gateIdentity:string,gateToken:string,controlOwner:string,wire:Buffer){
  Resource.parse(resource);
  const lines=wire.toString('utf8').split('\n');if(lines.length!==3)throw new AppFileOwnershipError('Revocation wire is incomplete');for(const line of lines.slice(0,-1))strictAppFileJson(line);
  const nativePid=parseAppFileGateFrames(wire,controlOwner,resource.uid,gateIdentity,gateToken,'revoked');
  const value=Proof.parse({version:1,resource,gateIdentity,gateTokenSha256:sha(gateToken),controlOwner,nativePid,state:'revoked',confirmedAt:new Date().toISOString(),wire:wire.toString('base64')});
  const file=this.file(resource),directory=path.dirname(file);const created=await mkdir(directory,{recursive:true,mode:0o700});
  const info=await lstat(directory);if(!info.isDirectory()||info.isSymbolicLink()||(info.mode&0o077)!==0||info.uid!==process.getuid?.())throw new AppFileOwnershipError('Revocation receipt directory is not private and owned');
  if(created){let current=path.dirname(directory),stop=path.dirname(created);for(;;){const parent=await open(current,'r');try{await parent.sync();}finally{await parent.close();}if(current===stop)break;current=path.dirname(current);}}
  const temporary=file+'.'+randomUUID()+'.tmp',handle=await open(temporary,'wx',0o600);
  try{await handle.writeFile(JSON.stringify(value));await handle.sync();}finally{await handle.close();}
  await rename(temporary,file);const dir=await open(directory,'r');try{await dir.sync();}finally{await dir.close();}
 }
 async confirm(binding:AppFileMutationOwner){
  const {nativeOwner,...expected}=AppFileMutationBinding.parse(binding);let handle;
  try{handle=await open(this.file(expected),constants.O_RDONLY|constants.O_NOFOLLOW|constants.O_NONBLOCK);}
  catch{throw new AppFileOwnershipError('No retained revocation receipt for the recorded resource; absence is not quiescence');}
  try{
   const info=await handle.stat();if(!info.isFile()||info.nlink!==1||info.size>16384||(info.mode&0o077)!==0||info.uid!==process.getuid?.())throw Error('invalid receipt inode');
   const buffer=Buffer.alloc(16385);let size=0;while(size<buffer.length){const read=await handle.read(buffer,size,buffer.length-size,size);if(!read.bytesRead)break;size+=read.bytesRead;}if(size>16384)throw Error('receipt bound');
   const value=Proof.parse(strictAppFileJson(new TextDecoder('utf-8',{fatal:true}).decode(buffer.subarray(0,size))));
   if(JSON.stringify(value.resource)!==JSON.stringify(Resource.parse(expected)))throw Error('different resource');
   const raw=Buffer.from(value.wire,'base64');if(raw.toString('base64')!==value.wire)throw Error('wire encoding');
   const frames=raw.toString('utf8').split('\n');if(frames.length!==3)throw Error('wire framing');strictAppFileJson(frames[0]!);const end=strictAppFileJson(frames[1]!) as {gateToken?:string};
   if(typeof end.gateToken!=='string'||sha(end.gateToken)!==value.gateTokenSha256||parseAppFileGateFrames(raw,value.controlOwner,value.resource.uid,value.gateIdentity,end.gateToken,'revoked')!==value.nativePid)throw Error('wire does not prove revocation');
  }catch{throw new AppFileOwnershipError('Retained resource revocation receipt is invalid; acknowledgment blocked');}
  finally{await handle.close();}
 }
}
