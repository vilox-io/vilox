import type {AppFilePushOptions} from './app-file-upload-contract.js';
import type {AppFilePullOptions} from './app-file-pull-contract.js';
import type {AppFileMutationOptions} from './app-file-mutations.js';
import {AppLogRequest,AppLogBudget,captureLogProcess,decodeAppLogs,linuxAppLogIdentity,linuxAppLogWindow,type AppLogOptions} from './app-logs.js';
import {AndroidAppFiles} from './android-app-files.js';
import type {AppFileOptions} from './app-files-contract.js';
import {HarmonyDriver} from './harmony.js';
import {hdcPath,harmonyShell} from './harmony-transport.js';
import {androidScreenState} from './screen-state.js';
import {androidLaunchWindowState} from './android-launch.js';
import {ObservationUnavailableError} from './errors.js';
import {targetRect} from './viewport.js';
import {sameTargetRegion} from './pixels.js';
import {startVideoHub} from './video-hub.js';
import {registerPreview} from './preview.js';
import {AndroidWebViews,type WebViewAction} from './webview.js';
import {AndroidForwardOwner,AndroidForwardOwnershipError} from './android-forwards.js';
import {resolveFresh,type Selector} from './locator.js';
import {normalizeTree,AndroidTreeReader} from './android-tree.js';
import {roleFor} from './roles.js';
import {IosDriver,wdaAvailable,discoverPhysicalIos} from './ios-wda.js';
import { execFile, spawn } from 'node:child_process';
import { promisify } from 'node:util';
import { access, stat, chmod } from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import { XMLParser } from 'fast-xml-parser';
import { ActionSchema, type Action, type Device, type Element, type Observation, type CaptureSink } from './contracts.js';
import { id } from './identity.js';
import {ActionRejectedError,type Driver} from './driver.js';
export {ActionSchema,DeviceSchema,Platform} from './contracts.js';
export type {Action,Device,Element,Observation,CaptureSink} from './contracts.js';
export {ActionRejectedError} from './driver.js';
export type {Driver} from './driver.js';

import {androidInstalledApkIdentity} from './android-app-identity.js';

const exec = promisify(execFile);
const quote = (s: string) => "'" + s.replaceAll("'", "'\\''") + "'";
export async function runCommand(file: string, args: string[], timeout = 15000): Promise<Buffer> {
  try { const r = await exec(file, args, { encoding: 'buffer', timeout, maxBuffer: 24 * 1024 * 1024 }); return r.stdout; }
  catch (e: any) {
    const stderr=String(e.stderr??'').trim();
    const outcome=`code=${String(e.code??'unknown')}, signal=${String(e.signal??'none')}, killed=${e.killed===true}`;
    throw new Error(`${path.basename(file)}: ${outcome}${stderr?'; '+stderr.slice(0,1500):'; no stderr'}`);
  }
}
export async function adbPath() {
  for (const p of [process.env.VELA_ADB_PATH, path.join(os.homedir(), 'Android/sdk/platform-tools/adb'), path.join(os.homedir(), 'Library/Android/sdk/platform-tools/adb')]) {
    if (p) try { await access(p); return p; } catch {}
  }
  return 'adb';
}
export async function devices(): Promise<Device[]> {
  const out: Device[] = [];
  try {
    const lines = (await runCommand(await adbPath(), ['devices', '-l'])).toString().split('\n').slice(1);
    for (const line of lines) {
      const m = /^(\S+)\s+(device|offline|unauthorized)\b(.*)$/.exec(line); if (!m) continue;
      out.push({ id: m[1]!, platform: 'android', status: m[2]!, name: /model:(\S+)/.exec(m[3]!)?.[1] ?? m[1]!, kind: m[1]!.startsWith('emulator-') ? 'simulator' : 'physical' });
    }
  } catch {}
  try {
    const helperReady=await wdaAvailable('simulator');
    const all = JSON.parse((await runCommand('xcrun', ['simctl', 'list', 'devices', 'booted', '--json'])).toString());
    for (const list of Object.values(all.devices ?? {}) as any[][]) for (const d of list) out.push({ id: d.udid, name: d.name, platform: 'ios', kind: 'simulator', status: d.state === 'Booted' ? (helperReady ? 'device' : 'driver_unavailable') : d.state.toLowerCase() });
  } catch {}
  try{out.push(...await discoverPhysicalIos());}catch{}
  try {
    for (const line of (await runCommand(await hdcPath(), ['list', 'targets', '-v'])).toString().trim().split('\n')) {
      const [serial,transport,state]=line.trim().split(/\s+/);
      if (!serial || !['TCP','USB'].includes(transport??'') || state!=='Connected') continue;
      const name=await harmonyShell(serial,['param','get','const.product.model'],3000).then(value=>value.trim(),()=>'');
      const kind=transport==='TCP'&&/^(127\.0\.0\.1|localhost):\d+$/.test(serial)?'simulator' as const:'physical' as const;
      const uitest=await harmonyShell(serial,['uitest','--version'],3000).then(value=>value.trim(),()=>"");
      out.push({id:serial,name:name||serial,platform:'harmony',status:uitest?'device':'driver_unavailable',kind});
    }
  } catch {}
  return out;
}
export function parseElements(xml: string): Element[] {
  const root = new XMLParser({ ignoreAttributes: false, attributeNamePrefix: '', processEntities: true }).parse(xml);
  const adapt=(n:any):any=>Array.isArray(n)?n.map(adapt):n&&typeof n==='object'?{...n,children:Object.values(n).filter(v=>v&&typeof v==='object').flatMap(v=>{const value=adapt(v);return Array.isArray(value)?value:[value];})}:n;
  return normalizeTree(adapt(root));
}

export class AndroidDriver implements Driver {
  private launchPendingApp?:string;
  readonly validatesCurrentContext=true as const;
  private treeReader:AndroidTreeReader;private webviews:AndroidWebViews;private forwardOwner:AndroidForwardOwner;private fileOwner:AndroidAppFiles;private helperChecksLock=false;
  assertQuiescent(){this.fileOwner.assertQuiescent();}
  async files(appId:string,options:AppFileOptions,signal?:AbortSignal){return this.fileOwner.files(appId,options,signal);}
 async mutateFiles(appId:string,options:AppFileMutationOptions,signal?:AbortSignal){return this.fileOwner.mutate(appId,options,signal);}
 async fileMutationOutcome(appId:string,mutationId:string){return this.fileOwner.mutationOutcome(appId,mutationId);}
 async pendingFileMutations(appId:string){return this.fileOwner.pendingMutations(appId);}
 async acknowledgeFileMutation(appId:string,mutationId:string,acceptUnknown:true){return this.fileOwner.acknowledgeMutation(appId,mutationId,acceptUnknown);}
 async cleanupFilePush(appId:string,transferId:string){return this.fileOwner.cleanupPush(appId,transferId);}
 async pushFile(appId:string,request:AppFilePushOptions,signal?:AbortSignal){return this.fileOwner.push(appId,request,signal);}
 async filePushOutcome(appId:string,transferId:string){return this.fileOwner.pushOutcome(appId,transferId);}
 async pendingFilePushes(appId:string){return this.fileOwner.pendingPushes(appId);}
 async acknowledgeFilePush(appId:string,transferId:string,acceptUnknown:true){return this.fileOwner.acknowledgePush(appId,transferId,acceptUnknown);}
 async pullFile(appId:string,request:AppFilePullOptions,signal?:AbortSignal){return this.fileOwner.pull(appId,request,signal);}
 async filePullOutcome(appId:string,transferId:string){return this.fileOwner.pullOutcome(appId,transferId);}
 async pendingFilePulls(appId:string){return this.fileOwner.pendingPulls(appId);}
 async acknowledgeFilePull(appId:string,transferId:string,acceptUnknown:true){return this.fileOwner.acknowledgePull(appId,transferId,acceptUnknown);}
 async readFilePullChunk(appId:string,transferId:string,offset:string,maxBytes:number){return this.fileOwner.readPullChunk(appId,transferId,offset,maxBytes);}
 async removeFilePullArtifact(appId:string,transferId:string){return this.fileOwner.removePullArtifact(appId,transferId);}
 async recoverFileResources(){await this.fileOwner.close();}
 async prepareFiles(appId:string,options:{timeoutMs?:number},signal?:AbortSignal){return this.fileOwner.prepare(appId,options,signal);}
  async releaseFiles(appId:string){return this.fileOwner.release(appId);}
  async webview(appId:string,action:WebViewAction){return this.webviews.execute(appId,action)}
  async close(){await this.fileOwner.close();try{await this.webviews.close();}finally{try{await this.treeReader.close();}finally{await this.forwardOwner.close();}}}
  async reconnect(_appId:string){await this.close();this.treeReader=new AndroidTreeReader(this,this.device.id,false,this.androidBackend);this.webviews=new AndroidWebViews(this,this.device.id);}
  constructor(readonly device: Device,private androidBackend:'helper'|'legacy-system'='helper') {this.fileOwner=new AndroidAppFiles(device,adbPath);this.forwardOwner=new AndroidForwardOwner(device.id,(args,timeout)=>this.rawAdb(args,timeout));this.treeReader=new AndroidTreeReader(this,device.id,false,androidBackend);this.webviews=new AndroidWebViews(this,device.id);}
  private async rawAdb(args:string[],timeout=15000){return runCommand(await adbPath(),['-s',this.device.id,...args],timeout);}
  async adb(args: string[], timeout = 15000) {
    if(args[0]==='forward'&&args[1]==='tcp:0'&&args.length===3)return this.forwardOwner.allocate(args[2]!,timeout);
    if(args[0]==='forward'&&args[1]==='--remove'&&args.length===3){await this.forwardOwner.release(args[2]!);return Buffer.alloc(0);}
    return this.rawAdb(args,timeout);
  }
  async shell(args: string[], timeout = 15000) { return this.adb(['shell', args.map(quote).join(' ')], timeout); }
  async logs(appId:string,input:AppLogOptions,signal?:AbortSignal){
    const options=AppLogRequest.parse(input),budget=new AppLogBudget(options.timeoutMs,signal),shell=(args:string[],timeout?:number)=>budget.read(ms=>this.shell(args,ms),timeout);
    try{
    const before=await linuxAppLogIdentity(shell,appId,true),since=await linuxAppLogWindow(shell,before.start,options.mode==='follow'?0:options.seconds);
    const file=await budget.read(()=>adbPath());
    const captured=await budget.read((timeoutMs,signal)=>captureLogProcess(file,['-s',this.device.id,'logcat',...(options.mode==='follow'?[]:['-d']),'-v','epoch','--pid='+before.pid,options.mode==='follow'?'-T':'-t',since.toFixed(6)],{...options,timeoutMs},signal));
    const after=await linuxAppLogIdentity(shell,appId,true);if(JSON.stringify(after)!==JSON.stringify(before))throw new ActionRejectedError('日志读取期间 App 进程已更换，结果未归属到当前进程');
    return decodeAppLogs(captured,appId,before.pid,'android-logcat',since,options);
    }finally{budget.close();}
  }
  async appIdentity(appId:string,options?:{strong?:boolean}){
    if(options?.strong)return androidInstalledApkIdentity((args,timeout)=>this.shell(args,timeout),appId);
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
  private async assertUnlocked(){if((await this.screenState()).locked)throw new ActionRejectedError('设备已锁屏，请先解锁后继续验证');}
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
  async observe(options:{screenshot?:boolean;tree?:boolean;query?:Selector}={}): Promise<Observation> {
    const started=performance.now(),timings:Record<string,number>={};
    const timed=async<T>(key:string,call:()=>Promise<T>)=>{const t=performance.now();try{return await call();}finally{timings[key]=Math.round(performance.now()-t);}};
    const checkedLock=!this.helperChecksLock||options.tree===false;
    if(checkedLock)await timed('lockStateMs',()=>this.assertUnlocked());
    const treeFailure=(error:Error)=>{if(error instanceof AndroidForwardOwnershipError)throw error;return{value:undefined,error:String(error.message),errorCode:'code'in error?String(error.code):undefined};};
    if(this.launchPendingApp&&options.tree!==false){
      const window=(await timed('launchWindowMs',()=>this.shell(['dumpsys','window','-a'],5000))).toString();
      const state=androidLaunchWindowState(window,this.launchPendingApp);
      if(state!=='ready')throw new ObservationUnavailableError(state==='pending'?'Android 启动窗口仍在变化；尚未开放语义操作':'Android 启动窗口就绪证据不完整；尚未开放语义操作');
      this.launchPendingApp=undefined;
    }
    let snapshot=options.tree===false?{value:undefined,error:'本观察仅采集截图，UI 树尚未采集',errorCode:'SCREENSHOT_ONLY'}:await timed('treeMs',()=>this.treeReader.read({includeInvisible:options.query!==undefined})).then(value=>({value,error:undefined as string|undefined,errorCode:undefined as string|undefined})).catch(treeFailure);
    this.helperChecksLock=snapshot.value?.unlocked===true;
    if(!this.helperChecksLock&&!checkedLock)await timed('lockStateMs',()=>this.assertUnlocked());
    let png=options.screenshot===false?undefined:await timed('screenshotMs',()=>this.adb(['exec-out','screencap','-p']));
    if(png&&snapshot.value){
      const before=snapshot.value;
      const after=await timed('consistencyTreeMs',()=>this.treeReader.read({includeInvisible:options.query!==undefined})).then(value=>({value,error:undefined as string|undefined,errorCode:undefined as string|undefined})).catch(treeFailure);
      const signature=(tree:NonNullable<typeof snapshot.value>)=>JSON.stringify({state:tree.deviceState?{appId:tree.deviceState.appId,width:tree.deviceState.width,height:tree.deviceState.height,rotation:tree.deviceState.rotation}:undefined,elements:tree.elements??parseElements(tree.raw)});
      if(!after.value){snapshot=after;png=undefined;}
      else{
        snapshot=after;
        if(signature(before)!==signature(after.value)){
          png=undefined;
          after.value.warnings.push('截图期间界面树发生变化，已丢弃未对齐的截图；需要视觉证据时请重新观察');
        }
      }
    }
    const window=snapshot.value?.deviceState?'':(await timed('windowMs',()=>this.shell(['dumpsys','window']))).toString();
    const sizes=[...window.matchAll(/\bcur=(\d+)x(\d+)/g)];
    // Multiple displays or unknown geometry need a real current screenshot, never guessed bounds.
    const helper=snapshot.value?.deviceState;
    // Current DisplayRotation fields start their own line; configs and saved
    // TaskSnapshots also contain mRotation but do not describe this capture.
    const rotations=[...window.matchAll(/^\s*mRotation=(ROTATION_(?:0|90|180|270)|[0-3])\b/gm)];
    const rotation=helper?.rotation??(sizes.length===1&&rotations.length===1?(rotations[0]![1]!.startsWith('ROTATION_')?Number(rotations[0]![1]!.slice(9))/90:Number(rotations[0]![1])):undefined);
    const geometry=helper?[helper.width,helper.height]:sizes.length===1?[Number(sizes[0]![1]),Number(sizes[0]![2])]:undefined;
    if(!png&&!geometry)png=await timed('geometryScreenshotMs',()=>this.adb(['exec-out','screencap','-p']));
    if(png&&(png.length<24||png.toString('hex',0,8)!=='89504e470d0a1a0a'))throw new Error('Invalid device screenshot');
    const width=png?png.readUInt32BE(16):geometry![0]!,height=png?png.readUInt32BE(20):geometry![1]!;
    if(width<=0||height<=0)throw new Error('Invalid screen geometry');
    const focused=helper?.appId??/mCurrentFocus=Window\{[^\n]*?\s(?:u\d+\s+)?([\w.]+)\//.exec(window)?.[1]??/mFocusedApp=.*?\s([\w.]+)\//.exec(window)?.[1]??'';
    timings.totalMs=Math.round(performance.now()-started);
    const tree=snapshot.value;
    for(const [key,value] of Object.entries(tree?.collectorTimings??{}))if(Number.isFinite(value)&&value>=0)timings['collector.'+key]=value;
    return{visibilityModel:tree?.visibilityModel,treeComplete:tree?.treeComplete===true&&!snapshot.error,treeScope:tree?.treeScope??'unknown',captureStartedAt:new Date(Date.now()-(performance.now()-started)).toISOString(),captureEndedAt:new Date().toISOString(),rotation,screenshotWidth:png?.readUInt32BE(16),screenshotHeight:png?.readUInt32BE(20),id:id('obs'),deviceId:this.device.id,at:new Date().toISOString(),appId:focused,width,height,screenshot:png?.toString('base64'),tree:tree?.raw??'',treeFormat:tree?.format,treeSource:tree?.source,deviceSnapshotId:helper?.snapshotId,deviceCapturedAtMs:helper?.capturedAtMs,elements:tree?.elements??(tree?parseElements(tree.raw):[]),treeError:snapshot.error,treeErrorCode:snapshot.errorCode,warnings:tree?.warnings,timings};
  }
  async act(input: Action, observed: Observation) {
    const action = ActionSchema.parse(input);
    if (action.type === 'observe') return;
    if (action.type === 'wait') { await new Promise(r => setTimeout(r, action.milliseconds)); return; }
    if (action.observationId !== observed.id || observed.deviceId !== this.device.id) throw new ActionRejectedError('Stale or foreign observation');
    if (Date.now() - Date.parse(observed.at) > 30000) throw new ActionRejectedError('Observation expired; observe again');
    if(action.type==='background'){
      const fresh=await this.observe({screenshot:false});if(fresh.appId!==observed.appId)throw new ActionRejectedError('App changed before background transition');
      const launcher=(await this.shell(['cmd','package','resolve-activity','--brief','-a','android.intent.action.MAIN','-c','android.intent.category.HOME'])).toString().trim().split('\n').at(-1)?.split('/')[0];
      if(!launcher||!/^[A-Za-z0-9_.]+$/.test(launcher))throw new ActionRejectedError('无法确认桌面身份，未发送后台操作');
      await this.shell(['input','keyevent','3']);await new Promise(r=>setTimeout(r,action.milliseconds));await this.assertUnlocked();
      const now=await this.observe({screenshot:false});if(![launcher,observed.appId].includes(now.appId))throw Error('后台期间前台被其他应用接管，未自动抢回焦点');
      await this.launch(observed.appId,false);return;
    }
    if(action.type==='switch_context'){const fresh=await this.observe({screenshot:false});if(fresh.appId!==action.appId)throw new ActionRejectedError('Requested App is not foreground');return;}
    if(action.type==='open_url'){const fresh=await this.observe({screenshot:false});if(fresh.appId!==observed.appId)throw new ActionRejectedError('App changed');const result=(await this.shell(['am','start','-W','-a','android.intent.action.VIEW','-d',action.url,'-p',observed.appId])).toString();if(/Error:|Exception/.test(result))throw Error('URL navigation failed: '+result);return;}
    if (action.type === 'tap'||action.type==='fill'||action.type==='long_press'||action.type==='double_tap') {
      const target = observed.elements.find(e => e.id === action.elementId); if (!target) throw new ActionRejectedError('Unknown element');
      const fresh = await this.observe({screenshot:false});
      const chosen=resolveFresh(target,observed,fresh);
      if(action.type==='fill'&&chosen.password)throw new ActionRejectedError('Cannot fill a password-protected subtree');
      if(action.type==='fill'&&chosen.editable===false)throw new ActionRejectedError('Cannot fill a read-only element');
      const [x1,y1,x2,y2]=targetRect(chosen,fresh)!;
      const payload={snapshotId:fresh.deviceSnapshotId,type:action.type,x:Math.round((x1+x2)/2),y:Math.round((y1+y2)/2),nativeId:chosen.nativeId,bounds:chosen.bounds,resourceId:chosen.resourceId,...('text'in action?{text:action.text}:{}),...('durationMs'in action?{durationMs:action.durationMs}:{})};
      if(await this.treeReader.action(payload))return;
      if(action.type==='fill'||action.type==='double_tap')throw new ActionRejectedError('This action requires the current Vela helper');
      if(action.type==='long_press')await this.shell(['input','swipe',String(payload.x),String(payload.y),String(payload.x),String(payload.y),String(action.durationMs)]);
      else await this.shell(['input','tap',String(payload.x),String(payload.y)]);
    } else if (action.type === 'tap_point') {
      if(!observed.screenshot)throw new ActionRejectedError('Pixel target needs a fresh screenshot; request visual observation');
      const fresh=await this.observe({screenshot:true,tree:false}).catch(()=>{throw new ActionRejectedError('Pixel target changed or unavailable; observe again')});
      if(fresh.appId!==observed.appId||fresh.width!==observed.width||fresh.height!==observed.height||(observed.rotation!==undefined&&fresh.rotation!==observed.rotation))throw new ActionRejectedError('Screen changed');
      const png=Buffer.from(fresh.screenshot!,'base64');
      if (!sameTargetRegion(Buffer.from(observed.screenshot,'base64'),png,action.x,action.y)) throw new ActionRejectedError('Pixel target changed; select an element or observe again');
      await this.shell(['input', 'tap', String(Math.min(observed.width-1,Math.round(action.x*observed.width))), String(Math.min(observed.height-1,Math.round(action.y*observed.height)))]);
    } else if (action.type === 'swipe') {
      const fresh=await this.observe({screenshot:false});
      if(fresh.appId!==observed.appId||fresh.width!==observed.width||fresh.height!==observed.height)throw new ActionRejectedError('Screen changed');
      if(await this.treeReader.action({snapshotId:fresh.deviceSnapshotId,type:'swipe',x:Math.min(observed.width-1,action.fromX*observed.width),y:Math.min(observed.height-1,action.fromY*observed.height),x2:Math.min(observed.width-1,action.toX*observed.width),y2:Math.min(observed.height-1,action.toY*observed.height),durationMs:action.durationMs}))return;
      const xy = [action.fromX*observed.width,action.fromY*observed.height,action.toX*observed.width,action.toY*observed.height].map(n => String(Math.round(n)));
      await this.shell(['input', 'swipe', ...xy, String(action.durationMs)]);
    } else if (action.type === 'back') {const fresh=await this.observe({screenshot:false});if(fresh.appId!==observed.appId)throw new ActionRejectedError('App changed');if(!await this.treeReader.action({snapshotId:fresh.deviceSnapshotId,type:'back'}))await this.shell(['input','keyevent','4']);}
    else if (action.type === 'type') {
      const fresh=await this.observe({screenshot:false});
      if(fresh.appId!==observed.appId)throw new ActionRejectedError('App changed');
      const focused=fresh.elements.filter(e=>e.focused&&(e.editable===true||(e.editable===undefined&&roleFor('android',e.className)==='textbox'))&&e.enabled!==false&&e.visible!==false&&!e.password);
      if(focused.length!==1)throw new ActionRejectedError('Typing requires one identified focused editable field');
      if(focused.length===1&&focused[0]!.nativeId){const target=focused[0]!;if(await this.treeReader.action({snapshotId:fresh.deviceSnapshotId,type:'fill',nativeId:target.nativeId,bounds:target.bounds,resourceId:target.resourceId,text:target.text+action.text}))return;}
      if (!/^[\x20-\x7e]*$/.test(action.text)) throw new ActionRejectedError('Unicode input requires an installed test IME; no text was sent');
      await this.shell(['input', 'text', action.text.replaceAll('%', '\\%').replaceAll(' ', '%s')]);
    }
  }
  async startPreview(runId:string){
    await this.assertUnlocked();
    return registerPreview(this.device.id,runId,async()=>{
      await this.assertUnlocked();
      return this.adb(['exec-out','screencap','-p'],5000);
    },{mime:'image/png',source:'android-screencap'});
  }
  async startCapture(store: CaptureSink, runId: string) {
    await this.assertUnlocked();
    const shared=await startVideoHub(await adbPath(),this.device.id,store,runId);
    if(shared){
      const logs=spawn(await adbPath(),['-s',this.device.id,'logcat','-v','threadtime','-T','1'],{stdio:['ignore','pipe','ignore']});
      const parts:Buffer[]=[];let bytes=0,error='';logs.on('error',e=>{error=e.message});logs.stdout.on('data',chunk=>{if(bytes<2*1024*1024)parts.push(chunk);bytes+=chunk.length});
      return async()=>{try{return[...await shared(),await store.blob(runId,id('logcat')+'.log',Buffer.concat(parts))]}finally{logs.kill('SIGTERM');if(error||bytes>2*1024*1024)await store.event(runId,'capture_warning',{message:error||'logcat truncated',evidenceTruncated:'logcat'})}};
    }
    const remote = `/sdcard/vela-${runId}.mp4`;
    const adb = await adbPath();
    const startedAt = Date.now();
    const script = `screenrecord --time-limit 180 --bit-rate 2000000 ${quote(remote)} & recording_pid=$!; echo VELA_PID=$recording_pid; wait $recording_pid`;
    const video = spawn(adb, ['-s', this.device.id, 'shell', script], { stdio: ['ignore', 'pipe', 'pipe'] });
    let error = '', pidOutput = '', remotePid: string | undefined;
    video.stdout?.on('data', d => { pidOutput += d.toString(); remotePid = /VELA_PID=(\d+)/.exec(pidOutput)?.[1]; });
    video.stderr?.on('data', d => { error = (error + d.toString()).slice(-2000); });
    video.on('error', e => { error = e.message; });
    const logs = spawn(adb, ['-s', this.device.id, 'logcat', '-v', 'threadtime', '-T', '1'], { stdio: ['ignore', 'pipe', 'ignore'] });
    logs.on('error', e => { error += `; logcat: ${e.message}`; });
    const parts: Buffer[] = []; let size = 0, logTruncated = false;
    logs.stdout?.on('data', d => { if (size < 2 * 1024 * 1024) { parts.push(d); size += d.length; } else logTruncated = true; });
    await store.event(runId, 'capture_started', { recordingLimitSeconds: 180, logsLimitBytes: 2 * 1024 * 1024 });
    return async () => {
      if (remotePid && video.exitCode === null) await this.shell(['kill', '-INT', remotePid]).catch(e => { error += e.message; });
      else if (video.exitCode === null) video.kill('SIGTERM');
      logs.kill('SIGTERM');
      if (video.exitCode === null) await Promise.race([new Promise<void>(r => video.once('exit', () => r())), new Promise<void>(r => setTimeout(r, 2500))]);
      const paths: string[] = [];
      const relative = `runs/${runId}/${id('recording')}.mp4`;
      const local = store.file(relative);
      try {
        await this.adb(['pull', remote, local], 45000);
        await chmod(local, 0o600);
        const info = await stat(local);
        if (info.size < 32) throw new Error('Recording file is empty');
        paths.push(relative);
        await store.event(runId, 'video_coverage', { path: relative, completeWindow: Date.now() - startedAt < 180000, bytes: info.size });
      } catch (e: any) {
        await store.event(runId, 'capture_warning', { message: error || e.message, evidenceMissing: 'video' });
      }
      paths.push(await store.blob(runId, id('logcat') + '.log', Buffer.concat(parts)));
      if (logTruncated) await store.event(runId, 'capture_warning', { message: 'Log capture reached its size limit', evidenceTruncated: 'logcat' });
      await this.shell(['rm', '-f', remote]).catch(() => {});
      return paths;
    };
  }
}

export function driverFor(device: Device): Driver {
  if (device.platform === 'android') return new AndroidDriver(device);
  if (device.platform === 'ios' && device.status === 'device') return new IosDriver(device);
  if (device.platform === 'harmony' && device.status === 'device') return new HarmonyDriver(device);
  throw new Error(`${device.platform} execution is not yet implemented; this device cannot be marked verified`);
}

export {SelectorSchema,selectElements,waitForTarget,suggestSelector} from './locator.js';

export {deviceCapabilities} from './capabilities.js';

export {videoPreview,devicePreview} from './video-hub.js';
export {WebViewAction} from './webview.js';

export {scrollToTarget} from './scroll.js';
export {targetRect,keyboardVisible} from './viewport.js';

export {validateAppLogCapture} from './app-logs.js';
export {validateAppFileCapture,AppFileCancelledError} from './app-files.js';
