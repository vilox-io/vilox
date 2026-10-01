import test from 'node:test';import assert from 'node:assert/strict';
import {mkdtemp} from 'node:fs/promises';import path from 'node:path';import os from 'node:os';
import {execFile} from 'node:child_process';import {promisify} from 'node:util';
import {Client} from '@modelcontextprotocol/sdk/client/index.js';
import {StdioClientTransport} from '@modelcontextprotocol/sdk/client/stdio.js';
import {startDeviceDaemon} from '../../packages/device/dist/daemon.js';
import {DeviceClient} from '@vela/device/client';
import {DeviceSessionClient} from '@vela/device';
import {id} from '../../packages/device/dist/identity.js';
import type {Device} from '@vela/device/protocol';
import {LocalDriver} from './support/device-runtime-fixture.js';
const exec=promisify(execFile);

test('SDK, CLI and MCP connect to the same runtime without a test project or model',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'mtest-device-daemon-'));
  const device:Device={id:id('local-fixture'),platform:'android',kind:'physical',name:'Local protocol fixture',status:'device'};
  const driver=new LocalDriver(device),daemon=await startDeviceDaemon(root,{discover:async()=>[device],makeDriver:()=>driver});
  const sdk=new DeviceClient(root);let mcp:Client|undefined;
  try{
    const opened=await sdk.call('open',{deviceId:device.id,appId:driver.appId,owner:'SDK fixture'});
    const cli=path.resolve('packages/device/dist/device-cli.js');
    const result=await exec(process.execPath,[cli,'sessions','--home',root]);
    assert.equal(JSON.parse(result.stdout).result[0].id,opened.id);
    mcp=new Client({name:'local-device-test',version:'1'});
    await mcp.connect(new StdioClientTransport({command:process.execPath,args:[cli,'mcp','--home',root],stderr:'pipe',env:Object.fromEntries(Object.entries(process.env).filter((entry):entry is [string,string]=>entry[1]!==undefined))}));
    const tools=await mcp.listTools();assert.ok(tools.tools.some(t=>t.name==='device_batch'));
    assert.equal(tools.tools.find(t=>t.name==='device_act')!.annotations!.destructiveHint,true);
    const invalid=await mcp.callTool({name:'device_capabilities',arguments:{unexpected:true}});
    assert.equal(invalid.isError,true,'MCP must preserve strict unknown-key rejection');
    const typo=await mcp.callTool({name:'device_snapshot',arguments:{sessionId:opened.id,screenshoot:true}});
    assert.equal(typo.isError,true,'a misspelled option must never be silently ignored');
    const call=await mcp.callTool({name:'device_snapshot',arguments:{sessionId:opened.id,requestId:'mcp-snapshot'}});
    assert.equal(call.isError,undefined,JSON.stringify(call));
    const text=(call.content as any[]).find(x=>x.type==='text')?.text;const receipt=JSON.parse(text);
    assert.equal(receipt.status,'completed');
    const snapshot=receipt.result;
    const action=await sdk.call('act',{sessionId:opened.id,requestId:'sdk-tap',input:{snapshotId:snapshot.id,action:{type:'tap',ref:snapshot.elements[1].ref}}});
    assert.equal(action.status,'completed');assert.equal(driver.actions.length,1);
    const history=await sdk.call('history',{sessionId:opened.id});assert.equal(history.length,2);
    const session=new DeviceSessionClient(sdk,opened);
    await session.locator({text:'下载',within:{text:'测试卡片'}}).tap();assert.equal(driver.actions.length,2);
    const direct=await exec(process.execPath,[cli,'click','--home',root,'--session-id',opened.id,'--text','下载','--within','{"text":"测试卡片"}','--request','cli-direct']);
    const directResult=JSON.parse(direct.stdout);assert.equal(directResult.status,'completed');assert.equal(directResult.requestId,'cli-direct');assert.equal(driver.actions.length,3);
    const failed=await mcp.callTool({name:'device_wait',arguments:{sessionId:opened.id,selector:{text:'missing'},timeoutMs:100}});
    assert.equal(failed.isError,true);assert.equal(JSON.parse((failed.content as any[])[0].text).status,'rejected');assert.equal(driver.actions.length,3);
    await sdk.call('close',{sessionId:opened.id});
    await session.close();
  }finally{await mcp?.close();sdk.close();await daemon.close();}
});

test('an owned device keeps an otherwise idle daemon alive; an empty daemon can exit',async()=>{
  const root=await mkdtemp(path.join(os.tmpdir(),'mtest-device-idle-'));
  const device:Device={id:id('local-fixture'),platform:'android',kind:'physical',name:'Local idle fixture',status:'device'};
  const driver=new LocalDriver(device),daemon=await startDeviceDaemon(root,{discover:async()=>[device],makeDriver:()=>driver,idleTimeoutMs:120});
  const client=new DeviceClient(root);
  try{
    const session=await client.call('open',{deviceId:device.id,appId:driver.appId,owner:'idle-test'});
    await new Promise(r=>setTimeout(r,180));assert.equal((await client.call('sessions'))[0].active,true);
    await client.call('close',{sessionId:session.id});
    await new Promise(r=>setTimeout(r,260));
    await assert.rejects(client.call('info'),/ENOENT|ECONNREFUSED|连接关闭/);
  }finally{client.close();await daemon.close();}
});
