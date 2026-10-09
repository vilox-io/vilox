import {networkCapabilities} from './traffic-provider.js';
import {AndroidTreeReader,AndroidDriver,SUPPORTED_COLLECTOR_REVISION,devices,adbPath,hdcPath,runCommand} from '@vela/device/integration';
import {deviceCapabilities} from '@vela/device/integration';
import {wdaAvailable,iosWdaProducts} from '@vela/device/integration';
export function androidCollectorReadiness(health:{collectorRevision:number;busy:boolean;phase:string;operationAgeMs:number;screenshotBackend:unknown}){
 const matched=health.collectorRevision===SUPPORTED_COLLECTOR_REVISION;
 return{name:'collector',status:matched?health.busy?'busy':'ready':'incompatible',detail:matched
  ?`采集器版本 ${health.collectorRevision}；${health.phase}；当前操作 ${health.operationAgeMs} ms；截图 ${String(health.screenshotBackend)}`
  :`采集器版本 ${health.collectorRevision} 与当前 Vela 所需版本 ${SUPPORTED_COLLECTOR_REVISION} 不匹配；请显式更新为当前 Vela 提供的 Helper，完成系统安装与无障碍授权后再验收`};
}
export async function doctor(){
 const tools=await Promise.all(([
  ['ffmpeg',process.env.VELA_FFMPEG_PATH??'ffmpeg',['-version']],['adb',await adbPath(),['version']],['xcode','xcodebuild',['-version']],['hdc',await hdcPath(),['-v']],
 ] as const).map(async([name,file,args])=>{try{return{name,status:'ready',detail:(await runCommand(file,[...args],10000)).toString().trim()};}catch(e){return{name,status:'unavailable',detail:String(e)};}}));
 const connected=await devices();
 const details=await Promise.all(connected.map(async device=>{
  const checks:{name:string;status:string;detail:string;path?:string}[]=[];
  if(device.platform==='android'&&device.status==='device'){
   for(const [name,args] of [['helper',['shell','settings','get','secure','enabled_accessibility_services']],['proxy',['shell','settings','get','global','http_proxy']]] as const){
    try{const result=(await runCommand(await adbPath(),['-s',device.id,...args],5000)).toString().trim();checks.push({name,status:name==='helper'?result.includes('dev.vela.helper')?'ready':'unavailable':'observed',detail:name==='helper'?'Vela 无障碍助手 '+(result.includes('dev.vela.helper')?'已启用':'未启用'):result});}catch(e){checks.push({name,status:'failed',detail:String(e)});}
   }
   const driver=new AndroidDriver(device),reader=new AndroidTreeReader(driver,device.id);
   try{const health=await reader.health();checks.push(androidCollectorReadiness(health));}
   catch(error){checks.push({name:'collector',status:'unavailable',detail:error instanceof Error?error.message:String(error)});}
   finally{await reader.close().catch(()=>{});await driver.close();}
   checks.push({name:'certificate' ,status:'not_checked',detail:'是否可信需通过本次代理 HTTPS 试验验证，不能由已安装证书推断'});
  }else if(device.platform==='ios'){
   const available=await wdaAvailable(device.kind);
   checks.push({name:'runner',status:available?'ready':'unavailable',detail:available?'WDA 构建产物；实际签名、信任与连接需单独验证':device.kind==='physical'?`运行 vela setup ios --device ${device.id} --team TEAM_ID；需要 Xcode、本机 Apple Development 签名、iproxy，以及手机 Developer Mode / UI Automation 授权`:'安装包中的 iOS Simulator Runner 缺失或无效，请重新安装当前 Vela 包',path:iosWdaProducts(device.kind)});
  }
  return{device,capabilities:{...deviceCapabilities(device),network:networkCapabilities(device)},checks};
 }));
 return{schema:'vela-doctor-v1',at:new Date().toISOString(),tools,devices:details};
}
