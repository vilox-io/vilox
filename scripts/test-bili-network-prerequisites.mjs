import assert from 'node:assert/strict';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdir, writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {chromium, expect} from '@playwright/test';
import {startServer} from '../dist/server.js';
import {ObservationUnavailableError} from '../packages/device/dist/errors.js';
import {adbPath} from '../packages/device/dist/index.js';
import {readInterceptionFailures} from '../dist/traffic.js';

const serial=process.argv[2];assert.match(serial??'',/^emulator-\d+$/,'An explicit Android emulator is required');
const repo=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const output=process.env.VELA_BILI_NETWORK_OUTPUT?path.resolve(process.env.VELA_BILI_NETWORK_OUTPUT):path.resolve(repo,'../work/vela-enterprise-goal/bili-network',`run-${Date.now()}`);
await mkdir(output,{recursive:true,mode:0o700});
const adb=await adbPath(),exec=promisify(execFile);
const adbCall=async args=>(await exec(adb,['-s',serial,...args],{timeout:20000,maxBuffer:4<<20})).stdout.trim();
assert.equal(await adbCall(['shell','getprop','ro.kernel.qemu']),'1');
const originalProxy=await adbCall(['shell','settings','get','global','http_proxy']);
assert.ok(['null',':0',''].includes(originalProxy),'Do not replace an existing proxy owner');
const reverses=async()=>(await adbCall(['reverse','--list'])).split('\n').filter(Boolean).sort();
const originalReverse=await reverses();
const report={serial,scope:'Real desktop web capture entry, Service and Go proxy with installed Bilibili; controlled owned-driver cold restart and search navigation. No CA installation, Mock, login, advertising click or autonomous business verdict.',pageErrors:[],cleanupErrors:[],phases:[],passed:false};
let backend,browser,page,runId,worker,stderrListener;
const diagnostics={tlsHandshakeErrors:0,untrustedCertificateErrors:0};
try{
 backend=await startServer(process.env.VELA_BILI_CAPTURE_HOME?path.resolve(process.env.VELA_BILI_CAPTURE_HOME):path.join(output,'home'));
 const workspace=await backend.service.call('bilibili.workspace',{}),project=workspace.projects.find(p=>p.platform==='android');assert.ok(project);
 browser=await chromium.launch({headless:true,executablePath:process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE??'/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',args:['--no-proxy-server']});
 page=await browser.newPage({viewport:{width:1500,height:1000}});page.on('pageerror',e=>report.pageErrors.push(e.message));
 await page.goto(backend.launchUrl,{waitUntil:'domcontentloaded'});
 await expect(page.getByLabel('测试设备').locator(`option[value="${serial}"]`)).toHaveCount(1,{timeout:30000});
 await page.getByLabel('测试设备').selectOption(serial);
 const pending=page.waitForResponse(r=>new URL(r.url()).pathname==='/api/call'&&r.request().method()==='POST'&&r.request().postDataJSON().method==='work.create');
 await page.getByRole('button',{name:'开始现场',exact:true}).click();
 const response=await pending;assert.equal(response.status(),200);const work=await response.json();
 runId=work.entries.find(e=>e.kind==='debug')?.id;assert.ok(runId);report.runId=runId;report.workId=work.id;
 await expect(page.getByRole('button',{name:'结束抓包',exact:true})).toBeVisible();
 const session=backend.service.sessions.get(runId);worker=session.network;assert.ok(worker);
 // White-box diagnostics only. The product currently resumes/discards this stream;
 // never retain raw worker lines, URLs, headers, query values or response bodies here.
 stderrListener=chunk=>{const text=chunk.toString();diagnostics.tlsHandshakeErrors+=(text.match(/handshake/gi)??[]).length;diagnostics.untrustedCertificateErrors+=(text.match(/unknown certificate|unknown ca|bad certificate|certificate unknown/gi)??[]).length;};
 worker.owned.child.stderr.on('data',stderrListener);
 report.phases.push('Desktop capture entry configured the owned simulator route');
 await session.driver.launch(project.appId,true);
 report.phases.push('Controlled cold restart through the already owned driver; app data preserved');
 let observed;const startupDeadline=Date.now()+30000;for(;;){try{observed=await backend.service.call('session.observe',{runId,screenshot:true});break;}catch(error){if(!(error instanceof ObservationUnavailableError)||Date.now()>=startupDeadline)throw error;await new Promise(resolve=>setTimeout(resolve,100));}}
 assert.equal(observed.appId,project.appId);
 const navigated=await backend.service.call('session.batch',{runId,steps:[{type:'wait_for',selector:{resourceId:'tv.danmaku.bili:id/expand_search'},timeoutMs:10000},{type:'tap',selector:{resourceId:'tv.danmaku.bili:id/expand_search'},timeoutMs:5000},{type:'wait_for',selector:{role:'textbox'},timeoutMs:10000}]});
 report.navigation={status:navigated.status,reason:navigated.reason};assert.equal(navigated.status,'completed',navigated.reason);
 report.phases.push('Fresh native observation confirmed the search page; no text or search submitted');
 // Fixed evidence window, not a retry of a request or a business success wait.
 await new Promise(resolve=>setTimeout(resolve,15000));
 const snapshot=await worker.snapshot();report.diagnostics=diagnostics;
 report.capture={inflight:snapshot.inflight,droppedFlows:snapshot.droppedFlows,observedRequestsComplete:snapshot.observedRequestsComplete,archiveError:!!snapshot.archiveError,flows:snapshot.flows.map(f=>{const u=new URL(f.url);return{id:f.id,endpoint:u.origin+u.pathname,method:f.method,status:f.status,protocol:f.protocol,complete:f.complete,hasError:!!f.error,hasDecodeError:!!f.decodeError,hasDecodedResponse:f.responseJson!==undefined};})};
 report.capture.interceptionFailures=snapshot.interceptionFailures;
 report.decodedBilibiliResponses=report.capture.flows.filter(f=>{const u=new URL(f.endpoint);return u.protocol==='https:'&&['bilibili.com','biliapi.net','biliapi.com'].some(h=>u.hostname===h||u.hostname.endsWith('.'+h))&&f.complete&&!f.hasError&&f.status>=200&&f.status<300&&f.hasDecodedResponse;}).length;
 if(snapshot.interceptionFailures?.length){
  await expect(page.getByRole('status',{name:'抓包诊断'})).toBeVisible({timeout:15000});
  report.desktopDiagnosticVisible=true;
  const archived=await backend.service.call('debug.traffic',{runId});
  for(const failure of snapshot.interceptionFailures)assert.ok(archived.interceptionFailures.some(f=>f.id===failure.id&&f.host===failure.host&&f.reason===failure.reason&&f.count>=failure.count),'The actual captured diagnostic must remain available');
  report.archivedDiagnosticsObserved=true;
  await page.getByRole('textbox',{name:'搜索流量'}).fill('vela-no-matching-flow');
  await expect(page.locator('.lab-flows > button')).toHaveCount(0,{timeout:15000});
  await expect(page.getByRole('status',{name:'抓包诊断'})).toBeVisible();
  await page.getByRole('textbox',{name:'搜索流量'}).fill('');
  await page.getByText('查看连接诊断',{exact:true}).click();
  for(const failure of snapshot.interceptionFailures)await expect(page.getByRole('status',{name:'抓包诊断'})).toContainText(failure.host||'无法限定域名');
  report.filteredDiagnosticVisible=true;
 }
 await page.screenshot({path:path.join(output,'capture.png'),fullPage:true});
 const back=await backend.service.call('session.batch',{runId,steps:[{type:'back'}]});assert.equal(back.status,'completed',back.reason);
 let afterBack=back.observation;const transitionDeadline=Date.now()+10000;
 while(!afterBack.elements.some(e=>e.text==='For You'||e.role==='textbox')){
  assert.ok(Date.now()<transitionDeadline,'The back transition did not reach a confirmed home or search page');
  await new Promise(resolve=>setTimeout(resolve,100));
  afterBack=await backend.service.call('session.observe',{runId});
 }
 if(!afterBack.elements.some(e=>e.text==='For You')){
  assert.ok(afterBack.elements.some(e=>e.role==='textbox'),'Another back requires freshly confirmed search state');
  const second=await backend.service.call('session.batch',{runId,steps:[{type:'back'}]});assert.equal(second.status,'completed',second.reason);
 }
 const home=await backend.service.call('session.batch',{runId,steps:[{type:'wait_for',selector:{text:'For You'},timeoutMs:10000}]});assert.equal(home.status,'completed',home.reason);
 report.prerequisite=report.decodedBilibiliResponses?'decoded-response-observed':'not-established';
 report.passed=report.decodedBilibiliResponses>0&&report.pageErrors.length===0;
}catch(error){report.error=String(error.stack??error).replaceAll(backend?.token??'NO_TOKEN','[redacted]');report.diagnostics=diagnostics;}
finally{
 if(stderrListener)worker?.owned?.child.stderr.removeListener('data',stderrListener);
 if(runId&&backend.service.sessions.has(runId))try{const run=await backend.service.call('session.cancel',{runId});report.cleanup=run.cleanup;}catch(e){report.cleanupErrors.push(String(e));}
 try{await browser?.close();report.browserClosed=true;}catch(e){report.cleanupErrors.push(String(e));}
 try{await backend?.close();report.serviceClosed=true;}catch(e){report.cleanupErrors.push(String(e));}
 if(runId&&backend)try{const failures=await readInterceptionFailures(backend.service.store,runId);report.archivedDiagnosticsAfterShutdown={groups:failures.length,count:failures.reduce((total,f)=>total+f.count,0)};}catch(e){report.cleanupErrors.push(String(e));}
 try{assert.equal(await adbCall(['shell','settings','get','global','http_proxy']),originalProxy);assert.deepEqual(await reverses(),originalReverse);report.proxyRestored=true;}catch(e){report.cleanupErrors.push(String(e));}
 if(report.cleanupErrors.length)report.passed=false;
 await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n',{mode:0o600});
 console.log(JSON.stringify({report:path.join(output,'report.json'),passed:report.passed,prerequisite:report.prerequisite,decodedBilibiliResponses:report.decodedBilibiliResponses,diagnostics,cleanupErrors:report.cleanupErrors,error:report.error}));
 if(!report.passed)process.exitCode=1;
}
