const {app,BrowserWindow,shell,dialog,ipcMain}=require('electron');
const path=require('node:path');
const os=require('node:os');
const fs=require('node:fs/promises');
let backend,window;
app.setName('Vela');
// LaunchServices may omit developer CLI locations; only this App and its children use this PATH.
if(process.platform==='darwin')process.env.PATH=['/opt/homebrew/bin','/usr/local/bin',process.env.PATH||'/usr/bin:/bin:/usr/sbin:/sbin'].join(':');
ipcMain.handle('mtest:choose-directory',async event=>{
  if(!window||event.sender!==window.webContents||!backend||new URL(event.senderFrame.url).origin!==backend.url)throw Error('Unsupported caller');
  const value=await dialog.showOpenDialog(window,{properties:['openDirectory']});return value.canceled?null:value.filePaths[0];
});
ipcMain.handle('mtest:choose-file',async(event,kind)=>{
  if(!window||event.sender!==window.webContents||!backend||new URL(event.senderFrame.url).origin!==backend.url)throw Error('Unsupported caller');
  if(!['apk','descriptor'].includes(kind))throw Error('Unsupported file type');
  const filters=kind==='apk'?[{name:'Android 测试包',extensions:['apk']}]:[{name:'Protobuf 描述文件',extensions:['pb','protoset','bin','json']}];
  const value=await dialog.showOpenDialog(window,{properties:['openFile'],filters});return value.canceled?null:value.filePaths[0];
});
app.whenReady().then(async()=>{
  if(app.isPackaged){process.env.MTEST_NETWORK_BINARY=path.join(process.resourcesPath,'bin','mtest-network');process.env.MTEST_HELPER_APK=path.join(process.resourcesPath,'bin','mtest-helper.apk');process.env.MTEST_IOS_HELPER_PRODUCTS=path.join(process.resourcesPath,'bin','ios-helper','Products');}
  process.env.VELA_DEVICE_ASSETS??=app.isPackaged?path.join(process.resourcesPath,'bin'):path.join(__dirname,'../bin');
  const {startServer}=await import('../dist/server.js');
  const {runtimeIdentity}=await import('../dist/runtime-identity.js');
  const root=process.env.VELA_HOME||path.join(os.homedir(),'.vela');
  let liveService=false;
  try{
    const existing=JSON.parse(await fs.readFile(path.join(root,'runtime','service.json'),'utf8'));
    if(!/^http:\/\/127\.0\.0\.1:\d+$/.test(existing.url))throw new Error('Invalid local service');
    const response=await fetch(existing.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+existing.token,'Content-Type':'application/json'},body:JSON.stringify({method:'service.info'}),signal:AbortSignal.timeout(1500)});
    liveService=true;
    const info=await response.json();
    if(!response.ok||info.product?.apiVersion!==4||info.buildId!==await runtimeIdentity()){const error=new Error('已有旧版 Vela 正在使用当前工作空间。请先退出旧版，再打开新版。');error.code='MTEST_VERSION_MISMATCH';throw error;}
    const [remotePage,localPage]=await Promise.all([fetch(existing.url+'/',{signal:AbortSignal.timeout(1500)}).then(r=>r.text()),fs.readFile(path.join(__dirname,'../web-dist/index.html'),'utf8')]);
    if(remotePage!==localPage){const error=new Error('已有不同版本的 Vela 正在使用当前工作空间。请先退出旧版，再打开新版。');error.code='MTEST_VERSION_MISMATCH';throw error;}
    backend={url:existing.url,launchUrl:existing.url+'/#token='+existing.token,close:async()=>{}};
  }catch(error){if(liveService||error.code==='MTEST_VERSION_MISMATCH')throw error;backend=await startServer(root);}
  window=new BrowserWindow({width:1380,height:930,minWidth:1000,minHeight:720,title:'Vela · 哔哩哔哩智能验证',backgroundColor:'#f7f8fa',webPreferences:{preload:path.join(__dirname,'preload.cjs'),nodeIntegration:false,contextIsolation:true,sandbox:true}});
  window.webContents.setWindowOpenHandler(({url})=>{if(url.startsWith('https://'))shell.openExternal(url);return{action:'deny'};});
  window.webContents.on('will-navigate',(event,url)=>{if(new URL(url).origin!==backend.url)event.preventDefault();});
  await window.loadURL(backend.launchUrl);
}).catch(e=>{dialog.showErrorBox('Vela 启动失败',e.message);app.quit();});
let closing=false;
app.on('before-quit',event=>{if(backend&&!closing){event.preventDefault();closing=true;backend.close().finally(()=>app.quit());}});
app.on('window-all-closed',()=>app.quit());
