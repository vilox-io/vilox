import {verifyIosConnection} from './platform-connections.js';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdtemp,writeFile,readFile,rm,stat,realpath,readdir,lstat} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {z} from 'zod';
import type {Device} from './contracts.js';
import {requireAndroidTransport,type Driver} from './driver.js';
import {ActionRejectedError,UnknownActionOutcomeError,UnsupportedDeviceOperation} from './errors.js';
import {hdc, harmonyShell} from './harmony-transport.js';

const exec=promisify(execFile);
const AppId=z.string().regex(/^[A-Za-z0-9_][A-Za-z0-9_.-]*$/);
export const ApplicationRequestSchema=z.discriminatedUnion('operation',[
 z.object({operation:z.literal('apps.list'),deviceId:z.string().min(1)}).strict(),
 z.object({operation:z.literal('apps.foreground'),deviceId:z.string().min(1)}).strict(),
 z.object({operation:z.literal('apps.info'),deviceId:z.string().min(1),appId:AppId,strong:z.boolean().default(false)}).strict(),
 z.object({operation:z.literal('apps.launch'),deviceId:z.string().min(1),appId:AppId,restart:z.boolean().default(false)}).strict(),
 z.object({operation:z.literal('apps.terminate'),deviceId:z.string().min(1),appId:AppId}).strict(),
 z.object({operation:z.literal('apps.install'),deviceId:z.string().min(1),path:z.string().min(1),splits:z.array(z.string().min(1)).max(127).default([])}).strict(),
 z.object({operation:z.literal('apps.uninstall'),deviceId:z.string().min(1),appId:AppId}).strict(),
]);
export type ApplicationRequest=z.infer<typeof ApplicationRequestSchema>;
export {UnsupportedDeviceOperation} from './errors.js';

export interface InstalledApplication {appId:string;name?:string;version?:string;path?:string}

export function parseHarmonyApplications(output:string):InstalledApplication[]{
 const apps=new Set<string>();let header=false;
 for(const raw of output.split(/\r?\n/)){const line=raw.trim();if(!line)continue;if(/^ID:\s*\d+:$/.test(line)){header=true;continue;}if(!header||!line.includes('.')||!AppId.safeParse(line).success)throw new ActionRejectedError('Harmony App inventory was not a complete BundleManager response');apps.add(line);}
 if(!header)throw new ActionRejectedError('Harmony App inventory header is unavailable');
 return [...apps].map(appId=>({appId}));
}

async function mutation<T>(work:()=>Promise<T>):Promise<T>{try{return await work();}catch(error){if(error instanceof ActionRejectedError)throw error;throw new UnknownActionOutcomeError(error instanceof Error?error.message:String(error),{cause:error});}}

export async function appleJson(args:string[]){
 const directory=await mkdtemp(path.join(os.tmpdir(),'vilox-coredevice-')),output=path.join(directory,'result.json');
 try{await exec('xcrun',['devicectl',...args,'--json-output',output],{timeout:120000,maxBuffer:1024*1024});const result=JSON.parse(await readFile(output,'utf8'));if(result.info?.outcome!=='success')throw new Error('CoreDevice did not confirm operation success');return result.result;}
 finally{await rm(directory,{recursive:true,force:true});}
}

/** Explicit data reset, separate from installation. A physical iPhone or Harmony App is not guessed. */
export async function resetSelectedAppData(device:Device,driver:Driver,appId:string,confirmAppId:string){
 AppId.parse(appId);if(confirmAppId!==appId)throw new ActionRejectedError('App data reset requires an exact confirmAppId');
 if(device.platform==='harmony'||device.platform==='ios'&&device.kind==='physical')throw new UnsupportedDeviceOperation('This backend has no verified selected-App data reset contract');
 if(!(await installedApplications(device,driver)).some(app=>app.appId===appId))throw new ActionRejectedError('Selected App is not installed');
 if(device.platform==='android'){
  const native=requireAndroidTransport(driver),user=(await native.shell(['am','get-current-user'])).toString().trim();if(!/^\d+$/.test(user))throw new ActionRejectedError('Current Android user is unavailable');
  return mutation(async()=>{await native.shell(['am','force-stop','--user',user,appId]);const receipt=(await native.shell(['pm','clear','--user',user,appId])).toString().trim();if(receipt!=='Success')throw new Error('PackageManager did not confirm the selected data reset');return{appId,user:Number(user),reset:true,method:'android-package-manager-clear',receipt:'native-selected-app-data-clear-acknowledged'};});
 }
 const container=(await exec('xcrun',['simctl','get_app_container',device.id,appId,'data'],{timeout:10000})).stdout.trim(),root=await realpath(container),devicesRoot=await realpath(path.join(os.homedir(),'Library/Developer/CoreSimulator/Devices'));
 if(container!==root||!(await lstat(root)).isDirectory()||!root.startsWith(path.join(devicesRoot,device.id,'data/Containers/Data/Application')+path.sep)||root.slice(path.join(devicesRoot,device.id,'data/Containers/Data/Application').length+1).includes(path.sep))throw new ActionRejectedError('Simulator App data container ownership is unavailable');
 return mutation(async()=>{
  if(!driver.terminate)throw new ActionRejectedError('App termination is unavailable; no data reset dispatched');
  await driver.terminate(appId);
  const current=(await exec('xcrun',['simctl','get_app_container',device.id,appId,'data'],{timeout:10000})).stdout.trim();if(current!==root)throw new Error('Simulator App container changed before reset');
  const metadata='.com.apple.mobile_container_manager.metadata.plist';for(const entry of await readdir(root))if(entry!==metadata)await rm(path.join(root,entry),{recursive:true,force:true});
  if((await readdir(root)).some(entry=>entry!==metadata))throw new Error('Simulator App data reset is incomplete');
  return{appId,reset:true,method:'simctl-selected-data-container',receipt:'native-container-identity-and-empty-readback'};
 });
}
export async function installedApplications(device:Device,driver:Driver):Promise<InstalledApplication[]>{
 if(device.platform==='android'){const lines=(await requireAndroidTransport(driver).shell(['pm','list','packages'])).toString().split(/\r?\n/).map(line=>line.trim()).filter(Boolean);if(!lines.length||lines.some(line=>!line.startsWith('package:')))throw new ActionRejectedError('Android App inventory is empty or unavailable');return lines.map(line=>({appId:AppId.parse(line.slice(8).trim())}));}
 if(device.platform==='harmony')return parseHarmonyApplications(await harmonyShell(device.id,['bm','dump','-a'],undefined,device.connection));
 if(device.kind==='physical'){
  const result=await appleJson(['device','info','apps','--device',device.id]);if(!Array.isArray(result.apps))throw new Error('CoreDevice app inventory is unavailable');
  return result.apps.map((app:any)=>({appId:AppId.parse(app.bundleIdentifier??app.applicationIdentifier),name:app.name,version:app.version,path:app.url}));
 }
 const listed=await exec('xcrun',['simctl','listapps',device.id],{timeout:15000,maxBuffer:8*1024*1024});
 const directory=await mkdtemp(path.join(os.tmpdir(),'vilox-sim-apps-')),file=path.join(directory,'apps.plist');
 try{await writeFile(file,listed.stdout,{mode:0o600});const converted=await exec('plutil',['-convert','json','-o','-',file],{timeout:10000,maxBuffer:8*1024*1024});return Object.entries(JSON.parse(converted.stdout)).map(([id,value])=>{const app=value as any;return{appId:AppId.parse(id),name:app.CFBundleDisplayName??app.CFBundleName,version:app.CFBundleShortVersionString,path:app.Path??app.Bundle};});}
 finally{await rm(directory,{recursive:true,force:true});}
}

/** Caller holds the device lease. A native receipt is not a test verdict. */
export async function applicationOperation(device:Device,driver:Driver,raw:ApplicationRequest){
 const request=ApplicationRequestSchema.parse(raw);
 if(request.deviceId!==device.id)throw new Error('Application operation device identity differs');
 if(device.platform==='ios'&&device.kind==='physical'&&device.connection)await verifyIosConnection(device.connection);
 if(request.operation==='apps.list')return{applications:(await installedApplications(device,driver)).sort((a,b)=>a.appId.localeCompare(b.appId))};
 if(request.operation==='apps.foreground'){if(!driver.foreground)throw new UnsupportedDeviceOperation('Foreground identity is unavailable');return driver.foreground();}
 if(request.operation==='apps.info'){if(!driver.appIdentity)throw new UnsupportedDeviceOperation('Installed App identity is unavailable');return driver.appIdentity(request.appId,{strong:request.strong});}
 if(request.operation==='apps.launch')return mutation(async()=>{await driver.launch(request.appId,request.restart);const observed=await driver.observe({screenshot:false,tree:false});if(observed.appId!==request.appId)throw new Error('Requested App was not confirmed foreground');return{appId:request.appId,foreground:true};});
 if(device.platform==='ios'&&device.kind==='physical'&&request.operation==='apps.terminate'&&driver.terminate)return mutation(async()=>{await driver.terminate!(request.appId);return{appId:request.appId,receipt:'native-termination-acknowledged'};});
 if(device.platform==='ios'&&device.kind==='physical'&&request.operation==='apps.terminate')throw new UnsupportedDeviceOperation('Physical iOS termination requires WDA App control');
 if(request.operation==='apps.install'){
  if(request.splits.length&&device.platform!=='android')throw new UnsupportedDeviceOperation('Split APK installation is Android-only');
  const files=[request.path,...request.splits].map(file=>path.resolve(file));if(new Set(files).size!==files.length)throw new ActionRejectedError('Installation contains duplicate artifacts');
  for(const file of files){const info=await stat(file),extension=path.extname(file).toLowerCase(),expected=device.platform==='android'?'.apk':device.platform==='harmony'?'.hap':'.app';if(extension!==expected||(device.platform==='ios'?!info.isDirectory():!info.isFile()))throw new UnsupportedDeviceOperation(`This native installer requires ${expected}; provide an extracted, platform-compatible artifact`);}
 }
 return mutation(async()=>{
 if(device.platform==='android'){
  const native=requireAndroidTransport(driver);
  if(request.operation==='apps.terminate')await native.shell(['am','force-stop',request.appId]);
  else{const output=(await native.adb(request.operation==='apps.install'?[request.splits.length?'install-multiple':'install','--no-incremental','-r',...[request.path,...request.splits].map(file=>path.resolve(file))]:['uninstall',request.appId],120000)).toString();if(!/^Success\s*$/m.test(output))throw new Error('Android package manager did not confirm success');}
 }else if(device.platform==='harmony'){
  if(request.operation==='apps.terminate'){const receipt=await harmonyShell(device.id,['aa','force-stop',request.appId],undefined,device.connection);if(!/force stop process successfully/i.test(receipt))throw Error('Harmony did not acknowledge termination');}
  else{const output=await hdc(device.id,request.operation==='apps.install'?['install','-r',path.resolve(request.path)]:['uninstall',request.appId],120000,device.connection);if(!/(?:install|uninstall) bundle successfully/i.test(output))throw new Error('Harmony package manager did not confirm success');}
 }else if(device.kind==='simulator'){
  await exec('xcrun',['simctl',request.operation==='apps.install'?'install':request.operation==='apps.uninstall'?'uninstall':'terminate',device.id,request.operation==='apps.install'?path.resolve(request.path):request.appId],{timeout:120000,maxBuffer:1024*1024});
 }else{
  await appleJson(['device',request.operation==='apps.install'?'install':'uninstall','app','--device',device.id,request.operation==='apps.install'?path.resolve(request.path):request.appId]);
 }
 if(request.operation==='apps.terminate')return{appId:request.appId,receipt:'native-termination-acknowledged'};
 if(request.operation==='apps.install')return{artifacts:[request.path,...request.splits].map(file=>path.resolve(file)),receipt:'native-package-manager-acknowledged'};
 const installed=(await installedApplications(device,driver)).some(app=>app.appId===request.appId);if(installed)throw new Error('Uninstalled App remains in native inventory');
 return{appId:request.appId,installed:false,receipt:'native-acknowledgement-and-inventory-readback'};
 });
}
