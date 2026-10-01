import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,writeFile} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {spawn,type ChildProcess} from 'node:child_process';
import {NetworkWorker,parseMacSystemProxy} from '../network.js';
import {Store} from '../store.js';

async function fixture(){const root=await mkdtemp(path.join(os.tmpdir(),'mtest-network-worker-'));const store=new Store(root);await store.init();return{root,store};}

const config=`<dictionary> {
  ExceptionsList : <array> {
    0 : 127.0.0.1
    1 : 10.0.0.0/8
    2 : *.local
  }
  HTTPEnable : 1
  HTTPPort : 7897
  HTTPProxy : 127.0.0.1
  HTTPSProxy : 127.0.0.1
  HTTPSPort : 7897
  HTTPSEnable : 1
}`;

test('Mac network worker follows configured upstream proxy without overriding explicit environment',()=>{
 const result=parseMacSystemProxy(config,{});
 assert.equal(result.HTTPS_PROXY,'http://127.0.0.1:7897/');
 assert.equal(result.HTTP_PROXY,'http://127.0.0.1:7897/');
 assert.ok(result.NO_PROXY?.includes('10.0.0.0/8'));
 assert.ok(result.NO_PROXY?.includes('.local'));
 assert.ok(result.NO_PROXY?.includes('10.0.0.0/8'));
 const explicit=parseMacSystemProxy(config,{HTTPS_PROXY:'http://custom:9000',NO_PROXY:'corp.local'});
 assert.equal(explicit.HTTPS_PROXY,undefined);
 assert.equal(explicit.HTTP_PROXY,'http://127.0.0.1:7897/');
 assert.equal(explicit.NO_PROXY,undefined);
});

test('worker readiness accepts loopback addresses and a normal CA path',async()=>{
 const {root,store}=await fixture(),script=path.join(root,'worker.cjs');
 await writeFile(script,`const http=require('node:http');const server=http.createServer((_q,r)=>r.end('ok'));server.listen(0,'127.0.0.1',()=>{const address='127.0.0.1:'+server.address().port;console.log(JSON.stringify({proxy:address,admin:address,ca:'/tmp/synthetic-ca.pem'}));});process.on('SIGTERM',()=>server.close(()=>process.exit(0)));`);
 const worker=new NetworkWorker(store,undefined,{binary:process.execPath,args:[script],upstreamEnv:async()=>({})});
 try{const info=await worker.start();assert.match(info.proxy,/^127\.0\.0\.1:\d+$/);assert.equal(info.ca,'/tmp/synthetic-ca.pem');assert.equal((await fetch('http://'+info.admin)).status,200);}finally{await worker.stop();}
});

test('malformed readiness is rejected only after the spawned child is confirmed closed',async()=>{
 const {root,store}=await fixture(),script=path.join(root,'malformed.cjs');let child:ChildProcess|undefined;
 await writeFile(script,`process.on('SIGTERM',()=>process.exit(0));console.log('not-json');setInterval(()=>{},1000);`);
 const worker=new NetworkWorker(store,undefined,{binary:process.execPath,args:[script],upstreamEnv:async()=>({}),spawn:(binary,args,options)=>{child=spawn(binary,args,options);return child;}});
 await assert.rejects(worker.start(),/json|JSON|Unexpected/i);assert.ok(child?.exitCode===0||child?.signalCode==='SIGTERM');await worker.stop();
});

test('stop while starting shares shutdown and prevents a child from spawning later',async()=>{
 const {store}=await fixture();let entered!:()=>void,release!:()=>void,spawnCount=0;const ready=new Promise<void>(resolve=>{entered=resolve}),gate=new Promise<void>(resolve=>{release=resolve;});
 const worker=new NetworkWorker(store,undefined,{upstreamEnv:async()=>{entered();await gate;return{};},spawn:()=>{spawnCount++;throw new Error('must not spawn');}});
 const starting=worker.start();await ready;const stopping=worker.stop();assert.strictEqual(worker.stop(),stopping);release();await stopping;await assert.rejects(starting,/cancelled/);assert.equal(spawnCount,0);
});

test('hung owned child is force-killed after the configured graceful budget',async()=>{
 const {root,store}=await fixture(),script=path.join(root,'hung.cjs');let child:ChildProcess|undefined;
 await writeFile(script,`process.on('SIGTERM',()=>{});const net=require('node:net');const server=net.createServer();server.listen(0,'127.0.0.1',()=>{const address='127.0.0.1:'+server.address().port;console.log(JSON.stringify({proxy:address,admin:address,ca:'/tmp/synthetic-ca.pem'}));});setInterval(()=>{},1000);`);
 const worker=new NetworkWorker(store,undefined,{binary:process.execPath,args:[script],upstreamEnv:async()=>({}),terminateTimeoutMs:80,killTimeoutMs:500,spawn:(binary,args,options)=>{child=spawn(binary,args,options);return child;}});
 try{await worker.start();const began=performance.now();await worker.stop();const elapsed=performance.now()-began;assert.equal(child?.signalCode,'SIGKILL');assert.ok(elapsed>=60&&elapsed<1500,`force-kill took ${elapsed}ms`);}finally{await worker.stop();}
});
