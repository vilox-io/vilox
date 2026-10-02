import test from 'node:test';
import assert from 'node:assert/strict';
import {spawn,execFile} from 'node:child_process';
import {promisify} from 'node:util';
import http from 'node:http';
import {EventEmitter} from 'node:events';
import {PassThrough} from 'node:stream';
import {McpServer} from '@modelcontextprotocol/sdk/server/mcp.js';
import {StdioServerTransport} from '@modelcontextprotocol/sdk/server/stdio.js';
import {mkdtemp,readFile,mkdir,writeFile} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {McpLifecycle} from '../mcp-lifecycle.js';
import {startServer} from '../server.js';

const cli=path.resolve(import.meta.dirname,'../cli.js');
const freshHome=()=>mkdtemp(path.join(os.tmpdir(),'vela-mcp-lifecycle-'));
async function bounded<T>(operation:Promise<T>,label:string,ms=5000):Promise<T>{
  let timer:ReturnType<typeof setTimeout>|undefined;
  try{return await Promise.race([operation,new Promise<never>((_,reject)=>{timer=setTimeout(()=>reject(new Error(`${label} did not settle within ${ms}ms`)),ms);})]);}
  finally{clearTimeout(timer);}
}
function deferred(){let resolve!:()=>void;const promise=new Promise<void>(done=>{resolve=done;});return{promise,resolve};}
function mcpChild(root:string,taskId?:string){
  if(process.env.MTEST_LIFECYCLE_BUILD_ROOT)assert.equal(path.dirname(cli),process.env.MTEST_LIFECYCLE_BUILD_ROOT,'spawn the actual isolated compile, not canonical dist');
  const env={...process.env};delete env.MTEST_TASK_ID;if(taskId)env.MTEST_TASK_ID=taskId;
  const launcher=process.env.MTEST_LIFECYCLE_LAUNCHER;
  if(launcher)assert.ok(path.isAbsolute(launcher),'exact launcher must be absolute');
  const child=spawn(launcher??process.execPath,[...(launcher?[]:[cli]),'--home',root,'mcp'],{env,stdio:'pipe'});
  const waiting=new Map<number,{resolve:(value:any)=>void;reject:(error:Error)=>void}>();
  let nextId=0,buffer='',stderr='';
  child.stderr.on('data',chunk=>{stderr+=String(chunk);});
  child.stdin.on('error',()=>{}); // A failed initialization may close its input before the first frame.
  child.stdout.on('data',chunk=>{
    buffer+=String(chunk);let newline:number;
    while((newline=buffer.indexOf('\n'))!==-1){
      const line=buffer.slice(0,newline);buffer=buffer.slice(newline+1);
      try{const message=JSON.parse(line),pending=waiting.get(message.id);if(!pending)continue;waiting.delete(message.id);
        if(message.error)pending.reject(new Error(message.error.message));else pending.resolve(message.result);
      }catch(error){for(const pending of waiting.values())pending.reject(error as Error);waiting.clear();}
    }
  });
  const exited=new Promise<{code:number|null;signal:NodeJS.Signals|null}>((resolve,reject)=>{
    child.once('error',reject);child.once('close',(code,signal)=>{
      for(const pending of waiting.values())pending.reject(new Error(`MCP child closed (${code??signal}): ${stderr}`));waiting.clear();resolve({code,signal});
    });
  });
  const send=(message:unknown)=>child.stdin.write(JSON.stringify(message)+'\n');
  const request=(method:string,params:unknown={})=>{
    const id=++nextId;
    return bounded(new Promise<any>((resolve,reject)=>{waiting.set(id,{resolve,reject});send({jsonrpc:'2.0',id,method,params});}),method);
  };
  return{child,exited,stderr:()=>stderr,request,
    initialize:async()=>{await request('initialize',{protocolVersion:'2025-11-25',capabilities:{},clientInfo:{name:'vela-lifecycle-test',version:'1'}});send({jsonrpc:'2.0',method:'notifications/initialized'});},
    stop:(signal?:NodeJS.Signals)=>{if(signal)assert.ok(child.kill(signal));else child.stdin.end();},
    cleanup:async()=>{
      if(child.exitCode===null&&child.signalCode===null){child.stdin.end();try{await bounded(exited,'test child cleanup');}catch{
        console.error(`Stopping only owned test child ${child.pid} after cleanup timeout`);child.kill('SIGKILL');await bounded(exited,'owned child SIGKILL');
      }}
    },
  };
}
async function endpoint(root:string){return JSON.parse(await readFile(path.join(root,'runtime/service.json'),'utf8')) as {url:string;token:string};}
async function info(target:{url:string;token:string}){
  const response=await fetch(target.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+target.token,'Content-Type':'application/json'},body:JSON.stringify({method:'service.info'}),signal:AbortSignal.timeout(1500)});
  assert.equal(response.status,200);return response.json();
}
async function leaseAbsent(root:string){await assert.rejects(readFile(path.join(root,'runtime/owner.json')),{code:'ENOENT'});}
async function listenerClosed(target:{url:string;token:string}){await assert.rejects(info(target));}
const stops=[undefined,'SIGTERM','SIGINT'] as const;

for(const initialized of [false,true])test(`unused MCP exits on EOF (${initialized?'initialized catalog':'no messages'})`,{timeout:15000},async()=>{
  const root=await freshHome(),mcp=mcpChild(root);
  try{
    if(initialized){await mcp.initialize();assert.ok((await mcp.request('tools/list')).tools.length>0);}
    mcp.stop();assert.deepEqual(await bounded(mcp.exited,'unused EOF exit'),{code:0,signal:null},mcp.stderr());
    await leaseAbsent(root);await assert.rejects(readFile(path.join(root,'runtime/service.json')),{code:'ENOENT'});
  }finally{await mcp.cleanup();}
});
for(const stop of stops)test(`owned backend drains and releases its lease on ${stop??'EOF'}`,{timeout:15000},async()=>{
  const root=await freshHome(),mcp=mcpChild(root);
  try{
    await mcp.initialize();const result=await mcp.request('tools/call',{name:'vela_works',arguments:{}});assert.notEqual(result.isError,true);
    const target=await endpoint(root),owner=JSON.parse(await readFile(path.join(root,'runtime/owner.json'),'utf8'));assert.equal(owner.pid,mcp.child.pid);
    assert.equal((await info(target)).pid,mcp.child.pid);
    mcp.stop(stop);assert.deepEqual(await bounded(mcp.exited,'owned shutdown exit'),{code:0,signal:null},mcp.stderr());
    await leaseAbsent(root);await listenerClosed(target);
  }finally{await mcp.cleanup();}
});
test('attached backend remains usable after MCP EOF and signals',{timeout:30000},async()=>{
  const root=await freshHome(),app=await startServer(root),owner=await readFile(path.join(root,'runtime/owner.json'),'utf8');
  try{for(const stop of stops){
    const mcp=mcpChild(root);
    try{
      await mcp.initialize();assert.notEqual((await mcp.request('tools/call',{name:'vela_works',arguments:{}})).isError,true);
      mcp.stop(stop);assert.deepEqual(await bounded(mcp.exited,'attached MCP exit'),{code:0,signal:null},mcp.stderr());
      assert.equal(await readFile(path.join(root,'runtime/owner.json'),'utf8'),owner);assert.equal((await info(app)).pid,process.pid);assert.ok(app.server.listening);
    }finally{await mcp.cleanup();}
  }}finally{await app.close();}
});
test('closing an owned home does not disturb an independent MCP backend',{timeout:20000},async()=>{
  const firstRoot=await freshHome(),secondRoot=await freshHome(),first=mcpChild(firstRoot),second=mcpChild(secondRoot);
  try{
    for(const mcp of [first,second]){await mcp.initialize();assert.notEqual((await mcp.request('tools/call',{name:'vela_works',arguments:{}})).isError,true);}
    const target=await endpoint(secondRoot),owner=await readFile(path.join(secondRoot,'runtime/owner.json'),'utf8');
    first.stop();assert.deepEqual(await bounded(first.exited,'first home exit'),{code:0,signal:null});await leaseAbsent(firstRoot);
    assert.equal((await info(target)).pid,second.child.pid);assert.equal(await readFile(path.join(secondRoot,'runtime/owner.json'),'utf8'),owner);
    assert.notEqual((await second.request('tools/call',{name:'vela_works',arguments:{}})).isError,true);
    second.stop('SIGTERM');assert.deepEqual(await bounded(second.exited,'survivor cleanup exit'),{code:0,signal:null});await leaseAbsent(secondRoot);
  }finally{await first.cleanup();await second.cleanup();}
});
test('task-scoped initialization failure exits without creating a backend',{timeout:15000},async()=>{
  const root=await freshHome(),mcp=mcpChild(root,'missing-task');
  try{
    assert.deepEqual(await bounded(mcp.exited,'failed task initialization exit'),{code:1,signal:null});
    assert.match(mcp.stderr(),/Task-scoped MCP.*will not start a replacement backend/);await leaseAbsent(root);
    await assert.rejects(readFile(path.join(root,'runtime/service.json')),{code:'ENOENT'});
  }finally{await mcp.cleanup();}
});

test('SDK transport close routes through the same owned lifecycle without recursive close',{timeout:15000},async()=>{
  const root=await freshHome(),app=await startServer(root),stdin=new PassThrough(),stdout=new PassThrough(),signals=new EventEmitter();
  const server=new McpServer({name:'vela-transport-lifecycle-test',version:'1'}),transport=new StdioServerTransport(stdin,stdout);let closes=0;
  const lifecycle=new McpLifecycle({stdin,signals,onError:()=>{},closeTransport:()=>server.close(),closeOwned:async()=>{closes++;await app.close();}});
  server.server.onclose=lifecycle.requestClose;
  try{
    await server.connect(transport);await transport.close();await bounded(lifecycle.close(),'transport shutdown');
    assert.equal(closes,1);await leaseAbsent(root);assert.equal(app.server.listening,false);assert.equal(stdin.listenerCount('data'),0);assert.equal(signals.listenerCount('SIGINT'),0);
  }finally{await lifecycle.close();await app.close();stdin.destroy();stdout.destroy();}
});

test('shutdown awaits an admitted endpoint startup and cannot leave a late backend',{timeout:15000},async()=>{
  const root=await freshHome(),stdin=new EventEmitter(),signals=new EventEmitter(),entered=deferred(),release=deferred();
  let owned:Awaited<ReturnType<typeof startServer>>|undefined,transportCloses=0;
  const lifecycle=new McpLifecycle({stdin,signals,onError:()=>{},closeTransport:async()=>{transportCloses++;lifecycle.requestClose();},closeOwned:async()=>{await owned?.close();}});
  try{
    const startup=lifecycle.start(async()=>{entered.resolve();await release.promise;owned=await startServer(root);});
    await entered.promise;
    const closing=lifecycle.close();assert.equal(lifecycle.close(),closing);assert.throws(()=>lifecycle.run(async()=>{}),/shutdown/);
    let settled=false;void closing.then(()=>{settled=true;});await Promise.resolve();assert.equal(settled,false);assert.equal(transportCloses,0);
    release.resolve();await bounded(startup,'endpoint startup');await bounded(closing,'startup shutdown');
    assert.equal(transportCloses,1);assert.ok(owned);assert.equal(owned.server.listening,false);await leaseAbsent(root);
    for(const event of ['end','close'])assert.equal(stdin.listenerCount(event),0);for(const event of ['SIGINT','SIGTERM'])assert.equal(signals.listenerCount(event),0);
    await lifecycle.close();assert.equal(transportCloses,1);
  }finally{release.resolve();await lifecycle.close();await owned?.close();}
});
test('owned in-flight calls drain through existing backend close before lease release',{timeout:15000},async()=>{
  const root=await freshHome(),app=await startServer(root),entered=deferred(),release=deferred();
  const original=app.service.call.bind(app.service);app.service.call=async(method,input)=>{if(method==='service.info'){entered.resolve();await release.promise;}return original(method,input);};
  const lifecycle=new McpLifecycle({stdin:new EventEmitter(),signals:new EventEmitter(),onError:()=>{},closeTransport:async()=>{},closeOwned:()=>app.close()});
  try{
    const call=lifecycle.run(()=>info(app));await bounded(entered.promise,'HTTP admission');
    const closing=lifecycle.close();let settled=false;void closing.then(()=>{settled=true;});await Promise.resolve();assert.equal(settled,false);
    assert.throws(()=>lifecycle.run(()=>info(app)),/shutdown/);assert.ok(app.server.listening);await readFile(path.join(root,'runtime/owner.json'));
    release.resolve();assert.equal((await bounded(call,'admitted call')).pid,process.pid);await bounded(closing,'request drain');await leaseAbsent(root);assert.equal(app.server.listening,false);
  }finally{release.resolve();await lifecycle.close();await app.close();}
});
test('failed close retains the real listener and lease, reports failure, and permits signal retry',{timeout:15000},async()=>{
  const root=await freshHome(),app=await startServer(root),owner=await readFile(path.join(root,'runtime/owner.json'),'utf8');
  const stdin=new EventEmitter(),signals=new EventEmitter(),errors:unknown[]=[];let fail=true,transportCloses=0;
  const original=app.service.close.bind(app.service);app.service.close=async()=>{if(fail){fail=false;throw new Error('injected cleanup failure');}await original();};
  const lifecycle=new McpLifecycle({stdin,signals,onError:error=>errors.push(error),closeTransport:async()=>{transportCloses++;lifecycle.requestClose();},closeOwned:()=>app.close()});
  try{
    const closing=lifecycle.close();assert.equal(lifecycle.close(),closing);await assert.rejects(bounded(closing,'failed close'),/injected cleanup failure/);
    assert.equal(errors.length,1,'transport-close recursion must not hide or duplicate the failed attempt');
    assert.equal(await readFile(path.join(root,'runtime/owner.json'),'utf8'),owner);assert.ok(app.server.listening);assert.equal((await info(app)).pid,process.pid);
    assert.equal(signals.listenerCount('SIGTERM'),1);assert.equal(stdin.listenerCount('end'),1);assert.throws(()=>lifecycle.run(()=>info(app)),/shutdown/);
    signals.emit('SIGTERM');await bounded(lifecycle.close(),'signal retry');assert.equal(transportCloses,1);assert.equal(errors.length,1);
    await leaseAbsent(root);assert.equal(app.server.listening,false);assert.equal(signals.listenerCount('SIGTERM'),0);assert.equal(stdin.listenerCount('end'),0);
  }finally{await lifecycle.close();await app.close();}
});

test('same API version with a different runtime rejects MCP and CLI attachment without replacing the peer',async()=>{
 const root=await freshHome();let calls=0;
 const peer=http.createServer((_req,res)=>{calls++;res.writeHead(200,{'Content-Type':'application/json'});res.end(JSON.stringify({product:{apiVersion:4},buildId:'older-runtime'}));});
 await new Promise<void>(resolve=>peer.listen(0,'127.0.0.1',resolve));
 const url=`http://127.0.0.1:${(peer.address() as import('node:net').AddressInfo).port}`;
 await mkdir(path.join(root,'runtime'),{recursive:true});await writeFile(path.join(root,'runtime/service.json'),JSON.stringify({url,token:'synthetic-peer-token'}));
 const mcp=mcpChild(root);
 try{
  await mcp.initialize();const response=await mcp.request('tools/call',{name:'vela_works',arguments:{}});
  assert.equal(response.isError,true);assert.match(response.content[0].text,/different Vela runtime/);assert.equal(calls,1);
  const launcher=process.env.MTEST_LIFECYCLE_LAUNCHER;
  await assert.rejects(promisify(execFile)(launcher??process.execPath,[...(launcher?[]:[cli]),'--home',root,'call','work.list']),error=>/different Vela runtime/.test(String((error as any).stderr)));
  await assert.rejects(promisify(execFile)(launcher??process.execPath,[...(launcher?[]:[cli]),'--home',root,'ui','--no-open']),error=>/different Vela runtime/.test(String((error as any).stderr)));
  assert.equal(calls,3,'only service.info probes reached the older peer');assert.equal(peer.listening,true);await leaseAbsent(root);
  mcp.stop();assert.deepEqual(await bounded(mcp.exited,'mismatched attachment EOF'),{code:0,signal:null});assert.equal(peer.listening,true);
 }finally{await mcp.cleanup();await new Promise<void>((resolve,reject)=>peer.close(error=>error?reject(error):resolve()));}
});
