import test from 'node:test';
import assert from 'node:assert/strict';
import net from 'node:net';
import {mkdtemp,mkdir} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {startDeviceDaemon,deviceSocketPath} from '../../packages/device/dist/daemon.js';
import {DeviceClient} from '@vela/device/client';
import {runtimeProtocolVersion} from '@vela/device/protocol';
import {LocalDriver} from './support/device-runtime-fixture.js';

function request(root:string,value:string):Promise<any>{
 return new Promise((resolve,reject)=>{
  const socket=net.createConnection(deviceSocketPath(root));let data='';socket.setEncoding('utf8');socket.setTimeout(3000,()=>socket.destroy(Error('Test response timeout')));
  socket.once('connect',()=>socket.write(value+'\n'));socket.on('error',reject);
  socket.on('data',part=>{data+=part;if(data.includes('\n')){socket.destroy();try{resolve(JSON.parse(data.split('\n')[0]!));}catch(error){reject(error);}}});
 });
}

test('JSON-RPC envelopes distinguish parse, method and parameter errors before any device operation',async t=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-wire-'));
 const device={id:path.basename(root),name:'fixture',platform:'android' as const,kind:'physical' as const,status:'device'},driver=new LocalDriver(device);
 const daemon=await startDeviceDaemon(root,{discover:async()=>[device],makeDriver:()=>driver});t.after(()=>daemon.close());
 const info=await request(root,JSON.stringify({jsonrpc:'2.0',id:17,method:'info',params:{}}));
 assert.equal(info.id,17);assert.equal(info.jsonrpc,'2.0');assert.equal(info.result.protocolVersion,runtimeProtocolVersion);assert.ok(info.result.methods.includes('batch'));
 const invalid:[string,number][]=[['{broken',-32700],[JSON.stringify({jsonrpc:'2.0',id:'null',method:'info',params:null}),-32602],[JSON.stringify({version:2,id:'old',method:'info',params:{}}),-32600],[JSON.stringify({jsonrpc:'2.0',id:0,method:'unknown',params:{}}),-32601],[JSON.stringify({jsonrpc:'2.0',id:'x',method:'open',params:{deviceId:device.id,appId:driver.appId,owner:'x',ignoredFlag:true}}),-32602],[JSON.stringify({jsonrpc:'2.0',id:'stop',method:'shutdown',params:{force:true}}),-32602]];
 for(const [frame,code] of invalid){const r=await request(root,frame);assert.equal(r.error.code,code);assert.equal(r.error.data.dispatched,false);assert.equal(r.error.data.retryable,false);assert.equal(r.jsonrpc,'2.0');}
 assert.equal(driver.launches,0);assert.equal(driver.actions.length,0);assert.equal(daemon.runtime.activeSessionCount,0);
});

test('SDK refuses incompatible or malformed daemon responses before sending a device method',async t=>{
 for(const scenario of ['version','envelope','null']){
  const root=await mkdtemp(path.join(os.tmpdir(),'vela-wire-version-')),socketPath=deviceSocketPath(root),methods:string[]=[];
  await mkdir(path.dirname(socketPath),{recursive:true});
  const connections=new Set<net.Socket>();
  const server=net.createServer(socket=>{connections.add(socket);socket.on('close',()=>connections.delete(socket));let data='';socket.on('data',part=>{data+=part;let at:number;while((at=data.indexOf('\n'))>=0){const r=JSON.parse(data.slice(0,at));data=data.slice(at+1);methods.push(r.method);socket.write(JSON.stringify({jsonrpc:'2.0',id:r.id,result:scenario==='null'?null:{protocolVersion:runtimeProtocolVersion-1},...(scenario==='envelope'?{error:{code:-32000,message:'both'}}:{})})+'\n');}});});
  await new Promise<void>(resolve=>server.listen(socketPath,resolve));
  const client=new DeviceClient(root);
  try{await assert.rejects(client.call('open',{deviceId:'never',appId:'never',owner:'never'}),e=>(e as any).code===(scenario==='envelope'?'PROTOCOL_ERROR':'PROTOCOL_MISMATCH'));assert.deepEqual(methods,['info']);}
  finally{client.close();for(const socket of connections)socket.destroy();await new Promise<void>(r=>server.close(()=>r()));}
 }
});
