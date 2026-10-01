import assert from 'node:assert/strict';
import {mkdir,writeFile} from 'node:fs/promises';
import {createHash} from 'node:crypto';
import {execFile} from 'node:child_process';import {promisify} from 'node:util';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';
import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';
import path from 'node:path';
import {DeviceSessionClient} from '@vela/device';
import {DeviceClient} from '@vela/device/client';
import {driverFor,adbPath} from '@vela/device/integration';
import {hdc} from '../packages/device/dist/harmony-transport.js';
import {startDeviceDaemon} from '../packages/device/dist/daemon.js';

const selected={android:{id:'emulator-5560',appId:'dev.vela.demo'},ios:{id:'C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4',appId:'dev.mtest.bridge.host'},harmony:{id:'127.0.0.1:5555',appId:'dev.vela.demo'}};
const platform=process.argv[2];assert.ok(Object.hasOwn(selected,platform));assert.equal(process.argv.length,3);
const target=selected[platform],repo=path.resolve(import.meta.dirname,'..'),output=path.resolve(repo,'../work/vela-enterprise-goal/app-diagnostics',platform+'-'+Date.now()),home=path.join(output,'home');await mkdir(output,{recursive:true,mode:0o700});
const report={platform,deviceId:target.id,appId:target.appId,scope:'Selected simulator and separate Demo foundation fixture. No Bilibili business claim, physical device, global logs, log clear, privacy change, account action or CA change.',startedAt:new Date().toISOString(),passed:false,closed:false,cleanupErrors:[],phases:[]};let daemon,client,session,mcp,entered;let reads=0,actions=0;
const exec=promisify(execFile),cli=path.join(repo,'packages/device/dist/device-cli.js');
const adb=platform==='android'?await adbPath():undefined;
const adbCall=async args=>(await exec(adb,['-s',target.id,...args],{timeout:5000})).stdout.trim();
async function routes(){return platform==='android'?{forwards:await adbCall(['forward','--list']),reverse:await adbCall(['reverse','--list']),proxy:await adbCall(['shell','settings','get','global','http_proxy'])}:undefined;}
const originalRoutes=await routes();
async function logProcessCount(pid){
 const raw=platform==='android'?await adbCall(['shell','ps','-A','-o','PID=,ARGS=']):platform==='harmony'?await hdc(target.id,['shell','ps -A -o PID=,ARGS='],5000):(await exec('ps',['-A','-o','pid=,args='],{timeout:5000})).stdout;
 const executable=platform==='android'?'logcat':platform==='harmony'?'hilog':'log';
 return raw.split('\n').filter(line=>new RegExp('^\\s*\\d+\\s+(?:\\S*/)?'+executable+'\\s').test(line)&&line.includes(String(pid))).length;
}
try{
 daemon=await startDeviceDaemon(home,{makeDriver:device=>{assert.equal(device.id,target.id);assert.equal(device.kind,'simulator');const driver=driverFor(device),logs=driver.logs.bind(driver),act=driver.act.bind(driver);driver.logs=(...args)=>{reads++;entered?.();return logs(...args);};driver.act=(...args)=>{actions++;return act(...args);};return driver;}});client=new DeviceClient(home);
 const opened=await client.call('open',{deviceId:target.id,appId:target.appId,owner:'app logs foundation acceptance',launch:'restart',startupTimeoutMs:60000},90000);session=new DeviceSessionClient(client,opened);
 const {receipt,value}=await session.logs({seconds:120,timeoutMs:10000,maxBytes:262144,maxEntries:1000});assert.equal(receipt.status,'completed');assert.equal(receipt.dispatched,false);assert.equal(value.appId,target.appId);assert.ok(Number.isSafeInteger(value.pid)&&value.pid>0);assert.equal(value.complete,false);assert.ok(value.entries.every(entry=>entry.pid===value.pid));assert.equal(value.bytes,Buffer.byteLength(value.entries.map(entry=>entry.text).join('\n')));assert.equal(value.sha256,createHash('sha256').update(value.entries.map(entry=>entry.text).join('\n')).digest('hex'));report.receipt=receipt;report.capture=value;
 const same=await client.call('logs',{sessionId:opened.id,requestId:receipt.id,input:{seconds:120,timeoutMs:10000,maxBytes:262144,maxEntries:1000}});assert.deepEqual(same,receipt);assert.equal(reads,1);report.receiptReadback=true;report.phases.push('SDK actual selected-App capture and persisted receipt without replay');
 await assert.rejects(client.call('logs',{sessionId:opened.id,requestId:'invalid-logs',input:{global:true}}),/Invalid parameters/);assert.equal(reads,1);report.phases.push('invalid global option rejected by public protocol before Driver capture');
 const cliResult=JSON.parse((await exec(process.execPath,[cli,'logs','--home',home,'--session-id',opened.id,'--seconds','120','--timeout','10000'],{timeout:20000,maxBuffer:2*1024*1024})).stdout);assert.equal(cliResult.status,'completed');assert.equal(cliResult.result.result.appId,target.appId);report.cli={status:cliResult.status,entries:cliResult.result.result.entries.length};report.phases.push('actual CLI logs use owned session');
 mcp=new Client({name:'vela-app-logs-acceptance',version:'1'});await mcp.connect(new StdioClientTransport({command:process.execPath,args:[cli,'mcp','--home',home],stderr:'pipe'}));
 const tool=(await mcp.listTools()).tools.find(t=>t.name==='device_logs');assert.equal(tool.annotations.readOnlyHint,true);
 const mcpCall=await mcp.callTool({name:'device_logs',arguments:{sessionId:opened.id,requestId:'mcp-logs',seconds:120,timeoutMs:10000}});assert.equal(mcpCall.isError,undefined);const mcpReceipt=JSON.parse(mcpCall.content.find(c=>c.type==='text').text);assert.equal(mcpReceipt.status,'completed');assert.equal(mcpReceipt.result.appId,target.appId);report.mcp={status:mcpReceipt.status,entries:mcpReceipt.result.entries.length};report.phases.push('actual MCP bounded read uses shared schema and selected App');
 const started=new Promise(resolve=>{entered=resolve;});const cancelling=client.call('logs',{sessionId:opened.id,requestId:'cancel-logs',input:{timeoutMs:10000}});await started;entered=undefined;await session.cancel();const cancelled=await cancelling;assert.equal(cancelled.status,'cancelled');report.cancelled=cancelled;report.phases.push('actual cancellation settles Driver before session reuse');
 const timed=await client.call('logs',{sessionId:opened.id,requestId:'timeout-logs',input:{timeoutMs:100}});assert.equal(timed.status,'rejected');report.timeout={status:timed.status,error:timed.error};report.phases.push('whole-operation 100ms budget rejects partial success');
 assert.equal(actions,0);report.uiActions=actions;
 const closingStarted=new Promise(resolve=>{entered=resolve;});const closing=client.call('logs',{sessionId:opened.id,requestId:'close-logs',input:{timeoutMs:10000}});await closingStarted;entered=undefined;await session.close();session=undefined;assert.equal((await closing).status,'cancelled');report.phases.push('actual close aborts read before releasing session');
 const count=await logProcessCount(value.pid);assert.equal(count,0);report.remoteOneShotProcessesAfterClose=count;report.passed=true;
}catch(error){report.error=String(error.stack??error);}
finally{
 for(const cleanup of [()=>session?.close(),()=>mcp?.close(),()=>{client?.close();},()=>daemon?.close()])try{await cleanup();}catch(error){report.cleanupErrors.push(String(error));}
 try{assert.deepEqual(await routes(),originalRoutes);report.routesUnchanged=true;}catch(error){report.cleanupErrors.push(String(error));}
 report.closed=report.cleanupErrors.length===0;if(!report.closed)report.passed=false;report.endedAt=new Date().toISOString();await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n',{mode:0o600});console.log(JSON.stringify({output,passed:report.passed,closed:report.closed,entries:report.capture?.entries.length,error:report.error,cleanupErrors:report.cleanupErrors}));if(!report.passed)process.exitCode=1;
}
