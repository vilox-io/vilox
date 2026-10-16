import {spawn} from 'node:child_process';
import {mkdir,open,readFile} from 'node:fs/promises';
import {fileURLToPath} from 'node:url';
import {Store,id} from './store.js';
import {assertServiceRuntime} from './runtime-identity.js';
import {startServer,type WorkspaceOwnerIdentity,type ServiceStopRecord} from './server.js';

export interface LocalEndpoint {url:string;token:string;pid?:number;buildId?:string;owner?:WorkspaceOwnerIdentity}
type RunningOwner={endpoint:LocalEndpoint;info:{product:{apiVersion:number};buildId:string;owner?:WorkspaceOwnerIdentity}};
export function validateEndpoint(endpoint:LocalEndpoint){
  if(!endpoint||!/^http:\/\/127\.0\.0\.1:\d+$/.test(endpoint.url)||typeof endpoint.token!=='string'||endpoint.token.length<32||endpoint.token.length>512||! /^[\x21-\x7e]+$/.test(endpoint.token))throw new Error('Workspace service record is invalid; select a public DeviceHost explicitly with --host');
}
export async function readRunningOwner(store:Store):Promise<RunningOwner|undefined>{
  let endpoint:LocalEndpoint;
  try{endpoint=await store.get('runtime','service');}catch(error:any){if(error.code==='ENOENT')return;throw error;}
  validateEndpoint(endpoint);
  let response:Response;
  try{response=await fetch(endpoint.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+endpoint.token,'Content-Type':'application/json'},body:JSON.stringify({method:'service.info',input:{}}),signal:AbortSignal.timeout(3000)});}catch{return;}
  const info=await response.json() as RunningOwner['info'];
  if(!response.ok)throw new Error(`Owning Vilox service refused attachment (${response.status})`);
  await assertServiceRuntime(info);
  return{endpoint,info};
}

/** Creation is a separate official process. IPC proves startup, not ownership
 * by this client; disconnecting or losing that IPC never shuts the Service down. */
export async function ensureWorkspaceOwner(root:string,store:Store):Promise<RunningOwner>{
  const existing=await readRunningOwner(store);if(existing)return existing;
  await mkdir(store.file('runtime'),{recursive:true,mode:0o700});
  const log=await open(store.file('runtime','service-owner.log'),'a',0o600);
  const child=spawn(process.execPath,[fileURLToPath(new URL('./cli.js',import.meta.url)),'service','serve','--home',root],{detached:true,env:{...process.env,ELECTRON_RUN_AS_NODE:'1'},stdio:['ignore','ignore',log.fd,'ipc']});
  child.unref();
  try{
    let busy=false;
    try{
      await new Promise<void>((resolve,reject)=>{
        const timer=setTimeout(()=>reject(Object.assign(Error('Owner startup outcome is unknown; inspect service status before another start'),{code:'SERVICE_START_UNKNOWN'})),30000);
        const finish=(error?:unknown)=>{clearTimeout(timer);error?reject(error):resolve();};
        child.once('error',finish);
        child.once('exit',(code,signal)=>finish(Error(`Owner exited before startup receipt (code=${code}, signal=${signal})`)));
        child.on('message',(message:any)=>{
          if(message?.type==='vilox-owner-ready'&&message.pid===child.pid)finish();
          if(message?.type==='vilox-owner-error')finish(Object.assign(Error(message.error),{code:message.code}));
        });
      });
    }catch(error:any){if(error.code!=='SERVICE_BUSY')throw error;busy=true;}
    // A competing bootstrap can reserve the lease before publishing its endpoint.
    // Observe that single startup; do not spawn again or dispatch a device request.
    const deadline=Date.now()+30000;
    for(;;){
      const running=await readRunningOwner(store);
      if(running){
        if(!busy&&running.endpoint.pid!==child.pid)throw Error('Workspace owner changed during startup; reconnect before dispatch');
        return running;
      }
      if(Date.now()>=deadline)throw Error('Reserved owner did not publish a startup receipt; inspect service ownership');
      await new Promise(resolve=>setTimeout(resolve,50));
    }
  }finally{if(child.connected)child.disconnect();await log.close();}
}

export async function serveWorkspaceOwner(root:string){
  let owner:Awaited<ReturnType<typeof startServer>>;
  try{owner=await startServer(root,0,{lifecycle:'managed',creatorPid:process.ppid});}
  catch(error:any){if(process.send)await new Promise<void>(resolve=>process.send!({type:'vilox-owner-error',error:error.message??String(error),code:error.code},()=>resolve()));throw error;}
  const shutdown=(signal:string)=>{void owner.close(signal).catch(error=>console.error(error instanceof Error?error.message:String(error)));};
  const terminate=()=>shutdown('SIGTERM'),interrupt=()=>shutdown('SIGINT');
  process.on('SIGTERM',terminate);process.on('SIGINT',interrupt);
  try{
    if(process.send){if(process.connected)await new Promise<void>(resolve=>process.send!({type:'vilox-owner-ready',pid:process.pid},()=>resolve()));if(process.connected)process.disconnect?.();}
    else console.log(JSON.stringify({product:'Vilox Service',url:owner.url,pid:process.pid}));
    await owner.closed;
  }finally{process.off('SIGTERM',terminate);process.off('SIGINT',interrupt);}
}

export async function workspaceOwnerStatus(root:string){
  const store=new Store(root);await store.init();
  try{
    const running=await readRunningOwner(store);
    let lease:{pid:number;token:string}|undefined;
    try{lease=JSON.parse(await readFile(store.file('runtime','owner.json'),'utf8'));}catch(error:any){if(error.code!=='ENOENT')throw error;}
    if(!running)return{state:'unavailable',leasePresent:Boolean(lease),leasePid:lease?.pid,cleanupConfirmed:false};
    const owner=running.info.owner;
    const lifecycle=owner?await store.get('service-owners',owner.id):undefined;
    return{state:'available',url:running.endpoint.url,buildId:running.info.buildId,owner,lifecycle,leaseMatchesOwner:Boolean(owner&&lease?.pid===owner.pid&&lease.token===owner.id)};
  }finally{store.close();}
}

/** Request one exact owner to drain itself, then read its durable result. A lost
 * ACK is reconciled by request ID; the stop request is never sent a second time. */
export async function stopWorkspaceOwner(root:string,timeoutMs=30000):Promise<ServiceStopRecord>{
  const store=new Store(root);await store.init();
  try{
    const running=await readRunningOwner(store);
    if(!running?.info.owner)throw Error('No reachable owner with a supported stop identity; inspect service status');
    const owner=running.info.owner,lease=JSON.parse(await readFile(store.file('runtime','owner.json'),'utf8'));
    if(owner.pid!==running.endpoint.pid||owner.id!==lease.token||owner.pid!==lease.pid||owner.runtime!==running.info.buildId)throw Error('Workspace owner identity changed; no stop was dispatched');
    const requestId=id('service_stop');let dispatchError:unknown;
    try{
      const response=await fetch(running.endpoint.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+running.endpoint.token,'Content-Type':'application/json','X-Vilox-Runtime':running.info.buildId},body:JSON.stringify({method:'service.stop',input:{ownerId:owner.id,requestId}}),signal:AbortSignal.timeout(3000)});
      const result:any=await response.json();
      if(!response.ok)throw Object.assign(Error(result.error??'Owner refused stop'),{code:'SERVICE_STOP_REJECTED'});
      if(result.accepted!==true||result.ownerId!==owner.id||result.requestId!==requestId)throw Error('Owner stop acknowledgment identity differs');
    }catch(error:any){if(error.code==='SERVICE_STOP_REJECTED')throw error;dispatchError=error;}
    const deadline=Date.now()+timeoutMs;
    for(;;){
      let record:ServiceStopRecord|undefined;
      try{record=await store.get('service-stop-requests',requestId);}catch(error:any){if(error.code!=='ENOENT')throw error;}
      if(record){
        if(record.owner.id!==owner.id||record.owner.pid!==owner.pid||record.owner.runtime!==owner.runtime)throw Error('Stop receipt belongs to a different owner');
        if(record.state==='cleanup_failed')throw Object.assign(Error(record.error??'Service cleanup remains unconfirmed'),{code:'RECOVERY_REQUIRED',requestId});
        if(record.state==='stopped'&&record.leaseReleased===true)return record;
      }else if(dispatchError)throw Object.assign(Error('Owner stop outcome is unknown; inspect request '+requestId+' without resending: '+String(dispatchError)),{code:'SERVICE_STOP_UNKNOWN',requestId});
      if(Date.now()>=deadline)throw Object.assign(Error('Owner stop is not confirmed; inspect request '+requestId+' without resending'),{code:'SERVICE_STOP_UNKNOWN',requestId});
      await new Promise(resolve=>setTimeout(resolve,50));
    }
  }finally{store.close();}
}
