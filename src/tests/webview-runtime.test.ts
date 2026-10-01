import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp} from 'node:fs/promises';
import os from 'node:os';import path from 'node:path';
import {execFile} from 'node:child_process';import {promisify} from 'node:util';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';
import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';
import {DeviceSessionClient,DeviceOperationError} from '@vela/device';
import {DeviceClient} from '@vela/device/client';
import {DeviceRuntimeError,deviceOperations} from '@vela/device/protocol';
import {DeviceRuntime} from '../../packages/device/dist/runtime.js';
import {startDeviceDaemon} from '../../packages/device/dist/daemon.js';
import {ActionRejectedError} from '../../packages/device/dist/errors.js';
import {compileDeviceCommand,renderCommand} from '../../packages/device/dist/command.js';
import {WebViewAction,parseWebViewResult,webViewElementQuery,type WebViewResult} from '../../packages/device/dist/webview.js';
import {runtimeCapabilities} from '../../packages/device/dist/runtime-capabilities.js';
import {LocalDriver} from './support/device-runtime-fixture.js';

const exec=promisify(execFile),targetId='fixture-page',expectedUrl='https://fixture.invalid/';
const fill=(text='中文 🎯')=>({type:'fill' as const,targetId,expectedUrl,selector:'#name',text});
class WebViewDriver extends LocalDriver {
 domCalls:WebViewAction[]=[];mutations=0;domValue='';mode:'normal'|'rejected'|'unknown'|'malformed'|'empty'='normal';pendingDOM?:Promise<void>;entered?:()=>void;settled?:()=>void;
 async webview(appId:string,action:WebViewAction):Promise<WebViewResult>{
  assert.equal(appId,'tv.danmaku.bili');this.domCalls.push(action);this.entered?.();
  try{
   if(this.pendingDOM)await this.pendingDOM;
   if(this.mode==='rejected')throw new ActionRejectedError('Controlled current target mismatch');
   if(this.mode==='malformed')return {targets:[]} as WebViewResult;
   if(action.type==='list')return{targets:this.mode==='empty'?[]:[{id:targetId,title:'Fixture',url:expectedUrl}],...(this.mode==='empty'?{reason:'Fixture does not expose a debuggable WebView'}:{})};
   if(action.type==='inspect')return{scope:'main-document',rootPath:[],url:expectedUrl,contextUrl:expectedUrl,title:'Fixture',elementQuery:webViewElementQuery,totalElements:0,complete:true,elements:[]};
   this.mutations++;if(action.type==='fill')this.domValue=action.text;
   if(this.mode==='unknown')throw Error('Controlled lost DOM acknowledgement');
   return action.type==='fill'?{dispatched:true,value:this.domValue}:{dispatched:true};
  }finally{this.settled?.();}
 }
}
async function fixture(nativeTimeoutMs=1000){
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-webview-runtime-'));
 const device={id:path.basename(root),name:'Local protocol fixture; no device',platform:'android' as const,kind:'simulator' as const,status:'device'};
 const driver=new WebViewDriver(device),runtime=new DeviceRuntime(root,{discover:async()=>[device],makeDriver:()=>driver,nativeTimeoutMs});
 const session=await runtime.open({deviceId:device.id,appId:driver.appId,allowedAppIds:['app.other'],owner:'WebView test'});
 return{root,device,driver,runtime,session};
}

test('WebView CLI/SDK/wire contracts reject unrecognized fields and preserve explicit empty fill and roots',async()=>{
 const invalid:any[]=[{type:'list',targetId},{type:'inspect'},{...fill(),expectedUrl:undefined},{...fill(),text:undefined},{...fill(),bypass:true},{...fill(),rootPath:[{kind:'frame',selector:'iframe'}]},{...fill(),rootPath:[{kind:'shadow',selector:'#host',grantUniversalAccess:true}]}];
 for(const action of invalid)assert.equal(WebViewAction.safeParse(action).success,false);
 for(const args of [['webview'],['webview','fill','--target',targetId,'--selector','#name','--value','x'],['webview','list','--value','x'],['webview','click','--target',targetId,'--expected-url',expectedUrl,'--selector','#name','--value','x'],['webview','inspect','--target',targetId,'--root-path','[{}]'],['webview','list','--force'],['webview','list','unexpected']])await assert.rejects(compileDeviceCommand(args));
 const action={...fill(''),rootPath:[{kind:'shadow' as const,selector:'#host'}]};
 const command=await compileDeviceCommand(['webview','fill','--session-id','owned','--target',targetId,'--expected-url',expectedUrl,'--selector','#name','--value','','--root-path',JSON.stringify(action.rootPath),'--request','once']);
 assert.equal(command.method,'webview');assert.deepEqual(command.params,{sessionId:'owned',requestId:'once',input:{action}});
 assert.equal(deviceOperations.webview.schema.safeParse({...command.params,input:{action,timeoutMs:1}}).success,false);
 assert.throws(()=>parseWebViewResult(fill(),{dispatched:true,value:'wrong'}),/not confirmed/);
 assert.throws(()=>parseWebViewResult(fill(),{targets:[]}));
 const inspection={scope:'main-document',rootPath:[],url:expectedUrl,contextUrl:expectedUrl,title:'',elementQuery:webViewElementQuery,totalElements:0,complete:true,elements:[]};
 assert.throws(()=>parseWebViewResult({type:'inspect',targetId,rootPath:[{kind:'shadow',selector:'#host'}]},inspection),/root was not confirmed/);
 assert.throws(()=>parseWebViewResult({type:'inspect',targetId},{...inspection,contextUrl:'https://wrong.invalid/'}),/root was not confirmed/);
 assert.throws(()=>parseWebViewResult({type:'inspect',targetId},{...inspection,totalElements:1}),/completeness does not match/);
 const platforms=runtimeCapabilities().platforms;assert.ok(platforms.find(p=>p.platform==='android')!.commands.includes('webview'));assert.ok(platforms.filter(p=>p.platform!=='android').every(p=>!p.commands.includes('webview')));
 const text=renderCommand({version:1,command:'webview',status:'completed',result:{status:'completed',result:{scope:'main-document',elements:[{tag:'INPUT',id:'name',text:'',value:'value'}]}}},'text');assert.match(text,/"tag": "INPUT"/);assert.ok(!text.includes('undefined nodes'));
});

test('WebView request receipts deduplicate mutations, reject conflicting IDs and invalidate old native snapshots',async()=>{
 const f=await fixture();try{
  const old=f.session.observation!,input={action:fill()};
  const [a,b]=await Promise.all([f.runtime.execute(f.session.id,'once','webview',input),f.runtime.execute(f.session.id,'once','webview',input)]);
  assert.equal(a.status,'completed');assert.equal(a.dispatched,true);assert.deepEqual(a,b);assert.equal(f.driver.mutations,1);
  assert.deepEqual(await f.runtime.execute(f.session.id,'once','webview',input),a);assert.equal(f.driver.domCalls.length,1);
  await assert.rejects(f.runtime.execute(f.session.id,'once','webview',{action:fill('different')}),error=>(error as DeviceRuntimeError).code==='REQUEST_REUSED');
  const stale=await f.runtime.execute(f.session.id,'native-stale','act',{snapshotId:old.id,action:{type:'tap',ref:old.elements[1]!.ref}});assert.equal(stale.status,'rejected');assert.equal(stale.errorCode,'STALE_SNAPSHOT');assert.equal(f.driver.actions.length,0);
 }finally{await f.runtime.shutdown();}
});

test('unsupported driver, malformed arguments and allowed-but-other foreground cannot send WebView commands',async()=>{
 const f=await fixture();try{
  const invalid=await f.runtime.execute(f.session.id,'invalid','webview',{action:{...fill(),force:true}});assert.equal(invalid.status,'rejected');assert.equal(invalid.nativeCalls,0);
  f.driver.appId='app.other';const wrong=await f.runtime.execute(f.session.id,'foreground','webview',{action:fill()});assert.equal(wrong.status,'rejected');assert.equal(wrong.dispatched,false);assert.equal(wrong.errorCode,'FOREGROUND_CHANGED');assert.equal(f.driver.domCalls.length,0);
  f.driver.appId='tv.danmaku.bili';f.driver.mode='empty';const empty=await f.runtime.execute(f.session.id,'empty','webview',{action:{type:'list'}});assert.equal(empty.status,'completed');assert.equal(empty.dispatched,false);assert.deepEqual((empty.result as any).targets,[]);assert.equal(f.driver.mutations,0);
  (f.driver as any).webview=undefined;const unsupported=await f.runtime.execute(f.session.id,'unsupported','webview',{action:{type:'list'}});assert.equal(unsupported.status,'rejected');assert.equal(unsupported.nativeCalls,0);assert.equal(unsupported.errorCode,'UNSUPPORTED_OPERATION');
 }finally{await f.runtime.shutdown();}
});

test('WebView pre-rejection stays usable; lost or malformed results require recovery without replay',async()=>{
 const f=await fixture();try{
  f.driver.mode='rejected';const rejected=await f.runtime.execute(f.session.id,'rejected','webview',{action:fill()});assert.equal(rejected.status,'rejected');assert.equal(rejected.dispatched,false);assert.equal((await f.runtime.listSessions())[0]!.state,'ready');assert.equal(f.driver.mutations,0);
  for(const mode of ['unknown','malformed'] as const){
   f.driver.mode=mode;const unknown=await f.runtime.execute(f.session.id,mode,'webview',{action:fill()});assert.equal(unknown.status,'unknown');assert.equal(unknown.dispatched,true);assert.equal((await f.runtime.listSessions())[0]!.state,'needs_recovery');
   const calls:number=f.driver.domCalls.length,mutations:number=f.driver.mutations;
   await assert.rejects(f.runtime.execute(f.session.id,mode+'-retry','webview',{action:fill()}),error=>(error as DeviceRuntimeError).code==='RECOVERY_REQUIRED');assert.equal(f.driver.domCalls.length,calls);
   f.driver.mode='normal';const recovery=await f.runtime.execute(f.session.id,mode+'-recover','recover',{});assert.equal(recovery.status,'completed');assert.equal((recovery.result as any).replayedActions,0);assert.equal(f.driver.domCalls.length,calls);assert.equal(f.driver.mutations,mutations);
  }
 }finally{await f.runtime.shutdown();}
});

test('pending WebView native work retains lease across timeout and failed close until actual settlement',async()=>{
 const f=await fixture(100);let release!:()=>void;const entered=new Promise<void>(resolve=>{f.driver.entered=resolve;}),settled=new Promise<void>(resolve=>{f.driver.settled=resolve;});
 f.driver.pendingDOM=new Promise(resolve=>{release=resolve;});let contender:DeviceRuntime|undefined;
 try{
  const pending=f.runtime.execute(f.session.id,'pending','webview',{action:fill()});await entered;const unknown=await pending;assert.equal(unknown.status,'unknown');assert.equal(unknown.errorCode,'NATIVE_TIMEOUT');
  await assert.rejects(f.runtime.close(f.session.id),error=>(error as DeviceRuntimeError).code==='NATIVE_PENDING');
  const root=await mkdtemp(path.join(os.tmpdir(),'vela-webview-contender-'));contender=new DeviceRuntime(root,{discover:async()=>[f.device],makeDriver:()=>new WebViewDriver(f.device)});
  await assert.rejects(contender.open({deviceId:f.device.id,appId:'tv.danmaku.bili',owner:'contender'}),/owned/);
  release();await settled;await new Promise<void>(resolve=>setImmediate(resolve));await f.runtime.close(f.session.id);
  const next=await contender.open({deviceId:f.device.id,appId:'tv.danmaku.bili',owner:'successor'});await contender.close(next.id);
 }finally{release();await f.runtime.shutdown();await contender?.shutdown();}
});

test('SDK, public CLI and generated MCP share WebView receipts and errors on one daemon',async()=>{
 const f=await fixture();await f.runtime.shutdown();
 const driver=new WebViewDriver(f.device),daemon=await startDeviceDaemon(f.root,{discover:async()=>[f.device],makeDriver:()=>driver});
 const client=new DeviceClient(f.root);let mcp:Client|undefined;
 try{
  const info=await client.call('info');assert.ok(info.methods.includes('webview'));
  const opened=await client.call('open',{deviceId:f.device.id,appId:driver.appId,owner:'parity'}),session=new DeviceSessionClient(client,opened);
  const listed=await session.webview({type:'list'});assert.equal(listed.receipt.dispatched,false);assert.equal(listed.value.targets[0]!.id,targetId);
  const sdk=await session.webview(fill(),{requestId:'one-shared-mutation'}),confirmedValue:string=sdk.value.value;assert.equal(confirmedValue,'中文 🎯');
  const command=path.resolve('dist/cli.js');
  const cli=await exec(process.execPath,[command,'device','webview','fill','--home',f.root,'--session-id',opened.id,'--target',targetId,'--expected-url',expectedUrl,'--selector','#name','--value','中文 🎯','--request','one-shared-mutation']);const cliResult=JSON.parse(cli.stdout);assert.deepEqual(cliResult.result,sdk.receipt);
  mcp=new Client({name:'webview-parity',version:'1'});await mcp.connect(new StdioClientTransport({command:process.execPath,args:[command,'device','mcp','--home',f.root],stderr:'pipe',env:Object.fromEntries(Object.entries(process.env).filter((entry):entry is [string,string]=>entry[1]!==undefined))}));
  const tool=(await mcp.listTools()).tools.find(tool=>tool.name==='device_webview')!;assert.ok(tool);assert.equal(tool.annotations!.readOnlyHint,false);assert.equal(tool.annotations!.destructiveHint,true);
  const call=await mcp.callTool({name:'device_webview',arguments:{sessionId:opened.id,requestId:'one-shared-mutation',action:fill()}});assert.equal(call.isError,undefined);assert.deepEqual(JSON.parse((call.content as any[])[0].text),sdk.receipt);assert.equal(driver.mutations,1);
  const invalid=await mcp.callTool({name:'device_webview',arguments:{sessionId:opened.id,action:{type:'list',force:true}}});assert.equal(invalid.isError,true);assert.equal(driver.mutations,1);
  driver.mode='unknown';await assert.rejects(session.webview(fill('unknown'),{requestId:'sdk-unknown'}),error=>error instanceof DeviceOperationError&&error.receipt.status==='unknown');
  const history=await session.history();assert.equal(history.at(-1)!.method,'webview');assert.equal(history.at(-1)!.status,'unknown');await session.recover();assert.equal(driver.mutations,2);await session.close();
 }finally{await mcp?.close();client.close();await daemon.close();}
});

test('disconnect cancels queued WebView work without releasing the still-running owner',async t=>{
 const f=await fixture();await f.runtime.shutdown();const driver=new WebViewDriver(f.device);
 const daemon=await startDeviceDaemon(f.root,{discover:async()=>[f.device],makeDriver:()=>driver});const client=new DeviceClient(f.root);let release!:()=>void;
 try{
  const opened=await client.call('open',{deviceId:f.device.id,appId:driver.appId,owner:'disconnect'});
  const entered=new Promise<void>(resolve=>{driver.entered=resolve;});driver.pendingDOM=new Promise(resolve=>{release=resolve;});
  const cancelled=new Promise<void>(resolve=>{const original=daemon.runtime.cancel.bind(daemon.runtime);t.mock.method(daemon.runtime,'cancel',(id:string)=>{const result=original(id);resolve();return result;});});
  const first=client.call('webview',{sessionId:opened.id,requestId:'first',input:{action:fill()}});const firstError=assert.rejects(first);
  await entered;const second=client.call('webview',{sessionId:opened.id,requestId:'queued',input:{action:fill('must not run')}});const secondError=assert.rejects(second);
  // The first native call is authoritatively live. Disconnect must cancel its queued successor.
  await new Promise<void>(resolve=>setImmediate(resolve));client.close();await cancelled;await Promise.all([firstError,secondError]);assert.equal(daemon.runtime.activeSessionCount,1);
  release();const closed=await daemon.runtime.close(opened.id);assert.equal(closed.state,'closed');assert.equal(driver.domCalls.length,1);assert.equal(driver.mutations,1);
 }finally{release?.();client.close();await daemon.close();}
});
