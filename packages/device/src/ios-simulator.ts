import {OwnedNativeProcess,type DeviceOwnership} from './native-process.js';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdir,stat,lstat} from 'node:fs/promises';
import {installedBundleContent} from './app-content.js';
import path from 'node:path';
import type {CaptureSink} from './contracts.js';
import {id} from './identity.js';

const exec=promisify(execFile);

/** Read-only recovery evidence tied to the saved launch configuration, not a guessed PID. */
export async function iosSimulatorRunnerStopped(deviceId:string,runFile:string,token:string,port:string,read:(file:string,args:string[])=>Promise<string>=async(file,args)=>(await exec(file,args,{timeout:10000,maxBuffer:4*1024*1024})).stdout){
  if(!/^[A-Fa-f0-9-]{36}$/.test(deviceId))throw new Error('Invalid simulator recovery identity');
  const configuration=JSON.parse(await read('/usr/bin/plutil',['-convert','json','-o','-',runFile]));
  const targets:any[]=[];const visit=(node:any)=>{if(!node||typeof node!=='object')return;if(node.TestBundlePath)targets.push(node);for(const value of Object.values(node))if(value&&typeof value==='object')visit(value);};visit(configuration);
  if(targets.length!==1)throw new Error('Simulator runner launch target is ambiguous');
  const target=targets[0],environment=target.EnvironmentVariables;
  if(environment?.VELA_WDA_TOKEN!==token||environment.USE_PORT!==port||environment.USE_IP!=='127.0.0.1')throw new Error('Simulator runner launch identity differs');
  const app=target.TestHostPath;
  if(typeof app!=='string'||!path.isAbsolute(app)||!app.endsWith('/Debug-iphonesimulator/WebDriverAgentRunner-Runner.app'))throw new Error('Simulator runner bundle path is unconfirmed');
  const plist=JSON.parse(await read('/usr/bin/plutil',['-convert','json','-o','-',path.join(app,'Info.plist')]));
  const bundleId=plist.CFBundleIdentifier;if(typeof bundleId!=='string'||!/^[A-Za-z0-9_.-]+\.xctrunner$/.test(bundleId))throw new Error('Simulator runner bundle identity is unavailable');
  const inventory=(await read('xcrun',['simctl','spawn',deviceId,'launchctl','list'])).trim().split(/\r?\n/);
  if(!/^PID\s+Status\s+Label$/.test(inventory[0]??'')||inventory.length<2)throw new Error('Simulator process inventory is unavailable');
  const labels=inventory.slice(1).map(line=>{const match=/^(?:\d+|-)\s+-?\d+\s+(\S+)$/.exec(line);if(!match)throw new Error('Simulator process inventory is incomplete');return match[1]!;});
  return{stopped:!labels.some(label=>label.includes(bundleId)),bundleId,source:'simulator-launchctl' as const};
}

export async function iosSimulatorAppInstalled(deviceId:string,bundleId:string){
  if(!/^[A-Za-z0-9.-]+$/.test(bundleId))throw new Error('iOS Bundle ID 无效');
  try{await exec('xcrun',['simctl','get_app_container',deviceId,bundleId,'app'],{timeout:15000,maxBuffer:4*1024*1024});return true;}
  catch{return false;}
}

/** Installed bundle metadata and executable bytes, without starting WDA or the App. */
export async function iosSimulatorAppIdentity(deviceId:string,appId:string,options?:{strong?:boolean}){
  if(!/^[A-Za-z0-9.-]+$/.test(appId))throw new Error('iOS Bundle ID 无效');
  const app=(await exec('xcrun',['simctl','get_app_container',deviceId,appId,'app'],{timeout:15000,maxBuffer:16384})).stdout.trim();
  if(!path.isAbsolute(app)||/[\0\r\n]/.test(app)||!app.includes('/Devices/'+deviceId+'/data/Containers/Bundle/Application/'))throw new Error('simctl 未返回所选 App 的明确安装容器');
  const plist=path.join(app,'Info.plist'),before=await lstat(plist,{bigint:true});
  if(!before.isFile()||before.isSymbolicLink())throw new Error('安装包 Info.plist 不可确认');
  const info=JSON.parse((await exec('/usr/bin/plutil',['-convert','json','-o','-',plist],{timeout:10000,maxBuffer:4*1024*1024})).stdout),name=info.CFBundleExecutable;
  if(info.CFBundleIdentifier!==appId||typeof name!=='string'||!name||name==='.'||name==='..'||path.basename(name)!==name||/[\\\0]/.test(name))throw new Error('安装包身份或可执行文件不可确认');
  const executable=path.join(app,name),original=await lstat(executable,{bigint:true});if(!original.isFile()||original.isSymbolicLink())throw new Error('安装包可执行文件不是普通文件');
  const contentIdentity=options?.strong?await installedBundleContent(app):undefined;
  for(const [file,initial] of [[plist,before],[executable,original]] as const){const after=await lstat(file,{bigint:true});if(after.ino!==initial.ino||after.dev!==initial.dev||after.size!==initial.size||after.mtimeNs!==initial.mtimeNs||after.ctimeNs!==initial.ctimeNs)throw new Error('安装包在身份核对期间变化');}
  const current=(await exec('xcrun',['simctl','get_app_container',deviceId,appId,'app'],{timeout:15000,maxBuffer:16384})).stdout.trim();if(current!==app)throw new Error('Installed App container changed during verification');
  return{appId,versionCode:typeof info.CFBundleVersion==='string'&&info.CFBundleVersion?info.CFBundleVersion:null,versionName:typeof info.CFBundleShortVersionString==='string'&&info.CFBundleShortVersionString?info.CFBundleShortVersionString:null,...(contentIdentity?{contentIdentity}:{}),source:'ios-simctl-installed-bundle'};
}

export function iosSimulatorDisplay(text:string){
  const ports=text.split(/\nPort:\n/).filter(port=>/^\s*Class: Display\s*$/m.test(port)&&/^\s*Display class: 0\s*$/m.test(port));
  if(ports.length!==1)return null;
  const width=/^\s*Default width: ([1-9]\d*)\s*$/m.exec(ports[0]!)?.[1],height=/^\s*Default height: ([1-9]\d*)\s*$/m.exec(ports[0]!)?.[1];
  return width&&height?width+'x'+height:null;
}

/** System settings read from the selected simulator; failed reads stay unknown. */
export async function iosSimulatorRuntimeContext(deviceId:string){
  const read=async(args:string[])=>exec('xcrun',['simctl',...args],{timeout:10000,maxBuffer:4*1024*1024}).then(result=>result.stdout.trim()||null).catch(()=>null);
  const [list,display,locale,languages,theme,font]=await Promise.all([read(['list','--json']),read(['io',deviceId,'enumerate']),read(['spawn',deviceId,'defaults','read','NSGlobalDomain','AppleLocale']),read(['spawn',deviceId,'defaults','read','NSGlobalDomain','AppleLanguages']),read(['ui',deviceId,'appearance']),read(['ui',deviceId,'content_size'])]);
  let runtime:any,device:any;if(list){const all=JSON.parse(list);for(const [key,devices] of Object.entries(all.devices??{})){const selected=(devices as any[]).find(item=>item.udid===deviceId&&item.state==='Booted');if(selected){device=selected;runtime=all.runtimes?.find((item:any)=>item.identifier===key);break;}}}
  return{os:runtime?.version&&runtime?.buildversion?runtime.version+' ('+runtime.buildversion+')':null,model:device?.deviceTypeIdentifier??null,display:display?iosSimulatorDisplay(display):null,locale,languages,theme,font};
}

/** Simulator-only media capture; all UI control goes through IosDriver/WDA. */
export async function startIosSimulatorCapture(deviceId:string,store:CaptureSink,runId:string,ownership?:DeviceOwnership){
  const relative=`artifacts/${runId}/${id('recording')}.mp4`,local=store.file(relative);
  await mkdir(path.dirname(local),{recursive:true,mode:0o700});
  const owned=await OwnedNativeProcess.start('xcrun',['simctl','io',deviceId,'recordVideo','--codec=h264','--force',local],{stdio:['ignore','ignore','pipe']},ownership,'simulator_video');
  const video=owned.child;
  let error='';video.on('error',e=>{error=e.message});video.stderr?.on('data',chunk=>{error=(error+chunk.toString()).slice(-1000);});
  try{await store.event(runId,'capture_started',{source:'simctl',recordingLimitSeconds:null});}
  catch(cause){await owned.stop();throw cause;}
  return async()=>{
    await owned.stop('SIGINT',5000);
    try{const size=(await stat(local)).size;if(size<32)throw new Error('empty recording');await store.event(runId,'video_coverage',{path:relative,bytes:size});return[relative];}
    catch(cause){await store.event(runId,'capture_warning',{message:error||String(cause),evidenceMissing:'video'});return[];}
  };
}
