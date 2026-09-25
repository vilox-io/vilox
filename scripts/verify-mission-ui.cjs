const {app,BrowserWindow}=require('electron');const fs=require('node:fs/promises');const path=require('node:path');
app.whenReady().then(async()=>{
 const {startServer}=await import('../dist/server.js');const backend=await startServer(path.resolve(process.env.MTEST_UI_ACCEPTANCE_HOME||'artifacts/intelligent-oops-home'));const errors=[];
 const win=new BrowserWindow({width:1440,height:1020,show:false,webPreferences:{sandbox:true,contextIsolation:true,nodeIntegration:false,backgroundThrottling:false}});win.webContents.on('console-message',(_e,level,message)=>{if(level>=3)errors.push(message)});
 const js=s=>win.webContents.executeJavaScript(s,true);const until=async s=>{const end=Date.now()+10000;while(Date.now()<end){if(await js(s))return;await new Promise(r=>setTimeout(r,100));}throw Error('UI timeout: '+s)};const frame=()=>js('new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(r)))');
 try{
  await win.loadURL(backend.launchUrl);await until("document.body.innerText.includes('视频样式 NA')&&!document.querySelector('.s-busy')");
  await js("[...document.querySelectorAll('nav button')].find(b=>b.textContent.includes('测试任务')).click()");await until("document.querySelectorAll('.s-task-row').length>0");await js("document.querySelector('.s-task-row').click()");await until("document.querySelectorAll('.s-case').length===6");await frame();
  if(process.env.MTEST_UI_ONLINE==='1'){if(!await js("document.querySelector('.s-context-receipt').textContent.includes('正文已读') && document.querySelectorAll('.s-context-receipt a').length>0"))throw Error('Actual knowledge references missing');}else if(!await js("document.querySelector('.s-context-receipt').textContent.includes('当前不可用')"))throw Error('Knowledge outage hidden');
  if(!await js("document.querySelector('.s-context-receipt').textContent.includes('AD-SCENE-PAUSED-PAGE')"))throw Error('Shared route evidence missing');
  await fs.writeFile('artifacts/studio-mission'+(process.env.MTEST_UI_ONLINE==='1'?'-online':'')+'.png',(await win.webContents.capturePage()).toPNG());
  await js("document.querySelector('.s-case summary').click()");if(!await js("document.querySelector('.s-case').open"))throw Error('Case details did not open');
  await js("[...document.querySelectorAll('.s-detail-tabs button')].find(b=>b.textContent.includes('范围与待确认')).click()");await until("!!document.querySelector('.s-questions')");
  const questionRows=await js("document.querySelectorAll('.s-question').length");if(questionRows>20)throw Error('Deferred nodes were presented as hundreds of questions');await frame();await fs.writeFile('artifacts/studio-questions'+(process.env.MTEST_UI_ONLINE==='1'?'-online':'')+'.png',(await win.webContents.capturePage()).toPNG());
  await js("[...document.querySelectorAll('.s-detail-tabs button')].find(b=>b.textContent.includes('执行与证据')).click()");await until("!!document.querySelector('.s-evidence-grid')");if(!await js("document.body.innerText.includes('尚未开始设备操作')"))throw Error('Unexecuted planning appeared as device acceptance');
  if(errors.length)throw Error(errors.join('\n'));await fs.writeFile('artifacts/studio-mission-ui-checks'+(process.env.MTEST_UI_ONLINE==='1'?'-online':'')+'.json',JSON.stringify({actualAnalysis:true,designedCases:6,onlineKnowledge:process.env.MTEST_UI_ONLINE==='1',knowledgeStateVisible:true,routeVisible:true,questionRows,noDeviceAcceptanceClaim:true,deviceActions:0,consoleErrors:errors},null,2));console.log('Mission UI checks passed');
 }finally{win.destroy();await backend.close();app.quit();}
}).catch(e=>{console.error(e);app.exit(1)});
