import assert from 'node:assert/strict';
import {_electron as electron,expect} from '@playwright/test';
import {mkdtemp,mkdir,rm,writeFile} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {fileURLToPath} from 'node:url';

const root=path.resolve(path.dirname(fileURLToPath(import.meta.url)),'..');
const executablePath=path.join(root,'release/desktop/mac-arm64/Vela.app/Contents/MacOS/Vela');
const output=path.resolve(process.env.VELA_PLATFORM_WORKSPACE_REPORT_DIR??path.join(root,'../work/vela-enterprise-goal/desktop-platform-workspace'));
await mkdir(output,{recursive:true});
const home=await mkdtemp(path.join(os.tmpdir(),'vela-platform-workspace-'));
const simulatorIds=JSON.parse(process.env.VELA_PLATFORM_SIMULATORS??'{}');
assert.match(simulatorIds.android??'',/^emulator-\d+$/);assert.match(simulatorIds.ios??'',/^[A-Fa-f0-9-]{36}$/);assert.match(simulatorIds.harmony??'',/^127\.0\.0\.1:[0-9]+$/);
const report={startedAt:new Date().toISOString(),status:'running',platforms:[],pageErrors:[],apiMethods:[],closed:false};
let app;
try{
 const env={...process.env,VELA_HOME:home};delete env.ELECTRON_RUN_AS_NODE;
 app=await electron.launch({executablePath,env,timeout:60000});
 const page=await app.firstWindow();page.on('pageerror',error=>report.pageErrors.push(String(error)));page.on('request',request=>{if(new URL(request.url()).pathname==='/api/call'&&request.method()==='POST')report.apiMethods.push(request.postDataJSON().method);});
 const environment=page.getByLabel('工作环境'),selectedDevice=page.getByLabel('测试设备',{exact:true});
 await expect(environment).toHaveValue('bilibili-android',{timeout:30000});
 await expect.poll(()=>selectedDevice.locator('option').count(),{timeout:30000}).toBeGreaterThan(1);
 if(simulatorIds.android)await selectedDevice.selectOption(simulatorIds.android);
 await expect(page.getByRole('button',{name:'开始现场'})).toBeVisible();
 report.platforms.push({platform:'android',selectedDeviceId:await selectedDevice.inputValue(),deviceOptions:await selectedDevice.locator('option').allTextContents()});
 for(const [target,projectId] of [['ios','bilibili-ios'],['harmony','bilibili-harmony']]){
  await page.getByRole('navigation',{name:'工作台导航'}).getByRole('button',{name:'设置'}).click();
  await page.getByRole('button',{name:'新增平台环境'}).click();
  await page.getByLabel('客户端').selectOption(target);
  await page.getByRole('button',{name:'保存环境'}).click();
  await expect(environment).toHaveValue(projectId);
  await expect(page.getByText('仅界面验证 · 暂无抓包与 Mock')).toBeVisible();
  await expect(page.getByRole('button',{name:'开始现场'})).toHaveCount(0);
  await expect.poll(()=>selectedDevice.locator('option').count(),{timeout:30000}).toBeGreaterThan(1);
  if(simulatorIds[target])await selectedDevice.selectOption(simulatorIds[target]);
  const options=await selectedDevice.locator('option').allTextContents();
  await page.getByLabel('验证目标').fill('检查哔哩哔哩首页标题');
  await page.getByRole('button',{name:'开始验证'}).first().click();
  await expect(page.locator('.lab-state-panel')).toContainText('未安装',{timeout:30000});
  await expect(page.getByRole('button',{name:'安装后继续'})).toBeVisible();
  const webview=page.getByLabel('WebView 操作',{exact:true});if(await webview.getAttribute('open')===null)await webview.locator('summary').first().click();await expect(webview.getByText('当前平台尚无 WebView 操作通道。',{exact:true})).toBeVisible();await expect(webview.getByRole('button',{name:'读取 WebView 页面',exact:true})).toHaveCount(0);
  report.platforms.push({platform:target,projectId,selectedDeviceId:await selectedDevice.inputValue(),deviceOptions:options,missingAppBlocked:true,webviewUnavailable:true});
  await page.screenshot({path:path.join(output,target+'.png')});
 }
 assert.equal(report.apiMethods.some(method=>['session.webview','session.recover'].includes(method)),false,'Unavailable platforms must not send WebView operations');
 if(report.pageErrors.length)throw Error('Renderer errors: '+report.pageErrors.join('; '));
 await app.close();app=undefined;report.closed=true;report.status='passed';
}catch(error){report.status='failed';report.failure=String(error.stack??error);process.exitCode=1;}
finally{
 if(app){await app.close();report.closed=true;}
 if(report.closed)await rm(home,{recursive:true,force:true});
 report.finishedAt=new Date().toISOString();await writeFile(path.join(output,'report.json'),JSON.stringify(report,null,2)+'\n');
 console.log(JSON.stringify({status:report.status,output,closed:report.closed,failure:report.failure}));
}
