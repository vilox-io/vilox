import {createReadStream} from 'node:fs';
import {access,readdir,stat,copyFile,mkdir} from 'node:fs/promises';
import {createHash} from 'node:crypto';
import path from 'node:path';import os from 'node:os';
import {constants} from 'node:fs';
import {Store} from './store.js';
import {adbPath,runCommand,DeviceLock,driverFor} from './devices.js';
import {requireBilibili} from './bilibili-workspace.js';
import type {Device,Project} from './contracts.js';
export interface AppBuild {id:string;projectId:string;appId:string;versionCode:string;versionName:string;name:string;hash:string;path:string;createdAt:string;}
async function hashFile(file:string){const hash=createHash('sha256');for await(const chunk of createReadStream(file))hash.update(chunk);return hash.digest('hex');}
async function manifestTool(){
 const sdkRoots=[process.env.ANDROID_HOME,process.env.ANDROID_SDK_ROOT,path.join(os.homedir(),'Android/sdk'),path.join(os.homedir(),'Library/Android/sdk')].filter((v):v is string=>!!v);
 for(const root of sdkRoots){let versions:string[]=[];try{versions=await readdir(path.join(root,'build-tools'));}catch{continue;}
  for(const version of versions.sort((a,b)=>b.localeCompare(a,undefined,{numeric:true}))){const file=path.join(root,'build-tools',version,'aapt2');try{await access(file);return file}catch{}}
 }throw Error('未找到 Android SDK 的 aapt2，无法核对 APK 身份');
}
export function parseApkManifest(text:string){const match=/^package: name='([^']+)' versionCode='([^']+)' versionName='([^']*)'/m.exec(text);if(!match)throw Error('APK 未提供可识别的包与版本身份');return{appId:match[1]!,versionCode:match[2]!,versionName:match[3]!};}
export async function importAppBuild(store:Store,projectId:string,file:string){
 const project=requireBilibili(await store.get<Project>('projects',projectId));
 if(project.platform!=='android'||!path.isAbsolute(file)||path.extname(file).toLowerCase()!=='.apk')throw Error('请选择本机 Android APK');
 const info=await stat(file);if(!info.isFile()||info.size>2*1024*1024*1024)throw Error('APK 文件无效或超过 2 GB');
 const hash=await hashFile(file),key='apk_'+hash;
 const folder=store.file('builds');await mkdir(folder,{recursive:true,mode:0o700});const target=path.join(folder,key+'.apk');
 try{await copyFile(file,target,constants.COPYFILE_EXCL);}catch(e:any){if(e.code!=='EEXIST')throw e;}
 if(await hashFile(target)!==hash)throw Error('复制后的 APK 内容不一致');
 const identity=parseApkManifest((await runCommand(await manifestTool(),['dump','badging',target],30000)).toString());
 if(identity.appId!==project.appId)throw Error('所选 APK 不属于当前哔哩哔哩客户端');
 const build:AppBuild={id:key,projectId, ...identity,name:path.basename(file),hash,path:target,createdAt:new Date().toISOString()};
 const id=key+'_'+projectId;build.id=id;try{await store.put('app-builds',id,build,true);}catch(e:any){if(e.code!=='EEXIST')throw e;return store.get<AppBuild>('app-builds',id);}return build;
}
export async function installAppBuild(store:Store,buildId:string,projectId:string,device:Device){
 const project=requireBilibili(await store.get<Project>('projects',projectId)),build=await store.get<AppBuild>('app-builds',buildId);
 if(project.platform!=='android'||device.platform!=='android'||build.projectId!==projectId||build.appId!==project.appId)throw Error('测试包与设备或客户端身份不一致');
 if(!build.path.startsWith(store.file('builds')+path.sep)||await hashFile(build.path)!==build.hash)throw Error('测试包内容或存储位置已变化');
 const lock=new DeviceLock();await lock.acquire(store,device.id);
 const driver=driverFor(device);
 try{
  const output=(await runCommand(await adbPath(),['-s',device.id,'install','-r','-d','-t',build.path],180000)).toString();
  if(!/(^|\n)Success\s*($|\n)/.test(output))throw Error('测试包安装未成功：'+output.slice(-600));
  const actual=await driver.appIdentity?.(project.appId);
  if(String(actual?.versionCode??'')!==build.versionCode)throw Error('安装后版本回读与所选 APK 不一致');
  return{buildId,deviceId:device.id,actual,clearedData:false};
 }finally{try{await driver.close?.();}finally{await lock.release();}}
}
