import assert from 'node:assert/strict';
import {mkdir,writeFile,readFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {chromium,expect} from '@playwright/test';
import {startServer} from '../dist/server.js';

// Browser/API race acceptance with fixture records; no model or device actions.
const repo=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const output=path.join(repo,'../work/vela-enterprise-goal/work-live-view',`run-${Date.now()}`);await mkdir(output,{recursive:true});
const backend=await startServer(path.join(output,'store'));const store=backend.service.store;
const report={scope:'Actual frontend and work.get with fixture records and preview transport; no device acceptance',phases:[],pageErrors:[],passed:false};
let browser,page,failure,heldRoute,holdId,heldResolve,previewUnavailable=false;
try{
 await backend.service.call('project.save',{id:'live-view',name:'Live view acceptance',appId:'tv.danmaku.bili',platform:'android'});
 const image=await readFile(path.join(repo,'../work/vela-enterprise-goal/android-transport/6g-bili.png'));
 for(const letter of ['A','B']){
  const device={id:`fixture-${letter}`,name:`设备 ${letter}`,platform:'android',kind:'simulator',status:'device'};
  const run={id:`run-${letter}`,projectId:'live-view',device,status:'running',verdict:'inconclusive',results:[],startedAt:new Date().toISOString()};
  await store.put('runs',run.id,run);const screenshot=await store.blob(run.id,'frame.png',image);
  await store.event(run.id,`任务 ${letter} 现场`,{});await store.event(run.id,'observation',{screenshot});
  await store.put('tasks',`task-${letter}`,{id:`task-${letter}`,projectId:'live-view',missionId:`mission-${letter}`,workId:`work-${letter}`,ownedRunIds:[run.id],status:'running'});
  await store.put('missions',`mission-${letter}`,{id:`mission-${letter}`,projectId:'live-view',status:'running',stage:'executing',activeTaskId:`task-${letter}`,runIds:[],discoveryRunIds:[],scenarioIds:[],gaps:[],timeline:[],taskIds:[],verdict:'inconclusive'});
  await store.put('test-works',`work-${letter}`,{id:`work-${letter}`,projectId:'live-view',title:`任务 ${letter}`,goal:`任务 ${letter}`,kind:'verify',control:'automatic',device,sourceIds:[],sampleIds:[],seedScenarioIds:[],captureNetwork:false,allowAccountActions:false,createdAt:new Date().toISOString(),updatedAt:new Date().toISOString(),entries:[{kind:'mission',id:`mission-${letter}`,label:'自动验证',at:new Date().toISOString()}],events:[]});
 }
 browser=await chromium.launch({headless:true,executablePath:process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE??'/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',args:['--no-proxy-server']});
 page=await browser.newPage({viewport:{width:1500,height:1000}});page.on('pageerror',e=>report.pageErrors.push(String(e)));
 await page.route('**/api/call',async route=>{
  const {method,input}=route.request().postDataJSON();
  if(method==='devices')return route.fulfill({json:[]});
  if(method==='run.preview')return route.fulfill({json:previewUnavailable?{available:false,reason:'fixture transport interrupted'}:{available:true,image:image.toString('base64'),mime:'image/png',mode:'on-demand'}});
  if(method==='work.get'&&input.id===holdId){holdId=undefined;heldRoute=route;heldResolve();return;}
  await route.continue();
 });
 await page.goto(backend.launchUrl,{waitUntil:'domcontentloaded'});
 await expect(page.getByLabel('工作环境').locator('option[value="live-view"]')).toHaveCount(1);
 await page.getByLabel('工作环境').selectOption('live-view');
 await page.locator('.lab-recent button').filter({hasText:'任务 A'}).click();
 await expect(page.getByAltText('当前测试设备预览')).toBeVisible();
 await expect.poll(()=>page.getByAltText('当前测试设备预览').evaluate(el=>el.complete&&el.naturalWidth>0)).toBe(true);
 await expect(page.locator('.lab-timeline')).toContainText('任务 A 现场');report.phases.push('active task-owned run appears before mission completion');
 const held=new Promise(resolve=>{heldResolve=resolve});holdId='work-A';await held;
 await page.locator('.lab-recent button').filter({hasText:'任务 B'}).click();
 await expect(page.locator('.lab-timeline')).toContainText('任务 B 现场');
 const replied=page.waitForResponse(r=>r.url().endsWith('/api/call')&&r.request().postDataJSON()?.method==='work.get'&&r.request().postDataJSON()?.input?.id==='work-A');
 await heldRoute.continue();heldRoute=undefined;await replied;
 await page.evaluate(()=>new Promise(resolve=>requestAnimationFrame(()=>requestAnimationFrame(resolve))));
 await expect(page.locator('.lab-timeline')).not.toContainText('任务 A 现场');await expect(page.locator('.lab-timeline')).toContainText('任务 B 现场');report.phases.push('late prior-work reply cannot replace selected work evidence');
 let pendingSelected;
 const selectionHeld=new Promise(resolve=>{pendingSelected=resolve});heldResolve=pendingSelected;holdId='work-A';
 await page.locator('.lab-recent button').filter({hasText:'任务 A'}).click();await selectionHeld;
 // Let the previous work's scheduled refresh fire while the user selection is in flight.
 await new Promise(resolve=>setTimeout(resolve,2500));
 await heldRoute.continue();heldRoute=undefined;
 await expect(page.locator('.lab-timeline')).toContainText('任务 A 现场');
 report.phases.push('background refresh cannot supersede a pending user selection');
 await page.locator('.lab-recent button').filter({hasText:'任务 B'}).click();
 await expect(page.locator('.lab-timeline')).toContainText('任务 B 现场');
 previewUnavailable=true;await expect(page.locator('.lab-phone')).toContainText('fixture transport interrupted',{timeout:15000});await expect(page.getByAltText('当前测试设备预览')).toHaveCount(0);report.phases.push('preview failure clears live image');
 const run=await store.get('runs','run-B');await store.put('runs',run.id,{...run,status:'completed'});
 const mission=await store.get('missions','mission-B');await store.put('missions',mission.id,{...mission,status:'completed',activeTaskId:undefined,runIds:['run-B']});
 await expect(page.getByAltText('最近执行证据')).toBeVisible({timeout:15000});
 await expect.poll(()=>page.getByAltText('最近执行证据').evaluate(el=>el.complete&&el.naturalWidth>0)).toBe(true);await expect(page.locator('.lab-device')).toContainText('最近执行证据');
 await expect(page.locator('.lab-recent button').filter({hasText:'任务 B'})).toContainText('执行结束',{timeout:10000});
report.phases.push('terminal run shows labeled retained evidence');
 const broken=await store.blob('run-B','broken.png','invalid image');await store.event('run-B','observation',{screenshot:broken});
 await page.locator('.lab-recent button').filter({hasText:'任务 B'}).click();
 await expect(page.locator('.lab-phone')).toContainText('设备证据无法解码');
 const restored=await store.blob('run-B','restored.png',image);await store.event('run-B','observation',{screenshot:restored});
 await page.locator('.lab-recent button').filter({hasText:'任务 B'}).click();
 await expect.poll(()=>page.getByAltText('最近执行证据').evaluate(el=>el.complete&&el.naturalWidth>0)).toBe(true);
 report.phases.push('corrupt evidence is explicit and a new valid artifact recovers');
await page.screenshot({path:path.join(output,'final.png'),fullPage:true});
 assert.deepEqual(report.pageErrors,[]);report.passed=true;
}catch(error){failure=error;report.error=String(error.stack??error)}finally{
 if(heldRoute)await heldRoute.abort().catch(()=>{});await browser?.close();await backend.close();await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2));console.log(JSON.stringify({output,...report}));
}
if(failure)process.exitCode=1;
