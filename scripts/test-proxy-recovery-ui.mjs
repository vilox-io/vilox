import assert from 'node:assert/strict';
import {mkdtemp,mkdir,writeFile,rm} from 'node:fs/promises';
import path from 'node:path';
import {createServer} from 'vite';
import {chromium,expect} from '@playwright/test';
const root=process.cwd();await mkdir('artifacts',{recursive:true});
const fixture=await mkdtemp(path.join(root,'artifacts/proxy-recovery-'));let server,browser;
const errors=[],calls=[];let mode='live',fail=false,holdNext=false,held;
try{
 await writeFile(path.join(fixture,'index.html'),'<div id="root"></div><script type="module" src="./main.tsx"></script>');
 await writeFile(path.join(fixture,'main.tsx'),`import React from 'react';import {createRoot} from 'react-dom/client';import ProxyRecovery from '/web/src/proxy-recovery.tsx';createRoot(document.getElementById('root')!).render(<ProxyRecovery device={{id:'emulator-test',name:'test',platform:'android',kind:'simulator',status:'device'}} active={false}/>);`);
 server=await createServer({configFile:false,root,server:{host:'127.0.0.1',port:0}});await server.listen();
 browser=await chromium.launch({headless:true,executablePath:'/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',args:['--no-proxy-server']});
 const page=await browser.newPage();page.on('pageerror',e=>errors.push(e.message));
 await page.route('**/api/call',route=>{
  const {method,input}=route.request().postDataJSON();calls.push({method,input});
  if(method==='proxy.status'){const json=mode==='done'?[]:[{id:'lease',runId:'run',state:'attached',canRecover:mode==='dead',reason:mode==='live'?'所属进程仍在运行，不能接管':'所属进程已退出，可尝试恢复原代理'}];if(holdNext){holdNext=false;held=()=>route.fulfill({json});return;}return route.fulfill({json});}
  assert.equal(method,'proxy.recover');assert.equal(input.device.id,'emulator-test');assert.equal(input.leaseId,'lease');
  if(fail)return route.fulfill({status:409,json:{error:'设备已被其他任务占用'}});
  mode='done';return route.fulfill({json:{state:'restored'}});
 });
 await page.goto(server.resolvedUrls.local[0]+path.relative(root,fixture)+'/index.html');
 await expect(page.getByRole('button',{name:'恢复原代理'})).toBeDisabled();
 assert.equal(calls.filter(c=>c.method==='proxy.recover').length,0);
 mode='dead';fail=true;await page.getByRole('button',{name:'重新检查'}).click();
 await expect(page.getByRole('button',{name:'恢复原代理'})).toBeEnabled();
 await page.getByRole('button',{name:'恢复原代理'}).click();
 await expect(page.getByRole('alert')).toHaveText('设备已被其他任务占用');
 await expect(page.getByRole('button',{name:'恢复原代理'})).toBeEnabled();
 fail=false;holdNext=true;await page.getByRole('button',{name:'重新检查'}).click();
 await expect.poll(()=>Boolean(held)).toBe(true);
 await page.getByRole('button',{name:'恢复原代理'}).click();
 await expect(page.getByRole('status')).toHaveText('代理已恢复，原测试不会自动重跑。');
 await expect(page.getByRole('button',{name:'恢复原代理'})).toHaveCount(0);
 await held();await expect(page.getByRole('status')).toBeVisible();await expect(page.getByRole('button',{name:'恢复原代理'})).toHaveCount(0);
 assert.deepEqual(errors,[]);console.log('Proxy recovery UI: live owner disabled; conflict visible; retry succeeds and clears pending lease.');
}finally{await browser?.close();await server?.close();await rm(fixture,{recursive:true,force:true})}
