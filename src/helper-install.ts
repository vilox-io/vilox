import {readFile} from 'node:fs/promises';import path from 'node:path';import {fileURLToPath} from 'node:url';
import {bytesHash,Store} from './store.js';import {AndroidDriver,DeviceLock} from './devices.js';import type {Device} from './contracts.js';
export async function helperArtifact(){
 const apk=process.env.MTEST_HELPER_APK??path.resolve(path.dirname(fileURLToPath(import.meta.url)),'../bin/mtest-helper.apk');
 const manifest=JSON.parse(await readFile(path.join(path.dirname(apk),'mtest-helper.json'),'utf8'));
 const bytes=await readFile(apk);
 if(manifest.package!=='dev.mtest.helper'||manifest.protocol!==1||bytesHash(bytes)!==manifest.sha256)throw new Error('手机助手文件校验失败，请重新构建或安装 MTest');
 return{apk,package:manifest.package,version:manifest.version,sha256:manifest.sha256,bytes:bytes.length,signing:manifest.signing};
}
export async function installHelper(device:Device,store:Store){
 if(device.platform!=='android')throw new Error('此手机助手仅支持 Android');
 const artifact=await helperArtifact(),driver=new AndroidDriver(device),lock=new DeviceLock();
 await lock.acquire(store,device.id);
 try{
  const output=(await driver.adb(['install','--no-incremental','-r',artifact.apk],120000)).toString();
  if(!output.includes('Success'))throw new Error('手机助手未安装成功');
  const packagePaths=(await driver.shell(['pm','path','dev.mtest.helper'])).toString().trim().split('\n');
  const installed=packagePaths.find(p=>p.endsWith('/base.apk'))?.replace(/^package:/,'');
  if(!installed||!/^\/data\/app\/[A-Za-z0-9_=+~.\/-]+\.apk$/.test(installed))throw new Error('无法核对已安装助手的文件路径');
  const hash=(await driver.shell(['sha256sum',installed])).toString().trim().split(/\s+/)[0];
  if(hash!==artifact.sha256)throw new Error('手机仍不是本次助手版本，未声明安装完成');
  const enabled=(await driver.shell(['settings','get','secure','enabled_accessibility_services'])).toString().split(':').map(s=>s.trim()).some(s=>['dev.mtest.helper/.TreeService','dev.mtest.helper/dev.mtest.helper.TreeService'].includes(s));
  if(!enabled)await driver.shell(['am','start','-n','dev.mtest.helper/.MainActivity']);
  return{...artifact,installed:true,accessibilityEnabled:enabled,instructions:enabled?'已核验安装版本，无障碍已开启，可以开始验证。':'手机上已打开 MTest 助手。请由设备持有人在系统无障碍设置中开启 MTest Device Helper；安装不等于已经授权。'};
 }finally{try{await driver.close();}finally{await lock.release();}}
}
