import {mkdir,open,readFile,rename,unlink,link} from 'node:fs/promises';
import {Store,id} from './store.js';

export interface ServiceLease{readonly id:string;assertOwned():Promise<void>;release():Promise<void>}

/** Reserve the workspace before initializing a service or publishing its endpoint.
 * Failed resource cleanup retains this exclusion; only the owner may release it. */
export async function acquireServiceLease(store:Store):Promise<ServiceLease>{
 const file=store.file('runtime','owner.json'),token=id('owner');await mkdir(store.file('runtime'),{recursive:true,mode:0o700});
 // Publish a fully written identity with an exclusive atomic link. Creating
 // owner.json before writing its bytes exposes an empty lease to competing clients.
 const write=async()=>{const temporary=file+'.'+token,f=await open(temporary,'wx',0o600);try{try{await f.writeFile(JSON.stringify({pid:process.pid,token}));await f.sync();}finally{await f.close();}await link(temporary,file);}finally{await unlink(temporary);}};
 try{await write();}catch(error:any){
  if(error.code!=='EEXIST')throw error;
  const recovery=file+'.recover';let handle;
  try{handle=await open(recovery,'wx',0o600);}catch{throw Object.assign(Error('工作空间服务正在恢复，请稍后重新连接'),{code:'SERVICE_BUSY'});}
  try{const previous=JSON.parse(await readFile(file,'utf8'));if(!Number.isSafeInteger(previous.pid)||previous.pid<=0)throw Error('服务归属记录无效');let dead=false;try{process.kill(previous.pid,0)}catch(e:any){dead=e.code==='ESRCH';}if(!dead)throw Object.assign(Error('已有 Vilox 服务正在使用此工作空间，请连接已有服务'),{code:'SERVICE_BUSY'});
  // Rename to a FIXED name, not a per-token one: rename atomically replaces any
  // existing target on POSIX, so one dead-service forensic copy is retained while
  // repeated crash-recovery cycles can no longer accumulate owner.json.abandoned-*
  // files without bound. The .recover lock serializes this section.
  await rename(file,file+'.abandoned');try{await write();}catch(error:any){if(error.code==='EEXIST')throw Object.assign(Error('已有 Vilox 服务正在使用此工作空间，请连接已有服务'),{code:'SERVICE_BUSY'});throw error;}}
  finally{await handle.close();await unlink(recovery);}
 }
 const assertOwned=async()=>{const owner=JSON.parse(await readFile(file,'utf8'));if(owner.pid!==process.pid||owner.token!==token)throw Error('工作空间服务归属发生变化');};
 return{id:token,assertOwned,release:async()=>{await assertOwned();await unlink(file);}};
}
