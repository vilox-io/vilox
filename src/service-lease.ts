import {mkdir,open,readFile,rename,unlink} from 'node:fs/promises';
import {Store,id} from './store.js';

export interface ServiceLease{assertOwned():Promise<void>;release():Promise<void>}

/** Reserve the workspace before initializing a service or publishing its endpoint.
 * Failed resource cleanup retains this exclusion; only the owner may release it. */
export async function acquireServiceLease(store:Store):Promise<ServiceLease>{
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
 const assertOwned=async()=>{const owner=JSON.parse(await readFile(file,'utf8'));if(owner.pid!==process.pid||owner.token!==token)throw Error('工作空间服务归属发生变化');};
 return{assertOwned,release:async()=>{await assertOwned();await unlink(file);}};
}
