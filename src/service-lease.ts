import {mkdir,open,readFile,rename,unlink} from 'node:fs/promises';
import {Store,id} from './store.js';

export interface ServiceLeaseIdentity{pid:number;token:string}

// A workspace lease and the endpoint record MUST be committed together: an
// orphaned endpoint pointing at a dead service, or an orphaned lease with no
// endpoint, leaves `connectWorkspace` wedged between attach and recovery. The
// lease owns the critical section; `publish` runs after the lease file is on
// disk and before the lease is reported acquired, so a failure anywhere in
// publish tears the lease back down atomically.
export async function acquireServiceLease(store:Store,publish?:(identity:ServiceLeaseIdentity)=>Promise<void>):Promise<()=>Promise<void>>{
 const file=store.file('runtime','owner.json'),token=id('owner');await mkdir(store.file('runtime'),{recursive:true,mode:0o700});
 const write=async()=>{const f=await open(file,'wx',0o600);try{await f.writeFile(JSON.stringify({pid:process.pid,token}));}finally{await f.close();}};
 try{await write();}catch(error:any){
  if(error.code!=='EEXIST')throw error;
  const recovery=file+'.recover';let handle;
  try{handle=await open(recovery,'wx',0o600);}catch{throw Error('工作空间服务正在恢复，请稍后重新连接');}
  try{const previous=JSON.parse(await readFile(file,'utf8'));if(!Number.isSafeInteger(previous.pid)||previous.pid<=0)throw Error('服务归属记录无效');let dead=false;try{process.kill(previous.pid,0)}catch(e:any){dead=e.code==='ESRCH';}if(!dead)throw Error('已有 Vela 服务正在使用此工作空间，请连接已有服务');
  // Rename to a FIXED name, not a per-token one: rename atomically replaces any
  // existing target on POSIX, so one dead-service forensic copy is retained while
  // repeated crash-recovery cycles can no longer accumulate owner.json.abandoned-*
  // files without bound. The .recover lock serializes this section.
  await rename(file,file+'.abandoned');await write();}
  finally{await handle.close();await unlink(recovery);}
 }
 if(publish){
  try{await publish({pid:process.pid,token});}
  catch(error){await unlink(file).catch(()=>{});throw error;}
 }
 return async()=>{const owner=JSON.parse(await readFile(file,'utf8'));if(owner.token!==token)throw Error('工作空间服务归属发生变化');await unlink(file);};
}
