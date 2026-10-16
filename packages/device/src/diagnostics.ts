import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdtemp,readFile,rm,readdir,stat} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {createHash} from 'node:crypto';
import {setTimeout as pause} from 'node:timers/promises';
import {XMLParser,XMLValidator} from 'fast-xml-parser';
import {z} from 'zod';
import type {Device} from './contracts.js';
import {requireAndroidTransport,type Driver} from './driver.js';
import {appleJson,installedApplications,UnsupportedDeviceOperation} from './applications.js';
import {ActionRejectedError} from './errors.js';
import {harmonyShell} from './harmony-transport.js';
import {linuxAppLogIdentity,AppLogRequest,captureLogProcess} from './app-logs.js';
import type {DeviceOwnership} from './native-process.js';

const exec=promisify(execFile),sha=(data:string)=>createHash('sha256').update(data).digest('hex');
const appId=z.string().regex(/^[A-Za-z0-9_][A-Za-z0-9_.-]*$/),timestamp=z.string().datetime();
export const DiagnosticRequestSchema=z.discriminatedUnion('operation',[
 z.object({operation:z.literal('perf.sample'),deviceId:z.string().min(1),appId,metric:z.enum(['memory','cpu']).default('memory'),durationMs:z.number().int().min(250).max(15000).default(1000)}).strict(),
 z.object({operation:z.literal('crashes.list'),deviceId:z.string().min(1),appId,since:timestamp,until:timestamp,maxEntries:z.number().int().min(1).max(100).default(20)}).strict().refine(value=>Date.parse(value.until)>=Date.parse(value.since),'Crash time window is reversed'),
 z.object({operation:z.literal('crashes.detail'),deviceId:z.string().min(1),appId,since:timestamp,until:timestamp,id:z.string().regex(/^[a-f0-9]{64}$/)}).strict().refine(value=>Date.parse(value.until)>=Date.parse(value.since),'Crash time window is reversed'),
]);
export type DiagnosticRequest=z.infer<typeof DiagnosticRequestSchema>;
const shellFor=(device:Device,driver:Driver)=>(args:string[],timeout=10000)=>device.platform==='android'?requireAndroidTransport(driver).shell(args,timeout).then(String):harmonyShell(device.id,args,timeout,device.connection);

export function parseLinuxPerfStat(raw:string){const fields=raw.slice(raw.lastIndexOf(')')+1).trim().split(/\s+/);if(!/^\d+$/.test(fields[11]??'')||!/^\d+$/.test(fields[12]??'')||!/^\d+$/.test(fields[19]??''))throw new ActionRejectedError('Native process counters are incomplete');return{ticks:Number(fields[11])+Number(fields[12]),start:fields[19]!};}
export function parseProcMemory(raw:string){const rss=[...raw.matchAll(/^VmRSS:\s+(\d+)\s+kB\s*$/gm)],peak=[...raw.matchAll(/^VmHWM:\s+(\d+)\s+kB\s*$/gm)];if(rss.length!==1)throw new ActionRejectedError('Native resident memory is missing or ambiguous');return{rssKb:Number(rss[0]![1]),...(peak.length===1?{peakRssKb:Number(peak[0]![1])}:{})};}

async function linuxPerf(device:Device,driver:Driver,request:Extract<DiagnosticRequest,{operation:'perf.sample'}>,signal?:AbortSignal){
 const shell=shellFor(device,driver),identity=await linuxAppLogIdentity(shell,request.appId,device.platform==='android'),startedAt=new Date().toISOString(),start=await shell(['cat',`/proc/${identity.pid}/stat`]);let native:string,metrics:Record<string,number>,method:string;
 if(request.metric==='cpu'){
  const ticks=Number((await shell(['getconf','CLK_TCK'])).trim()),t0=Number((await shell(['cat','/proc/uptime'])).trim().split(/\s+/)[0]);if(!(ticks>0&&t0>0))throw new ActionRejectedError('Native CPU clock is unavailable');
  await pause(request.durationMs,undefined,{signal});const end=await shell(['cat',`/proc/${identity.pid}/stat`]),t1=Number((await shell(['cat','/proc/uptime'])).trim().split(/\s+/)[0]),before=parseLinuxPerfStat(start),after=parseLinuxPerfStat(end);
  if(before.start!==identity.start||after.start!==identity.start||after.ticks<before.ticks||!Number.isFinite(t1)||t1<=t0)throw new ActionRejectedError('CPU window or process identity changed');
  native=JSON.stringify({startStat:start,endStat:end,startUptime:t0,endUptime:t1,clockTicksPerSecond:ticks});metrics={cpuPercent:100*(after.ticks-before.ticks)/ticks/(t1-t0),durationMs:(t1-t0)*1000};method='native-proc-stat-window';
 }else{
  native=await shell(['cat',`/proc/${identity.pid}/status`]);metrics=parseProcMemory(native);method='native-proc-status';
  if(device.platform==='android'){
   const memory=await shell(['dumpsys','meminfo',String(identity.pid)]),header=/\*\* MEMINFO in pid (\d+) \[([^\]]+)\] \*\*/.exec(memory),pss=[...memory.matchAll(/TOTAL PSS:\s*(\d+)\b/g)];
   if(!header||Number(header[1])!==identity.pid||header[2]!==request.appId||pss.length!==1)throw new ActionRejectedError('Android PSS sample does not identify this App process');metrics.pssKb=Number(pss[0]![1]);native+='\n'+memory;method='android-meminfo-and-proc-status';
  }
 }
 signal?.throwIfAborted();const after=await linuxAppLogIdentity(shell,request.appId,device.platform==='android');if(JSON.stringify(after)!==JSON.stringify(identity))throw new ActionRejectedError('Process changed during performance capture');
 return{deviceId:device.id,appId:request.appId,process:{pid:identity.pid,startIdentity:identity.start,uid:identity.uid},startedAt,endedAt:new Date().toISOString(),metric:request.metric,metrics,method,native:{sha256:sha(native),data:native},complete:true};
}

export async function iosAppProcess(device:Device,driver:Driver,appId:string){
 const app=(await installedApplications(device,driver)).filter(app=>app.appId===appId);if(app.length!==1||!app[0]!.path)throw new ActionRejectedError('Installed iOS App path is unavailable');
 if(device.kind==='physical'){
  const result=await appleJson(['device','info','processes','--device',device.id]),bundlePath=fileURLToPath(app[0]!.path!),processes=result.runningProcesses;
  if(!Array.isArray(processes))throw new ActionRejectedError('CoreDevice process inventory is incomplete');
  const matches=processes.filter((p:any)=>typeof p.executable==='string'&&p.executable.startsWith('file:')&&fileURLToPath(p.executable).startsWith(bundlePath.replace(/\/$/,'')+'/'));
  if(matches.length!==1||!Number.isSafeInteger(matches[0].processIdentifier))throw new ActionRejectedError('iOS App main process is missing or ambiguous');
  return{pid:matches[0].processIdentifier as number,executable:matches[0].executable as string,identityBasis:'CoreDevice PID and executable' as const};
 }
 const prefix=app[0]!.path!.replace(/\/$/,'')+'/',table=(await exec('ps',['-axo','pid=,lstart=,command='],{timeout:10000,maxBuffer:8*1024*1024})).stdout;
 const matches=table.split('\n').flatMap(line=>{const match=/^\s*(\d+)\s+(.{24})\s+(.+)$/.exec(line);return match&&match[3]!.startsWith(prefix)?[{pid:Number(match[1]),startIdentity:match[2]!,executable:match[3]!}]:[];});
 if(matches.length!==1)throw new ActionRejectedError('Simulator App process is missing or ambiguous');return matches[0]!;
}

/** Exact schema columns and PID references; a same-named process never substitutes for ownership. */
export function parseActivityMonitor(xml:string,pid:number){
 if(XMLValidator.validate(xml)!==true||xml.length>4*1024*1024)throw new ActionRejectedError('Activity Monitor XML is invalid or exceeds its budget');
 const nodes=new XMLParser({preserveOrder:true,ignoreAttributes:false,trimValues:true,parseTagValue:false}).parse(xml),references=new Map<string,any[]>();let columns:string[]=[],rows:any[][]=[];
 const walk=(values:any[])=>{for(const node of values){const name=Object.keys(node).find(k=>k!==':@');if(!name)continue;const children=node[name],attributes=node[':@']??{};if(attributes['@_id'])references.set(attributes['@_id'],children);if(name==='schema'&&attributes['@_name']==='activity-monitor-process-live')columns=children.filter((c:any)=>c.col).map((c:any)=>c.col.find((v:any)=>v.mnemonic)?.mnemonic?.[0]?.['#text']??'');if(name==='row')rows.push(children);if(Array.isArray(children))walk(children);}};walk(nodes);
 const processIndex=columns.indexOf('process'),pidIndex=columns.indexOf('pid'),memoryIndex=columns.indexOf('memory-real'),timeIndex=columns.indexOf('start');if(processIndex<0||pidIndex<0||memoryIndex<0||timeIndex<0)throw new ActionRejectedError('Activity Monitor columns are missing');
 const number=(node:any,seen=new Set<string>()):number=>{const ref=node?.[':@']?.['@_ref'];if(ref){if(seen.has(ref)||!references.has(ref))return NaN;seen.add(ref);const children=references.get(ref)!;return Number(children.find(c=>Object.hasOwn(c,'#text'))?.['#text']);}const name=Object.keys(node??{}).find(k=>k!==':@');return Number(name?node[name]?.find((c:any)=>Object.hasOwn(c,'#text'))?.['#text']:NaN);};
 const samples=rows.filter(row=>number(row[pidIndex])===pid).map(row=>{const process=row[processIndex],processReference=process?.[':@']?.['@_id']??process?.[':@']?.['@_ref'];if(typeof processReference!=='string'||!references.has(processReference))throw new ActionRejectedError('Native process lifetime reference is incomplete');const identity=references.get(processReference)!.find(node=>node.pid);if(number(identity)!==pid)throw new ActionRejectedError('Native process lifetime does not match the App PID');return{timeNs:number(row[timeIndex]),rssKb:number(row[memoryIndex])/1024,processReference};});
 if(new Set(samples.map(sample=>sample.processReference)).size>1)throw new ActionRejectedError('Native process lifetime changed during capture');
 if(!samples.length||samples.some(s=>!Number.isFinite(s.timeNs)||s.timeNs<0||!Number.isFinite(s.rssKb)||s.rssKb<0))throw new ActionRejectedError('Activity Monitor sample for the exact App PID is incomplete');return samples.sort((a,b)=>a.timeNs-b.timeNs);
}
async function applePerf(device:Device,driver:Driver,request:Extract<DiagnosticRequest,{operation:'perf.sample'}>,signal?:AbortSignal,ownership?:DeviceOwnership){
 const identity=await iosAppProcess(device,driver,request.appId),startedAt=new Date().toISOString();let metrics:Record<string,number>,native:string,method:string,processReference:string|undefined;
 if(device.kind==='simulator'){
  const value=(await exec('ps',['-p',String(identity.pid),'-o','pid=,rss=,pcpu=,lstart=,command='],{timeout:10000})).stdout.trim(),match=/^(\d+)\s+(\d+)\s+([\d.]+)\s+(.{24})\s+(.+)$/.exec(value);
  if(!match||Number(match[1])!==identity.pid||(!('startIdentity'in identity)||match[4]!==identity.startIdentity)||match[5]!==identity.executable)throw new ActionRejectedError('Simulator performance identity changed');metrics={rssKb:Number(match[2])};native=value;method='simulator-host-ps-rss';
  if(request.metric==='cpu'){const cpu=async()=>{const raw=(await exec('ps',['-p',String(identity.pid),'-o','time='],{timeout:10000})).stdout.trim(),m=/^(?:(\d+)-)?(?:(\d+):)?(\d+):(\d+(?:\.\d+)?)$/.exec(raw);if(!m)throw new ActionRejectedError('Simulator CPU clock is incomplete');return{raw,seconds:Number(m[1]??0)*86400+Number(m[2]??0)*3600+Number(m[3])*60+Number(m[4])};},before=await cpu(),begin=performance.now();await pause(request.durationMs,undefined,{signal});const after=await cpu(),durationMs=performance.now()-begin;if(after.seconds<before.seconds)throw new ActionRejectedError('Simulator CPU process clock changed');metrics={cpuPercent:100000*(after.seconds-before.seconds)/durationMs,durationMs};native=JSON.stringify({identity,start:before,end:after,durationMs});method='simulator-host-ps-cpu-window';}
 }else{
  if(request.metric!=='memory')throw new UnsupportedDeviceOperation('Physical iOS CPU requires a separate Time Profiler contract');
  const directory=await mkdtemp(path.join(os.tmpdir(),'vilox-perf-')),trace=path.join(directory,'sample.trace'),exported=path.join(directory,'sample.xml');
  try{
   await captureLogProcess('xcrun',['xctrace','record','--device',device.id,'--template','Activity Monitor','--time-limit',`${Math.max(3,request.durationMs/1000)}s`,'--attach',String(identity.pid),'--output',trace],AppLogRequest.parse({captureId:'perf_'+crypto.randomUUID().replaceAll('-',''),timeoutMs:120000,maxBytes:1024*1024}),signal,ownership);
   await exec('xcrun',['xctrace','export','--input',trace,'--xpath','/trace-toc/run/data/table[@schema="activity-monitor-process-live"]','--output',exported],{timeout:30000,maxBuffer:1024*1024});
   if((await stat(exported)).size>4*1024*1024)throw new ActionRejectedError('Performance export exceeds its budget');native=await readFile(exported,'utf8');const samples=parseActivityMonitor(native,identity.pid);processReference=samples[0]!.processReference;metrics={rssKb:samples.at(-1)!.rssKb,peakRssKb:Math.max(...samples.map(s=>s.rssKb)),samples:samples.length};method='ios-xctrace-activity-monitor';
  }finally{await rm(directory,{recursive:true,force:true});}
 }
 signal?.throwIfAborted();if(JSON.stringify(await iosAppProcess(device,driver,request.appId))!==JSON.stringify(identity))throw new ActionRejectedError('iOS process changed during performance capture');
 return{deviceId:device.id,appId:request.appId,process:{...identity,...(processReference?{nativeLifetimeReference:processReference}:{})},startedAt,endedAt:new Date().toISOString(),metric:request.metric,metrics,method,native:{sha256:sha(native),data:native},complete:true};
}

export function parseAndroidExitRecords(raw:string,appId:string,since:number,until:number,zone:string){
 if(!raw.startsWith('ACTIVITY MANAGER PROCESS EXIT INFO')||!raw.includes('package: '+appId))throw new ActionRejectedError('Native App exit inventory is unavailable');
 const blocks=raw.split(/ApplicationExitInfo #\d+:\s*/).slice(1),records=[];
 for(const block of blocks){const header=/timestamp=([0-9-]+ [0-9:.]+) pid=(\d+) realUid=(\d+) packageUid=(\d+)[^\n]*\n\s*process=(\S+) reason=(\d+) \((.*?)\) subreason=\d+ \((.*?)\)/.exec(block);if(!header)throw new ActionRejectedError('Native App exit inventory contains an incomplete record');
  const process=header[5]!,at=Date.parse(header[1]!.replace(' ','T')+zone);if(!Number.isFinite(at))throw new ActionRejectedError('Native exit timestamp is invalid');if((process!==appId&&!process.startsWith(appId+':'))||at<since||at>until)continue;
  if(![4,5,6].includes(Number(header[6])))continue; // Android CRASH, CRASH_NATIVE and ANR only.
  records.push({id:sha(block),pid:Number(header[2]),uid:Number(header[4]),process,timestamp:new Date(at).toISOString(),reasonCode:Number(header[6]),kind:Number(header[6])===4?'crash':Number(header[6])===5?'native-crash':'anr',reason:header[7]!,method:'android-application-exit-info',native:{sha256:sha(block),data:block}});
 }return records;
}
export function parseIpsCrash(raw:string,expectedApp:string){
 const newline=raw.indexOf('\n');if(newline<0)throw new ActionRejectedError('IPS crash document is incomplete');
 const header=JSON.parse(raw.slice(0,newline));
 if(header.bundleID&&header.bundleID!==expectedApp)return undefined;
 const content=raw.slice(newline+1).trim();
 if(!content.startsWith('{')){
  const identifier=/^Identifier:\s*(\S+)\s*$/m.exec(content)?.[1],bundle=identifier??header.bundleID;
  if(header.bundleID&&identifier&&header.bundleID!==identifier)throw new ActionRejectedError('IPS bundle identities conflict');
  if(bundle&&bundle!==expectedApp)return undefined;
  if(bundle!==expectedApp)throw new ActionRejectedError('Text IPS report has no verifiable App identity');
  const process=/^Process:\s*(.*?)\s*\[(\d+)\]\s*$/m.exec(content),filename=/^Path:\s*(.+)$/m.exec(content)?.[1]?.trim(),reason=/^Exception Type:\s*(.+)$/m.exec(content)?.[1]?.trim();
  const nativeDate=(field:string)=>{const value=new RegExp('^'+field+':\\s*(.+)$','m').exec(content)?.[1]?.trim();return value?Date.parse(value):NaN;},at=nativeDate('Date/Time'),started=nativeDate('Launch Time'),pid=Number(process?.[2]);
  if(!filename||!reason||!Number.isSafeInteger(pid)||pid<=0||!Number.isFinite(at)||!Number.isFinite(started)||started>at)throw new ActionRejectedError('Text IPS App, process, launch time or exception identity is incomplete');
  return{id:sha(raw),pid,process:filename,processStart:new Date(started).toISOString(),timestamp:new Date(at).toISOString(),reason,method:'ios-crash-reporter-text',native:{sha256:sha(raw),data:raw}};
 }
 const body=JSON.parse(content),bundle=body.bundleInfo?.CFBundleIdentifier??header.bundleID;
 if(header.bundleID&&body.bundleInfo?.CFBundleIdentifier&&header.bundleID!==body.bundleInfo.CFBundleIdentifier)throw new ActionRejectedError('IPS bundle identities conflict');
 if(bundle!==expectedApp)return undefined;
 const at=Date.parse(body.captureTime??header.timestamp),started=Date.parse(body.procLaunch);if(!Number.isFinite(at)||!Number.isFinite(started)||started>at||!Number.isSafeInteger(body.pid)||body.pid<=0||typeof body.procPath!=='string'||!body.exception?.type)throw new ActionRejectedError('IPS App, process, launch time or exception identity is incomplete');
 return{id:sha(raw),pid:body.pid,process:body.procPath,processStart:new Date(started).toISOString(),timestamp:new Date(at).toISOString(),reason:String(body.exception.type),method:'ios-ips-crash-report',native:{sha256:sha(raw),data:raw}};
}

/** Runtime fatal logs are evidence of a fatal exception, not proof of process exit. */
export function parseAndroidCrashLog(raw:string,appId:string,since:number,until:number){
 const blocks=new Map<number,{pid:number;at:number;lines:string[];messages:string[]}>(),records:any[]=[];
 const finish=(block:{pid:number;at:number;lines:string[];messages:string[]})=>{
  const process=block.messages.map(message=>/^Process:\s*(\S+),\s*PID:\s*(\d+)\s*$/.exec(message)).find(Boolean);
  if(!process||Number(process[2])!==block.pid||(process[1]!==appId&&!process[1]!.startsWith(appId+':'))||block.at<since||block.at>until)return;
  const native=block.lines.join('\n'),reason=block.messages.find(message=>message&&!message.startsWith('FATAL EXCEPTION:')&&!message.startsWith('Process:')&&!message.startsWith('at '))??block.messages[0]!;
  records.push({id:sha(native),pid:block.pid,process:process[1],timestamp:new Date(block.at).toISOString(),kind:'fatal-exception',processExitConfirmed:false,reason,method:'android-logcat-crash-buffer',native:{sha256:sha(native),data:native}});
 };
 for(const line of raw.split(/\r?\n/)){
  const entry=/^\s*(\d{10,}(?:\.\d+)?)\s+(\d+)\s+\d+\s+[A-Z]\s+AndroidRuntime:\s*(.*)$/.exec(line);if(!entry)continue;
  const at=Number(entry[1])*1000,pid=Number(entry[2]),message=entry[3]!;
  if(!Number.isFinite(at)||!Number.isSafeInteger(pid)||pid<=0)throw new ActionRejectedError('Native Android crash log identity is invalid');
  if(message.startsWith('FATAL EXCEPTION:')){const previous=blocks.get(pid);if(previous)finish(previous);blocks.set(pid,{pid,at,lines:[],messages:[]});}
  const block=blocks.get(pid);if(block){block.lines.push(line);block.messages.push(message);}
 }
 for(const block of blocks.values())finish(block);
 return records;
}
export function parseHarmonyFaultlog(raw:string,expectedApp:string,zone:string){
 const process=/^Process name:\s*(\S+)\s*$/m.exec(raw)?.[1];if(process!==expectedApp&&!process?.startsWith(expectedApp+':'))return undefined;
 const pid=Number(/^Pid:\s*(\d+)\s*$/m.exec(raw)?.[1]),uid=Number(/^Uid:\s*(\d+)\s*$/m.exec(raw)?.[1]),time=/^Timestamp:\s*(.+)\s*$/m.exec(raw)?.[1]?.trim(),reason=/^Reason:\s*(.+)$/m.exec(raw)?.[1];
 const at=time?Date.parse(/(?:Z|[+-]\d\d:?\d\d)$/.test(time)?time:time.replace(' ','T')+zone):NaN;
 if(!Number.isSafeInteger(pid)||pid<=0||!Number.isSafeInteger(uid)||uid<0||!Number.isFinite(at)||!reason)throw new ActionRejectedError('Harmony App faultlog identity or timestamp is incomplete');
 return{id:sha(raw),pid,uid,process:process!,timestamp:new Date(at).toISOString(),reason,method:'harmony-native-faultlog',native:{sha256:sha(raw),data:raw}};
}
async function crashInventory(device:Device,driver:Driver,request:Extract<DiagnosticRequest,{operation:'crashes.list'|'crashes.detail'}>,signal?:AbortSignal){
 let records:any[],source:string,clock:Record<string,unknown>={windowBasis:'native-utc',recordedTimestamps:'native-utc',hostOffsetVerified:false};const startedAt=new Date().toISOString();
 if(device.platform==='android'){
  const shell=shellFor(device,driver),clockStart=Date.now(),sample=(await shell(['date','+%s%3N%z'])).trim(),clockEnd=Date.now(),match=/^(\d{13,})([+-]\d{4})$/.exec(sample);if(!match||clockEnd-clockStart>2000)throw new ActionRejectedError('Android crash millisecond clock calibration is unavailable');
  const offset=Number(match[1])-(clockStart+clockEnd)/2,zone=match[2]!.slice(0,3)+':'+match[2]!.slice(3),since=Date.parse(request.since)+offset,until=Date.parse(request.until)+offset;
  records=[];source='android-native-crash-evidence';const sources:{source:string;available:boolean;error?:string}[]=[];
  for(const [name,read] of [
   ['android-application-exit-info',async()=>parseAndroidExitRecords(await shell(['dumpsys','activity','exit-info',request.appId]),request.appId,since,until,zone)],
   ['android-logcat-crash-buffer',async()=>parseAndroidCrashLog(await shell(['logcat','-b','crash','-d','-v','epoch','AndroidRuntime:E','*:S']),request.appId,since,until)],
  ] as const){signal?.throwIfAborted();try{records.push(...await read());sources.push({source:name,available:true});}catch(error){sources.push({source:name,available:false,error:error instanceof Error?error.message:String(error)});}}
  if(sources.every(item=>!item.available))throw new ActionRejectedError('Native Android crash sources unavailable: '+sources.map(item=>item.error).join('; '));
  clock={windowBasis:'host-utc-calibrated-to-device',recordedTimestamps:'device-utc',hostOffsetVerified:true,sources,offsetMs:offset,uncertaintyMs:(clockEnd-clockStart)/2+1,hostSampleStart:new Date(clockStart).toISOString(),hostSampleEnd:new Date(clockEnd).toISOString()};
 }else if(device.platform==='ios'){
  const apps=(await installedApplications(device,driver)).filter(app=>app.appId===request.appId);if(apps.length!==1||!apps[0]!.path)throw new ActionRejectedError('Crash inventory requires an installed App path');
  const directory=await mkdtemp(path.join(os.tmpdir(),'vilox-crashes-'));records=[];source=device.kind==='physical'?'coredevice-system-crash-logs':'simulator-ips-crash-logs';
  try{
   const local=path.join(os.homedir(),'Library/Logs/DiagnosticReports');
   const files=device.kind==='physical'?(await appleJson(['device','info','files','--device',device.id,'--domain-type','systemCrashLogs'])).files:(await readdir(local)).map(name=>({relativePath:name,resources:{isDirectory:false,isSymbolicLink:false,isReadable:true}}));
   if(!Array.isArray(files))throw new ActionRejectedError('Native crash inventory is incomplete');
   const candidates=files.filter((file:any)=>typeof file.relativePath==='string'&&file.relativePath.endsWith('.ips')&&!file.relativePath.includes('/')&&!file.relativePath.includes('..'));
   if(candidates.length>100)throw new ActionRejectedError('Scoped crash inventory exceeds 100 documents; absence cannot be proved');
   for(const file of candidates){signal?.throwIfAborted();if(file.resources?.isDirectory||file.resources?.isSymbolicLink||file.resources?.isReadable===false)throw new ActionRejectedError('Scoped crash document cannot be read');let filename=path.join(local,file.relativePath);
    if(device.kind==='physical'){filename=path.join(directory,file.relativePath);await appleJson(['device','copy','from','--device',device.id,'--domain-type','systemCrashLogs','--source',file.relativePath,'--destination',filename]);}
    if((await stat(filename)).size>4*1024*1024)throw new ActionRejectedError('Scoped crash document exceeds 4 MiB');const record=parseIpsCrash(await readFile(filename,'utf8'),request.appId);if(record&&device.kind==='simulator'&&!record.process.includes('/'+device.id+'/'))continue;if(record&&Date.parse(record.timestamp)>=Date.parse(request.since)&&Date.parse(record.timestamp)<=Date.parse(request.until))records.push(record);
   }
  }finally{await rm(directory,{recursive:true,force:true});}
 }else{
  const shell=shellFor(device,driver),directory='/data/log/faultlog/faultlogger',zone=(await shell(['date','+%z'])).trim();if(!/^[+-]\d{4}$/.test(zone))throw new ActionRejectedError('Harmony faultlog timezone is unavailable');
  const list=async()=>{const raw=await shell(['ls','-1',directory]);const names=raw.trim()?raw.trim().split(/\r?\n/):[];if(names.some(name=>!/^[A-Za-z0-9_.-]+$/.test(name)))throw new ActionRejectedError('Harmony faultlog inventory is unreadable or malformed');return names.filter(name=>/^(?:cppcrash|jscrash|appfreeze)-/.test(name)).sort();};
  const names=await list();if(names.length>200)throw new ActionRejectedError('Harmony faultlog inventory exceeds its bounded budget');records=[];source='harmony-native-faultlog';
  for(const name of names){signal?.throwIfAborted();const filename=directory+'/'+name,size=Number((await shell(['stat','-c','%s',filename])).trim());if(!Number.isSafeInteger(size)||size<1||size>1024*1024)throw new ActionRejectedError('Native faultlog size is missing or exceeds its budget');const record=parseHarmonyFaultlog(await shell(['cat',filename]),request.appId,zone.slice(0,3)+':'+zone.slice(3));if(record&&Date.parse(record.timestamp)>=Date.parse(request.since)&&Date.parse(record.timestamp)<=Date.parse(request.until))records.push(record);}
  if(JSON.stringify(await list())!==JSON.stringify(names))throw new ActionRejectedError('Native faultlog inventory changed during capture');
 }
 signal?.throwIfAborted();if(request.operation==='crashes.detail'){const record=records.find(record=>record.id===request.id);if(!record)throw new ActionRejectedError('Crash identity is missing or outside this App/time window');return{deviceId:device.id,appId:request.appId,source,since:request.since,until:request.until,clock,record,historyComplete:false,complete:true};}
 const selected=records.sort((a,b)=>Date.parse(b.timestamp)-Date.parse(a.timestamp)).slice(0,request.maxEntries);return{deviceId:device.id,appId:request.appId,source,since:request.since,until:request.until,clock,startedAt,endedAt:new Date().toISOString(),records:selected,total:records.length,historyComplete:false,complete:selected.length===records.length};
}
export async function diagnosticOperation(device:Device,driver:Driver,raw:unknown,signal?:AbortSignal,ownership?:DeviceOwnership){
 const request=DiagnosticRequestSchema.parse(raw);if(request.deviceId!==device.id)throw new ActionRejectedError('Diagnostic device identity differs');signal?.throwIfAborted();
 return request.operation==='perf.sample'?device.platform==='ios'?applePerf(device,driver,request,signal,ownership):linuxPerf(device,driver,request,signal):crashInventory(device,driver,request,signal);
}
