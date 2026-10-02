const {app,BrowserWindow,shell,dialog,ipcMain}=require('electron');
const path=require('node:path');
const os=require('node:os');
const fs=require('node:fs/promises');
let backend,window;
const {saveFilePull}=require('./file-pull-export.cjs');
const fileExports=new Map();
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
ipcMain.handle('mtest:save-file-pull',async(event,input)=>{
  if(!window||event.sender!==window.webContents||event.senderFrame!==window.webContents.mainFrame||!backend||new URL(event.senderFrame.url).origin!==backend.url)throw Error('Unsupported caller');
  if(closing)throw Error('Vela 正在关闭');
  if(!input||Object.keys(input).some(key=>!['runId','transferId'].includes(key))||!/^session_[a-f0-9]{16}$/.test(input.runId)||!/^transfer_[a-f0-9]{32}$/.test(input.transferId))throw Error('Invalid transfer identity');
  const key=input.runId+':'+input.transferId;if(fileExports.has(key))throw Error('文件正在保存');
  const abort=new AbortController();let settled;const done=new Promise(resolve=>{settled=resolve;});fileExports.set(key,{abort,done});
  try{
    const response=await fetch(backend.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+backend.token,'Content-Type':'application/json'},body:JSON.stringify({method:'session.files.pull.outcome',input}),signal:abort.signal}),value=await response.json();
    if(!response.ok)throw Error(value.error||'下载结果不可读取');const {AppFilePullOutcome}=await import('@vela/device/protocol'),outcome=AppFilePullOutcome.parse(value.outcome);
    if(outcome.request.transferId!==input.transferId||outcome.state!=='completed'||outcome.artifactRemovedAt)throw Error('没有本次下载的完整产物');
    const selected=await dialog.showSaveDialog(window,{title:'保存完整文件（请选择新文件名）',defaultPath:path.basename(outcome.request.path),buttonLabel:'保存到新文件'});
    abort.signal.throwIfAborted();if(selected.canceled||!selected.filePath)return{state:'cancelled'};
    return await saveFilePull({backend,runId:input.runId,outcome,destination:selected.filePath,signal:abort.signal});
  }finally{fileExports.delete(key);settled();}
});
ipcMain.handle('mtest:cancel-file-pull-save',async(event,input)=>{
  if(!window||event.sender!==window.webContents||event.senderFrame!==window.webContents.mainFrame||!backend||new URL(event.senderFrame.url).origin!==backend.url)throw Error('Unsupported caller');
  if(!input||Object.keys(input).some(key=>!['runId','transferId'].includes(key))||!/^session_[a-f0-9]{16}$/.test(input.runId)||!/^transfer_[a-f0-9]{32}$/.test(input.transferId))throw Error('Invalid transfer identity');
  const active=fileExports.get(input.runId+':'+input.transferId);active?.abort.abort(Error('用户取消保存'));return{cancelRequested:!!active};
});
app.whenReady().then(async()=>{
  const {requireOops}=await import('@vela/cli/oops');
  await requireOops();
  process.env.VELA_DEVICE_ASSETS??=app.isPackaged?path.join(process.resourcesPath,'native-assets'):path.join(__dirname,'../packages/device/assets');
  if(app.isPackaged){process.env.MTEST_NETWORK_BINARY=path.join(process.resourcesPath,'bin','mtest-network');process.env.MTEST_HELPER_APK=path.join(process.env.VELA_DEVICE_ASSETS,'mtest-helper.apk');}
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
    backend={url:existing.url,token:existing.token,launchUrl:existing.url+'/#token='+existing.token,close:async()=>{}};
  }catch(error){if(liveService||error.code==='MTEST_VERSION_MISMATCH')throw error;backend=await startServer(root);}
  window=new BrowserWindow({width:1380,height:930,minWidth:1000,minHeight:720,title:'Vela · 哔哩哔哩智能验证',backgroundColor:'#f7f8fa',webPreferences:{preload:path.join(__dirname,'preload.cjs'),nodeIntegration:false,contextIsolation:true,sandbox:true}});
  window.webContents.setWindowOpenHandler(({url})=>{if(url.startsWith('https://'))shell.openExternal(url);return{action:'deny'};});
  window.webContents.on('will-navigate',(event,url)=>{if(new URL(url).origin!==backend.url)event.preventDefault();});
  window.on('close',handleWindowClose);
  window.on('closed',()=>{window=undefined;});
  await window.loadURL(backend.launchUrl);
}).catch(e=>{dialog.showErrorBox('Vela 启动失败',e.message);app.quit();});
let closing=false,quitAllowed=false;
function handleWindowClose(event){if(!quitAllowed){event.preventDefault();if(backend&&!closing)app.quit();}}
app.on('before-quit',event=>{
  if(!backend||quitAllowed)return;
  event.preventDefault();
  if(closing)return;
  closing=true;
  Promise.resolve().then(async()=>{const active=[...fileExports.values()];for(const value of active)value.abort.abort(Error('Vela 正在关闭'));if(active.length)await Promise.all(active.map(value=>value.done));await backend.close();}).then(()=>{
    closing=false;quitAllowed=true;app.quit();
  },error=>{
    closing=false;
    const detail=error&&error.message?error.message:String(error);
    dialog.showErrorBox('Vela 尚未安全关闭',`后台资源未能确认释放，Vela 和工作空间租约仍会保留。请检查错误后再次正常关闭以重试：\n\n${detail}`);
    if(window&&!window.isDestroyed())window.show();
  });
});
app.on('window-all-closed',()=>app.quit());
