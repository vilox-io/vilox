#!/usr/bin/env node
import assert from 'node:assert/strict';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {createServer} from 'node:net';
import {mkdir,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {devices,AndroidDriver} from '../dist/devices.js';
import {Store} from '../dist/store.js';
import {AndroidProxyLease} from '../dist/proxy-lease.js';
import {startServer} from '../dist/server.js';
import {_electron as electron,expect} from '@playwright/test';
const exec=promisify(execFile),root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const serial=process.argv[2];
assert.match(serial??'',/^emulator-\d+$/,'Explicit Android emulator serial required');
const device=(await devices()).find(d=>d.id===serial);
assert.equal(device?.platform,'android');assert.equal(device?.kind,'simulator');assert.equal(device?.status,'device');
const output=path.resolve(root,'../work/vela-enterprise-goal/proxy-recovery',`run-${Date.now()}`);
await mkdir(output,{recursive:true});
const store=new Store(path.join(output,'home'));await store.init();
const driver=new AndroidDriver(device);
const current=async()=>(await driver.shell(['settings','get','global','http_proxy'])).toString().trim();
const mappings=async()=>(await driver.adb(['reverse','--list'])).toString().trim().split('\n').filter(Boolean).sort();
const report={device:serial,originalProxy:await current(),originalMappings:await mappings(),recovered:false};
const listener=createServer(socket=>socket.destroy());
await new Promise(resolve=>listener.listen(0,'127.0.0.1',resolve));
const port=listener.address().port;
let failure,service,app;
try{
 const source=`import {Store} from ${JSON.stringify(new URL('../dist/store.js',import.meta.url).href)};import {DeviceLock} from ${JSON.stringify(new URL('../dist/devices.js',import.meta.url).href)};import {AndroidProxyLease} from ${JSON.stringify(new URL('../dist/proxy-lease.js',import.meta.url).href)};const store=new Store(process.env.ACCEPT_HOME);await store.init();const device=JSON.parse(process.env.ACCEPT_DEVICE);await new DeviceLock().acquire(store,device.id);const record=await new AndroidProxyLease(store,device).attach('crash-fixture',process.env.ACCEPT_PROXY);console.log(JSON.stringify(record));process.exit(0);`;
 const {stdout}=await exec(process.execPath,['--input-type=module','-e',source],{cwd:root,env:{...process.env,ACCEPT_HOME:store.root,ACCEPT_DEVICE:JSON.stringify(device),ACCEPT_PROXY:`127.0.0.1:${port}`},timeout:30000});
 const lease=JSON.parse(stdout);report.lease=lease;
 assert.throws(()=>process.kill(lease.ownerPid,0),{code:'ESRCH'});
 assert.equal(await current(),lease.installed);
 if(process.env.VELA_PACKAGED_EXECUTABLE){
  const env={...process.env,VELA_HOME:store.root};delete env.ELECTRON_RUN_AS_NODE;
  app=await electron.launch({executablePath:path.resolve(process.env.VELA_PACKAGED_EXECUTABLE),env,timeout:60000});
  report.runtime=await app.evaluate(({app})=>({isPackaged:app.isPackaged,appPath:app.getAppPath()}));
  assert.equal(report.runtime.isPackaged,true);assert.ok(report.runtime.appPath.endsWith('app.asar'));
  const page=await app.firstWindow();report.pageErrors=[];page.on('pageerror',error=>report.pageErrors.push(String(error)));
  await expect(page.getByLabel('测试设备').locator(`option[value="${serial}"]`)).toHaveCount(1,{timeout:30000});
  await page.getByLabel('测试设备').selectOption(serial);
  const panel=page.getByRole('region',{name:'代理恢复'});
  await expect(panel.getByRole('button',{name:'恢复原代理'})).toBeEnabled({timeout:15000});
  await page.screenshot({path:path.join(output,'before-recovery.png')});
  await panel.getByRole('button',{name:'恢复原代理'}).click();
  await expect(panel.getByRole('status')).toHaveText('代理已恢复，原测试不会自动重跑。',{timeout:15000});
  await expect(panel.getByRole('button',{name:'恢复原代理'})).toHaveCount(0);
  await page.screenshot({path:path.join(output,'after-recovery.png')});
  assert.equal((await store.get('proxy-leases',lease.id)).state,'restored');
  assert.deepEqual(report.pageErrors,[]);
 }else{
 service=await startServer(store.root,0);
 const request=path.join(output,'request.json');
 await writeFile(request,JSON.stringify({leaseId:lease.id,device}));
 const response=await exec(process.execPath,[path.join(root,'dist/cli.js'),'--home',store.root,'call','proxy.recover','--file',request],{cwd:root,timeout:30000});
 await writeFile(path.join(output,'cli-response.json'),response.stdout);
 const recovered=JSON.parse(response.stdout);
 assert.equal(recovered.state,'restored');
 }
 report.finalProxy=await current();report.finalMappings=await mappings();
 assert.equal(report.finalProxy,report.originalProxy);assert.deepEqual(report.finalMappings,report.originalMappings);
 report.recovered=true;
}catch(error){failure=error;report.error=String(error.stack??error);}
finally{
 if(app){try{await app.close();report.desktopClosed=true;}catch(error){report.desktopCloseError=String(error);failure??=error;}}
 // A failed assertion must not strand an owned proxy. Recovery still enforces
 // dead-owner identity and the global lock; conflicts remain explicit failures.
 for(const lease of await store.list('proxy-leases'))if(lease.state!=='restored'){
  try{await AndroidProxyLease.recover(store,device,lease.id);}catch(error){report.cleanupError=String(error);failure??=error;}
 }
 await new Promise(resolve=>listener.close(resolve));
 if(service){try{await service.close();report.serviceClosed=true;}catch(error){report.serviceCloseError=String(error);failure??=error;}}
 await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n');
}
console.log(JSON.stringify({output,...report},null,2));
if(failure)process.exitCode=1;
