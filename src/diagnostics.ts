import {AndroidTreeReader} from './android-tree.js';
import {AndroidDriver} from './devices.js';
import {devices,adbPath,runCommand} from './devices.js';
import {deviceCapabilities} from './device-kit/capabilities.js';
import {iosHelperAvailable} from './device-kit/ios-simulator.js';
export async function doctor(){
 const tools=await Promise.all(([
  ['ffmpeg',process.env.MTEST_FFMPEG_PATH??'ffmpeg',['-version']],['adb',await adbPath(),['version']],['xcode','xcodebuild',['-version']],['hdc',process.env.MTEST_HDC_PATH??'hdc',['-v']],
 ] as const).map(async([name,file,args])=>{try{return{name,status:'ready',detail:(await runCommand(file,[...args],10000)).toString().trim()};}catch(e){return{name,status:'unavailable',detail:String(e)};}}));
 const connected=await devices();
 const details=await Promise.all(connected.map(async device=>{
  const checks:{name:string;status:string;detail:string}[]=[];
  if(device.platform==='android'&&device.status==='device'){
   for(const [name,args] of [['helper',['shell','settings','get','secure','enabled_accessibility_services']],['proxy',['shell','settings','get','global','http_proxy']]] as const){
    try{const result=(await runCommand(await adbPath(),['-s',device.id,...args],5000)).toString().trim();checks.push({name,status:name==='helper'?result.includes('dev.mtest.helper')?'ready':'unavailable':'observed',detail:name==='helper'?'MTest 无障碍助手 '+(result.includes('dev.mtest.helper')?'已启用':'未启用'):result});}catch(e){checks.push({name,status:'failed',detail:String(e)});}
   }
   const driver=new AndroidDriver(device),reader=new AndroidTreeReader(driver,device.id);
   try{const health=await reader.health();checks.push({name:'collector',status:health.busy?'busy':'ready',detail:`采集器版本 ${health.collectorRevision}；${health.phase}；当前操作 ${health.operationAgeMs} ms`});}
   catch(error){checks.push({name:'collector',status:'unavailable',detail:error instanceof Error?error.message:String(error)});}
   finally{await reader.close().catch(()=>{});await driver.close();}
   checks.push({name:'certificate' ,status:'not_checked',detail:'是否可信需通过本次代理 HTTPS 试验验证，不能由已安装证书推断'});
  }else if(device.platform==='ios')checks.push({name:'runner',status:await iosHelperAvailable()?'ready':'unavailable',detail:'模拟器 Runner 构建产物；真机签名与连接另行验证'});
  return{device,capabilities:deviceCapabilities(device),checks};
 }));
 return{schema:'mtest-doctor-v1',at:new Date().toISOString(),tools,devices:details};
}
export function timingReport(events:{type:string;data:unknown}[]){
 const samples:Record<string,number[]>={};
 for(const event of events){const d=event.data as any;for(const [name,value] of Object.entries(d?.timings??{}))if(typeof value==='number'&&Number.isFinite(value))(samples[name]??=[]).push(value);}
 const timing=Object.fromEntries(Object.entries(samples).map(([name,values])=>{values.sort((a,b)=>a-b);return[name,{count:values.length,p50:values[Math.max(0,Math.ceil(values.length*.5)-1)],p95:values[Math.max(0,Math.ceil(values.length*.95)-1)],total:values.reduce((a,b)=>a+b,0)}]}));
 return{timing,observations:events.filter(e=>e.type==='observation').length,screenshots:events.filter(e=>e.type==='observation'&&(e.data as any)?.screenshot).length,actions:events.filter(e=>e.type==='action').length,unknownActions:events.filter(e=>e.type==='action_error').length};
}
