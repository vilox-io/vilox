import assert from 'node:assert/strict';
import {navigationCoverage} from './navigation-coverage.mjs';
import {execFile as callback} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdir,writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {chromium,expect} from '@playwright/test';
import {startServer} from '../dist/server.js';

const serial=process.argv[2];if(!/^emulator-\d+$/.test(serial??''))throw Error('Provide an explicit emulator serial');
const exec=promisify(callback),adb=process.env.ANDROID_HOME?path.join(process.env.ANDROID_HOME,'platform-tools/adb'):'/Users/aeatho/Android/sdk/platform-tools/adb';
const command=async args=>(await exec(adb,['-s',serial,...args],{timeout:15000})).stdout.trim();
assert.equal(await command(['get-state']),'device');assert.equal(await command(['shell','getprop','ro.kernel.qemu']),'1');
assert.match(await command(['shell','pm','list','packages','tv.danmaku.bili']),/^package:tv\.danmaku\.bili$/m);
const repo=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..'),output=path.join(repo,'../work/vela-enterprise-goal/natural-task',`run-${Date.now()}`);
await mkdir(output,{recursive:true});const root=path.join(output,'store'),backend=await startServer(root);
const goal='只设计并执行一条 Android 哔哩哔哩搜索入口往返用例：从首页点击顶部搜索入口；预期进入搜索页且有可编辑搜索输入框；不输入、不提交搜索，返回首页，预期能看到 For You 推荐页签。仅验证这条界面导航要求，不推导其他业务用例。不要点击视频或广告，不登录，不接受用户协议、隐私政策或权限授权；如遇这些前置阻断，请记录阻塞并结束。不开启抓包、不构造 Mock、不读取代码或知识库；本轮不是广告验收。';
const report={serial,goal,scope:'Real CLI work -> model analysis/planning -> scoped simulator execution -> independent checks; Bilibili navigation only',progress:[],passed:false};
let failure,workId,browser,page,cliProcess,submission,cliFinished=false;
report.pageErrors=[];report.livePreviewVerified=false;
const started=performance.now();
try{
 const memory=(await command(['shell','cat','/proc/meminfo'])).match(/^MemTotal:\s+(\d+) kB$/m);assert.ok(memory,'Missing emulator memory identity');
 report.environment={avd:await command(['shell','getprop','ro.boot.qemu.avd_name']),memoryKiB:Number(memory[1])};
 await backend.service.call('project.save',{id:'bili-navigation',name:'Bilibili navigation acceptance',appId:'tv.danmaku.bili',platform:'android',contextProvider:'generic',deviceId:serial});
 submission=new Promise(resolve=>{
  cliProcess=callback(process.execPath,[path.join(repo,'dist/cli.js'),'--home',root,'task',goal,'--device',serial,'--project-id','bili-navigation','--no-network'],{cwd:repo,timeout:10*60*1000,maxBuffer:4*1024*1024},(error,stdout,stderr)=>{
   cliFinished=true;resolve({error,stdout,stderr});
  });
 });
 let work;
 for(;;){
  work=(await backend.service.store.list('test-works'))[0];
  if(work?.entries.length)break;
  if(cliFinished){const result=await submission;throw Error('CLI ended before registering a mission: '+(result.error?.message??result.stderr));}
  if(performance.now()-started>60000)throw Error('CLI did not register a mission within 60 seconds');
  await new Promise(resolve=>setTimeout(resolve,250));
 }
 work=await backend.service.call('work.get',{id:work.id});
 workId=work.id;report.workId=workId;report.submitMs=performance.now()-started;
 console.log(JSON.stringify({output,workId,status:work.status}));
 browser=await chromium.launch({headless:true,executablePath:process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE??'/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',args:['--no-proxy-server']});
 page=await browser.newPage({viewport:{width:1500,height:1000}});page.on('pageerror',error=>report.pageErrors.push(String(error)));
 await page.goto(backend.launchUrl,{waitUntil:'domcontentloaded'});
 await expect(page.getByLabel('工作环境').locator('option[value="bili-navigation"]')).toHaveCount(1,{timeout:30000});
 await page.getByLabel('工作环境').selectOption('bili-navigation');
 await page.locator('.lab-recent button').filter({hasText:work.title}).click();
 const missionId=work.entries.at(-1).id;let previous='';
 for(;;){
  const mission=await backend.service.store.get('missions',missionId);
  const task=mission.activeTaskId?await backend.service.store.get('tasks',mission.activeTaskId):undefined;
  const events=task?await backend.service.store.events(task.id):[];
  const latest=events.at(-1);const snapshot={elapsedMs:Math.round(performance.now()-started),mission:mission.status,stage:mission.stage,task:task?.kind,taskStatus:task?.status,event:latest?.type,tool:latest?.data?.item?.tool};
  const changed=JSON.stringify({...snapshot,elapsedMs:0});if(changed!==previous){report.progress.push(snapshot);console.log(JSON.stringify(snapshot));previous=changed;}
  if(!report.livePreviewVerified&&await page.getByAltText('当前测试设备预览').count()){
   const image=page.getByAltText('当前测试设备预览');
   if(await image.evaluate(el=>el.complete&&el.naturalWidth>0)){
    report.livePreviewVerified=true;report.livePanel=await page.locator('.lab-device').innerText();
    await page.screenshot({path:path.join(output,'running-work.png'),fullPage:true});
   }
  }
  if(mission.status!=='running')break;
  if(performance.now()-started>10*60*1000)throw Error('Acceptance task exceeded the 10 minute observation budget');
  await new Promise(resolve=>setTimeout(resolve,2000));
 }
 await backend.service.missions.wait(missionId);
 const submitted=await submission;
 report.cli={exitCode:submitted.error?.code??0,stderr:submitted.stderr};
 report.work=await backend.service.call('work.get',{id:workId});report.elapsedMs=performance.now()-started;
 report.tasks=await backend.service.store.list('tasks');
 await page.screenshot({path:path.join(output,'terminal-work.png'),fullPage:true});
 assert.equal(report.cli.exitCode,0,JSON.stringify({exitCode:report.cli.exitCode,status:report.work.status,verdict:report.work.verdict,summary:report.work.current?.summary}));
 const terminal=JSON.parse(submitted.stdout);assert.equal(terminal.id,workId);assert.equal(terminal.verdict,'passed');
 assert.equal(report.work.current.status,'completed',JSON.stringify({status:report.work.current.status,summary:report.work.current.summary,tasks:report.tasks.map(task=>({kind:task.kind,status:task.status,summary:task.summary}))}));
 assert.equal(report.work.verdict,'passed');
 const frozen=await backend.service.store.get('executions',report.work.current.executionPackageId);
 report.requirementCoverage=navigationCoverage(frozen.suite);
 assert.ok(Object.values(report.requirementCoverage).every(Boolean),'The frozen suite omitted a requested independent navigation assertion: '+JSON.stringify(report.requirementCoverage));
 await expect(page.locator('.lab-result-heading .badge')).not.toHaveClass(/running/,{timeout:15000});
 await expect(page.locator('.lab-device')).toContainText('最近执行证据',{timeout:15000});
 await expect(page.getByAltText('最近执行证据')).toBeVisible();
 await expect.poll(()=>page.getByAltText('最近执行证据').evaluate(el=>el.complete&&el.naturalWidth>0)).toBe(true);
 await page.screenshot({path:path.join(output,'completed-work.png'),fullPage:true});
 report.finalPanel=await page.locator('.lab-device').innerText();assert.deepEqual(report.pageErrors,[]);assert.equal(report.livePreviewVerified,true);
 assert.ok(report.work.review?.items.length>0);assert.ok(report.work.review.items.every(item=>item.state==='passed'));
 assert.ok(report.tasks.some(task=>task.kind==='run'&&task.runIds?.length));
 report.passed=true;
}catch(error){failure=error;report.error=String(error.stack??error);if(workId)report.work=await backend.service.call('work.get',{id:workId}).catch(()=>undefined)}finally{
 await browser?.close();
 if(cliProcess&&!cliFinished)cliProcess.kill('SIGINT');
 try{await backend.close();report.serviceClosed=true}catch(error){failure??=error;report.passed=false;report.cleanupError=String(error)}
 if(submission){const result=await submission;report.cli??={exitCode:result.error?.code??0,stderr:result.stderr};}
 report.totalMs=performance.now()-started;
 await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n');
 console.log(JSON.stringify({report:path.join(output,'report.json'),passed:report.passed,error:report.error}));
}
if(failure)process.exitCode=1;
