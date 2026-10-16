import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,mkdir,cp,writeFile,readFile,rm} from 'node:fs/promises';
import {spawn,execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {request} from 'node:http';
import path from 'node:path';
import os from 'node:os';
import {createHash} from 'node:crypto';
import {createScenario} from '@vilox/wright';
import {proxyConfigure,proxyStatus,proxyStop,ProxyConfigurationSchema} from '../proxy-daemon.js';
const exec=promisify(execFile),sha=(v:Uint8Array)=>createHash('sha256').update(v).digest('hex');
test('persistent proxy validates exact immutable scene and rejects infrastructure ambiguity',()=>{
 assert.equal(ProxyConfigurationSchema.safeParse({version:1,caDirectory:'/tmp/ca',evidenceFile:'/tmp/evidence',scenarioFile:'/tmp/scene'}).success,false);
 assert.equal(ProxyConfigurationSchema.safeParse({version:1,caDirectory:'relative',evidenceFile:'/tmp/evidence'}).success,false);
});
test('independent daemon keeps manual Mock across clients and a supported restart',{skip:!process.env.VILOX_PROXY_TEST_BINARY,timeout:60000},async()=>{
 const home=await mkdtemp(path.join(os.tmpdir(),'vilox-proxy-daemon-')),root=path.join(home,'proxy-service'),binary=process.env.VILOX_PROXY_TEST_BINARY!;let child:ReturnType<typeof spawn>|undefined;
 const start=async()=>{const file=path.join(root,'configuration.json');const c=JSON.parse(await readFile(file,'utf8'));await writeFile(file,JSON.stringify({...c,enabled:true}));child=spawn(process.execPath,[path.resolve('dist/cli.js'),'proxy','serve','--home',home],{env:process.env,stdio:['ignore','pipe','pipe','ipc']});let stderr='';child.stderr!.on('data',v=>stderr+=v);await new Promise<void>((resolve,reject)=>{const timer=setTimeout(()=>reject(Error(stderr||'No daemon startup receipt')),15000);child!.on('message',(m:any)=>{if(m.type==='proxy-ready'){clearTimeout(timer);resolve();}if(m.type==='proxy-error'){clearTimeout(timer);reject(Error(m.message));}});child!.once('exit',()=>{clearTimeout(timer);reject(Error(stderr));});});};
 const through=(port:number,host:string,pathname:string)=>new Promise<string>((resolve,reject)=>{const req=request({hostname:'127.0.0.1',port,path:'http://'+host+pathname,headers:{host}},res=>{let data='';res.on('data',b=>data+=b);res.on('end',()=>res.statusCode===200?resolve(data):reject(Error(data)));});req.on('error',reject);req.end();});
 try{
  await mkdir(path.join(root,'bin'),{recursive:true});await cp(binary,path.join(root,'bin/vilox-network'));await exec(binary,['--initialize-ca','--data',path.join(home,'network')]);
  const ca=sha(await readFile(path.join(home,'network/ca.pem'))),scene=createScenario('project','Manual',[{id:'manual',host:'fixture.test',path:'/value',method:'GET',protocol:'json',body:{value:'persisted'}} as any],[],['case']),sceneFile=path.join(home,'scene.json');const bytes=Buffer.from(JSON.stringify(scene));await writeFile(sceneFile,bytes);
  const server=await import('node:net');const listener=server.createServer();await new Promise<void>(r=>listener.listen(0,'127.0.0.1',r));const port=(listener.address() as any).port;await new Promise<void>(r=>listener.close(()=>r()));
  await proxyConfigure(home,{version:1,port,access:'loopback',caDirectory:path.join(home,'network'),evidenceFile:path.join(root,'evidence/flows.db'),scenarioFile:sceneFile,scenarioSha256:sha(bytes),profileId:'core'});
  await start();const before:any=await proxyStatus(home);assert.equal(before.state,'ready');assert.equal(JSON.parse(await through(port,'fixture.test','/value')).value,'persisted');assert.equal(JSON.parse(await through(port,'vilox-proxy.test','/__vilox__/probe')).viloxProxy,true);
  // A client disappearing does not terminate the independent daemon.
  assert.equal((await proxyStatus(home) as any).daemonId,before.daemonId);
  const stopped=await proxyStop(home);assert.equal(stopped.cleanupConfirmed,true);await new Promise<void>(r=>child!.exitCode!==null?r():child!.once('close',()=>r()));
  await start();const after:any=await proxyStatus(home);assert.notEqual(after.daemonId,before.daemonId);assert.notEqual(after.workerId,before.workerId);assert.equal(after.selection.id,before.selection.id);assert.equal(sha(await readFile(path.join(home,'network/ca.pem'))),ca);assert.equal(JSON.parse(await through(port,'fixture.test','/value')).value,'persisted');await proxyStop(home);await new Promise<void>(r=>child!.exitCode!==null?r():child!.once('close',()=>r()));child=undefined;
 }finally{if(child?.exitCode===null){try{await proxyStop(home);}catch{}await new Promise<void>(r=>child!.exitCode!==null?r():child!.once('close',()=>r()));}await rm(home,{recursive:true,force:true});}
});
