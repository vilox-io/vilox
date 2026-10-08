import {readFile} from 'node:fs/promises';import path from 'node:path';
import {helperApk} from './native-assets.js';
import {bytesHash,Store} from './store.js';import {AndroidDriver,DeviceLock,AndroidTreeReader} from '@vela/device/integration';import type {Device} from '@vela/wright';
import {SUPPORTED_COLLECTOR_REVISION} from '@vela/device/integration';
export async function helperArtifact(){
 const apk=helperApk();
 const manifest=JSON.parse(await readFile(path.join(path.dirname(apk),'vela-helper.json'),'utf8'));
 const bytes=await readFile(apk);
 if(manifest.package!=='dev.vela.helper'||manifest.protocol!==1||manifest.collectorRevision!==SUPPORTED_COLLECTOR_REVISION||bytesHash(bytes)!==manifest.sha256)throw new Error('手机助手文件校验失败，请重新构建或安装 Vela');
 return{apk,package:manifest.package,version:manifest.version,sha256:manifest.sha256,bytes:bytes.length,signing:manifest.signing,collectorRevision:manifest.collectorRevision};
}
async function inspectHelper(device:Device,driver:AndroidDriver,artifact:Awaited<ReturnType<typeof helperArtifact>>){
 const user=(await driver.shell(['am','get-current-user'])).toString().trim();
 if(!/^(0|[1-9]\d{0,8})$/.test(user))throw Error('无法确认助手所属的当前 Android 用户');
 const packages=(await driver.shell(['pm','list','packages','--user',user,artifact.package])).toString().trim().split('\n');
 const present=packages.includes('package:'+artifact.package);
 const packagePaths=present?(await driver.shell(['pm','path','--user',user,artifact.package])).toString().trim().split('\n'):[];
 const installed=packagePaths.find(p=>p.endsWith('/base.apk'))?.replace(/^package:/,'');
 if(!installed)return{...artifact,installed:false,current:false,accessibilityEnabled:false,ready:false,health:undefined,healthError:undefined,systemFrozen:undefined,systemFreezeError:undefined,instructions:'此设备尚未安装 Vela 助手。'};
 if(!/^\/data\/app\/[A-Za-z0-9_=+~.\/-]+\.apk$/.test(installed))throw Error('无法核对已安装助手的文件路径');
 const hash=(await driver.shell(['sha256sum',installed])).toString().trim().split(/\s+/)[0],current=hash===artifact.sha256;
 const enabled=(await driver.shell(['settings','get','secure','enabled_accessibility_services'])).toString().split(':').map(s=>s.trim()).some(s=>['dev.vela.helper/.TreeService','dev.vela.helper/dev.vela.helper.TreeService'].includes(s));
 let systemFrozen:boolean|undefined,systemFreezeError:string|undefined;
 try{systemFrozen=/this package: dev\.vela\.helper has been frozen/.test((await driver.shell(['dumpsys','activity','service','dev.vela.helper/.TreeService'],3000)).toString());}catch(error){systemFreezeError=error instanceof Error?error.message:String(error);}
 const reader=new AndroidTreeReader(driver,device.id);
 let health:Awaited<ReturnType<AndroidTreeReader['health']>>|undefined,healthError:string|undefined;
 try{if(systemFrozen)healthError='手机系统已冻结 Vela 助手，请允许其后台运行后重新检查';else if(enabled)health=await reader.health();}catch(error){healthError=error instanceof Error?error.message:String(error);}finally{await reader.close();}
 const ready=current&&enabled&&health!==undefined&&!health.busy&&health.collectorRevision===artifact.collectorRevision;
 return{...artifact,installed:true,current,installedHash:hash,accessibilityEnabled:enabled,ready,health,healthError,systemFrozen,systemFreezeError,instructions:systemFrozen?'手机系统已冻结 Vela Device Helper；请在应用电池设置允许后台运行，恢复后重新检查。无需重装或重开无障碍。':!current?'手机助手版本与当前 App 不一致，需要更新。':ready?'已核验安装版本、服务连接和采集器状态，可以开始验证。':enabled?'版本正确，但采集器尚未就绪；请查看健康状态，不需要重复安装。':'请由设备持有人在系统无障碍设置中开启 Vela Device Helper；安装不等于已经授权。'};
}
export async function helperStatus(device:Device){
 if(device.platform!=='android')throw Error('此手机助手仅支持 Android');
 const driver=new AndroidDriver(device);
 try{return await inspectHelper(device,driver,await helperArtifact());}finally{await driver.close();}
}
export async function installHelper(device:Device,store:Store){
 if(device.platform!=='android')throw new Error('此手机助手仅支持 Android');
 const artifact=await helperArtifact(),driver=new AndroidDriver(device),lock=new DeviceLock();
 await lock.acquire(store,device.id);
 try{
  const existing=await inspectHelper(device,driver,artifact);
  if(existing.current)return{...existing,updated:false};
  const output=(await driver.adb(['install','--no-incremental','-r',artifact.apk],120000)).toString();
  if(!output.includes('Success'))throw new Error('手机助手未安装成功');
  const result=await inspectHelper(device,driver,artifact);
  if(!result.current)throw Error('手机仍不是本次助手版本，未声明安装完成');
  if(!result.accessibilityEnabled)await driver.shell(['am','start','-n','dev.vela.helper/.MainActivity']);
  return{...result,updated:true};
 }finally{
  // The machine-wide lease must be released even when driver cleanup fails;
  // chaining them let one close error leave the device locked to this process.
  const cleanup:unknown[]=[];
  try{await driver.close();}catch(error){cleanup.push(error);}
  try{await lock.release();}catch(error){cleanup.push(error);}
  if(cleanup.length)throw cleanup.length===1?cleanup[0]:new AggregateError(cleanup,'Device helper install cleanup failed');
 }
}
