import assert from 'node:assert/strict';
import { test } from 'node:test';
import { source, schema, harness, deferred } from './native-harness.mjs';

function transport(){
 const h=harness(),server=new source.NativeServer(h.config,'/diagnostic',schema,h.driver,h.diagnostic);
 const session=()=>server.runtime.hello('device').session.sessionId;
 function connection(){
  const callbacks=new Map(),sends=[];const closed=deferred();let closeCount=0;
  const socket={on:(event,callback)=>callbacks.set(event,callback),off:(event,callback)=>{if(callbacks.get(event)===callback)callbacks.delete(event);},
   async send(options){sends.push(options.data);},async close(){closeCount++;closed.resolve();}};
  server.accept(socket);
  return{callbacks,sends,closed,closeCount:()=>closeCount,write(bytes){callbacks.get('message')?.({message:Uint8Array.from(bytes).buffer});}};
 }
 function frame(route,body,{close=true,header=''}={}){
  const text=JSON.stringify(body);return Buffer.from(`POST ${route} HTTP/1.1\r\nContent-Length: ${Buffer.byteLength(text)}\r\n${close?'Connection: close\r\n':''}${header}\r\n${text}`);
 }
 async function request(route,body,{fragment=false,header=''}={}){
  if(route==='/v2/observe')body={projection:'combined',...body};
  if(route==='/v2/candidate')body={fields:['id','text','visible','keyboardVisible'],...body};
  const c=connection(),wire=frame(route,body,{header});
  if(fragment){for(const part of [wire.subarray(0,3),wire.subarray(3,17),wire.subarray(17,wire.length-1),wire.subarray(wire.length-1)])c.write(part);}else c.write(wire);
  await c.closed.promise;return{...c,body:c.sends.length?JSON.parse(c.sends[0].split('\r\n\r\n')[1]):null};
 }
 const command=(sequence='1')=>({protocolVersion:'2.0.0',requestId:'request-'+sequence,sessionId:session(),sequence,operation:'terminate',params:{app:'dev.vilox.demo'}});
 return{...h,server,session,command,connection,frame,request};
}
test('fragmented UTF-8 and complete JSON frames dispatch exactly one validated SDK task',async()=>{
 const h=transport(),command=h.command();const r=await h.request('/v2/execute',command,{fragment:true});
 assert.match(r.sends[0],/^HTTP\/1.1 200 OK/);assert.equal(r.body.status,'completed');
 assert.equal(r.body.requestId,command.requestId);assert.equal(h.calls.filter(call=>call.name==='shell').length,1);
 assert.equal(h.server.runtime.status(h.session()).state,'idle');
});
test('one persistent stream handles coalesced status and execute frames without replay',async()=>{
 const h=transport(),c=h.connection();
 const wire=Buffer.concat([h.frame('/v2/hello',{deviceId:'device'},{close:false}),h.frame('/v2/execute',h.command(),{close:false}),h.frame('/v2/session/status',{sessionId:h.session()})]);
 c.write(wire.subarray(0,5));c.write(wire.subarray(5));await c.closed.promise;
 assert.equal(c.sends.length,3);assert.match(c.sends[0],/Connection: keep-alive/);assert.match(c.sends[1],/Connection: keep-alive/);
 assert.equal(JSON.parse(c.sends[1].split('\r\n\r\n')[1]).status,'completed');assert.equal(h.calls.filter(call=>call.name==='shell').length,1);
});
test('schema and operation shape rejection happens before admission or any SDK access',async()=>{
 for(const update of [{protocolVersion:'1.0.0'},{sequence:'01'},{sequence:'0'},{sequence:'900719925474099199999'},{unexpected:true},{params:{app:'dev.vilox.demo',arbitrary:true}}]){
  const h=transport(),response=await h.request('/v2/execute',{...h.command(),...update});
  assert.match(response.sends[0],/^HTTP\/1.1 400/);assert.equal(h.calls.length,0);assert.equal(h.server.runtime.status(h.session()).state,'idle');
 }
});
test('candidate requires explicit field requirements before SDK access',async()=>{
 const h=transport(),c=h.connection();
 c.write(h.frame('/v2/candidate',{sessionId:h.session()}));await c.closed.promise;
 assert.match(c.sends[0],/^HTTP\/1.1 400/);assert.equal(h.calls.length,0);
 const wrong=await h.request('/v2/candidate',{sessionId:h.session(),fields:'text'});
 assert.match(wrong.sends[0],/^HTTP\/1.1 400/);assert.equal(h.calls.length,0);
});
test('capture target plans and exclusive native alternatives are enforced at the real HTTP boundary', async () => {
 for (const update of [
  { operation: 'tap', params: { app: 'dev.vilox.demo', selector: { nodeId: '1:0' } } },
  { operation: 'tap', params: { app: 'dev.vilox.demo', selector: { nodeId: '1:0' } }, targetGuard: { kind: 'selector' } },
  { operation: 'tap', params: { app: 'dev.vilox.demo', selector: { nodeId: '1:0' } }, targetGuard: { kind: 'snapshot', fields: ['id'] } },
  { operation: 'tap', params: { app: 'dev.vilox.demo', selector: { nodeId: '1:0' } }, targetGuard: { kind: 'selector', fields: ['id', 'id'] } },
  { operation: 'pinch', params: { app: 'dev.vilox.demo', selector: { nodeId: '1:0' }, center: [1, 1], scale: 2 }, targetGuard: { kind: 'snapshot' } },
 ]) {
  const h = transport(), response = await h.request('/v2/execute', { ...h.command(), ...update });
  assert.match(response.sends[0], /^HTTP\/1.1 400/);
  assert.equal(h.calls.length, 0);
  assert.equal(h.server.runtime.status(h.session()).state, 'idle');
 }
});
test('old protocol routes are absent instead of aliases',async()=>{
 const h=transport();for(const route of ['/v1/hello','/v1/input','/v2/result','/v2/acknowledge','/v2/fence','/v2/journal']){
  const response=await h.request(route,{sessionId:h.session()});assert.match(response.sends[0],/^HTTP\/1.1 400/);
 }
 assert.equal(h.calls.length,0);
});
test('duplicate length and read lifetime headers close before any SDK effect',async()=>{
 for(const header of ['Content-Length: 2\r\n','Transfer-Encoding: chunked\r\n','X-Vilox-Read-Lifetime: connection\r\nX-Vilox-Read-Lifetime: connection\r\n']){
  const h=transport(),response=await h.request('/v2/execute',h.command(),{header});assert.deepEqual(response.sends,[]);assert.equal(h.calls.length,0);
 }
});
test('stop/status use an independent connection while execute is awaiting the SDK',async()=>{
 const h=transport(),entered=deferred(),release=deferred();h.fixture.hook=async name=>{if(name==='shell'){entered.resolve();await release.promise;}};
 const pending=h.request('/v2/execute',h.command());await entered.promise;
 assert.equal((await h.request('/v2/session/status',{sessionId:h.session()})).body.state,'running');
 assert.equal((await h.request('/v2/session/stop',{sessionId:h.session()})).body.state,'stopping');release.resolve();
 assert.equal((await pending).body.status,'interrupted');assert.equal((await h.request('/v2/session/status',{sessionId:h.session()})).body.state,'stopped');
});
test('new sessions require completed stop, release captures and reject previous session commands',async()=>{
 const h=transport(),old=h.session();assert.match((await h.request('/v2/session/open',{sessionId:old})).sends[0],/^HTTP\/1.1 400/);
 await h.request('/v2/session/stop',{sessionId:old});const opened=await h.request('/v2/session/open',{sessionId:old});
 assert.notEqual(opened.body.session.sessionId,old);
 const response=await h.request('/v2/execute',{...h.command(),sessionId:old});assert.equal(response.body.code,'NATIVE_SESSION_CHANGED');assert.equal(h.calls.some(call=>call.name==='shell'),false);
});

test('native read errors preserve their exact HTTP status and canonical method',async()=>{
 const stopped=transport();await stopped.request('/v2/session/stop',{sessionId:stopped.session()});
 const denied=await stopped.request('/v2/observe',{sessionId:stopped.session()});
 assert.match(denied.sends[0],/^HTTP\/1.1 409 Conflict/);assert.deepEqual(denied.body,{code:'NATIVE_OBSERVATION_SESSION_STOPPING',method:'observe'});
 const wrong=transport(),changed=await wrong.request('/v2/candidate',{sessionId:'retired'});
 assert.match(changed.sends[0],/^HTTP\/1.1 409 Conflict/);assert.deepEqual(changed.body,{code:'NATIVE_OBSERVATION_SESSION_CHANGED',method:'candidate'});
 const failed=transport();failed.fixture.hook=async name=>{if(name==='layout')throw new Error('SDK read failed');};
 const read=await failed.request('/v2/observe',{sessionId:failed.session()});assert.match(read.sends[0],/^HTTP\/1.1 500/);assert.equal(read.body.code,'NATIVE_OBSERVATION_CAPTURE_FAILED');
 const invalid=await wrong.request('/v2/app-context',{unexpected:true});assert.match(invalid.sends[0],/^HTTP\/1.1 400/);assert.equal(invalid.body.method,'app-context');assert.equal(invalid.body.code,'NATIVE_OBSERVATION_REQUEST_INVALID');
});
