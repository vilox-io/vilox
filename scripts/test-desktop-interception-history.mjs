import assert from 'node:assert/strict';
import {_electron as electron,expect} from '@playwright/test';
import {cp,mkdir,readFile,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {Store} from '../dist/store.js';
import {readInterceptionFailures} from '../dist/traffic.js';
import {adbPath} from '../packages/device/dist/index.js';

const source=path.resolve(process.argv[2]??'');assert.ok(process.argv[2],'Provide the closed capture home');
const serial=process.argv[3];assert.match(serial??'',/^emulator-\d+$/);
const repo=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const output=path.resolve(repo,'../work/vela-enterprise-goal/desktop-interception-history',`run-${Date.now()}`),home=path.join(output,'home');
await mkdir(output,{recursive:true,mode:0o700});
const originalStore=new Store(source),runs=await originalStore.list('runs');
assert.ok(runs.length&&runs.every(r=>r.status!=='running'),'History must come from closed runs');
const run=runs.find(r=>r.device.id===serial);assert.ok(run);
const failures=await readInterceptionFailures(originalStore,run.id);assert.ok(failures.some(f=>f.reason==='certificate_rejected'));
await cp(source,home,{recursive:true,filter:file=>{const top=path.relative(source,file).split(path.sep)[0];return !['runtime','network'].includes(top);}});
const adb=await adbPath(),exec=promisify(execFile);
const adbCall=async args=>(await exec(adb,['-s',serial,...args],{timeout:20000})).stdout.trim();
assert.equal(await adbCall(['shell','getprop','ro.kernel.qemu']),'1');
const originalProxy=await adbCall(['shell','settings','get','global','http_proxy']),originalReverse=await adbCall(['reverse','--list']);
const report={scope:'Actual rebuilt packaged Electron app reads a copy of closed real Bilibili capture evidence. No new capture, app actions, CA installation, model or business pass.',source,runId:run.id,phases:[],pageErrors:[],cleanupErrors:[],passed:false};
let app,releaseHeld;
try{
 const env={...process.env,VELA_HOME:home};delete env.ELECTRON_RUN_AS_NODE;
 app=await electron.launch({executablePath:path.join(repo,'release/desktop/mac-arm64/Vela.app/Contents/MacOS/Vela'),env,timeout:60000});
 assert.equal(await app.evaluate(({app})=>app.isPackaged),true);
 const page=await app.firstWindow();page.on('pageerror',e=>report.pageErrors.push(e.message));
 await expect(page.getByLabel('工作环境')).toHaveValue('bilibili-android',{timeout:30000});
 await page.locator('.lab-recent button').filter({hasText:'日常调试现场'}).first().click();
 const notice=page.getByRole('status',{name:'抓包诊断'});await expect(notice).toBeVisible({timeout:30000});await expect(notice).toContainText('客户端拒绝了证书');await expect(notice).toContainText('不能证明连接的发起场景');
 await notice.getByText('查看连接诊断',{exact:true}).click();await expect(notice).toContainText('grpc.biliapi.net:443');
 report.phases.push('Reopened actual archived Bilibili TLS rejection diagnostics in packaged UI');
 await page.getByRole('textbox',{name:'搜索流量'}).fill('vela-no-matching-flow');
 await expect(page.locator('.lab-flows > button')).toHaveCount(0,{timeout:15000});await expect(notice).toBeVisible();
  report.phases.push('HTTP flow filter did not conceal connection failures');
 let seen,done;const heldSeen=new Promise(resolve=>{seen=resolve;}),heldRelease=new Promise(resolve=>{releaseHeld=resolve;}),heldDone=new Promise(resolve=>{done=resolve;});
 await page.route('**/api/call',async route=>{
  const request=route.request().postDataJSON();
  if(request.method==='debug.traffic'&&request.input?.query==='vela-held-no-match'){
   const actual=await route.fetch();seen();await heldRelease;try{await route.fulfill({response:actual});}finally{done();}
  }else await route.continue();
 });
 await page.getByRole('textbox',{name:'搜索流量'}).fill('vela-held-no-match');await heldSeen;
 await page.getByRole('textbox',{name:'搜索流量'}).fill('/resolve');
 await expect.poll(()=>page.locator('.lab-flows > button').count(),{timeout:15000}).toBeGreaterThan(0);
 const oldReply=page.waitForResponse(r=>new URL(r.url()).pathname==='/api/call'&&r.request().method()==='POST'&&r.request().postDataJSON().input?.query==='vela-held-no-match');
 releaseHeld();await heldDone;await(await oldReply).finished();
 await page.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))));
 assert.ok(await page.locator('.lab-flows > button').count()>0,'A late older query replaced the current result');await expect(notice).toBeVisible();
 report.phases.push('Delayed real backend response for an older search did not replace the newer query');
 await page.screenshot({path:path.join(output,'history-diagnostics.png'),fullPage:true});
 const connection=JSON.parse(await readFile(path.join(home,'runtime/service.json'),'utf8'));
 const response=await fetch(connection.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+connection.token,'Content-Type':'application/json'},body:JSON.stringify({method:'run.traffic.page',input:{runId:run.id,offset:0,limit:10}}),signal:AbortSignal.timeout(15000)});
 assert.equal(response.status,200);const packet=await response.json();assert.ok(packet.interceptionFailures.some(f=>f.reason==='certificate_rejected'));assert.ok(packet.counts.tlsHandshakeFailures>0);
 report.api={groups:packet.totalInterceptionFailureGroups,firstPage:packet.interceptionFailures.length,count:packet.counts.tlsHandshakeFailures,nextOffset:packet.nextOffset};
 report.phases.push('Packaged service returned bounded diagnostics to the model-facing evidence API');
 assert.deepEqual(report.pageErrors,[]);report.passed=true;
}catch(error){report.error=String(error.stack??error);}
finally{
 releaseHeld?.();
 if(app)try{await app.close();report.closed=true;}catch(e){report.cleanupErrors.push(String(e));}
 try{assert.equal(await adbCall(['shell','settings','get','global','http_proxy']),originalProxy);assert.equal(await adbCall(['reverse','--list']),originalReverse);report.simulatorRouteUnchanged=true;}catch(e){report.cleanupErrors.push(String(e));}
 if(report.cleanupErrors.length)report.passed=false;
 await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n',{mode:0o600});console.log(JSON.stringify({report:path.join(output,'report.json'),passed:report.passed,closed:report.closed,error:report.error,cleanupErrors:report.cleanupErrors}));
 if(!report.passed)process.exitCode=1;
}
