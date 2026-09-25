const {app,BrowserWindow}=require('electron');
const fs=require('node:fs/promises');const os=require('node:os');const path=require('node:path');
app.whenReady().then(async()=>{
 const {startServer}=await import('../dist/server.js');const root=await fs.mkdtemp(path.join(os.tmpdir(),'mtest-studio-ui-'));const backend=await startServer(root);const errors=[];
 await backend.service.call('project.save',{id:'bilibili',name:'哔哩哔哩',appId:'tv.danmaku.bili',repositoryPath:'/workspace/kntr',context:'界面验收用隔离项目，不连接手机、不运行模型。'});
 const window=new BrowserWindow({width:1440,height:1020,show:false,webPreferences:{sandbox:true,contextIsolation:true,nodeIntegration:false,backgroundThrottling:false}});
 window.webContents.on('console-message',(_event,level,message)=>{if(level>=3)errors.push(message)});
 const evaluate=code=>window.webContents.executeJavaScript(code,true);
 const until=async(code)=>{const end=Date.now()+10000;while(Date.now()<end){if(await evaluate(code))return;await new Promise(r=>setTimeout(r,100));}throw Error('UI condition timed out: '+code);};
 try{
  await window.loadURL(backend.launchUrl);await until("document.body.innerText.includes('哔哩哔哩') && !document.body.innerText.includes('连接工作台')");
  await evaluate('new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(r)))');await fs.mkdir('artifacts',{recursive:true});await fs.writeFile('artifacts/studio-home.png',(await window.webContents.capturePage()).toPNG());
  const state=await evaluate("({title:document.querySelector('h1').textContent,disabled:[...document.querySelectorAll('button')].find(x=>x.textContent.includes('开始智能测试')).disabled,overflow:document.documentElement.scrollWidth>innerWidth})");
  if(!state.disabled||state.overflow)throw Error('Initial composer state invalid');
  await evaluate("[...document.querySelectorAll('button')].find(x=>x.textContent.includes('从需求设计测试')).click()");
  if(!await evaluate("document.querySelector('textarea').value.includes('根据附件需求')"))throw Error('Suggestion did not fill composer');
  await evaluate("[...document.querySelectorAll('nav button')].find(x=>x.textContent.includes('设备连接')).click()");await until("document.querySelector('h1')?.textContent==='连接测试环境'");await fs.writeFile('artifacts/studio-devices.png',(await window.webContents.capturePage()).toPNG());
  await evaluate("[...document.querySelectorAll('button')].find(x=>x.textContent.includes('项目设置')).click()");await until("!!document.querySelector('.s-modal')");
  await evaluate("(()=>{const i=document.querySelector('.s-modal input');Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(i,'界面验收项目');i.dispatchEvent(new Event('input',{bubbles:true}));})()");
  await evaluate("document.querySelector('.s-modal button[type=submit]').click()");await until("!document.querySelector('.s-modal')");
  const updated=await backend.service.store.get('projects','bilibili');if(updated.name!=='界面验收项目')throw Error('Project form did not persist');
  await evaluate("[...document.querySelectorAll('nav button')].find(x=>x.textContent.includes('测试工作台')).click()");
  window.setSize(1080,820);await new Promise(r=>setTimeout(r,150));await fs.writeFile('artifacts/studio-compact.png',(await window.webContents.capturePage()).toPNG());
  if(await evaluate('document.documentElement.scrollWidth>innerWidth'))throw Error('Compact viewport horizontal overflow');
  if(errors.length)throw Error(errors.join('\n'));await fs.writeFile('artifacts/studio-ui-checks.json',JSON.stringify({isolated:true,root,checks:['empty submit disabled','home screenshot','suggestion fills input','device navigation','project edit persists','1080px no horizontal overflow','no console errors'],screenshots:['studio-home.png','studio-devices.png','studio-compact.png']},null,2));console.log('Studio UI checks passed');
 }finally{window.destroy();await backend.close();app.quit();}
}).catch(e=>{console.error(e);app.exit(1)});
