import assert from 'node:assert/strict';
import {chromium,_electron as electron,expect} from '@playwright/test';
import {execFile} from 'node:child_process';import {promisify} from 'node:util';
import {mkdir,readFile,writeFile} from 'node:fs/promises';import {createHash} from 'node:crypto';
import path from 'node:path';import {fileURLToPath} from 'node:url';
import {startServer} from '../dist/server.js';
import {Store} from '../dist/store.js';
import {adbPath} from '@vela/device/integration';

const [mode,serial]=process.argv.slice(2);assert.ok(['source','packaged'].includes(mode));assert.match(serial??'',/^emulator-\d+$/);assert.equal(process.argv.length,4);
const repo=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..'),output=path.resolve(repo,'../work/vela-enterprise-goal/app-diagnostics/desktop',`${mode}-${Date.now()}`),home=path.join(output,'home');await mkdir(output,{recursive:true,mode:0o700});
const exec=promisify(execFile),adb=await adbPath(),adbCall=async args=>(await exec(adb,['-s',serial,...args],{timeout:30000})).stdout.trim();
assert.equal(await adbCall(['shell','getprop','ro.kernel.qemu']),'1');assert.match(await adbCall(['emu','avd','name']),/^AndroidWorldAvd/);
const originalProxy=await adbCall(['shell','settings','get','global','http_proxy']),originalForwards=await adbCall(['forward','--list']),originalReverse=await adbCall(['reverse','--list']);
const installed=(await adbCall(['shell','pm','path','dev.vela.demo'])).replace(/^package:/,'');assert.match(installed,/^\/data\/app\/.+\/base\.apk$/);await adbCall(['pull',installed,path.join(output,'installed-demo.apk')]);
const sha=b=>createHash('sha256').update(b).digest('hex');assert.equal(sha(await readFile(path.join(output,'installed-demo.apk'))),sha(await readFile(path.join(repo,'bin/vela-demo.apk'))));
const report={mode,serial,scope:'Actual desktop frontend, HTTP service and Android Driver App logs. Controlled readonly workspace presentation adds a Demo project and private test-work records reference actual debug sessions. Product work.create correctly rejects Demo; this is not Bilibili business or product admission acceptance. Owned Demo/emulator only; temporary proxy restored; no CA/trust, account or external deployment.',phases:[],calls:[],apiCalls:[],pageErrors:[],cleanupErrors:[],passed:false};
let backend,app,browser,page,connection,work,archived,releaseHeld;
const phase=name=>report.phases.push(name);
const device={id:serial,name:'AndroidWorldAvd',platform:'android',kind:'simulator',status:'device'};
async function call(method,input={}){const response=await fetch(connection.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+connection.token,'Content-Type':'application/json'},body:JSON.stringify({method,input}),signal:AbortSignal.timeout(30000)});const value=await response.json();report.calls.push({method,input,status:response.status,value});assert.equal(response.status,200,JSON.stringify(value));return value;}

const panel=()=>page.getByLabel('App 日志',{exact:true});
const content=()=>panel().getByLabel('App 日志内容',{exact:true});
const read=async()=>{await panel().getByRole('button',{name:'读取 App 日志',exact:true}).click();await expect(content()).toBeVisible();};
try{
 if(mode==='source'){
  backend=await startServer(home);connection={url:backend.url,token:backend.token};browser=await chromium.launch({executablePath:process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE??'/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',headless:true});page=await browser.newPage({viewport:{width:1440,height:1000}});
 }else{
  const env={...process.env,VELA_HOME:home};delete env.ELECTRON_RUN_AS_NODE;app=await electron.launch({executablePath:path.join(repo,'release/desktop/mac-arm64/Vela.app/Contents/MacOS/Vela'),env,timeout:60000});assert.equal(await app.evaluate(({app})=>app.isPackaged),true);page=await app.firstWindow();await expect(page.getByLabel('工作环境')).toHaveValue('bilibili-android',{timeout:30000});connection=JSON.parse(await readFile(path.join(home,'runtime/service.json'),'utf8'));
 }
 page.on('pageerror',e=>report.pageErrors.push(e.message));page.on('request',request=>{if(new URL(request.url()).pathname==='/api/call'&&request.method()==='POST'){const body=request.postDataJSON();report.apiCalls.push({method:body.method,input:body.input});}});
 const project=await call('project.save',{id:'desktop-app-logs-fixture',name:'App 日志桌面夹具',platform:'android',appId:'dev.vela.demo',maxActions:100,timeoutSeconds:180});
 const store=new Store(home);
 async function fixtureWork(key,title){const session=await call('debug.start',{projectId:project.id,device,configureDeviceProxy:true});const at=new Date().toISOString();await store.put('test-works',key,{id:key,projectId:project.id,title,goal:title,kind:'mock',createdAt:at,updatedAt:at,control:'manual',device,sourceIds:[],sampleIds:[],seedScenarioIds:[],captureNetwork:true,allowAccountActions:false,entries:[{kind:'debug',id:session.run.id,at,label:'Controlled UI fixture'}],events:[]});return call('work.get',{id:key});}
 archived=await fixtureWork('work_ui_archived','App 日志已结束现场');await call('work.finish',{id:archived.id});
 work=await fixtureWork('work_ui_active','App 日志当前手动现场');assert.equal(work.control,'manual');
 await page.route('**/api/call',async route=>{const packet=route.request().postDataJSON();if(packet.method==='workspace.state'){const response=await route.fetch();const actual=await response.json();assert.ok(!actual.projects.some(p=>p.id===project.id),'Product must still filter Demo projects');await route.fulfill({response,json:{...actual,projects:[...actual.projects,project]}});}else await route.fallback();});
 if(mode==='source')await page.goto(connection.url+'/#token='+connection.token);else await page.getByTitle('刷新设备和工作空间').click();
 await expect(page.getByLabel('工作环境').locator('option').filter({hasText:'App 日志桌面夹具'})).toHaveCount(1);await page.getByLabel('工作环境').selectOption(project.id);
 await page.locator('.lab-recent button').filter({hasText:'App 日志当前手动现场'}).click();await panel().locator('summary').first().click();await expect(panel().getByRole('button',{name:'读取 App 日志',exact:true})).toBeEnabled();
 await read();const actual=await call('run.get',{runId:work.current.id});const result=actual.events.filter(e=>e.type==='app_logs_result').at(-1).data.result;assert.equal(result.appId,'dev.vela.demo');assert.equal(result.complete,false);assert.ok(result.entries.every(e=>e.pid===result.pid));assert.equal(actual.events.filter(e=>e.type==='action').length,0);phase('actual desktop UI reads selected App logs through HTTP and HostSessions without UI actions');
 await panel().getByLabel('日志范围（秒）').fill('0');const before=report.apiCalls.filter(c=>c.method==='session.logs').length;await panel().getByRole('button',{name:'读取 App 日志',exact:true}).click();await expect(panel().getByRole('alert')).toContainText('1–120');await expect(content()).toHaveCount(0);assert.equal(report.apiCalls.filter(c=>c.method==='session.logs').length,before);phase('invalid range clears old logs and rejects before HTTP/device capture');
 await panel().getByLabel('日志范围（秒）').fill('10');await read();
 let failed=false;await page.route('**/api/call',async route=>{const packet=route.request().postDataJSON();if(!failed&&packet.method==='session.logs'){failed=true;const response=await route.fetch();assert.equal(response.status(),200);await route.fulfill({status:400,contentType:'application/json',body:JSON.stringify({error:'Controlled log delivery failure'})});}else await route.fallback();});
 const callsBeforeFailure=report.apiCalls.filter(c=>c.method==='session.logs').length;await panel().getByRole('button',{name:'读取 App 日志',exact:true}).click();await expect(panel().getByRole('alert')).toContainText('Controlled log delivery failure');await expect(content()).toHaveCount(0);assert.equal(report.apiCalls.filter(c=>c.method==='session.logs').length,callsBeforeFailure+1);phase('actual read delivery failure clears old result without retry');
 await read();await expect(panel().getByText('日志可能未完整记录事件，空结果不能证明事件未发生。')).toBeVisible();await page.screenshot({path:path.join(output,'app-logs-panel.png'),fullPage:true});phase('explicit fresh read recovers and displays incomplete-channel warning');
 let seen,done;const arrived=new Promise(r=>{seen=r;}),delivered=new Promise(r=>{done=r;}),release=new Promise(r=>{releaseHeld=r;});let held=false;
 await page.route('**/api/call',async route=>{const packet=route.request().postDataJSON();if(!held&&packet.method==='session.logs'){held=true;const response=await route.fetch();assert.equal(response.status(),200);seen();await release;try{await route.fulfill({response});}finally{done();}}else await route.fallback();});
 await panel().getByRole('button',{name:'读取 App 日志',exact:true}).click();await arrived;await page.locator('.lab-recent button').filter({hasText:'App 日志已结束现场'}).click();await panel().locator('summary').click();await expect(panel().getByText('在手动现场中读取当前被测 App 的日志。')).toBeVisible();releaseHeld();await delivered;await page.evaluate(()=>new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(r))));await expect(content()).toHaveCount(0);phase('delayed response from old scene cannot populate archived work');
 await call('work.finish',{id:work.id});work=undefined;assert.deepEqual(report.pageErrors,[]);report.passed=true;
}catch(error){report.error=String(error.stack??error).replaceAll(connection?.token??'NO_TOKEN_TO_REDACT','[redacted]');}
finally{
 releaseHeld?.();
 for(const cleanup of [()=>work&&connection?call('work.finish',{id:work.id}):undefined,()=>browser?.close(),()=>app?.close(),()=>backend?.close()])try{await cleanup();}catch(error){report.cleanupErrors.push(String(error));}
 try{assert.equal(await adbCall(['shell','settings','get','global','http_proxy']),originalProxy);assert.equal(await adbCall(['forward','--list']),originalForwards);assert.equal(await adbCall(['reverse','--list']),originalReverse);report.routesUnchanged=true;}catch(error){report.cleanupErrors.push(String(error));}
 report.closed=report.cleanupErrors.length===0;if(!report.closed)report.passed=false;await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n',{mode:0o600});console.log(JSON.stringify({output,passed:report.passed,phases:report.phases.length,closed:report.closed,error:report.error,cleanupErrors:report.cleanupErrors}));if(!report.passed)process.exitCode=1;
}
