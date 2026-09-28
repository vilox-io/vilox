import {spawn,type ChildProcess} from 'node:child_process';
import {createServer} from 'node:net';
import {mkdir,writeFile,readFile,access,chmod} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {z} from 'zod';
const identifier=z.string().regex(/^[A-Za-z0-9_.-]{1,160}$/);
const Scope=z.object({deviceId:identifier,runId:identifier,attemptId:identifier}).strict();
export const ProxyRule=z.object({id:identifier,host:z.string().min(1),method:z.string().regex(/^[A-Z]+$/),path:z.string().startsWith('/'),query:z.record(z.string(),z.array(z.string())).optional(),kind:z.enum(['respond','json.patch','grpc.patch']),bodyBase64:z.string().optional(),status:z.number().int().min(200).max(599).optional(),headers:z.record(z.string(),z.string()).optional(),patches:z.array(z.record(z.string(),z.unknown())).optional(),schemaHash:z.string().regex(/^[a-f0-9]{64}$/).optional()}).strict();
export interface ProxyOptions{directory:string;pythonPath:string;codecPath:string;caDirectory:string;scope:z.input<typeof Scope>;rulesJSON:string;schemaPath?:string;upstreamCAPath?:string}
async function freePort(){const server=createServer();await new Promise<void>((resolve,reject)=>{server.once('error',reject);server.listen(0,'127.0.0.1',resolve);});const port=(server.address() as import('node:net').AddressInfo).port;await new Promise<void>(resolve=>server.close(()=>resolve()));return port;}
async function stopOwnedWorker(child:ChildProcess){
 if(child.exitCode!==null||child.signalCode!==null||!child.pid)return;
 const waitForExit=async(signal:NodeJS.Signals,timeoutMs:number)=>{
  if(child.exitCode!==null||child.signalCode!==null)return true;
  let listener:()=>void,timer:ReturnType<typeof setTimeout>;
  return await new Promise<boolean>(resolve=>{
   listener=()=>{clearTimeout(timer);resolve(true);};child.once('exit',listener);
   timer=setTimeout(()=>{child.off('exit',listener);resolve(false);},timeoutMs);child.kill(signal);
  });
 };
 if(await waitForExit('SIGINT',5000))return;
 if(await waitForExit('SIGTERM',5000))return;
 throw Error('Owned proxy worker shutdown not confirmed; scope remains unavailable');
}
export class ManagedProxy{
 private constructor(readonly port:number,readonly directory:string,private child:ChildProcess,readonly ready:Record<string,unknown>){}
 static async start(input:ProxyOptions):Promise<ManagedProxy>{
  const scope=Scope.parse(input.scope),rules=JSON.parse(input.rulesJSON);
  z.array(ProxyRule).max(1000).parse(rules);
  // Validate but preserve original JSON bytes: JS number decoding must not rewrite a 64-bit literal.
  if(new Set(rules.map((r:any)=>r.id)).size!==rules.length)throw Error('Duplicate mock rule IDs');
  for(const rule of rules){if(rule.kind==='respond'&&typeof rule.bodyBase64!=='string')throw Error('Response bodyBase64 required');if(rule.kind!=='respond'&&!rule.patches?.length)throw Error('Patch operations required');if(rule.kind==='grpc.patch'&&(!input.schemaPath||!rule.schemaHash))throw Error('gRPC patch requires pinned local schema');}
  await access(input.pythonPath);await access(input.codecPath);
  const directory=path.resolve(input.directory);await mkdir(path.dirname(directory),{recursive:true,mode:0o700});await mkdir(directory,{mode:0o700});
  const caDirectory=path.resolve(input.caDirectory);await mkdir(caDirectory,{recursive:true,mode:0o700});await chmod(caDirectory,0o700);
  const base={version:1,directory,scope,codecPath:path.resolve(input.codecPath),schemaPath:input.schemaPath?path.resolve(input.schemaPath):undefined};
  const serialized=JSON.stringify(base);const config=serialized.slice(0,-1)+',"rules":'+input.rulesJSON+'}';
  const configPath=path.join(directory,'config.json');await writeFile(configPath,config,{mode:0o600});
  if(input.upstreamCAPath)await access(input.upstreamCAPath);
  const port=await freePort(),addon=fileURLToPath(new URL('../../services/proxy/addon.py',import.meta.url));
  const child=spawn(input.pythonPath,['-c','from mitmproxy.tools.main import mitmdump; mitmdump()','-q','--listen-host','127.0.0.1','--listen-port',String(port),'--set',`confdir=${caDirectory}`,'--set','stream_large_bodies=8m','--set','connection_strategy=lazy',...(input.upstreamCAPath?['--set',`ssl_verify_upstream_trusted_ca=${path.resolve(input.upstreamCAPath)}`]:[]),'-s',addon],{stdio:['ignore','ignore','pipe'],env:{...process.env,MTEST_PROXY_CONFIG:configPath}});
  let startupError:Error|undefined,stderr='';child.on('error',error=>{startupError=error;});child.stderr?.on('data',b=>{stderr=(stderr+b.toString()).slice(-8000);});
  try{
   const deadline=performance.now()+20000;
   while(performance.now()<deadline){
    if(startupError||child.exitCode!==null||child.signalCode!==null)throw Error('Proxy worker startup failed: '+(startupError?.message??stderr));
    try{const ready=JSON.parse(await readFile(path.join(directory,'ready.json'),'utf8'));if(ready.pid!==child.pid)throw Error('Proxy identity mismatch');return new ManagedProxy(port,directory,child,ready);}catch(error:any){if(error.code!=='ENOENT')throw error;}
    await new Promise(resolve=>setTimeout(resolve,50));
   }
   throw Error('Proxy readiness timed out');
  }catch(error){try{await stopOwnedWorker(child);}catch(cleanup){throw new AggregateError([error,cleanup],'Proxy startup and owned-worker cleanup failed');}throw error;}
 }
 async close(){
  await stopOwnedWorker(this.child);
 }
 async events(){const data=await readFile(path.join(this.directory,'events.jsonl'),'utf8');return data.split('\n').filter(Boolean).map(line=>JSON.parse(line));}
}
