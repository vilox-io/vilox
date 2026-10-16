import {z} from 'zod';
import {networkCapabilities} from './traffic-provider.js';
import {SUPPORTED_COLLECTOR_REVISION,devices,adbPath,hdcPath,runCommand,deviceCapabilities,wdaAvailable,iosWdaProducts} from '@vilox/device/integration';
import type {NextAction} from './errors.js';

export const DoctorInputSchema=z.object({deviceId:z.string().min(1).max(256).optional(),platform:z.enum(['android','ios','harmony']).optional(),timeoutMs:z.number().int().min(100).max(60000).default(15000)}).strict();
export type DoctorInput=z.input<typeof DoctorInputSchema>;
interface DoctorDependencies {list:typeof devices;run:typeof runCommand;adb:typeof adbPath;hdc:typeof hdcPath;wda:typeof wdaAvailable}
interface DiagnosticCheck {name:string;status:string;detail:string;elapsedMs?:number;path?:string}
const next=(id:string,description:string,kind:NextAction['kind']='read_only',operation?:string):NextAction=>({id,kind,description,operation,requiredEvidence:[],automatic:false});
export function androidCollectorReadiness(health:{collectorRevision:number;busy:boolean;phase:string;operationAgeMs:number;screenshotBackend:unknown}){
 const matched=health.collectorRevision===SUPPORTED_COLLECTOR_REVISION;
 return{name:'collector',status:matched?health.busy?'busy':'ready':'incompatible',detail:matched
  ?`采集器版本 ${health.collectorRevision}；${health.phase}；当前操作 ${health.operationAgeMs} ms；截图 ${String(health.screenshotBackend)}`
  :`采集器版本 ${health.collectorRevision} 与当前 Vilox 所需版本 ${SUPPORTED_COLLECTOR_REVISION} 不匹配；请显式更新为当前 Vilox 提供的 Helper，完成系统安装与无障碍授权后再验收`};
}
/** Diagnose public facts. Never construct a driver, create a forward, prepare,
 * attach, launch a Runner or infer physical health from an enabled setting. */
export async function doctor(input:DoctorInput={},dependencies:Partial<DoctorDependencies>={}){
 const value=DoctorInputSchema.parse(input),ports={list:devices,run:runCommand,adb:adbPath,hdc:hdcPath,wda:wdaAvailable,...dependencies};
 const began=performance.now(),remaining=()=>value.timeoutMs-(performance.now()-began);
 const budget=(maximum:number)=>{const ms=Math.min(maximum,remaining());if(ms<=0)throw Object.assign(new Error('Doctor original deadline reached'),{code:'TIMEOUT'});return Math.max(1,Math.floor(ms));};
 const elapsed=()=>Math.round((performance.now()-began)*100)/100;
 const toolNames=value.platform?['ffmpeg',({android:'adb',ios:'xcode',harmony:'hdc'} as const)[value.platform]]:['ffmpeg','adb','xcode','hdc'];
 const tools=await Promise.all(toolNames.map(async name=>{
  const start=performance.now();
  try{
   const file=name==='adb'?await ports.adb():name==='hdc'?await ports.hdc():name==='ffmpeg'?process.env.VILOX_FFMPEG_PATH??'ffmpeg':'xcodebuild';
   const detail=(await ports.run(file,[name==='adb'?'version':name==='hdc'?'-v':'-version'],budget(10000))).toString().trim();budget(10000);
   return{name,status:'ready',detail,elapsedMs:performance.now()-start};
  }catch(error){return{name,status:'unavailable',detail:error instanceof Error?error.message:String(error),elapsedMs:performance.now()-start};}
 }));
 const toolsMs=elapsed(),inventoryStart=performance.now();
 const connected=await ports.list({inventoryOnly:true,deviceId:value.deviceId,platform:value.platform,deadline:Date.now()+budget(15000)});budget(15000);
 const inventoryMs=performance.now()-inventoryStart;
 // Re-filter even injected inventories: a targeted diagnosis never samples a sibling.
 const selected=connected.filter(device=>(!value.deviceId||device.id===value.deviceId)&&(!value.platform||device.platform===value.platform));
 const details=await Promise.all(selected.map(async device=>{
  const checks:DiagnosticCheck[]=[],blockers:string[]=[],actions:NextAction[]=[];
  if(device.connection)checks.push({name:'control_transport',status:'observed',detail:`已选择 ${device.connection.transport} / ${device.connection.backend}，端点 ${device.connection.target}，绑定代次 ${device.connection.generation}；保存的验证时间 ${device.connection.verifiedAt}。这不是当前原生健康或 Runner 启动证明。`});
  if(device.status!=='device'){blockers.push('transport_or_driver_unavailable');actions.push(next('verify_connection','核对精确设备的连接/授权与工具诊断；库存没有证明可运行原生采集。','user'));}
  if(!value.deviceId){
   checks.push({name:'native',status:'not_checked',detail:'本次只读主机库存；指定精确 deviceId 后才读取该设备的准备事实。'});
   actions.push(next('target_doctor','对这台精确设备执行目标诊断，避免读取其他手机。','read_only','doctor'));
  }else if(device.platform==='android'&&device.status==='device'){
   const facts=new Map<string,string>();
   for(const [name,args] of [
    ['accessibility_enabled',['shell','settings','get','secure','accessibility_enabled']],
    ['accessibility_services',['shell','settings','get','secure','enabled_accessibility_services']],
    ['proxy',['shell','settings','get','global','http_proxy']],
   ] as const){
    const start=performance.now();
    try{const fact=(await ports.run(await ports.adb(),['-s',device.transportId??device.id,...args],budget(5000))).toString().trim();budget(5000);facts.set(name,fact);checks.push({name,status:'observed',detail:fact,elapsedMs:performance.now()-start});}
    catch(error){checks.push({name,status:'unavailable',detail:error instanceof Error?error.message:String(error),elapsedMs:performance.now()-start});}
   }
   const services=facts.get('accessibility_services')?.split(':');
   const component=services?.some(service=>['dev.vilox.helper/.TreeService','dev.vilox.helper/dev.vilox.helper.TreeService'].includes(service));
   const configured=facts.has('accessibility_enabled')&&services!==undefined?facts.get('accessibility_enabled')==='1'&&component:undefined;
   checks.push({name:'helper',status:configured===undefined?'not_checked':configured?'observed':'blocked',detail:configured?'系统配置已启用 Vilox TreeService；不等同当前 Helper 健康或版本验证。':configured===undefined?'无障碍配置读取失败，Helper 就绪状态未知。':'本次系统配置未同时启用无障碍与 Vilox TreeService。'});
   if(configured!==true){blockers.push(configured===undefined?'helper_configuration_unknown':'helper_not_enabled');actions.push(next('verify_helper','核对当前 Vilox Helper 安装及系统无障碍授权；诊断不会自动安装或改设置。','user'));}
   checks.push({name:'collector',status:'not_checked',detail:`未创建通道或请求 Helper health；实际 revision ${SUPPORTED_COLLECTOR_REVISION}、instance、busy 和采集能力须在明确拥有的原生会话取证。`});
   checks.push({name:'certificate',status:'not_checked',detail:'代理设置和证书存在不证明本次 App HTTPS/Mock 通路成功。'});
  }else if(device.platform==='ios'&&value.deviceId){
   const available=await ports.wda(device.kind);budget(5000);
   checks.push({name:'runner_products',status:available?'observed':'blocked',detail:available?'本机 WDA 产物可用；实际签名、信任、连接、Runner 健康与停止证明均未验证。':'本机当前平台 WDA 产物不可用；需要显式 setup/安装交付后验证。',path:iosWdaProducts(device.kind)});
   if(!available){blockers.push('runner_products_unavailable');actions.push(next('verify_runner_products','核对本机签名与对应平台的 Runner 产物；不隐式启动或附着 Runner。','user'));}
  }else if(value.deviceId){checks.push({name:'native',status:'not_checked',detail:'本次库存未验证原生采集后端；需要明确拥有的原生会话取证。'});}
  actions.push(next('inspect_owner','执行前核对当前 owner、保留的清理与原请求收据；系统设置不能替代原生闭合证明。','read_only','workspace.state'));
  return{device,readiness:blockers.length?'blocked' as const:'needs_verification' as const,blockers,capabilities:{...deviceCapabilities(device),network:networkCapabilities(device),basis:'platform-implementation',runtimeVerified:false},checks,nextActions:actions};
 }));budget(1000);
 const totalMs=elapsed();
 return{schema:'vilox-doctor-v2',at:new Date().toISOString(),scope:{mode:value.deviceId?'target':'inventory',deviceId:value.deviceId,platform:value.platform},contract:{opensDeviceSession:false,preparesDevice:false,createsDeviceChannel:false,mutatesDevice:false},tools,devices:details,
  ...(value.deviceId&&!details.length?{targetIssue:{code:'DEVICE_UNOBSERVED',detail:'本次只读库存没有确认该精确设备；不是设备不存在或物理停止证明。',nextActions:[next('verify_inventory','核对精确设备 ID、平台工具、连接与本次库存诊断。','user')]}}:{}),
  timings:{totalMs,toolsMs,inventoryMs,deviceFactsMs:Math.max(0,totalMs-toolsMs-inventoryMs)},limitations:['库存和系统配置不证明原生运行就绪、输入完成、资源停止或业务通过。','诊断不读取未指定设备的系统设置，不创建会话或自动恢复设备。']};
}
