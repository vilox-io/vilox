import {collectObservation,requireActionableImage,type ObservationOptions} from './observation-contract.js';
import {LocalDriverOwnership} from './driver-ownership.js';
import {NativeActionScope} from './action-execution.js';
import type {RunTask} from './run-control.js';
import {wirelessDevices,wirelessOperation} from './wireless.js';
import {savedDeviceConnections,deviceTransport} from './device-connection.js';
import type {ActionExecutionOptions} from './driver.js';
import {FrameSourcePool} from './frames.js';
import {AndroidVideoFrameSource,androidAudioProbe} from './android-capture.js';
import type {SystemRequest} from './system-operations.js';
import {AndroidRecording} from './android-recording.js';
import type {DeviceOwnership} from './native-process.js';
import {AppLogRequest,AppLogBudget,captureLogProcess,decodeAppLogs,linuxAppLogIdentity,linuxAppLogWindow,type AppLogOptions} from './app-logs.js';
import {HarmonyDriver} from './harmony.js';
import {hdcPath,harmonyShell} from './harmony-transport.js';
import {androidScreenState} from './screen-state.js';
import {androidLaunchWindowState} from './android-launch.js';
import {ObservationUnavailableError,TargetChangedError,NativeCommandRejectedError,settingsIntentWasRejected,type NativeCommandExit} from './errors.js';
import {targetRect} from './viewport.js';
import {sameTargetRegion,sameImageRegion} from './pixels.js';
import {AndroidWebViews,type WebViewAction} from './webview.js';
import {AndroidForwardOwner,AndroidForwardOwnershipError} from './android-forwards.js';
import {resolveFresh} from './target.js';
import {resolveScroll} from './scroll.js';
import {gestureTarget,pinchPoints,androidKeys} from './gestures.js';
import {DeviceTunnel} from './tunnel.js';
import {normalizeTree,AndroidTreeReader,HelperReadError,type AndroidScreenshot} from './android-tree.js';
import {roleFor} from './roles.js';
import {IosDriver,wdaAvailable,discoverPhysicalIos} from './ios-wda.js';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { access } from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import { XMLParser } from 'fast-xml-parser';
import { ActionSchema, type Action, type Device, type Element, type Observation, type CaptureSink } from './contracts.js';
import { id } from './identity.js';
import {ActionRejectedError,type Driver} from './driver.js';
import {SnapshotFrameSource} from './frames.js';
import {DeviceLock} from './lease.js';
import type {DeviceAllocator,DeviceLeaseStore} from './allocator.js';
export {ActionSchema,DeviceSchema,Platform} from './contracts.js';
export type {Action,Device,Element,Observation,CaptureSink} from './contracts.js';
export {ActionRejectedError} from './driver.js';
export type {Driver,ActionExecutionOptions} from './driver.js';
export type {DeviceFrame,DeviceFrameSource,FrameRequest} from './frames.js';
export {DeviceLock};
export {DeviceCriteriaSchema,matchDevice} from './allocator.js';
export type {DeviceCriteria,DeviceAllocator,DeviceLeaseStore} from './allocator.js';

import {androidInstalledApkIdentity} from './android-app-identity.js';

const exec = promisify(execFile);
const quote = (s: string) => "'" + s.replaceAll("'", "'\\''") + "'";
export async function runCommand(file: string, args: string[], timeout = 15000): Promise<Buffer> {
  try { const r = await exec(file, args, { encoding: 'buffer', timeout, maxBuffer: 24 * 1024 * 1024 }); return r.stdout; }
  catch (e: any) {
    const stderr=String(e.stderr??'').trim();
    const outcome=`code=${String(e.code??'unknown')}, signal=${String(e.signal??'none')}, killed=${e.killed===true}`;
    const error=new Error(`${path.basename(file)}: ${outcome}${stderr?'; '+stderr.slice(0,1500):'; no stderr'}`);Object.defineProperty(error,'nativeExit',{value:{exitCode:e.code,signal:e.signal,killed:e.killed===true,stderr}});throw error;
  }
}
export async function adbPath() {
  for (const p of [process.env.VILOX_ADB_PATH, path.join(os.homedir(), 'Android/sdk/platform-tools/adb'), path.join(os.homedir(), 'Library/Android/sdk/platform-tools/adb')]) {
    if (p) try { await access(p); return p; } catch {}
  }
  return 'adb';
}
/** Inventory reads do not contact a device, start a driver, or prove native readiness. */
export interface DeviceListOptions {platform?:Device['platform'];deviceId?:string;inventoryOnly?:boolean;deadline?:number}
export async function devices(options:DeviceListOptions={}): Promise<Device[]> {
  const out: Device[] = [];
  const selected=(device:Device)=>(options.platform===undefined||device.platform===options.platform)&&(options.deviceId===undefined||device.id===options.deviceId);
  const timeout=(maximum=15000)=>{const remaining=options.deadline===undefined?maximum:Math.min(maximum,options.deadline-Date.now());if(remaining<=0)throw Error('Device inventory deadline reached');return remaining;};
  if(options.platform===undefined||options.platform==='android'){
  try {
    const adb=await adbPath(),lines = (await runCommand(adb, ['devices', '-l'],timeout())).toString().split('\n').slice(1),android:Device[]=[];
    for (const line of lines) {
      const m = /^(\S+)\s+(device|offline|unauthorized)\b(.*)$/.exec(line); if (!m) continue;
      const model=/model:(\S+)/.exec(m[3]!)?.[1];android.push({ id: m[1]!, platform: 'android', status:m[2]==='device'&&(m[1]!.includes(':')||m[1]!.includes('_adb-tls-'))?'needs_enrollment':m[2]!, name:model??m[1]!,model, kind: m[1]!.startsWith('emulator-') ? 'simulator' : 'physical' });
    }
    for(const saved of await wirelessDevices()){const alias=android.find(d=>d.id===saved.transportId);if(alias){const usb=android.find(d=>d.id===saved.id&&d.status==='device');if(usb){if(alias.status==='needs_enrollment')usb.transportId=saved.transportId;android.splice(android.indexOf(alias),1);}else{alias.transportId=alias.id;alias.id=saved.id;if(alias.status==='needs_enrollment')alias.status='device';}}}
    for(const connection of await savedDeviceConnections('android')){const device=android.find(value=>value.id===connection.deviceId);if(device){device.connection=connection;device.transportId=connection.target;if(!lines.some(line=>line.startsWith(connection.target+'\tdevice')||line.startsWith(connection.target+' ')&&/\bdevice\b/.test(line)))device.status='offline';}}
    if(!options.inventoryOnly)await Promise.all(android.filter(device=>selected(device)&&device.status==='device').map(async device=>{device.osVersion=await runCommand(adb,['-s',deviceTransport(device),'shell','getprop','ro.build.version.release'],timeout(3000)).then(value=>value.toString().trim(),()=>undefined);device.model??=await runCommand(adb,['-s',deviceTransport(device),'shell','getprop','ro.product.model'],timeout(3000)).then(value=>value.toString().trim(),()=>undefined);device.name=device.model||device.name;}));out.push(...android.filter(selected));
  } catch {}
  }
  if(options.platform===undefined||options.platform==='ios'){
  try {
    const helperReady=await wdaAvailable('simulator');
    const all = JSON.parse((await runCommand('xcrun', ['simctl', 'list', 'devices', 'booted', '--json'],timeout())).toString());
    for (const [runtime,list] of Object.entries(all.devices ?? {}) as [string,any[]][]) for (const d of list){const device:Device={ id: d.udid, name: d.name,model:d.name,osVersion:runtime.replace(/^.*\.iOS-/,'').replaceAll('-','.'), platform: 'ios', kind: 'simulator', status: d.state === 'Booted' ? (helperReady ? 'device' : 'driver_unavailable') : d.state.toLowerCase() };if(selected(device))out.push(device);}
  } catch {}
  try{out.push(...(await discoverPhysicalIos({inventoryOnly:options.inventoryOnly,deviceId:options.deviceId,deadline:options.deadline})).filter(selected));}catch{}
  }
  if(options.platform===undefined||options.platform==='harmony'){
  try {
    const connections=await savedDeviceConnections('harmony'),lines=(await runCommand(await hdcPath(), ['list', 'targets', '-v'],timeout())).toString().trim().split('\n'),seen=new Set<string>();
    for (const line of lines) {
      const [serial,transport,state]=line.trim().split(/\s+/);
      if (!serial || !['TCP','USB'].includes(transport??'') || !['Connected','Offline'].includes(state??'')) continue;
      const connection=connections.find(value=>value.target===serial||value.aliases.includes(serial)),stableId=connection?.deviceId??serial;
      if(options.deviceId!==undefined&&stableId!==options.deviceId||seen.has(stableId))continue;seen.add(stableId);
      const kind=transport==='TCP'&&/^(127\.0\.0\.1|localhost):\d+$/.test(serial)?'simulator' as const:'physical' as const;
      const device:Device={id:stableId,name:stableId,platform:'harmony',status:'device',kind,...(connection?{connection,transportId:connection.target}:{})};
      if(connection?!lines.some(value=>{const parts=value.trim().split(/\s+/);return parts[0]===connection.target&&parts[1]===(connection.transport==='network'?'TCP':'USB')&&parts[2]==='Connected';}):state!=='Connected'){out.push({...device,status:'offline'});continue;}
      if(!connection&&transport==='TCP'&&kind==='physical'){out.push({...device,status:'needs_enrollment'});continue;}
      if(options.inventoryOnly){out.push(device);continue;}
      const [name,osVersion,uitest]=await Promise.all([harmonyShell(stableId,['param','get','const.product.model'],timeout(3000),connection).then(value=>value.trim(),()=>''),harmonyShell(stableId,['param','get','const.ohos.fullname'],timeout(3000),connection).then(value=>value.trim(),()=>''),harmonyShell(stableId,['uitest','--version'],timeout(3000),connection).then(value=>value.trim(),()=>'')]);
      out.push({...device,name:name||stableId,model:name||undefined,osVersion:osVersion||undefined,status:uitest?'device':'driver_unavailable'});
    }
  } catch {}
  }
  return out;
}
export function parseElements(xml: string): Element[] {
  const root = new XMLParser({ ignoreAttributes: false, attributeNamePrefix: '', processEntities: true }).parse(xml);
  const adapt=(n:any):any=>Array.isArray(n)?n.map(adapt):n&&typeof n==='object'?{...n,children:Object.values(n).filter(v=>v&&typeof v==='object').flatMap(v=>{const value=adapt(v);return Array.isArray(value)?value:[value];})}:n;
  return normalizeTree(adapt(root));
}

export class AndroidDriver implements Driver {
  readonly platformTransport={platform:'android' as const,adb:(args:string[],timeout?:number)=>this.adb(args,timeout),shell:(args:string[],timeout?:number)=>this.shell(args,timeout)};
  private launchPendingApp?:string;
  private readonly actions=new NativeActionScope();
  readonly validatesCurrentContext=true as const;
  private treeReader:AndroidTreeReader;private webviews:AndroidWebViews;private forwardOwner:AndroidForwardOwner;private helperChecksLock=false;private frameSources=new FrameSourcePool();
  get controlSignal(){return this.treeReader.controlAbort.signal;}
  runTask(task:RunTask){return this.treeReader.runTask(task);}
  runStatus(){return this.treeReader.runStatus();}
  runHistory(){return this.treeReader.runHistory();}
  async prepare(){if((this.device.transportId||this.device.connection?.transport==='network')&&(await this.rawAdb(['shell','getprop','ro.serialno'])).toString().trim()!==this.device.id)throw new ActionRejectedError('Wireless hardware identity changed');await this.assertUnlocked();await this.treeReader.screenshotBackend();const health=await this.treeReader.health();if(health.busy)throw new ActionRejectedError('Native collection is still unsettled');}
  async preparationIdentity(){await this.assertUnlocked();const health=await this.treeReader.health();if(health.busy)throw new ActionRejectedError('Native collection is still unsettled');return{helperInstance:health.instance,collectorRevision:health.collectorRevision,currentUser:(await this.shell(['am','get-current-user'])).toString().trim()};}
  private appProofs=new Map<string,Awaited<ReturnType<typeof androidInstalledApkIdentity>>>();
  async webview(appId:string,action:WebViewAction){return this.webviews.execute(appId,action)}
  async system(request:SystemRequest,signal?:AbortSignal){
    if(request.operation==='audio.probe'){await this.assertUnlocked();return androidAudioProbe(this.device.id,this,this.ownership,request,signal);}
    if(request.operation==='permissions.read')return this.treeReader.permissions(request.appId,request.permission);
    if(request.operation!=='clipboard.read'&&request.operation!=='clipboard.write')throw new ActionRejectedError('Android system operation is unavailable in this driver');
    if(request.foreground!==true)throw new ActionRejectedError('Android clipboard requires explicit temporary Helper foreground permission');
    const before=await this.foreground();if(before.appId==='dev.vilox.helper')throw new ActionRejectedError('Clipboard operation requires a foreground App to restore');
    let result:unknown,error:unknown;
    try{
      await this.launch('dev.vilox.helper');
      if((await this.foreground()).appId!=='dev.vilox.helper')throw new ActionRejectedError('Clipboard Helper foreground is unconfirmed');
      result=await this.treeReader.clipboard(request.operation,request.operation==='clipboard.write'?request.text:undefined);
    }catch(failure){error=failure;}
    try{await this.treeReader.quiesce();await this.launch(before.appId);if((await this.foreground()).appId!==before.appId)throw Error('Foreground App restoration is unconfirmed');}catch(cleanup){throw new AggregateError([error,cleanup].filter(Boolean),'Clipboard operation or foreground restoration failed');}
    if(error)throw error;return result;
  }
  // Close independent readers, then their shared transport dependency. A failed
  // reader retains its forwards so the same owned session can retry cleanup.
  async close(){const errors:unknown[]=[];for(const close of [()=>this.frameSources.close(),()=>this.webviews.close(),()=>this.treeReader.close()])try{await close();}catch(error){errors.push(error);}if(!errors.length)try{await this.forwardOwner.close();}catch(error){errors.push(error);}if(errors.length===1)throw errors[0];if(errors.length>1)throw new AggregateError(errors,'Android driver cleanup failed');}
  connectionState(){return this.treeReader.connectionState();}
  reconcileConnection(input:Parameters<AndroidTreeReader['reconcileConnection']>[0]){return this.treeReader.reconcileConnection(input);}
  async reconnectWireless(address:string){const connected=await wirelessOperation(await adbPath(),{operation:'connect',address,deviceId:this.device.id});if('connection' in connected)this.device.connection=connected.connection;this.device.transportId=address;this.routeVerified=false;this.forwardOwner.setTransportSerial(address);}
  allocateHelperChannel(excludedLocal:string){return this.forwardOwner.allocate('localabstract:vilox_a11y_v1',undefined,excludedLocal);}
  async reconnect(_appId:string){await this.close();const previous=this.treeReader.connectionState();this.treeReader=new AndroidTreeReader(this,this.device.id,this.ownership,previous);this.webviews=new AndroidWebViews(this,deviceTransport(this.device));}
  constructor(readonly device: Device,private ownership?:DeviceOwnership) {this.forwardOwner=new AndroidForwardOwner(device.id,(args,timeout)=>this.rawAdb(args,timeout),undefined,ownership,deviceTransport(device));this.treeReader=new AndroidTreeReader(this,device.id,ownership);this.webviews=new AndroidWebViews(this,deviceTransport(device));}
  openTunnel(hostPort:number,devicePort:number){return DeviceTunnel.open(this.device,hostPort,devicePort,this.ownership,async args=>(await this.adb(args)).toString());}
  private routeVerified=false;
  private async rawAdb(args:string[],timeout=15000){const file=await adbPath(),serial=deviceTransport(this.device),hostMetadata=args[0]==='forward'&&['--list','--remove'].includes(args[1]??'');if((this.device.transportId||this.device.connection?.transport==='network')&&!this.routeVerified&&!hostMetadata){const observed=(await runCommand(file,['-s',serial,'shell','getprop','ro.serialno'],Math.min(timeout,5000))).toString().trim();if(observed!==this.device.id)throw new ActionRejectedError('Wireless endpoint hardware changed; no device operation dispatched');this.routeVerified=true;}return runCommand(file,['-s',serial,...args],timeout);}
  async adb(args: string[], timeout = 15000) {
    if(args[0]==='forward'&&args[1]==='tcp:0'&&args.length===3)return this.forwardOwner.allocate(args[2]!,timeout);
    if(args[0]==='forward'&&args[1]==='--remove'&&args.length===3){await this.forwardOwner.release(args[2]!);return Buffer.alloc(0);}
    return this.rawAdb(args,timeout);
  }
  async shell(args: string[], timeout = 15000) { const mutating=args[0]==='input'||args[0]==='am'&&['start','force-stop'].includes(args[1]??'');const work=async()=>{try{return await this.adb(['shell',args.map(quote).join(' ')],timeout);}catch(error){if(settingsIntentWasRejected(args,(error as {nativeExit?:NativeCommandExit}).nativeExit))throw new NativeCommandRejectedError('Android rejected the unsupported settings Intent before starting an Activity',{cause:error});throw error;}};return this.actions.step(()=>mutating?this.treeReader.externalInput(work):work(),mutating); }
  private nativeAction(payload:Parameters<AndroidTreeReader['action']>[0]){return this.actions.step(()=>this.treeReader.action(payload),true,completed=>completed===false);}
  async logs(appId:string,input:AppLogOptions,signal?:AbortSignal){
    const options=AppLogRequest.parse(input),budget=new AppLogBudget(options.timeoutMs,signal),shell=(args:string[],timeout?:number)=>budget.read(ms=>this.shell(args,ms),timeout);
    try{
    const before=await linuxAppLogIdentity(shell,appId,true),since=await linuxAppLogWindow(shell,before.start,options.mode==='follow'?0:options.seconds);
    const file=await budget.read(()=>adbPath());
    const captured=await budget.read((timeoutMs,signal)=>captureLogProcess(file,['-s',deviceTransport(this.device),'logcat',...(options.mode==='follow'?[]:['-d']),'-v','epoch','--pid='+before.pid,options.mode==='follow'?'-T':'-t',since.toFixed(6)],{...options,timeoutMs},signal));
    const after=await linuxAppLogIdentity(shell,appId,true);if(JSON.stringify(after)!==JSON.stringify(before))throw new ActionRejectedError('日志读取期间 App 进程已更换，结果未归属到当前进程');
    return decodeAppLogs(captured,appId,before.pid,'android-logcat',since,options);
    }finally{budget.close();}
  }
  async appIdentity(appId:string,options?:{strong?:boolean}){
    if(options?.strong){const proof=await androidInstalledApkIdentity((args,timeout)=>this.shell(args,timeout),appId,this.appProofs.get(appId));this.appProofs.set(appId,proof);return proof;}
    if(!/^[A-Za-z0-9_.]+$/.test(appId))throw new Error('Invalid app ID');
    const dump=(await this.shell(['dumpsys','package',appId])).toString();
    const versionCode=/versionCode=(\d+)/.exec(dump)?.[1],versionName=/versionName=([^\n]+)/.exec(dump)?.[1];
    if(!versionCode)throw new Error('Cannot identify installed App build');
    return{appId,versionCode,versionName,lastUpdateTime:/lastUpdateTime=([^\n]+)/.exec(dump)?.[1],debuggable:/pkgFlags=.*DEBUGGABLE/.test(dump)};
  }
  async runtimeContext(appId?:string){
    if(appId&&!/^[A-Za-z0-9_.]+$/.test(appId))throw new Error('Invalid app ID');
    const reads=[['os',['getprop','ro.build.fingerprint']],['display',['wm','size']],['density',['wm','density']],['theme',['cmd','uimode','night']]] as const;
    const read=async(args:string[])=>this.shell(args,5000).then(b=>{const value=b.toString().trim();return value&&value!=='null'?value:null;}).catch(()=>null);
    const [entries,dump,appLocales]=await Promise.all([Promise.all(reads.map(async([key,args])=>[key,await read([...args])])),read(['dumpsys','window']),appId?read(['cmd','locale','get-app-locales',appId]):null]);
    // Settings overrides can be unset while Android has an effective value.
    // Read WindowManager's global Configuration, not a guessed default.
    const configuration=/^\s*mGlobalConfiguration[=:]\s*\{([^\n]+)/m.exec(dump??'')?.[1];
    const scale=/^(\d+(?:\.\d+)?)\s/.exec(configuration??'')?.[1];
    const locales=/\[([^\]]+)\]/.exec(configuration??'')?.[1]?.trim();
    const override=/^Locales for ([A-Za-z0-9_.]+) for user \d+ are \[([^\]]*)\]$/.exec(appLocales??'');
    return {...Object.fromEntries(entries),font:scale&&Number(scale)>0?scale:null,locale:locales||null,...(appId?{appLocale:override?.[1]===appId?(override[2]||'system'):null}:{})};
  }
  async diagnoseForeground(expectedAppId:string,since:string){
    if(!/^[A-Za-z0-9_.]+$/.test(expectedAppId)||!Number.isFinite(Date.parse(since)))throw Error('Invalid foreground diagnostic scope');
    const [windowResult,exitResult]=await Promise.allSettled([
      this.shell(['dumpsys','window'],5000),this.shell(['dumpsys','activity','exit-info',expectedAppId],5000),
    ]);
    const clockStart=Date.now();
    const clockResult=await this.shell(['date','+%s%z'],5000).then(value=>value.toString().trim(),()=>null);
    const clockEnd=Date.now();
    const window=windowResult.status==='fulfilled'?windowResult.value.toString():'';
    const actualAppId=/mCurrentFocus=Window\{[^\n]*?\s(?:u\d+\s+)?([\w.]+)\//.exec(window)?.[1]??/mFocusedApp=.*?\s([\w.]+)\//.exec(window)?.[1]??null;
    const clock=/^(\d{10,})([+-])(\d{2})(\d{2})$/.exec(clockResult??'');
    const deviceNow=clock?Number(clock[1])*1000:null;
    const zone=clock?`${clock[2]}${clock[3]}:${clock[4]}`:null;
    const offset=deviceNow===null?null:deviceNow-(clockStart+clockEnd)/2;
    const records:Array<{timestamp:string;pid:number;process:string;reason:string;subreason:string}>=[];
    if(exitResult.status==='fulfilled'&&zone&&offset!==null){
      const raw=exitResult.value.toString();
      const pattern=/timestamp=([0-9-]+ [0-9:.]+) pid=(\d+)[^\n]*\n\s*process=([^\s]+) reason=\d+ \(([^)]*)\) subreason=\d+ \(([^)]*)\)/g;
      for(const match of raw.matchAll(pattern)){
        if(match[3]!==expectedAppId&&!match[3]!.startsWith(expectedAppId+':'))continue;
        const timestamp=Date.parse(match[1]!.replace(' ','T')+zone);
        if(!Number.isFinite(timestamp)||timestamp<Date.parse(since)+offset-3000||timestamp>deviceNow!+2000)continue;
        records.push({timestamp:match[1]!,pid:Number(match[2]),process:match[3]!,reason:match[4]!,subreason:match[5]!});
        if(records.length===5)break;
      }
    }
    return{expectedAppId,actualAppId,observedAt:new Date().toISOString(),focusStatus:windowResult.status==='fulfilled'?'observed':'unavailable',
      exitInfoStatus:exitResult.status==='rejected'?'unavailable':!clock?'clock_unavailable':records.length?'matching_record':'no_matching_record',
      processExits:records,deviceTime:deviceNow===null?null:new Date(deviceNow).toISOString(),since,
      note:'Only process records within this run window are shown. No matching record does not prove that the App process survived.'};
  }
  async screenState(){return androidScreenState((await this.shell(['dumpsys','window','policy'],5000)).toString());}
  async foreground(){const observation=await this.observe({screenshot:false,tree:false});if(!observation.appId)throw new ObservationUnavailableError('Foreground App is unavailable');return{appId:observation.appId};}
  private async assertUnlocked(){if((await this.screenState()).locked)throw new ActionRejectedError('设备已锁屏，请先解锁后继续验证');}
  async attach(appId:string,options:ObservationOptions={screenshot:false}){
    if(!/^[a-zA-Z0-9_.]+$/.test(appId))throw new ActionRejectedError('Invalid app ID');
    const current=await this.observe(options);
    if(current.coverage?.request.tree&&(current.treeError||!current.tree))throw Object.assign(new ObservationUnavailableError(`Current Android window has no native UI evidence${current.treeError?': '+current.treeError:''}`),{
      diagnostic:{operation:'attach',deviceId:this.device.id,expectedAppId:appId,observedAppId:current.appId,observationId:current.id,treeError:current.treeError,treeErrorCode:current.treeErrorCode,timings:current.timings},
    });
    if(current.appId!==appId)throw new ActionRejectedError(`Foreground App is ${current.appId||'(unknown)'}, expected ${appId}`);
    return current;
  }
  async launch(appId: string, coldStart=false) {
    if (!/^[a-zA-Z0-9_.]+$/.test(appId)) throw new Error('Invalid app ID');
    await this.assertUnlocked();
    if(!coldStart){
      const window=(await this.shell(['dumpsys','window'])).toString();
      const focused=/mCurrentFocus=Window\{[^\n]*?\s(?:u\d+\s+)?([\w.]+)\//.exec(window)?.[1]??/mFocusedApp=.*?\s([\w.]+)\//.exec(window)?.[1];
      if(focused===appId)return{mode:'reused' as const};
    }
    const user = (await this.shell(['am', 'get-current-user'])).toString().trim();
    const resolved = (await this.shell(['cmd', 'package', 'resolve-activity', '--brief', '--user', user, '-a', 'android.intent.action.MAIN', '-c', 'android.intent.category.LAUNCHER', appId])).toString();
    const activity = resolved.split('\n').map(x => x.trim()).find(x => x.startsWith(appId + '/'));
    if (!activity) throw new Error('App launcher not found: ' + appId);
    if(coldStart)await this.shell(['am','force-stop','--user',user,appId]);
    const response = (await this.shell(['am', 'start', '-W', '--user', user, '-n', activity])).toString();
    if (/Error:|Exception/.test(response)) throw new Error(response);
    this.launchPendingApp=appId;
    return{mode:coldStart?'restarted' as const:'activated' as const};
  }
  async observe(options:ObservationOptions={}){return collectObservation(options,request=>this.captureObservation(request));}
 private async captureObservation(options:ObservationOptions={}): Promise<Observation> {
    const started=performance.now(),timings:Record<string,number>={};
    const timed=async<T>(key:string,call:()=>Promise<T>)=>{const t=performance.now();try{return await call();}finally{timings[key]=Math.round(performance.now()-t);}};
    let nativeScreenshot=false;
    try{nativeScreenshot=options.screenshot!==false&&await this.treeReader.screenshotBackend()==='accessibility';}
    catch(error){if(options.request?.tree?.fallback!=='uiautomator')throw error;timings.helperFallbackAdmissionMs=Math.round(performance.now()-started);}
    const checkedLock=!nativeScreenshot&&(!this.helperChecksLock||options.tree===false);
    if(checkedLock)await timed('lockStateMs',()=>this.assertUnlocked());
    const treeFailure=(error:Error)=>{
      if(error instanceof AndroidForwardOwnershipError)throw error;
      if(error instanceof HelperReadError&&error.code==='READ_MOVING'&&['scroll-settle','validate-root'].includes(error.phase))throw new ObservationUnavailableError(error.message,{cause:error});
      return{value:undefined,error:String(error.message),errorCode:'code'in error?String(error.code):undefined};
    };
    if(this.launchPendingApp&&options.tree!==false){
      const window=(await timed('launchWindowMs',()=>this.shell(['dumpsys','window','-a'],5000))).toString();
      const state=androidLaunchWindowState(window,this.launchPendingApp);
      if(state!=='ready')throw new ObservationUnavailableError(state==='pending'?'Android 启动窗口仍在变化；尚未开放语义操作':'Android 启动窗口就绪证据不完整；尚未开放语义操作');
      this.launchPendingApp=undefined;
    }
    const readTree=async()=>{try{return await this.treeReader.read({includeInvisible:options.completeTree===true});}catch(error){if(options.request?.tree?.fallback!=='uiautomator'||error instanceof AndroidForwardOwnershipError)throw error;return this.treeReader.readUiautomator();}};
    let snapshot=options.tree===false?{value:undefined,error:'本观察仅采集截图，UI 树尚未采集',errorCode:'SCREENSHOT_ONLY'}:await timed('treeMs',readTree).then(value=>({value,error:undefined as string|undefined,errorCode:undefined as string|undefined})).catch(treeFailure);
    this.helperChecksLock=snapshot.value?.unlocked===true;
    if(!this.helperChecksLock&&!checkedLock&&!nativeScreenshot)await timed('lockStateMs',()=>this.assertUnlocked());
    let screen:AndroidScreenshot|undefined;
    if(nativeScreenshot)screen=await timed('screenshotMs',()=>this.treeReader.screenshot()).catch(error=>{
      if(error instanceof HelperReadError&&(
        error.phase==='screenshot-validation'&&['SCREENSHOT_CONTEXT_CHANGED','SCREENSHOT_DISPLAY_CHANGED'].includes(error.code)
        ||['screenshot-context','screenshot-validation'].includes(error.phase)&&['NO_ACTIVE_WINDOW','STALE_ACTIVE_ROOT','SCREENSHOT_CONTEXT_UNAVAILABLE'].includes(error.code)
      ))throw new ObservationUnavailableError(error.message,{cause:error});
      throw error;
    });
    // Android 10 has no AccessibilityService screenshot API. Its declared ADB
    // backend is chosen before capture, never as recovery from a native failure.
    let png=options.screenshot===false?undefined:nativeScreenshot?screen!.bytes:await timed('screenshotMs',()=>this.adb(['exec-out','screencap','-p']));
    if(png&&snapshot.value){
      const before=snapshot.value;
      const after=await timed('consistencyTreeMs',readTree).then(value=>({value,error:undefined as string|undefined,errorCode:undefined as string|undefined})).catch(treeFailure);
      const signature=(tree:NonNullable<typeof snapshot.value>)=>JSON.stringify({state:tree.deviceState?{appId:tree.deviceState.appId,width:tree.deviceState.width,height:tree.deviceState.height,rotation:tree.deviceState.rotation}:undefined,elements:options.request?.image==='aligned'?(tree.elements??parseElements(tree.raw)):undefined});
      if(!after.value){snapshot=after;png=undefined;}
      else{
        snapshot=after;
        const state=after.value.deviceState;
        if(signature(before)!==signature(after.value)||screen&&(!state||screen.context.appId!==state.appId||screen.context.width!==state.width||screen.context.height!==state.height||screen.context.rotation!==state.rotation)){
          png=undefined;
          after.value.warnings.push('截图期间界面树发生变化，已丢弃未对齐的截图；需要视觉证据时请重新观察');
          throw new ObservationUnavailableError('Android tree or screenshot context changed during capture; no aligned pixels returned');
        }
      }
    }
    const context=png?screen?.context:undefined;
    const window=snapshot.value?.deviceState||context?'':(await timed('windowMs',()=>this.shell(['dumpsys','window']))).toString();
    const sizes=[...window.matchAll(/\bcur=(\d+)x(\d+)/g)];
    // Multiple displays or unknown geometry need a real current screenshot, never guessed bounds.
    const helper=snapshot.value?.deviceState;
    // Current DisplayRotation fields start their own line; configs and saved
    // TaskSnapshots also contain mRotation but do not describe this capture.
    const rotations=[...window.matchAll(/^\s*mRotation=(ROTATION_(?:0|90|180|270)|[0-3])\b/gm)];
    const rotation=helper?.rotation??context?.rotation??(sizes.length===1&&rotations.length===1?(rotations[0]![1]!.startsWith('ROTATION_')?Number(rotations[0]![1]!.slice(9))/90:Number(rotations[0]![1])):undefined);
    const geometry=helper?[helper.width,helper.height]:context?[context.width,context.height]:sizes.length===1?[Number(sizes[0]![1]),Number(sizes[0]![2])]:undefined;
    if(!png&&!geometry){if(nativeScreenshot)throw new ObservationUnavailableError('Android screenshot context changed during capture');png=await timed('geometryScreenshotMs',()=>this.adb(['exec-out','screencap','-p']));}
    if(png&&(png.length<24||png.toString('hex',0,8)!=='89504e470d0a1a0a'))throw new Error('Invalid device screenshot');
    const width=png?png.readUInt32BE(16):geometry![0]!,height=png?png.readUInt32BE(20):geometry![1]!;
    if(width<=0||height<=0)throw new Error('Invalid screen geometry');
    const focused=helper?.appId??context?.appId??/mCurrentFocus=Window\{[^\n]*?\s(?:u\d+\s+)?([\w.]+)\//.exec(window)?.[1]??/mFocusedApp=.*?\s([\w.]+)\//.exec(window)?.[1]??'';
    timings.totalMs=Math.round(performance.now()-started);
    const tree=snapshot.value;
    for(const [key,value] of Object.entries(tree?.collectorTimings??{}))if(Number.isFinite(value)&&value>=0)timings['collector.'+key]=value;
    return{visibilityModel:tree?.visibilityModel,treeComplete:tree?.treeComplete===true&&!snapshot.error,treeScope:tree?.treeScope??'unknown',captureStartedAt:new Date(Date.now()-(performance.now()-started)).toISOString(),captureEndedAt:new Date().toISOString(),rotation,screenshotWidth:png?.readUInt32BE(16),screenshotHeight:png?.readUInt32BE(20),id:id('obs'),deviceId:this.device.id,at:new Date().toISOString(),appId:focused,width,height,screenshot:png?.toString('base64'),tree:tree?.raw??'',treeFormat:tree?.format,treeSource:tree?.source,deviceSnapshotId:helper?.snapshotId,deviceCapturedAtMs:helper?.capturedAtMs,elements:tree?.elements??(tree?parseElements(tree.raw):[]),treeError:snapshot.error,treeErrorCode:snapshot.errorCode,warnings:tree?.warnings,timings};
  }
 async openFrameSource(){
  await this.assertUnlocked();
  return this.frameSources.open(()=>AndroidVideoFrameSource.open(this.device.id,this,this.ownership));
 }
  private async observeBeforeInput(options:{screenshot?:boolean;tree?:boolean}={screenshot:false}){
    try{return await this.observe(options);}
    catch(error){
      // This completed observation precedes any input request. A moving page
      // rejects revalidation; it does not make an unsubmitted gesture unknown.
      if(error instanceof ObservationUnavailableError)throw new TargetChangedError(error.message);
      throw error;
    }
  }
  async act(input:Action,observed:Observation,execution?:ActionExecutionOptions){return this.actions.run(execution,()=>this.performAction(input,observed));}
  private async performAction(input: Action, observed: Observation) {
    const action = ActionSchema.parse(input);
    if (action.type === 'observe') return;
    if (action.type === 'wait') { await new Promise(r => setTimeout(r, action.milliseconds)); return; }
    if (action.observationId !== observed.id || observed.deviceId !== this.device.id) throw new ActionRejectedError('Stale or foreign observation');
    if (Date.now() - Date.parse(observed.at) > 30000) throw new ActionRejectedError('Observation expired; observe again');
    if(action.type==='background'){
      const fresh=await this.observeBeforeInput();if(fresh.appId!==observed.appId)throw new ActionRejectedError('App changed before background transition');
      const launcher=(await this.shell(['cmd','package','resolve-activity','--brief','-a','android.intent.action.MAIN','-c','android.intent.category.HOME'])).toString().trim().split('\n').at(-1)?.split('/')[0];
      if(!launcher||!/^[A-Za-z0-9_.]+$/.test(launcher))throw new ActionRejectedError('无法确认桌面身份，未发送后台操作');
      await this.shell(['input','keyevent','3']);await new Promise(r=>setTimeout(r,action.milliseconds));await this.assertUnlocked();
      const now=await this.observe({screenshot:false});if(![launcher,observed.appId].includes(now.appId))throw Error('后台期间前台被其他应用接管，未自动抢回焦点');
      await this.launch(observed.appId,false);return;
    }
    if(action.type==='switch_context'){const fresh=await this.observeBeforeInput();if(fresh.appId!==action.appId)throw new ActionRejectedError('Requested App is not foreground');return;}
    if(action.type==='open_url'){
      const fresh=await this.observeBeforeInput();if(fresh.appId!==observed.appId)throw new ActionRejectedError('App changed');
      let args=['am','start','-W','-a','android.intent.action.VIEW','-d',action.url,'-p',observed.appId];
      if(action.androidActivity!==undefined){
        if(!/^[A-Za-z_][A-Za-z0-9_]*(?:\.[A-Za-z_][A-Za-z0-9_]*)*$/.test(observed.appId))throw new ActionRejectedError('Observed Android package identity is invalid');
        const user=(await this.shell(['am','get-current-user'])).toString().trim();if(!/^(?:0|[1-9]\d*)$/.test(user))throw new ActionRejectedError('Current Android user is unavailable');
        const component=observed.appId+'/'+action.androidActivity,qualified=action.androidActivity.startsWith('.')?observed.appId+action.androidActivity:action.androidActivity;
        const output=(await this.shell(['cmd','package','resolve-activity','--brief','--user',user,'-a','android.intent.action.VIEW','-d',action.url,'-n',component])).toString();
        const matches=output.split(/\r?\n/).map(line=>line.trim()).filter(line=>/^[A-Za-z0-9_.$]+\/\.?[A-Za-z0-9_.$]+$/.test(line)),resolved=matches[0]?.split('/');
        if(/Error:|Exception/.test(output)||matches.length!==1||resolved?.[0]!==observed.appId||(resolved[1]!.startsWith('.')?resolved[0]+resolved[1]:resolved[1])!==qualified)throw new ActionRejectedError('The selected Android activity does not resolve to the observed App for the current user');
        const currentUser=(await this.shell(['am','get-current-user'])).toString().trim(),current=await this.observeBeforeInput();
        if(currentUser!==user||current.appId!==observed.appId)throw new ActionRejectedError('App or Android user changed during activity verification');
        args=['am','start','-W','--user',user,'-a','android.intent.action.VIEW','-d',action.url,'-n',component];
      }
      const result=(await this.shell(args)).toString();if(/Error:|Exception/.test(result))throw Error('URL navigation failed: '+result);return;
    }
    if (action.type === 'tap'||action.type==='fill'||action.type==='append'||action.type==='long_press'||action.type==='double_tap') {
      const target = observed.elements.find(e => e.id === action.elementId); if (!target) throw new ActionRejectedError('Unknown element');
      const fresh = await this.observeBeforeInput();
      const chosen=resolveFresh(target,observed,fresh);
      if(action.type==='fill'&&chosen.password&&action.sensitive!==true)throw new ActionRejectedError('Password fields require an explicitly sensitive fill');
      if(action.type==='fill'&&action.sensitive===true&&chosen.password!==true)throw new ActionRejectedError('Sensitive fill requires a platform-confirmed password field');
      if(action.type==='fill'&&chosen.editable===false)throw new ActionRejectedError('Cannot fill a read-only element');
      if(action.type==='append'&&(chosen.editable===false||chosen.password||chosen.textAvailable===false))throw new ActionRejectedError('Append requires one readable non-password editable field');
      const rect=targetRect(chosen,fresh,action.type==='fill'||action.type==='append'?undefined:'touch');
      if(!rect)throw new ActionRejectedError('Target has no independent touch region');
      const [x1,y1,x2,y2]=rect;
      const appendText=action.type==='append'?chosen.text+action.text:undefined;if(appendText!==undefined&&appendText.length>10000)throw new ActionRejectedError('Combined input exceeds 10000 characters');
      const textInput=action.type==='fill'||action.type==='append',value=textInput?appendText??action.text:undefined,finalTextLength=textInput?action.finalTextLength??value!.length:undefined;
      if(textInput&&finalTextLength!<value!.length)throw new ActionRejectedError('Final text length is shorter than the fresh native input payload');
      const payload={snapshotId:fresh.deviceSnapshotId,type:action.type==='append'?'fill':action.type,x:Math.round((x1+x2)/2),y:Math.round((y1+y2)/2),nativeId:chosen.nativeId,bounds:chosen.bounds,resourceId:chosen.resourceId,...(value===undefined?{}:{text:value,finalTextLength}),...(action.type==='fill'&&action.sensitive?{sensitive:true}:{}),...('durationMs'in action?{durationMs:action.durationMs}:{})};
      if(await this.nativeAction(payload))return;
      if(action.type==='fill'||action.type==='append'||action.type==='double_tap')throw new ActionRejectedError('This action requires the current Vilox helper');
      if(action.type==='long_press')await this.shell(['input','swipe',String(payload.x),String(payload.y),String(payload.x),String(payload.y),String(action.durationMs)]);
      else await this.shell(['input','tap',String(payload.x),String(payload.y)]);
    } else if(action.type==='press'||action.type==='pinch'||action.type==='drag'){
      const fresh=await this.observeBeforeInput();if(fresh.appId!==observed.appId||fresh.width!==observed.width||fresh.height!==observed.height)throw new ActionRejectedError('Gesture context changed');
      if(action.type==='press'){await this.shell(['input','keyevent',androidKeys[action.key]]);return;}
      const from=gestureTarget(action.elementId,observed,fresh);
      if(action.type==='pinch'){const points=pinchPoints(from.rect,action.scale);if(!await this.nativeAction({snapshotId:fresh.deviceSnapshotId,type:'pinch',nativeId:from.element.nativeId,x:points.center.x,y:points.center.y,radius:points.radius,scale:action.scale,durationMs:action.durationMs}))throw new ActionRejectedError('Pinch requires the current native helper');return;}
      const to=gestureTarget(action.targetId,observed,fresh);await this.shell(['input','touchscreen','draganddrop',...([from.x,from.y,to.x,to.y].map(value=>String(Math.round(value)))),String(action.durationMs)]);
    } else if (action.type === 'tap_point') {
      requireActionableImage(observed);
      if(!observed.screenshot)throw new ActionRejectedError('Pixel target needs a fresh screenshot; request visual observation');
      const fresh=await this.observe({request:{image:'screen'}}).catch(()=>{throw new ActionRejectedError('Pixel target changed or unavailable; observe again')});
      if(fresh.appId!==observed.appId||fresh.width!==observed.width||fresh.height!==observed.height||(observed.rotation!==undefined&&fresh.rotation!==observed.rotation))throw new ActionRejectedError('Screen changed');
      const png=Buffer.from(fresh.screenshot!,'base64');
      if (!(action.region?sameImageRegion(Buffer.from(observed.screenshot,'base64'),png,action.region):sameTargetRegion(Buffer.from(observed.screenshot,'base64'),png,action.x,action.y))) throw new ActionRejectedError('Pixel target changed; select an element or observe again');
      await this.shell(['input', 'tap', String(Math.min(observed.width-1,Math.round(action.x*observed.width))), String(Math.min(observed.height-1,Math.round(action.y*observed.height)))]);
    } else if (action.type === 'swipe'||action.type==='scroll') {
      const fresh=await this.observeBeforeInput();
      if(fresh.appId!==observed.appId||fresh.width!==observed.width||fresh.height!==observed.height)throw new ActionRejectedError('Screen changed');
      const gesture=action.type==='scroll'?resolveScroll(action,observed,fresh):action;
      const scrolling=action.type==='scroll';
      let container:Element|undefined;
      if(scrolling){
        const original=observed.elements.find(element=>element.id===action.elementId);
        if(!original)throw new ActionRejectedError('Unknown scroll container');
        container=resolveFresh(original,observed,fresh);
      }
      if(await this.nativeAction({snapshotId:fresh.deviceSnapshotId,type:scrolling?'scroll':'swipe',...(scrolling?{nativeId:container?.nativeId}:{}),x:Math.min(observed.width-1,gesture.fromX*observed.width),y:Math.min(observed.height-1,gesture.fromY*observed.height),x2:Math.min(observed.width-1,gesture.toX*observed.width),y2:Math.min(observed.height-1,gesture.toY*observed.height),durationMs:gesture.durationMs}))return;
      if(scrolling)throw new ActionRejectedError('Semantic scrolling requires the current native Helper');
      const xy = [gesture.fromX*observed.width,gesture.fromY*observed.height,gesture.toX*observed.width,gesture.toY*observed.height].map(n => String(Math.round(n)));
      await this.shell(['input', 'swipe', ...xy, String(action.durationMs)]);
    } else if (action.type === 'back') {const fresh=await this.observeBeforeInput();if(fresh.appId!==observed.appId)throw new ActionRejectedError('App changed');if(!await this.nativeAction({snapshotId:fresh.deviceSnapshotId,type:'back'}))await this.shell(['input','keyevent','4']);}
    else if (action.type === 'type') {
      const fresh=await this.observeBeforeInput();
      if(fresh.appId!==observed.appId)throw new ActionRejectedError('App changed');
      const focused=fresh.elements.filter(e=>e.focused&&(e.editable===true||(e.editable===undefined&&roleFor('android',e.className)==='textbox'))&&e.enabled!==false&&e.visible!==false&&!e.password);
      if(focused.length!==1)throw new ActionRejectedError('Typing requires one identified focused editable field');
      if(focused.length===1&&focused[0]!.nativeId){const target=focused[0]!,text=target.text+action.text;if(await this.nativeAction({snapshotId:fresh.deviceSnapshotId,type:'fill',nativeId:target.nativeId,bounds:target.bounds,resourceId:target.resourceId,text,finalTextLength:text.length}))return;}
      if (!/^[\x20-\x7e]*$/.test(action.text)) throw new ActionRejectedError('Unicode input requires an installed test IME; no text was sent');
      await this.shell(['input', 'text', action.text.replaceAll('%', '\\%').replaceAll(' ', '%s')]);
    }
  }
  createRecording(store:CaptureSink,runId:string){return new AndroidRecording(this.device,this,adbPath,store,runId,this.ownership);}

}

export function driverFor(device: Device,ownership?:DeviceOwnership): Driver {
  if (device.platform === 'android') {const journal=ownership?new LocalDriverOwnership(ownership,'android'):undefined,driver=new AndroidDriver(device,journal?.scope);return journal?.bind(driver)??driver;}
  if (device.platform === 'ios') return new IosDriver(device,undefined,ownership);
  if (device.platform === 'harmony' && device.status === 'device') {const journal=ownership?new LocalDriverOwnership(ownership,'harmony'):undefined,driver=new HarmonyDriver(device,undefined,journal?.scope);return journal?.bind(driver)??driver;}
  throw new Error(`${device.platform} execution is not yet implemented; this device cannot be marked verified`);
}

/** Default local device inventory, driver factory, and exclusive lease owner. */
export class LocalDeviceAllocator implements DeviceAllocator {
  readonly acquisitionScope='lease-only' as const;
  list() { return devices(); }
  open(device: Device,ownership?:DeviceOwnership) { return driverFor(device,ownership); }
  async acquire(store: DeviceLeaseStore, deviceId: string, sessionId?:string) {
    const lock = new DeviceLock();
    await lock.acquire(store, deviceId,sessionId);
    return () => lock.release();
  }
}

export {AndroidTreeReader} from './android-tree.js';
export {hdcPath} from './harmony-transport.js';

export {deviceCapabilities} from './capabilities.js';

export {WebViewAction} from './webview.js';

export {targetRect,keyboardVisible} from './viewport.js';

export {validateAppLogCapture} from './app-logs.js';
