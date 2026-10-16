import {createServer} from 'node:http';
import {spawn,execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {randomBytes,createHash,X509Certificate} from 'node:crypto';
import {readFile,writeFile,mkdir,rename,open,access} from 'node:fs/promises';
import {fileURLToPath} from 'node:url';
import path from 'node:path';
import {z} from 'zod';
import {Store} from './store.js';
import {NetworkWorker} from './network.js';
import {acquireServiceLease} from './service-lease.js';
import {localProxyAddresses} from './network-address.js';
import {networkBinary} from './native-assets.js';
import {startProxySupervisor} from './proxy-supervisor.js';

const hash=(b:Uint8Array|string)=>createHash('sha256').update(b).digest('hex');
const absolute=z.string().refine(p=>path.isAbsolute(p),'Use an absolute host path');
export const ProxyConfigurationSchema=z.object({version:z.literal(1),enabled:z.boolean().default(true),port:z.number().int().min(1024).max(65535).default(8899),access:z.enum(['loopback','any-client']).default('loopback'),caDirectory:absolute,evidenceFile:absolute,scenarioFile:absolute.optional(),scenarioSha256:z.string().regex(/^[a-f0-9]{64}$/).optional(),schemaFile:absolute.optional(),schemaSha256:z.string().regex(/^[a-f0-9]{64}$/).optional(),profileId:z.string().default('core')}).strict().superRefine((c,ctx)=>{if(Boolean(c.scenarioFile)!==Boolean(c.scenarioSha256)||Boolean(c.schemaFile)!==Boolean(c.schemaSha256))ctx.addIssue({code:'custom',message:'Selected scene and schema require exact content hashes'});});
type Configuration=z.infer<typeof ProxyConfigurationSchema>;
type Endpoint={schema:2;daemonId:string;ownerPid:number;state:string;control:{url:string;token:string};workerId?:string;workerPid?:number;admin?:string;proxy?:string;selection?:{id:string;rules:number;schemaHash:string};error?:string;cleanupConfirmed?:boolean;updatedAt:string};
const json=async(p:string)=>JSON.parse(await readFile(p,'utf8'));
async function atomic(file:string,value:unknown){await mkdir(path.dirname(file),{recursive:true,mode:0o700});const temp=file+'.'+randomBytes(8).toString('hex')+'.tmp',handle=await open(temp,'wx',0o600);try{await handle.writeFile(JSON.stringify(value,null,2)+'\n');await handle.sync();}finally{await handle.close();}await rename(temp,file);}
export const proxyRoot=(home:string)=>path.join(home,'proxy-service');
async function configuration(root:string):Promise<Configuration>{
 try{return ProxyConfigurationSchema.parse(await json(path.join(root,'configuration.json')));}catch(e:any){if(e.code!=='ENOENT')throw e;}
 // Explicit legacy migration: immutable selection and the original CA are reused.
 const selected=await json(path.join(root,'config/active-mock.json'));
 return ProxyConfigurationSchema.parse({version:1,port:8899,access:'any-client',caDirectory:path.join(path.dirname(root),'network'),evidenceFile:path.join(root,'evidence/flows.db'),scenarioFile:selected.scenarioFile,scenarioSha256:selected.scenarioSha256,schemaFile:selected.schemaFile,schemaSha256:selected.schemaSha256,profileId:selected.profileId});
}
async function verifiedSelection(c:Configuration){
 let scene:any;
 if(c.scenarioFile){const bytes=await readFile(c.scenarioFile);if(hash(bytes)!==c.scenarioSha256)throw Error('Selected Mock content changed');scene=JSON.parse(bytes.toString());if(!scene.id||!Array.isArray(scene.rules))throw Error('Invalid selected Mock');}
 if(c.schemaFile&&hash(await readFile(c.schemaFile))!==c.schemaSha256)throw Error('Selected schema content changed');
 return scene;
}
function publicEndpoint(e:any){if(!e)return{state:'not_configured'};return{daemonId:e.daemonId,ownerPid:e.ownerPid,state:e.state,workerId:e.workerId,workerPid:e.workerPid,proxy:e.proxy,selection:e.selection??e.startupScene,error:e.error,cleanupConfirmed:e.cleanupConfirmed,updatedAt:e.updatedAt,legacy:e.schema!==2};}
async function control(root:string,route:string,body?:unknown){
 const e=await json(path.join(root,'endpoint.json')) as Endpoint;if(e.schema!==2||!/^http:\/\/127\.0\.0\.1:\d+$/.test(e.control?.url))throw Error('Legacy proxy must be migrated to the independently packaged runtime before management');
 const response=await fetch(e.control.url+route,{method:body===undefined?'GET':'POST',headers:{Authorization:'Bearer '+e.control.token,'Content-Type':'application/json'},...(body===undefined?{}:{body:JSON.stringify({...body as object,daemonId:e.daemonId})}),signal:AbortSignal.timeout(20000)});const value=await response.json() as any;if(!response.ok)throw Error(value.error??'Proxy control failed');if(value.daemonId!==e.daemonId)throw Error('Proxy owner changed');return value;
}
export async function proxyStatus(home:string){
 const root=proxyRoot(home);let e:any;try{e=await json(path.join(root,'endpoint.json'));}catch(error:any){if(error.code==='ENOENT')return{state:'not_configured',root,independent:true};throw error;}
 if(e.schema!==2)return{...publicEndpoint(e),reachable:false,requiresMigration:true,root,independent:true,note:'Legacy saved state is not a live health proof'};
 if(e.state==='stopped')return{...publicEndpoint(e),reachable:false,cleanupConfirmed:true,root,independent:true};
 if(e.state==='failed'&&e.cleanupConfirmed)return{...publicEndpoint(e),reachable:false,root,independent:true};
 try{return{...await control(root,'/status'),root,independent:true,addresses:await localProxyAddresses({port:Number(e.proxy?.split(':').at(-1)??8899)})};}catch(error){return{...publicEndpoint(e),state:'unreachable',reachable:false,root,independent:true,cleanupConfirmed:false,diagnostic:{code:'PROXY_CONTROL_UNREACHABLE',message:error instanceof Error?error.message:String(error),nextAction:'Inspect the recorded proxy owner and its logs; do not start another owner or overwrite its configuration.',automatic:false}};}
}
export async function proxyConfigure(home:string,input:unknown){
 const root=proxyRoot(home),c=ProxyConfigurationSchema.parse(input),status=await proxyStatus(home);if(!['not_configured','stopped','failed'].includes(status.state))throw Error('Stop the exact independent proxy before replacing configuration');await verifiedSelection(c);await atomic(path.join(root,'configuration.json'),c);return{configured:true,root,configuration:c};
}
export async function proxySetup(home:string,input:unknown){
 const value=z.object({access:z.enum(['loopback','any-client']),port:z.number().int().min(1024).max(65535).default(8899)}).strict().parse(input),status=await proxyStatus(home);if(status.state!=='not_configured')throw Error('Existing proxy configuration must be preserved; use its status and controls');
 await promisify(execFile)(networkBinary(),['--initialize-ca','--data',path.join(home,'network')],{timeout:15000});return proxyConfigure(home,{version:1,...value,caDirectory:path.join(home,'network'),evidenceFile:path.join(proxyRoot(home),'evidence/flows.db')});
}
export async function proxyChooseScene(home:string,scenario:unknown,profileId:string,schemaFile?:string){
 const root=proxyRoot(home),c=await configuration(root),directory=path.join(root,'config/scenes');await mkdir(directory,{recursive:true,mode:0o700});const bytes=Buffer.from(JSON.stringify(scenario)),digest=hash(bytes),scenePath=path.join(directory,digest+'.json');await writeFile(scenePath,bytes,{mode:0o600,flag:'wx'}).catch((e:any)=>{if(e.code!=='EEXIST')throw e;});
 let schemaPath:string|undefined,schemaHash:string|undefined;if(schemaFile){const bytes=await readFile(schemaFile);schemaHash=hash(bytes);schemaPath=path.join(directory,schemaHash+'.schema');await writeFile(schemaPath,bytes,{mode:0o600,flag:'wx'}).catch((e:any)=>{if(e.code!=='EEXIST')throw e;});}
 return proxySelect(home,{...c,profileId,scenarioFile:scenePath,scenarioSha256:digest,schemaFile:schemaPath,schemaSha256:schemaHash});
}
export async function proxyStart(home:string){
 const root=proxyRoot(home),status=await proxyStatus(home);if(status.state==='ready')return status;if(!['not_configured','stopped','failed'].includes(status.state))throw Error('Inspect the original proxy lifecycle before starting another owner');const c=await configuration(root);await atomic(path.join(root,'configuration.json'),{...c,enabled:true});
 const stable=path.join(root,'runtime/node_modules/@vilox/workbench/dist/cli.js');if(!await access(stable).then(()=>true,()=>false))await(await import('./proxy-install.js')).installProxyRuntime(home);
 if(await startProxySupervisor(home)){const deadline=Date.now()+30000;for(;;){const current=await proxyStatus(home);if(current.state==='ready')return current;if(current.state==='failed'&&current.ownerPid!==status.ownerPid)throw Error(current.error??'Supervised proxy startup failed');if(Date.now()>=deadline)throw Error('Supervised proxy readiness is unconfirmed; inspect its original owner before another start');await new Promise(r=>setTimeout(r,100));}}
 await mkdir(root,{recursive:true,mode:0o700});const log=await open(path.join(root,'daemon.log'),'a',0o600);let child;try{child=spawn(process.execPath,[stable,'proxy','serve','--home',home],{detached:true,env:{...process.env,ELECTRON_RUN_AS_NODE:'1'},stdio:['ignore',log.fd,log.fd,'ipc']});child.unref();await new Promise<void>((resolve,reject)=>{const timer=setTimeout(()=>reject(Error('Proxy startup receipt unavailable; inspect status before another start')),30000);const finish=(e?:Error)=>{clearTimeout(timer);e?reject(e):resolve();};child!.once('error',finish);child!.once('exit',()=>finish(Error('Proxy exited before startup')));child!.on('message',(m:any)=>{if(m?.type==='proxy-ready'&&m.pid===child!.pid)finish();if(m?.type==='proxy-error')finish(Error(m.message));});});}finally{if(child?.connected)child.disconnect();await log.close();}return proxyStatus(home);
}
export async function proxyStop(home:string){
 const root=proxyRoot(home),requestId='proxy_stop_'+randomBytes(8).toString('hex'),e=await json(path.join(root,'endpoint.json'));let dispatch:unknown;
 try{await control(root,'/stop',{requestId});}catch(error){dispatch=error;}
 const deadline=Date.now()+30000;for(;;){let receipt:any;try{receipt=await json(path.join(root,'requests',requestId+'.json'));}catch(error:any){if(error.code!=='ENOENT')throw error;}if(receipt){if(receipt.daemonId!==e.daemonId)throw Error('Stop receipt owner differs');if(receipt.state==='stopped')return receipt;if(receipt.state==='cleanup_failed')throw Error('Independent proxy cleanup remains unconfirmed');}else if(dispatch)throw Error('Proxy stop outcome unknown; inspect '+requestId+' without resending');if(Date.now()>deadline)throw Error('Proxy stop receipt pending: '+requestId);await new Promise(r=>setTimeout(r,100));}
}
export async function proxySelect(home:string,input:unknown){return control(proxyRoot(home),'/select',{configuration:ProxyConfigurationSchema.parse(input)});}
export const ProxyEvidenceInputSchema=z.object({cursor:z.string().min(1).max(256).optional(),limit:z.number().int().min(1).max(200).default(200)}).strict();
export async function proxyEvidence(home:string,input:unknown={}){const page=ProxyEvidenceInputSchema.parse(input??{}),query=new URLSearchParams({limit:String(page.limit),...(page.cursor?{cursor:page.cursor}:{})});return control(proxyRoot(home),'/evidence?'+query);}

/** A separate supervised process. No Mac/MCP/phone lifetime owns this daemon. */
export async function serveProxy(home:string){
 const root=proxyRoot(home);let c=await configuration(root);if(!c.enabled)return;const store=new Store(path.join(root,'store'));await store.init();const lease=await acquireServiceLease(store),daemonId='proxy_'+randomBytes(16).toString('hex');let worker:NetworkWorker|undefined,closing=false,stopId:string|undefined,selection:any,unexpectedExit=false,failed=false;
 const endpoint:Endpoint={schema:2,daemonId,ownerPid:process.pid,state:'starting',control:{url:'',token:randomBytes(32).toString('hex')},updatedAt:new Date().toISOString()};
 const publish=async(state:string,error?:string)=>{await lease.assertOwned();endpoint.state=state;endpoint.error=error;endpoint.updatedAt=new Date().toISOString();await atomic(path.join(root,'endpoint.json'),endpoint);};
 let resolve!:()=>void;const done=new Promise<void>(r=>resolve=r);let mutation=Promise.resolve();
 const enqueue=<T>(fn:()=>Promise<T>)=>{const task=mutation.then(fn);mutation=task.then(()=>{},()=>{});return task;};
 const reply=(res:import('node:http').ServerResponse,status:number,value:unknown)=>{res.writeHead(status,{'Content-Type':'application/json'});res.end(JSON.stringify(value));};
 const health=async()=>{const h=await worker!.call<any>('/health');if(h.workerId!==endpoint.workerId||h.proxy!==endpoint.proxy||!h.ready)throw Error('Proxy worker identity changed');return h;};
 const server=createServer(async(req,res)=>{try{
  if(req.headers.authorization!=='Bearer '+endpoint.control.token){reply(res,401,{error:'Unauthorized'});return;}
  if(req.method==='GET'&&req.url==='/status'){const h=await health();reply(res,200,{...publicEndpoint(endpoint),reachable:true,workerHealth:{workerId:h.workerId,pid:h.pid,sessionProtocol:h.sessionProtocol,status:h.status},caFingerprint256:new X509Certificate(await readFile(path.join(c.caDirectory,'ca.pem'))).fingerprint256});return;}
  if(req.method==='GET'&&req.url?.split('?')[0]==='/evidence'){const url=new URL(req.url,'http://localhost'),page=ProxyEvidenceInputSchema.parse({cursor:url.searchParams.get('cursor')??undefined,limit:url.searchParams.has('limit')?Number(url.searchParams.get('limit')):200}),query=new URLSearchParams({limit:String(page.limit),...(page.cursor?{cursor:page.cursor}:{})}),evidence=await worker!.call<any>('/flows/history/page?'+query);if(evidence.workerId!==endpoint.workerId||evidence.protocol!==1||evidence.bodiesIncluded!==false)throw Error('History page identity differs');reply(res,200,{daemonId,evidence});return;}
  let bytes=0,body='';for await(const part of req){bytes+=part.length;if(bytes>65536)throw Error('Control request too large');body+=part;}const input=JSON.parse(body);if(input.daemonId!==daemonId)throw Error('Proxy owner changed');
  if(req.method==='POST'&&req.url==='/stop'){await enqueue(async()=>{if(closing)throw Error('Stop already requested');stopId=z.string().regex(/^proxy_stop_[a-f0-9]{16}$/).parse(input.requestId);await atomic(path.join(root,'configuration.json'),{...c,enabled:false});await atomic(path.join(root,'requests',stopId+'.json'),{daemonId,requestId:stopId,state:'accepted'});closing=true;reply(res,202,{daemonId,accepted:true,requestId:stopId});resolve();});return;}
  if(req.method==='POST'&&req.url==='/select'){const next=ProxyConfigurationSchema.parse(input.configuration);await enqueue(async()=>{if(closing)throw Error('Proxy is stopping');if(next.enabled!==c.enabled||next.port!==c.port||next.access!==c.access||next.caDirectory!==c.caDirectory||next.evidenceFile!==c.evidenceFile)throw Error('Scene selection cannot replace proxy infrastructure');const scene=await verifiedSelection(next);if(!scene)throw Error('Choose an immutable scene');const h=await health();if(h.status.activeSessions>0)throw Error('Active test sessions retain proxy configuration');await worker!.activate(scene,next.profileId,next.schemaFile);try{await atomic(path.join(root,'configuration.json'),next);}catch(error){await publish('recovery-required','Scene activation was acknowledged but configuration persistence failed');throw error;}c=next;selection=scene;const current=await health();endpoint.selection={id:scene.id,rules:scene.rules.length,schemaHash:current.status.schemaHash};await publish('ready');});reply(res,200,{daemonId,selected:endpoint.selection});return;}
  reply(res,404,{error:'Unknown control operation'});
 }catch(error){reply(res,409,{daemonId,error:error instanceof Error?error.message:'Proxy operation failed'});}});
 const stop=()=>{closing=true;resolve();};process.on('SIGTERM',stop);process.on('SIGINT',stop);
 try{
  const pending=(await store.list<any>('network-workers')).filter(r=>r.state!=='closed');for(const record of pending)if(!await NetworkWorker.restoreAbandoned(store,record.id,record.ownerPid,record.deviceId))throw Error('Prior network worker closure is unconfirmed');
  selection=await verifiedSelection(c);await mkdir(path.dirname(c.evidenceFile),{recursive:true,mode:0o700});
  // Require an existing CA; accidental loss must never silently mint a new identity.
  const ca=new X509Certificate(await readFile(path.join(c.caDirectory,'ca.pem')));await readFile(path.join(c.caDirectory,'ca-key.pem'));if(!ca.ca)throw Error('Invalid existing proxy CA');
  const stableBinary=path.join(root,'bin/vilox-network');worker=new NetworkWorker(store,daemonId,{binary:stableBinary,captureArchive:false,spawn:(file,args,options)=>{const child=spawn(file,args,options);child.once('close',()=>{if(!closing){unexpectedExit=true;closing=true;resolve();}});return child;},args:['--data',c.caDirectory,'--evidence',c.evidenceFile,'--proxy',(c.access==='any-client'?'0.0.0.0':'127.0.0.1')+':'+c.port,...(c.access==='any-client'?['--proxy-allow-any-client']:[])],proxy:{host:c.access==='any-client'?'0.0.0.0':'127.0.0.1',port:c.port}});
  const info=await worker.start();endpoint.workerId=info.workerId;endpoint.admin=info.admin;endpoint.proxy=info.proxy;
  if(selection)await worker.activate(selection,c.profileId,c.schemaFile);const h=await worker.call<any>('/health');endpoint.workerPid=h.pid;if(selection)endpoint.selection={id:selection.id,rules:selection.rules.length,schemaHash:h.status.schemaHash};
  await new Promise<void>((r,j)=>{server.once('error',j);server.listen(0,'127.0.0.1',r);});endpoint.control.url='http://127.0.0.1:'+(server.address() as import('node:net').AddressInfo).port;await atomic(path.join(root,'configuration.json'),c);await publish('ready');
  if(process.send){process.send({type:'proxy-ready',pid:process.pid});process.disconnect?.();}await done;if(unexpectedExit)throw Error('Independent proxy worker exited unexpectedly');
 }catch(error){failed=true;if(process.send)process.send({type:'proxy-error',message:error instanceof Error?error.message:'Proxy startup failed'});await publish('failed',error instanceof Error?error.message:'Proxy startup failed');throw error;}
 finally{
  process.off('SIGTERM',stop);process.off('SIGINT',stop);try{await mutation;await worker?.stop();endpoint.cleanupConfirmed=true;await publish(failed?'failed':'stopped',failed?endpoint.error:undefined);await lease.release();if(stopId)await atomic(path.join(root,'requests',stopId+'.json'),{daemonId,requestId:stopId,state:'stopped',workerId:endpoint.workerId,cleanupConfirmed:true});}catch(error){endpoint.cleanupConfirmed=false;await publish('recovery-required','Proxy cleanup remains unconfirmed');if(stopId)await atomic(path.join(root,'requests',stopId+'.json'),{daemonId,requestId:stopId,state:'cleanup_failed'});throw error;}finally{server.close();store.close();}
 }
}
