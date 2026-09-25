const {app,BrowserWindow,shell,dialog}=require('electron');
const path=require('node:path');
const os=require('node:os');
const fs=require('node:fs/promises');
let backend,window;
app.setName('MTest');
// LaunchServices may omit developer CLI locations; only this App and its children use this PATH.
if(process.platform==='darwin')process.env.PATH=['/opt/homebrew/bin','/usr/local/bin',process.env.PATH||'/usr/bin:/bin:/usr/sbin:/sbin'].join(':');
app.whenReady().then(async()=>{
  if(app.isPackaged){process.env.MTEST_NETWORK_BINARY=path.join(process.resourcesPath,'bin','mtest-network');process.env.MTEST_HELPER_APK=path.join(process.resourcesPath,'bin','mtest-helper.apk');}
  const {startServer}=await import('../dist/server.js');
  const root=process.env.MTEST_HOME||path.join(os.homedir(),'.mtest');
  try{
    const existing=JSON.parse(await fs.readFile(path.join(root,'runtime','service.json'),'utf8'));
    if(!/^http:\/\/127\.0\.0\.1:\d+$/.test(existing.url))throw new Error('Invalid local service');
    const response=await fetch(existing.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+existing.token,'Content-Type':'application/json'},body:JSON.stringify({method:'service.info'}),signal:AbortSignal.timeout(1500)});
    if(!response.ok||(await response.json()).product?.apiVersion!==3)throw new Error('Service needs the current workbench');
    backend={url:existing.url,launchUrl:existing.url+'/#token='+existing.token,close:async()=>{}};
  }catch{backend=await startServer(root);}
  window=new BrowserWindow({width:1380,height:930,minWidth:1000,minHeight:720,title:'MTest · 智能移动测试',backgroundColor:'#f7f8fa',webPreferences:{nodeIntegration:false,contextIsolation:true,sandbox:true}});
  window.webContents.setWindowOpenHandler(({url})=>{if(url.startsWith('https://'))shell.openExternal(url);return{action:'deny'};});
  window.webContents.on('will-navigate',(event,url)=>{if(new URL(url).origin!==backend.url)event.preventDefault();});
  await window.loadURL(backend.launchUrl);
}).catch(e=>{dialog.showErrorBox('MTest 启动失败',e.message);app.quit();});
let closing=false;
app.on('before-quit',event=>{if(backend&&!closing){event.preventDefault();closing=true;backend.close().finally(()=>app.quit());}});
app.on('window-all-closed',()=>app.quit());
