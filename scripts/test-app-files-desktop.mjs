import assert from 'node:assert/strict';
import {_electron as electron,expect} from '@playwright/test';
import {execFile} from 'node:child_process';import {promisify} from 'node:util';
import {mkdir,readFile,writeFile,lstat,unlink,rmdir} from 'node:fs/promises';
import {createHash,randomUUID} from 'node:crypto';import path from 'node:path';import {pathToFileURL} from 'node:url';

const repo=path.resolve(import.meta.dirname,'..'),args=process.argv.slice(2);
assert.equal(args.length,2,'Usage: test-app-files-desktop.mjs APP_BUNDLE NEW_OUTPUT_DIRECTORY');
const bundle=path.resolve(args[0]),output=path.resolve(args[1]),home=path.join(output,'home');
await mkdir(output,{mode:0o700});
const base=path.resolve(process.env.VELA_FILES_VALIDATION??path.join(repo,'packages/device/dist')),
 {DeviceLock}=await import(pathToFileURL(path.join(base,'lease.js')).href),
 {Store}=await import(pathToFileURL(path.join(process.env.VELA_FILES_BACKEND??path.join(repo,'dist'),'store.js')).href);
const exec=promisify(execFile),device={id:'C341D1E4-D9A3-4336-BBF0-891F2AE0D3F4',name:'iPhone 18 Pro',platform:'ios',kind:'simulator',status:'device'},appId='dev.mtest.bridge.host',
 relative='Library/Caches/vela-packaged-ui-'+randomUUID(),fixtureFiles=[{name:'二进制 ; $(literal).bin',bytes:Buffer.from(Array.from({length:2048},(_,i)=>i%256))},{name:'截断二进制.bin',bytes:Buffer.from(Array.from({length:131073},(_,i)=>i%256))}],
 digest=b=>createHash('sha256').update(b).digest('hex'),identity=async file=>{const s=await lstat(file,{bigint:true});assert.equal(s.isSymbolicLink(),false);return s.uid+':'+s.dev+':'+s.ino;},
 lookup=async()=>(await exec('xcrun',['simctl','get_app_container',device.id,appId,'data'],{timeout:5000})).stdout.trim(),lock=new DeviceLock(),store=new Store(home);
const report={scope:'Actual explicitly selected Mac package UI/HTTP/HostSessions and selected iOS Simulator Demo binary download. Private Demo project/manual work presentation fixture and null network metadata only; production filtering remains asserted. No Bilibili admission/business, CA/trust, physical device, network/Mock or installed Applications replacement.',bundle,device,appId,passed:false,closed:false,phases:[],downloads:[],apiCalls:[],pageErrors:[],cleanupErrors:[]};
let app,page,connection,container,rootIdentity,directoryIdentity,active,archived,releaseHeld;
const phase=name=>{report.phases.push(name);console.log(JSON.stringify({phase:name}));};
async function call(method,input={}){const response=await fetch(connection.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+connection.token,'Content-Type':'application/json'},body:JSON.stringify({method,input}),signal:AbortSignal.timeout(150000)}),value=await response.json();assert.equal(response.status,200,JSON.stringify(value));return value;}
const panel=()=>page.getByLabel('App 文件',{exact:true}),result=()=>panel().getByLabel('App 文件结果',{exact:true});
async function read(file){await panel().getByLabel('App 相对路径').fill(relative+'/'+file.name);await panel().getByRole('button',{name:'读取文件',exact:true}).click();await expect(result()).toBeVisible();}
async function download(file,truncated){
 const saved=path.join(output,'download-'+report.downloads.length+'.bin');
 await app.evaluate(({session},savePath)=>{globalThis.velaFileDownload=undefined;session.defaultSession.once('will-download',(_event,item)=>{const filename=item.getFilename();item.setSavePath(savePath);item.once('done',(_event,state)=>{globalThis.velaFileDownload={filename,state,saved:item.getSavePath(),bytes:item.getReceivedBytes()};});});},saved);
 await panel().getByRole('button',{name:truncated?'下载已读取的部分':'下载已读取的内容',exact:true}).click();
 await expect.poll(()=>app.evaluate(()=>globalThis.velaFileDownload?.state),{timeout:15000}).toBe('completed');
 const observed=await app.evaluate(()=>globalThis.velaFileDownload),bytes=await readFile(saved),expected=file.bytes.subarray(0,truncated?65536:file.bytes.length);
 assert.equal(observed.filename,file.name);assert.equal(observed.saved,saved);assert.equal(observed.bytes,expected.length);assert.deepEqual(bytes,expected);
 report.downloads.push({...observed,sha256:digest(bytes),truncated});
}
try{
 await lock.acquire({file:(...parts)=>path.join(output,...parts)},device.id);container=await lookup();rootIdentity=await identity(container);
 await mkdir(path.join(container,relative),{mode:0o700});directoryIdentity=await identity(path.join(container,relative));
 for(const file of fixtureFiles){await writeFile(path.join(container,relative,file.name),file.bytes,{mode:0o600,flag:'wx'});file.identity=await identity(path.join(container,relative,file.name));}
 await lock.release();
 const env={...process.env,VELA_HOME:home};delete env.ELECTRON_RUN_AS_NODE;delete env.VELA_DEVICE_ASSETS;
 app=await electron.launch({executablePath:path.join(bundle,'Contents/MacOS',path.basename(bundle,'.app')),env,timeout:60000});
 page=await app.firstWindow();page.on('pageerror',error=>report.pageErrors.push(error.message));
 await expect(page.getByRole('navigation',{name:'工作台导航'})).toBeVisible({timeout:30000});
 report.runtime=await app.evaluate(({app,BrowserWindow})=>({isPackaged:app.isPackaged,appPath:app.getAppPath(),pid:process.pid,visible:BrowserWindow.getAllWindows()[0].isVisible()}));
 assert.equal(report.runtime.isPackaged,true);assert.equal(report.runtime.visible,true);assert.equal(report.runtime.appPath,path.join(bundle,'Contents/Resources/app.asar'));
 connection=JSON.parse(await readFile(path.join(home,'runtime/service.json'),'utf8'));phase('actual visible Mac package owns its isolated local HTTP backend');
 const project=await call('project.save',{id:'desktop-files-package-fixture',name:'App 文件发行包夹具',platform:'ios',appId,maxActions:100,timeoutSeconds:600});
 async function fixtureWork(id,title){const created=await call('session.start',{projectId:project.id,device,captureNetwork:false});const at=new Date().toISOString();await store.put('test-works',id,{id,projectId:project.id,title,goal:title,kind:'mock',createdAt:at,updatedAt:at,control:'manual',device,sourceIds:[],sampleIds:[],seedScenarioIds:[],captureNetwork:false,allowAccountActions:false,entries:[{kind:'debug',id:created.run.id,at,label:'Explicit private UI foundation fixture'}],events:[]});return call('work.get',{id});}
 archived=await fixtureWork('work_files_pkg_archived','文件发行包已结束现场');await call('work.finish',{id:archived.id});active=await fixtureWork('work_files_pkg_active','文件发行包当前手动现场');
 await page.route('**/api/call',async route=>{const packet=route.request().postDataJSON();report.apiCalls.push({method:packet.method,input:packet.input});
  if(['debug.traffic','lab.activation'].includes(packet.method)&&[active.current.id,archived.current.id].includes(packet.input?.runId)){await route.fulfill({status:200,contentType:'application/json',body:'null'});return;}
  if(packet.method==='workspace.state'){const response=await route.fetch(),actual=await response.json();assert.ok(!actual.projects.some(p=>p.id===project.id));await route.fulfill({response,json:{...actual,projects:[...actual.projects,project]}});return;}
  await route.fallback();
 });
 await page.getByTitle('刷新设备和工作空间').click();await expect(page.getByLabel('工作环境').locator('option').filter({hasText:'App 文件发行包夹具'})).toHaveCount(1);await page.getByLabel('工作环境').selectOption(project.id);
 await page.locator('.lab-recent button').filter({hasText:'文件发行包当前手动现场'}).click();await panel().locator('summary').click();
 await panel().getByLabel('App 相对路径').fill(relative);await panel().getByRole('button',{name:'列出目录',exact:true}).click();await expect(result()).toContainText('2 个条目');phase('actual packaged frontend lists exact owned selected-App files through HTTP/HostSessions');
 await read(fixtureFiles[0]);await expect(result()).toContainText('2048 字节');await expect(result()).toContainText(digest(fixtureFiles[0].bytes));await download(fixtureFiles[0],false);phase('actual native desktop download preserves Unicode literal filename and all binary bytes/hash');
 await read(fixtureFiles[1]);await expect(result()).toContainText('已截断');await download(fixtureFiles[1],true);phase('actual partial download contains exactly the displayed 65536-byte capture');
 const before=report.apiCalls.filter(c=>c.method==='session.files').length;await panel().getByLabel('App 相对路径').fill('../outside');await panel().getByRole('button',{name:'读取文件',exact:true}).click();await expect(panel().getByRole('alert')).toContainText('规范相对路径');await expect(result()).toHaveCount(0);assert.equal(report.apiCalls.filter(c=>c.method==='session.files').length,before);phase('invalid path clears previous file and rejects before HTTP/device read');
 let failed=false;await page.route('**/api/call',async route=>{const packet=route.request().postDataJSON();if(!failed&&packet.method==='session.files'){failed=true;const response=await route.fetch();assert.equal(response.status(),200);await route.fulfill({status:400,contentType:'application/json',body:JSON.stringify({error:'Controlled packaged file delivery failure'})});}else await route.fallback();});
 await panel().getByLabel('App 相对路径').fill(relative+'/'+fixtureFiles[0].name);await panel().getByRole('button',{name:'读取文件',exact:true}).click();await expect(panel().getByRole('alert')).toContainText('Controlled packaged file delivery failure');await expect(result()).toHaveCount(0);phase('real dispatched read with controlled delivery failure clears prior bytes without automatic replay');
 await read(fixtureFiles[0]);await page.screenshot({path:path.join(output,'actual-file-panel.png'),fullPage:true});
 let arrive,finish;const arrived=new Promise(r=>{arrive=r;}),finished=new Promise(r=>{finish=r;}),held=new Promise(r=>{releaseHeld=r;});let hold=true;
 await page.route('**/api/call',async route=>{const packet=route.request().postDataJSON();if(hold&&packet.method==='session.files'){hold=false;const response=await route.fetch();assert.equal(response.status(),200);arrive();await held;try{await route.fulfill({response});}finally{finish();}}else await route.fallback();});
 await panel().getByRole('button',{name:'读取文件',exact:true}).click();await Promise.race([arrived,new Promise((_,reject)=>setTimeout(()=>reject(Error('held file read not observed')),15000))]);
 await page.locator('.lab-recent button').filter({hasText:'文件发行包已结束现场'}).click();await panel().locator('summary').click();await expect(panel().getByText('在手动现场中读取当前被测 App 的数据文件。')).toBeVisible();releaseHeld();await finished;await page.evaluate(()=>new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(r))));await expect(result()).toHaveCount(0);phase('late prior-scene response cannot populate archived work');
 const run=await call('run.get',{runId:active.current.id});assert.equal(run.events.filter(e=>e.type==='action').length,0);report.uiActions=0;report.actualReads=run.events.filter(e=>e.type==='app_files_result').map(e=>({request:e.data.request,path:e.data.result.path,operation:e.data.result.operation,bytes:e.data.result.bytes,sha256:e.data.result.sha256,source:e.data.result.source}));
 assert.ok(report.actualReads.some(r=>r.sha256===report.downloads[0].sha256));assert.ok(report.actualReads.some(r=>r.sha256===report.downloads[1].sha256));assert.deepEqual(report.pageErrors,[]);
 await call('work.finish',{id:active.id});active=undefined;report.passed=true;
}catch(error){report.error=String(error.stack??error).replaceAll(connection?.token??'NO_TOKEN','[redacted]').replaceAll(container??'NO_CONTAINER','[selected-container]');}
finally{
 releaseHeld?.();
 for(const cleanup of [()=>active&&connection?call('work.finish',{id:active.id}):undefined,()=>app?.close()])try{await cleanup();}catch(error){report.cleanupErrors.push(String(error));}
 try{if(report.runtime?.pid){assert.throws(()=>process.kill(report.runtime.pid,0),{code:'ESRCH'});report.appProcessExited=true;}if(connection){await assert.rejects(fetch(connection.url+'/api/call',{method:'POST',signal:AbortSignal.timeout(1500)}));report.backendClosed=true;}}catch(error){report.cleanupErrors.push(String(error));}
 try{await lock.release();if(directoryIdentity){await lock.acquire({file:(...parts)=>path.join(output,...parts)},device.id);assert.equal(await lookup(),container);assert.equal(await identity(container),rootIdentity);assert.equal(await identity(path.join(container,relative)),directoryIdentity);for(const file of fixtureFiles.filter(f=>f.identity)){const pathname=path.join(container,relative,file.name);assert.equal(await identity(pathname),file.identity);assert.equal(digest(await readFile(pathname)),digest(file.bytes));await unlink(pathname);}await rmdir(path.join(container,relative));}await lock.release();report.fixtureRemoved=true;}catch(error){report.cleanupErrors.push(String(error));}
 report.closed=report.cleanupErrors.length===0;if(!report.closed)report.passed=false;await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n',{mode:0o600});console.log(JSON.stringify({output,passed:report.passed,closed:report.closed,phases:report.phases.length,downloads:report.downloads.length,error:report.error,cleanupErrors:report.cleanupErrors}));if(!report.passed)process.exitCode=1;
}
