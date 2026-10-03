import {createReadStream} from 'node:fs';
import {access,readdir,stat,lstat,copyFile,mkdir,mkdtemp,cp,rm,rename} from 'node:fs/promises';
import {createHash} from 'node:crypto';
import path from 'node:path';import os from 'node:os';
import {constants} from 'node:fs';
import {Store,digest} from './store.js';
import {adbPath,runCommand,DeviceLock,driverFor} from './devices.js';
import type {Device,Project} from './contracts.js';
export interface AppBuild {id:string;projectId:string;appId:string;versionCode:string;versionName:string;name:string;hash:string;path:string;createdAt:string;platform?:'android'|'ios';format?:'apk'|'simulator-app';architectures?:string[];binarySha256?:string;}
async function hashFile(file:string){const hash=createHash('sha256');for await(const chunk of createReadStream(file))hash.update(chunk);return hash.digest('hex');}
async function manifestTool(){
 const sdkRoots=[process.env.ANDROID_HOME,process.env.ANDROID_SDK_ROOT,path.join(os.homedir(),'Android/sdk'),path.join(os.homedir(),'Library/Android/sdk')].filter((v):v is string=>!!v);
 for(const root of sdkRoots){let versions:string[]=[];try{versions=await readdir(path.join(root,'build-tools'));}catch{continue;}
  for(const version of versions.sort((a,b)=>b.localeCompare(a,undefined,{numeric:true}))){const file=path.join(root,'build-tools',version,'aapt2');try{await access(file);return file}catch{}}
 }throw Error('未找到 Android SDK 的 aapt2，无法核对 APK 身份');
}
export function parseApkManifest(text:string){const match=/^package: name='([^']+)' versionCode='([^']+)' versionName='([^']*)'/m.exec(text);if(!match)throw Error('APK 未提供可识别的包与版本身份');return{appId:match[1]!,versionCode:match[2]!,versionName:match[3]!};}
export function parseSimulatorAppManifest(value:any){
 const {CFBundleIdentifier:appId,CFBundleVersion:versionCode,CFBundleShortVersionString:versionName,CFBundleExecutable:executable,CFBundleSupportedPlatforms:platforms}=value??{};
 if(typeof appId!=='string'||!appId||typeof versionCode!=='string'||!versionCode||typeof versionName!=='string'||!versionName||typeof executable!=='string'||!executable||executable==='.'||executable==='..'||path.basename(executable)!==executable||/[\\\0]/.test(executable))throw Error('iOS App 缺少明确的包、版本或可执行文件身份');
 if(!Array.isArray(platforms)||platforms.length!==1||platforms[0]!=='iPhoneSimulator'||value.DTPlatformName&&value.DTPlatformName!=='iphonesimulator')throw Error('只接受 iOS Simulator .app，不接受真机 App、IPA 或 Catalyst 包');
 return{appId,versionCode,versionName,executable};
}
/** Fingerprint the complete standalone bundle, including empty directories and
 * permission bits. Links are refused; copying never dereferences a bundle link.
 * This detects changing inputs, not an atomic snapshot of another process. */
export async function simulatorAppHash(root:string){
 const hash=createHash('sha256');let total=0n;
 async function visit(relative:string){
  const file=path.join(root,relative),before=await lstat(file,{bigint:true});
  if(before.isSymbolicLink()||!before.isFile()&&!before.isDirectory())throw Error('Simulator App 必须是普通目录和文件，不能包含链接或特殊文件');
  hash.update(JSON.stringify([relative,before.isDirectory()?'directory':'file',String(before.mode&0o777n)]));
  if(before.isDirectory())for(const name of (await readdir(file)).sort())await visit(relative?relative+'/'+name:name);
  else{total+=before.size;if(total>2147483648n)throw Error('Simulator App 超过 2 GB');hash.update(String(before.size));hash.update(await hashFile(file));}
  const after=await lstat(file,{bigint:true});if(after.dev!==before.dev||after.ino!==before.ino||after.size!==before.size||after.mtimeNs!==before.mtimeNs||after.ctimeNs!==before.ctimeNs||after.mode!==before.mode)throw Error('Simulator App 在核对期间变化，请使用已完成的构建产物');
 }
 await visit('');return hash.digest('hex');
}
async function simulatorAppIdentity(root:string){
 const info=await lstat(path.join(root,'Info.plist'));if(!info.isFile()||info.isSymbolicLink())throw Error('Simulator App Info.plist 不是普通文件');
 const identity=parseSimulatorAppManifest(JSON.parse((await runCommand('/usr/bin/plutil',['-convert','json','-o','-',path.join(root,'Info.plist')],10000)).toString())),file=path.join(root,identity.executable),executable=await lstat(file);
 if(!executable.isFile()||executable.isSymbolicLink()||(executable.mode&0o111)===0)throw Error('Simulator App 可执行文件不可确认');
 const architectures=(await runCommand('/usr/bin/lipo',['-archs',file],10000)).toString().trim().split(/\s+/);
 if(!architectures.length||architectures.some(arch=>!['arm64','x86_64'].includes(arch)))throw Error('可执行文件不是已核验的 iOS Simulator Mach-O');
 for(const arch of architectures){const platforms=[...(await runCommand('xcrun',['vtool','-arch',arch,'-show-build',file],10000)).toString().matchAll(/^\s*platform\s+(\S+)\s*$/gm)].map(match=>match[1]);if(platforms.length!==1||platforms[0]!=='IOSSIMULATOR')throw Error('可执行文件不是已核验的 iOS Simulator Mach-O');}
 return{...identity,architectures};
}
async function importSimulatorApp(store:Store,project:Project,file:string){
 if(process.platform!=='darwin'||!path.isAbsolute(file)||path.extname(file).toLowerCase()!=='.app'||!(await lstat(file)).isDirectory())throw Error('请选择本机 iOS Simulator .app 目录');
 const hash=await simulatorAppHash(file),identity=await simulatorAppIdentity(file);if(identity.appId!==project.appId)throw Error('所选 App 不属于当前哔哩哔哩客户端');
 const folder=store.file('builds'),key='ios_app_'+hash,target=path.join(folder,key+'.app');await mkdir(folder,{recursive:true,mode:0o700});
 let exists=false;try{await lstat(target);exists=true;}catch(error:any){if(error.code!=='ENOENT')throw error;}
 if(!exists){
  const temporary=await mkdtemp(path.join(folder,'.ios-app-'));
  try{const staged=path.join(temporary,'bundle.app');await cp(file,staged,{recursive:true,dereference:false,errorOnExist:true,force:false});if(await simulatorAppHash(staged)!==hash||await simulatorAppHash(file)!==hash)throw Error('复制后的 Simulator App 内容不一致');
   try{await rename(staged,target);}catch(error:any){if(!['EEXIST','ENOTEMPTY'].includes(error.code))throw error;}
  }finally{await rm(temporary,{recursive:true,force:true});}
 }
 if(await simulatorAppHash(target)!==hash)throw Error('已暂存的 Simulator App 内容不一致');const copied=await simulatorAppIdentity(target);if(JSON.stringify(copied)!==JSON.stringify(identity))throw Error('暂存后 App 构建身份变化');
 const build:AppBuild={id:key+'_'+project.id,projectId:project.id,appId:identity.appId,versionCode:identity.versionCode,versionName:identity.versionName,name:path.basename(file),hash,path:target,platform:'ios',format:'simulator-app',architectures:identity.architectures,binarySha256:await hashFile(path.join(target,identity.executable)),createdAt:new Date().toISOString()};
 try{await store.put('app-builds',build.id,build,true);}catch(error:any){if(error.code!=='EEXIST')throw error;return store.get<AppBuild>('app-builds',build.id);}return build;
}
export async function importAppBuild(store:Store,projectId:string,file:string){
 const project=await store.get<Project>('projects',projectId);
 if(project.platform==='ios')return importSimulatorApp(store,project,file);
 if(project.platform!=='android'||!path.isAbsolute(file)||path.extname(file).toLowerCase()!=='.apk')throw Error('请选择本机 Android APK');
 const info=await stat(file);if(!info.isFile()||info.size>2*1024*1024*1024)throw Error('APK 文件无效或超过 2 GB');
 const hash=await hashFile(file),key='apk_'+hash;
 const folder=store.file('builds');await mkdir(folder,{recursive:true,mode:0o700});const target=path.join(folder,key+'.apk');
 try{await copyFile(file,target,constants.COPYFILE_EXCL);}catch(e:any){if(e.code!=='EEXIST')throw e;}
 if(await hashFile(target)!==hash)throw Error('复制后的 APK 内容不一致');
 const identity=parseApkManifest((await runCommand(await manifestTool(),['dump','badging',target],30000)).toString());
 if(identity.appId!==project.appId)throw Error('所选 APK 不属于当前哔哩哔哩客户端');
 const build:AppBuild={id:key,projectId,...identity,name:path.basename(file),hash,path:target,platform:'android',format:'apk',binarySha256:hash,createdAt:new Date().toISOString()};
 const id=key+'_'+projectId;build.id=id;try{await store.put('app-builds',id,build,true);}catch(e:any){if(e.code!=='EEXIST')throw e;return store.get<AppBuild>('app-builds',id);}return build;
}
/** Only an explicit, receipt-bound home migration can relocate immutable imported storage. */
export async function importedStoragePath(store:Store,receipt:AppBuild,expected:string){
 if(receipt.path===expected)return expected;
 let relocation:{version:number;from:string;to:string;receipts:Record<string,string>};
 try{relocation=await store.get('runtime','home-relocation');}catch(error:any){if(error.code==='ENOENT')throw Error('Imported App receipt storage identity mismatch');throw error;}
 if(relocation.version!==1||!path.isAbsolute(relocation.from)||path.resolve(relocation.to)!==path.resolve(store.root)||receipt.path!==path.join(relocation.from,'builds',path.basename(expected))||relocation.receipts[receipt.id]!==digest(receipt))throw Error('Imported App receipt relocation does not match the preserved original');
 return expected;
}
/** Resolve the original imported receipt and revalidate its staged content and manifest.
 * Receipt identity alone (or a caller's expected hash) never authorizes execution. */
export async function validatedAppBuild(store:Store,buildId:string,project:Project){
 const receipt=await store.get<AppBuild>('app-builds',buildId),build={...receipt},platform=build.platform??'android';
 if(build.id!==buildId||build.projectId!==project.id||build.appId!==project.appId||platform!==project.platform||!/^([a-f0-9]{64})$/.test(build.hash)||typeof build.versionCode!=='string'||!build.versionCode||typeof build.versionName!=='string')throw Error('Imported App receipt project/app/platform/version mismatch');
 const key=(platform==='ios'?'ios_app_':'apk_')+build.hash;
 const expectedPath=store.file('builds',key+(platform==='ios'?'.app':'.apk'));
 if(buildId!==key+'_'+project.id)throw Error('Imported App receipt storage identity mismatch');
 build.path=await importedStoragePath(store,receipt,expectedPath);
 let binarySha256:string;
 if(platform==='ios'){
  if(build.format!=='simulator-app'||await simulatorAppHash(build.path)!==build.hash)throw Error('测试包内容与导入回执不一致');
  const identity=await simulatorAppIdentity(build.path);
  if(identity.appId!==build.appId||identity.versionCode!==build.versionCode||identity.versionName!==build.versionName||digest(identity.architectures)!==digest(build.architectures??[]))throw Error('Imported App manifest differs from original receipt');
  binarySha256=await hashFile(path.join(build.path,identity.executable));
  if(await simulatorAppHash(build.path)!==build.hash)throw Error('Imported App content changed during validation');
 }else if(platform==='android'){
  if(build.format!==undefined&&build.format!=='apk')throw Error('Imported APK receipt format mismatch');
  const before=await lstat(build.path,{bigint:true});
  if(!before.isFile()||before.isSymbolicLink()||before.size>2147483648n||await hashFile(build.path)!==build.hash)throw Error('测试包内容与导入回执不一致');
  const identity=parseApkManifest((await runCommand(await manifestTool(),['dump','badging',build.path],30000)).toString());
  if(identity.appId!==build.appId||identity.versionCode!==build.versionCode||identity.versionName!==build.versionName)throw Error('Imported APK manifest differs from original receipt');
  const after=await lstat(build.path,{bigint:true});
  if(before.dev!==after.dev||before.ino!==after.ino||before.mtimeNs!==after.mtimeNs||before.ctimeNs!==after.ctimeNs||before.size!==after.size||await hashFile(build.path)!==build.hash)throw Error('Imported APK changed during validation');
  binarySha256=build.hash;
 }else throw Error('Unsupported selected App build platform');
 if(build.binarySha256!==undefined&&build.binarySha256!==binarySha256)throw Error('Imported binary differs from original receipt');
 return{build,platform,binarySha256,receiptHash:digest(receipt)};
}
export async function installAppBuild(store:Store,buildId:string,projectId:string,device:Device){
 const project=await store.get<Project>('projects',projectId),{build,binarySha256}=await validatedAppBuild(store,buildId,project);
 if(project.platform==='ios'){
  if(device.platform!=='ios'||device.kind!=='simulator'||build.projectId!==projectId||build.appId!==project.appId||build.platform!=='ios'||build.format!=='simulator-app')throw Error('iOS 测试包与明确的模拟器或客户端身份不一致');
  if(path.dirname(build.path)!==store.file('builds')||await simulatorAppHash(build.path)!==build.hash)throw Error('测试包内容或存储位置已变化');const identity=await simulatorAppIdentity(build.path);
  if(identity.appId!==build.appId||identity.versionCode!==build.versionCode||identity.versionName!==build.versionName||JSON.stringify(identity.architectures)!==JSON.stringify(build.architectures))throw Error('iOS 测试包身份与导入回执不一致');
  const lock=new DeviceLock();await lock.acquire(store,device.id);const driver=driverFor(device);
  try{
   const listed=JSON.parse((await runCommand('xcrun',['simctl','list','devices','booted','--json'],10000)).toString());if(!Object.values(listed.devices??{}).flat().some((value:any)=>value.udid===device.id&&value.state==='Booted'))throw Error('所选 iOS 模拟器未启动');
   const architectures=(await runCommand('xcrun',['simctl','getenv',device.id,'SIMULATOR_ARCHS'],10000)).toString().trim().split(/\s+/);if(architectures.some(arch=>!['arm64','x86_64'].includes(arch))||!architectures.some(arch=>identity.architectures.includes(arch)))throw Error('Simulator App 架构与所选模拟器不匹配');
   await runCommand('xcrun',['simctl','install',device.id,build.path],180000);
   const actual=await driver.appIdentity?.(project.appId,{strong:true}),expected={appId:build.appId,versionCode:build.versionCode,versionName:build.versionName,executableSha256:binarySha256};if(actual?.appId!==expected.appId||String(actual?.versionCode??'')!==expected.versionCode||String(actual?.versionName??'')!==expected.versionName||actual.executableSha256!==expected.executableSha256)throw Error('安装后 iOS 包、版本或可执行文件回读不一致：'+JSON.stringify({expected,actual}));
   return{buildId,deviceId:device.id,actual,clearedData:false};
  }finally{try{await driver.close?.();}finally{await lock.release();}}
 }
 if(project.platform!=='android'||device.platform!=='android'||build.projectId!==projectId||build.appId!==project.appId)throw Error('测试包与设备或客户端身份不一致');
 if(!build.path.startsWith(store.file('builds')+path.sep)||await hashFile(build.path)!==build.hash)throw Error('测试包内容或存储位置已变化');
 const lock=new DeviceLock();await lock.acquire(store,device.id);
 const driver=driverFor(device);
 try{
  const output=(await runCommand(await adbPath(),['-s',device.id,'install','-r','-d','-t',build.path],180000)).toString();
  if(!/(^|\n)Success\s*($|\n)/.test(output))throw Error('测试包安装未成功：'+output.slice(-600));
  const actual=await driver.appIdentity?.(project.appId,{strong:true});
  if(actual?.appId!==build.appId||String(actual?.versionCode??'')!==build.versionCode||String(actual?.versionName??'')!==build.versionName||actual.apkSha256!==binarySha256)throw Error('安装后 APK 字节或身份回读与导入回执不一致');
  return{buildId,deviceId:device.id,actual,clearedData:false};
 }finally{try{await driver.close?.();}finally{await lock.release();}}
}
