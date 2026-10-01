import assert from 'node:assert/strict';
import {mkdir,readFile,writeFile} from 'node:fs/promises';
import {createHash} from 'node:crypto';
import {execFile} from 'node:child_process';import {promisify} from 'node:util';
import path from 'node:path';import {fileURLToPath} from 'node:url';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';
import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';
import {DeviceSessionClient,DeviceOperationError} from '@vela/device';
import {DeviceClient} from '@vela/device/client';
import {startDeviceDaemon} from '../packages/device/dist/daemon.js';
import {adbPath,driverFor} from '../packages/device/dist/index.js';
import {targetGeometry} from '../packages/device/dist/viewport.js';

const [serial]=process.argv.slice(2);assert.match(serial??'',/^emulator-\d+$/);assert.equal(process.argv.length,3);
const repo=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..'),output=path.resolve(repo,'../work/vela-enterprise-goal/webview-parity',`run-${Date.now()}`),home=path.join(output,'home');
await mkdir(output,{recursive:true,mode:0o700});
const exec=promisify(execFile),adb=await adbPath(),cli=path.join(repo,'packages/cli/bin/vela.mjs');
const adbCall=async args=>(await exec(adb,['-s',serial,...args],{timeout:30000,maxBuffer:8*1024*1024})).stdout.trim();
assert.equal(await adbCall(['shell','getprop','ro.kernel.qemu']),'1');assert.match(await adbCall(['emu','avd','name']),/^AndroidWorldAvd/);
const originalForwards=await adbCall(['forward','--list']),originalProxy=await adbCall(['shell','settings','get','global','http_proxy']);
const installed=(await adbCall(['shell','pm','path','dev.vela.demo'])).replace(/^package:/,'');assert.match(installed,/^\/data\/app\/.+\/base\.apk$/);
await adbCall(['pull',installed,path.join(output,'installed-demo.apk')]);const hash=bytes=>createHash('sha256').update(bytes).digest('hex');
assert.equal(hash(await readFile(path.join(output,'installed-demo.apk'))),hash(await readFile(path.join(repo,'bin/vela-demo.apk'))));
const report={nativeObservations:[],scope:'Actual Android Driver + DeviceRuntime + public root SDK, independent @vela/cli bin and generated device MCP over one owned daemon. Independent Demo only; no Bilibili business, physical devices, CA or network acceptance.',serial,checks:[],calls:[],driverWebViewCalls:[],sessions:[],cleanupErrors:[],passed:false};
let daemon,client,session,mcp,error,target;
const check=name=>report.checks.push(name);
function field(packet,id){const matches=packet.elements.filter(element=>element.id===id);assert.equal(matches.length,1,id+' current unique');return matches[0];}
async function sdk(action,requestId){const start=performance.now();try{const result=await session.webview(action,requestId?{requestId}:{});report.calls.push({entry:'SDK',action,requestId,receipt:result.receipt,wallMs:performance.now()-start});return result;}catch(error){report.calls.push({entry:'SDK',action,requestId,receipt:error.receipt,errorCode:error.code,error:String(error),wallMs:performance.now()-start});throw error;}}
const inspect=async rootPath=>(await sdk({type:'inspect',targetId:target.id,...(rootPath?{rootPath}:{})})).value;
function action(type,selector,text){return{type,targetId:target.id,expectedUrl:target.url,selector,...(type==='fill'?{text}:{})};}
async function runCli(args,expectedExit=0){
 const start=performance.now();let result,code=0;
 try{result=await exec(process.execPath,[cli,'device',...args,'--session-id',session.info.id,'--home',home],{cwd:repo,timeout:30000,maxBuffer:8*1024*1024});}
 catch(error){assert.ok(Number.isInteger(error.code),'CLI did not terminate normally');code=error.code;result=error;}
 const packet=JSON.parse(result.stdout);report.calls.push({entry:'CLI',args,exitCode:code,result:packet,stderr:result.stderr,wallMs:performance.now()-start});assert.equal(code,expectedExit,JSON.stringify(packet));return packet;
}
async function tool(action,requestId,structured=true){const start=performance.now();const result=await mcp.callTool({name:'device_webview',arguments:{sessionId:session.info.id,action,...(requestId?{requestId}:{})}});const row={entry:'MCP',action,requestId,result,wallMs:performance.now()-start};report.calls.push(row);const packet=structured?JSON.parse(result.content.find(item=>item.type==='text').text):undefined;row.packet=packet;return{result,packet};}
async function open(launch){const info=await client.call('open',{deviceId:serial,appId:'dev.vela.demo',owner:'WebView public parity fixture',launch});session=new DeviceSessionClient(client,info);report.sessions.push(info.id);return info;}
async function ready(){
 const deadline=performance.now()+15000;let packet;
 do{const listed=(await sdk({type:'list'})).value;if(listed.targets.length===1){target=listed.targets[0];packet=await inspect();if(packet.elements.some(e=>e.id==='result'&&e.text==='Vela Demo WebView')){target.url=packet.url;return packet;}}await new Promise(resolve=>setTimeout(resolve,100));}while(performance.now()<deadline);
 throw Error('Expected single Demo WebView document did not become ready within the observation budget');
}
try{
 daemon=await startDeviceDaemon(home,{makeDriver:device=>{
  assert.equal(device.id,serial);const driver=driverFor(device),execute=driver.webview.bind(driver);
  const observe=driver.observe.bind(driver);driver.observe=async options=>{const packet=await observe(options);const targets=packet.elements.filter(e=>e.text==='WEBVIEW 诊断面板');report.nativeObservations.push({id:packet.id,at:packet.at,appId:packet.appId,width:packet.width,height:packet.height,treeScope:packet.treeScope,targets:targets.map(e=>({node:e,geometry:targetGeometry(e,packet)}))});return packet;};
  driver.webview=(appId,action)=>{report.driverWebViewCalls.push({appId,action,at:new Date().toISOString()});return execute(appId,action);};return driver;
 }});client=new DeviceClient(home);
 const info=await client.call('info');assert.ok(info.methods.includes('webview'));
 const capabilities=await client.call('capabilities');assert.ok(capabilities.platforms.find(p=>p.platform==='android').commands.includes('webview'));assert.ok(capabilities.platforms.filter(p=>p.platform!=='android').every(p=>!p.commands.includes('webview')));check('wire advertises WebView and capabilities restrict it to the implemented Android path');
 await open('restart');const menu=await session.wait({selector:{text:'WEBVIEW 诊断面板',className:'android.widget.Button'},state:'actionable',stableMs:150,timeoutMs:15000});const buttons=menu.elements.filter(e=>e.text==='WEBVIEW 诊断面板'&&e.className==='android.widget.Button');assert.equal(buttons.length,1);await session.act(menu.id,{type:'tap',ref:buttons[0].ref});await ready();check('one explicitly selected simulator, Demo APK and current WebView document verified');
 mcp=new Client({name:'vela-webview-simulator',version:'1'});await mcp.connect(new StdioClientTransport({command:process.execPath,args:[cli,'device','mcp','--home',home],stderr:'pipe',env:Object.fromEntries(Object.entries(process.env).filter(entry=>entry[1]!==undefined))}));
 const registered=(await mcp.listTools()).tools.find(tool=>tool.name==='device_webview');assert.ok(registered);assert.equal(registered.annotations.readOnlyHint,false);assert.equal(registered.annotations.destructiveHint,true);
 const listed=await runCli(['webview','list','--request','cli-list']);assert.equal(listed.result.dispatched,false);assert.equal(listed.result.result.targets[0].id,target.id);
 const inspected=await tool({type:'inspect',targetId:target.id},'mcp-inspect');assert.equal(inspected.result.isError,undefined);assert.equal(field(inspected.packet.result,'name').value,'');check('public CLI list and generated MCP inspect expose the same current target and typed receipt');
 const text='SDK CLI MCP 中文 🎯';const fill=action('fill','#name',text),requestId='shared-fill-once';
 const cliFill=await runCli(['webview','fill','--target',target.id,'--expected-url',target.url,'--selector','#name','--value',text,'--request',requestId]);const calls=report.driverWebViewCalls.length;
 const duplicateSdk=await sdk(fill,requestId),duplicateMcp=await tool(fill,requestId);assert.deepEqual(duplicateSdk.receipt,cliFill.result);assert.deepEqual(duplicateMcp.packet,cliFill.result);assert.equal(report.driverWebViewCalls.length,calls);assert.equal(field(await inspect(),'name').value,text);check('same CLI/SDK/MCP request ID returns the original receipt with no second driver dispatch');
 await assert.rejects(sdk(action('fill','#name','conflicting'),requestId),error=>error.code==='REQUEST_REUSED');check('same request ID with different content is explicitly rejected');
 const changed=await runCli(['webview','fill','--target','foreign-target','--expected-url',target.url,'--selector','#name','--value','must not write','--request','changed-target'],2);assert.equal(changed.status,'rejected');assert.equal(changed.result.dispatched,false);assert.equal(field(await inspect(),'name').value,text);check('changed target is rejected before mutation and remains safe to observe');
 const wrong=await runCli(['webview','fill','--target',target.id,'--expected-url','https://wrong.invalid/','--selector','#name','--value','must not write','--request','wrong-page'],2);assert.equal(wrong.status,'rejected');assert.equal(wrong.result.dispatched,false);assert.equal(field(await inspect(),'name').value,text);check('wrong URL cannot fill or produce a completed mutation receipt');
 const checkbox=await runCli(['webview','fill','--target',target.id,'--expected-url',target.url,'--selector','#checkbox-control','--value','must not write','--request','checkbox'],2);assert.equal(checkbox.status,'rejected');assert.equal(field(await inspect(),'checkbox-control').value,'original');check('nontext input rejection travels through the public CLI');
 const native=await session.snapshot();await sdk(action('fill','#name',''));assert.equal(field(await inspect(),'name').value,'');await assert.rejects(session.act(native.id,{type:'tap',ref:native.elements[0].ref}),error=>error instanceof DeviceOperationError&&error.receipt.errorCode==='STALE_SNAPSHOT');check('empty fill clears correctly and WebView work invalidates prior native snapshot refs');
 const unknown=await runCli(['webview','fill','--target',target.id,'--expected-url',target.url,'--selector','#focus-replace','--value','must not write','--request','focus-unknown'],3);assert.equal(unknown.status,'unknown');const beforeRecovery=report.driverWebViewCalls.length;
 await assert.rejects(sdk(action('fill','#name','must not retry')),error=>error.code==='RECOVERY_REQUIRED');const blocked=await tool(action('fill','#name','must not retry'),'mcp-blocked');assert.equal(blocked.result.isError,true);assert.equal(blocked.packet.code,'RECOVERY_REQUIRED');assert.equal(report.driverWebViewCalls.length,beforeRecovery);
 const recovery=await session.recover();assert.equal(recovery.replayedActions,0);assert.equal(field(await inspect(),'name').value,'');assert.equal(field(await inspect(),'focus-replace').value,'');const beforeRepeat=report.driverWebViewCalls.length;
 await assert.rejects(sdk(action('fill','#focus-replace','must not write'),'focus-unknown'),error=>error instanceof DeviceOperationError&&error.receipt.status==='unknown');assert.equal(report.driverWebViewCalls.length,beforeRepeat);check('unknown CLI outcome blocks SDK/MCP mutations; recovery and duplicate history never replay it');
 for(const [selector,rootPath,value] of [['#shadow-input',[{kind:'shadow',selector:'#shadow-host'}],'shadow 中文'],['#nested',[{kind:'frame',selector:'#frame',expectedUrl:'about:srcdoc'}],'frame 中文']]){
  await sdk({...action('fill',selector,value),rootPath});assert.equal(field(await inspect(rootPath),selector.slice(1)).value,value);
 }check('shadow root and explicit same-origin iframe retain live value confirmation through SDK');
 const beforeInvalid=report.driverWebViewCalls.length,invalid=await tool({type:'list',force:true},'invalid',false);assert.equal(invalid.result.isError,true);assert.equal(report.driverWebViewCalls.length,beforeInvalid);check('MCP rejects unknown action flags without opening a second execution path');
 const arm=await tool(action('click','#arm-delay'),'arm-delay');assert.equal(arm.result.isError,undefined);assert.equal(field(await inspect(),'delay-state').text,'armed');
 await assert.rejects(sdk(action('fill','#late-input','must not write after release'),'deadline-unknown'),error=>error instanceof DeviceOperationError&&error.receipt.status==='unknown');const oldId=session.info.id;
 await session.close();session=undefined;assert.equal((await client.call('sessions')).find(s=>s.id===oldId).state,'closed');await open('reuse');await ready();assert.equal(field(await inspect(),'delay-state').text,'armed','Successor must reuse the existing document without restart');
 const deadline=performance.now()+6000;let observed;
 do{observed=await inspect();if(field(observed,'delay-state').text==='fired')break;await new Promise(resolve=>setTimeout(resolve,100));}while(performance.now()<deadline);
 assert.equal(field(observed,'delay-state').text,'fired','Original renderer callback must actually resume');assert.equal(field(observed,'late-input').value,'');assert.equal(field(observed,'late-at').text,'not-triggered');check('after unknown timeout, old session closes and successor observes the resumed callback with no old fill/input');
 const history=await client.call('history',{sessionId:oldId});assert.equal(history.filter(r=>r.id===requestId).length,1);assert.equal(history.find(r=>r.id==='deadline-unknown').status,'unknown');report.history=history;check('durable history preserves exactly one shared fill and the actual unknown timeout');
 await session.close();session=undefined;await mcp.close();mcp=undefined;client.close();client=undefined;await daemon.close();daemon=undefined;report.closed=true;report.passed=true;
}catch(caught){error=caught;report.error=String(caught.stack??caught);}
finally{
 for(const cleanup of [()=>session?.close(),()=>mcp?.close(),()=>{client?.close();},()=>daemon?.close()])try{await cleanup();}catch(caught){report.cleanupErrors.push(String(caught));}
 try{assert.equal(await adbCall(['forward','--list']),originalForwards);assert.equal(await adbCall(['shell','settings','get','global','http_proxy']),originalProxy);report.routesUnchanged=true;}catch(caught){report.cleanupErrors.push(String(caught));}
 if(report.cleanupErrors.length)report.passed=false;
 await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n',{mode:0o600});console.log(JSON.stringify({output,passed:report.passed,checks:report.checks.length,closed:report.closed,error:report.error,cleanupErrors:report.cleanupErrors}));
 if(error||!report.passed)process.exitCode=1;
}
