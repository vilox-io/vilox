import {hdcPath} from './harmony-transport.js';
import {readFile,access} from 'node:fs/promises';
import {createHash} from 'node:crypto';
import path from 'node:path';
import {nativeAsset} from './native-assets.js';
import {adbPath,runCommand} from './index.js';
import {DeviceLock} from './lease.js';

export async function androidHelperAsset(){
 const apk=nativeAsset('mtest-helper.apk');
 const manifest=JSON.parse(await readFile(nativeAsset('mtest-helper.json'),'utf8'));
 const bytes=await readFile(apk);
 if(manifest.package!=='dev.mtest.helper'||manifest.protocol!==1||!Number.isSafeInteger(manifest.collectorRevision)||manifest.bytes!==bytes.length||manifest.sha256!==createHash('sha256').update(bytes).digest('hex'))throw Error('Android helper manifest or checksum mismatch');
 return{apk,packageName:manifest.package as string,collectorRevision:manifest.collectorRevision as number,sha256:manifest.sha256 as string};
}

/** Host-only inspection. It never enables permissions or sends operations to a phone. */
export async function deviceDoctor(platform:'android'|'ios'|'harmony',kind:'simulator'|'physical'='simulator'){
 const checks:Array<{name:string;status:'ready'|'missing'|'not_implemented';detail:string}>=[];
 if(platform==='harmony'){
  try{await runCommand(await hdcPath(),['-v']);checks.push({name:'hdc',status:'ready',detail:'Host HDC is available; device UiTest readiness requires a session probe'});}catch(error){checks.push({name:'hdc',status:'missing',detail:String(error)});}
  return{platform,ready:checks.every(c=>c.status==='ready'),scope:'host prerequisites only; not device acceptance',checks};
 }
 const tools=platform==='android'?[[await adbPath(),['version']]] as const:[['xcodebuild',['-version']],['xcrun',['--version']],...(kind==='physical'?[['iproxy',['--version']] as const]:[])] as const;
 for(const [file,args] of tools){try{await runCommand(file,[...args],10000);checks.push({name:path.basename(file),status:'ready',detail:'Host tool available'});}catch(error){checks.push({name:path.basename(file),status:'missing',detail:String(error)});}}
 try{
  if(platform==='android'){const asset=await androidHelperAsset();checks.push({name:'helper',status:'ready',detail:`Verified collector ${asset.collectorRevision}; sha256 ${asset.sha256}`});}
  else{const root=process.env.MTEST_IOS_WDA_ROOT??nativeAsset('ios-wda'),base=path.join(root,kind);const manifest=JSON.parse(await readFile(path.join(base,'manifest.json'),'utf8'));await access(path.join(base,'Products',manifest.xctestrun));checks.push({name:'runner',status:'ready',detail:'Build products exist; device signing, trust and runtime readiness are not checked'});}
 }catch(error){checks.push({name:'native-assets',status:'missing',detail:String(error)});}
 return{platform,ready:checks.every(c=>c.status==='ready'),scope:'host prerequisites only; not device acceptance',checks};
}

/** Explicit installation only. Shares the same device lease as all runtime sessions. */
export async function prepareAndroidDevice(root:string,deviceId:string){
 if(!deviceId.trim()||deviceId.startsWith('-'))throw Error('An explicit Android device serial is required');
 const asset=await androidHelperAsset(),adb=await adbPath(),lock=new DeviceLock();
 await lock.acquire({file:(...parts)=>path.join(root,...parts)},deviceId);
 try{
  const installed=(await runCommand(adb,['-s',deviceId,'install','-r',asset.apk],120000)).toString();
  if(!/\bSuccess\b/.test(installed))throw Error('Helper installation did not report success: '+installed);
  const enabled=(await runCommand(adb,['-s',deviceId,'shell','settings','get','secure','enabled_accessibility_services'],5000)).toString().trim().split(':');
  const accessible=enabled.some(s=>s==='dev.mtest.helper/.TreeService'||s==='dev.mtest.helper/dev.mtest.helper.TreeService');
  return{deviceId,installed:true,accessibilityEnabled:accessible,status:accessible?'installed':'needs_user_action',next:accessible?'Open a device session to verify helper protocol and tree readiness':'Enable Vela Run in Android Accessibility settings',collectorRevision:asset.collectorRevision};
 }finally{await lock.release();}
}
