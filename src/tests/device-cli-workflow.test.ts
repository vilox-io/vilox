import test from 'node:test';
import assert from 'node:assert/strict';
import {mkdtemp,readFile,mkdir} from 'node:fs/promises';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import path from 'node:path';
import os from 'node:os';
import {startDeviceDaemon} from '../../packages/device/dist/daemon.js';
import {compileDeviceCommand} from '../../packages/device/dist/command.js';
import {LocalDriver} from './support/device-runtime-fixture.js';
const exec=promisify(execFile);

test('CLI named session workflow is directory-scoped and screenshot output cannot overwrite evidence',async t=>{
 const root=await mkdtemp(path.join(os.tmpdir(),'vela-cli-flow-')),home=path.join(root,'runtime'),cwd=path.join(root,'project'),foreign=path.join(root,'other');await mkdir(cwd);await mkdir(foreign);
 const device={id:path.basename(root),name:'fixture',platform:'android' as const,kind:'physical' as const,status:'device'},driver=new LocalDriver(device);
 const png=Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII=','base64');
 const original=driver.observe.bind(driver);driver.observe=async()=>({...await original(),screenshot:png.toString('base64'),screenshotWidth:1,screenshotHeight:1});
 const daemon=await startDeviceDaemon(home,{discover:async()=>[device],makeDriver:()=>driver});t.after(()=>daemon.close());
 const cli=path.resolve('dist/cli.js');
 const call=async(args:string[],directory=cwd)=>JSON.parse((await exec(process.execPath,[cli,'device',...args,'--home',home],{cwd:directory,timeout:10000})).stdout);
 const opened=await call(['open','tv.danmaku.bili','-d',device.id]);assert.equal(opened.sessionName,'default');
 await assert.rejects(call(['open','tv.danmaku.bili','-d',device.id]));assert.equal(driver.launches,1);
 await assert.rejects(call(['click','--text','下载'],foreign));assert.equal(driver.actions.length,0);
 const click=await call(['click','--text','下载','--json']);assert.equal(click.status,'completed');assert.equal(click.sessionId,opened.sessionId);assert.equal(driver.actions.length,1);
 const screenshot=await call(['screenshot','-o','proof.png']);assert.equal(screenshot.status,'completed');assert.deepEqual(await readFile(path.join(cwd,'proof.png')),png);
 await assert.rejects(call(['screenshot','proof.png']));assert.deepEqual(await readFile(path.join(cwd,'proof.png')),png);
 await call(['close']);assert.equal(daemon.runtime.activeSessionCount,0);await assert.rejects(call(['snapshot']));
});

test('aligned command parser rejects removed aliases and ambiguous inputs before starting the daemon',async()=>{
 for(const args of [['tap'],['run'],['prepare'],['serve'],['shutdown'],['daemon'],['open','a','--app','b','-d','phone'],['screenshot','a.png','-o','b.png'],['click','--text','x','--session','name','--session-id','id'],['snapshot','--json','--format','text']])await assert.rejects(compileDeviceCommand(args));
 const named=await compileDeviceCommand(['click','-s','regression','--text','搜索']);assert.equal(named.binding?.name,'regression');assert.equal(named.method,'batch');
 const raw=await compileDeviceCommand(['snapshot','--session-id','from-sdk']);assert.equal(raw.binding,undefined);assert.equal(raw.params?.sessionId,'from-sdk');
});


test('case validation entry cannot accidentally execute a suite',async()=>{
 const cli=path.resolve('dist/cli.js');
 for(const args of [['case','missing-suite.json'],['test','validate','missing-suite.json']]){
  await assert.rejects(exec(process.execPath,[cli,...args],{timeout:10000}),error=>/Use vela case validate/.test((error as any).stderr));
 }
});
