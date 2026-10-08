import {FrameSourcePool} from './frames.js';
import {HarmonyWebViews} from './harmony-webview.js';
import type {WebViewAction} from './webview.js';
import {FrameRecording} from './frame-recording.js';
import {AppLogRequest,AppLogBudget,captureLogProcess,decodeAppLogs,linuxAppLogIdentity,harmonyAppLogWindow,type AppLogOptions} from './app-logs.js';
import {hdcPath,harmonyShell} from './harmony-transport.js';
import {HarmonyCliControl} from './harmony-cli-control.js';
import type {HarmonyControl} from './harmony-control.js';
import type {Driver} from './driver.js';
import {ActionSchema,type Device,type Element,type Observation,type Action,type CaptureSink} from './contracts.js';
import {ActionRejectedError,ObservationUnavailableError,TargetChangedError} from './errors.js';
import {resolveScroll} from './scroll.js';
import {gestureTarget,harmonyKeys} from './gestures.js';
import {DeviceTunnel} from './tunnel.js';
import type {DeviceOwnership} from './native-process.js';
import {resolveFresh} from './target.js';
import {targetRect} from './viewport.js';
import {roleFor} from './roles.js';
import {sameTargetRegion,sameImageRegion} from './pixels.js';
import {id} from './identity.js';
import {HarmonyScreenSource,harmonyScreenConfigured} from './harmony-screen.js';
import {SnapshotFrameSource,type DeviceFrameSource} from './frames.js';
const bool=(value:unknown)=>value===true||value==='true'||value===1||value==='1';
const optionalBool=(value:unknown):boolean|undefined=>value===true||value==='true'||value===1||value==='1'?true:value===false||value==='false'||value===0||value==='0'?false:undefined;
const bounds=(value:unknown):[number,number,number,number]|undefined=>{const match=typeof value==='string'?/^\[(-?\d+),(-?\d+)\]\[(-?\d+),(-?\d+)\]$/.exec(value):null;if(!match)return;return match.slice(1).map(Number) as [number,number,number,number];};
/** Preserve window ancestry and raw identities; redact passwords before host publication. */
export function harmonyTree(raw:any,unfiltered?:unknown){
 const geometry=bounds(raw?.attributes?.bounds);if(!geometry||geometry[0]!==0||geometry[1]!==0||geometry[2]<=0||geometry[3]<=0)throw Error('UiTest screen geometry unavailable');
 const windows=(raw.children??[]).filter((n:any)=>bool(n.attributes?.focused)&&n.attributes?.bundleName);
 const apps=[...new Set<string>(windows.map((n:any)=>n.attributes.bundleName))];if(apps.length!==1)throw new ObservationUnavailableError('UiTest foreground window is missing or ambiguous');
 const elements:Element[]=[];let complete=true;
 function visit(n:any,parentId?:string,packageName='',depth=0,drawingOrder=0,inheritedPassword=false){
  if(depth>128||elements.length>=12000){complete=false;return;}if(!n||typeof n!=='object'){complete=false;return;}
  const a=n.attributes??{},rect=bounds(a.bounds),password=inheritedPassword||optionalBool(a.password)===true||optionalBool(a.isPassword)===true;packageName=a.bundleName||packageName;let parent=parentId;
  if(!rect||rect[2]<rect[0]||rect[3]<rect[1]||n.children!==undefined&&!Array.isArray(n.children)){complete=false;return;}
  if(rect){
   parent=String(elements.length);const type=String(a.type??''),editable=optionalBool(a.editable??a.isEditable);
   const windowId=Number(a.hostWindowId),zIndex=Number(a.zIndex);
   elements.push({id:parent,parentId,nativeId:a.hashcode||a.hierarchy,packageName,className:type,resourceId:a.id??'',text:password?'':typeof a.text==='string'?a.text:'',textAvailable:!password&&typeof a.text==='string',description:password?'':String(a.description??''),password,role:roleFor('harmony',type),bounds:rect,rawBounds:bounds(a.origBounds),visible:a.visible===undefined?undefined:bool(a.visible),enabled:a.enabled===undefined?undefined:bool(a.enabled),focused:bool(a.focused),checked:a.checked===undefined?undefined:bool(a.checked),selected:a.selected===undefined?undefined:bool(a.selected),editable,clickable:bool(a.clickable),scrollable:bool(a.scrollable),drawingOrder,...(Number.isFinite(windowId)&&a.hostWindowId!==undefined?{windowId}:{}),...(Number.isFinite(zIndex)&&a.zIndex!==undefined?{zIndex}:{})});  }
  for(const [index,child] of (n.children??[]).entries())visit(child,parent,packageName,depth+1,index,password);
 }
 // Default UiTest dumps filter invisible nodes. Only the explicitly unfiltered
 // window list, bracketed by matching foreground/viewport reads, proves its scope.
 if(unfiltered!==undefined){
  if(!Array.isArray(unfiltered)||!unfiltered.length)throw new ObservationUnavailableError('UiTest unfiltered windows are unavailable');
  const focused=unfiltered.filter(n=>bool(n?.attributes?.focused)&&n?.attributes?.bundleName),window=windows.find((n:any)=>n.attributes.bundleName===apps[0]);
  if(focused.length!==1||focused[0]?.attributes.bundleName!==apps[0]||!window?.attributes?.hashcode||focused[0]?.attributes.hashcode!==window.attributes.hashcode)throw new ObservationUnavailableError('UiTest window identity changed during full capture');
  const displays=new Set(unfiltered.map(n=>n?.attributes?.displayId));
  if(displays.size!==1||displays.has(undefined))throw new ObservationUnavailableError('UiTest full scope spans unknown or multiple displays');
  unfiltered.forEach(n=>visit(n));
 }else visit(raw);
 return{elements,treeComplete:unfiltered!==undefined&&complete,reportedTreeComplete:complete,width:geometry[2],height:geometry[3],appId:apps[0]!};
}
function treeSignature(tree:ReturnType<typeof harmonyTree>){return JSON.stringify({appId:tree.appId,width:tree.width,height:tree.height,elements:tree.elements.filter(element=>element.packageName===tree.appId)});}
export function harmonyEntry(output:string,appId:string){
 const start=output.indexOf('{');if(start<0)throw Error(`目标鸿蒙 App ${appId} 未安装，或系统无法读取其身份`);
 const data=JSON.parse(output.slice(start));if(data.name!==appId)throw Error('Bundle identity mismatch');
 const module=data.hapModuleInfos?.find((m:any)=>m.moduleName===data.entryModuleName);const ability=module?.mainElementName||module?.mainAbility;
 if(!module?.moduleName||!ability)throw Error('Bundle has no explicit launch entry');return{module:module.moduleName as string,ability:ability as string,versionCode:data.versionCode,versionName:data.versionName};
}
export class HarmonyDriver implements Driver {
 readonly validatesCurrentContext=true as const;
 readonly recordingSupported=true;
 private control:HarmonyControl;private frameSources=new FrameSourcePool();private screenshotFrames?:Promise<DeviceFrameSource>;
 private webviews:HarmonyWebViews;
 constructor(readonly device:Device,private controlFactory:(device:Device)=>HarmonyControl=defaultHarmonyControl,private ownership?:DeviceOwnership){
  this.control=controlFactory===defaultHarmonyControl?new HarmonyCliControl(device.id,undefined,undefined,ownership):controlFactory(device);
  this.webviews=new HarmonyWebViews(device.id,ownership);
 }
 async webview(appId:string,action:WebViewAction){if((action.type==='click'||action.type==='fill')&&(await this.foreground()).appId!==appId)throw new ActionRejectedError('Selected App is no longer foreground; no input dispatched');return this.webviews.execute(appId,action);}
 async prepare(){await this.control.ready();}
 openTunnel(hostPort:number,devicePort:number){return DeviceTunnel.open(this.device,hostPort,devicePort,this.ownership);}
 async foreground(){await this.control.ready();return{appId:harmonyTree(await this.control.tree()).appId};}
 async close(){const errors:unknown[]=[];try{await this.frameSources.close();this.screenshotFrames=undefined;}catch(error){errors.push(error);}try{await this.webviews.close();}catch(error){errors.push(error);}try{await this.control.close();}catch(error){errors.push(error);}if(errors.length===1)throw errors[0];if(errors.length>1)throw new AggregateError(errors,'Harmony driver cleanup failed');}
 async reconnect(appId:string){await this.close();this.control=this.controlFactory===defaultHarmonyControl?new HarmonyCliControl(this.device.id,undefined,undefined,this.ownership):this.controlFactory(this.device);this.webviews=new HarmonyWebViews(this.device.id,this.ownership);await this.launch(appId);}
 private shell(args:string[],timeout?:number){return harmonyShell(this.device.id,args,timeout);}
 async logs(appId:string,input:AppLogOptions,signal?:AbortSignal){
  const options=AppLogRequest.parse(input),budget=new AppLogBudget(options.timeoutMs,signal),shell=(args:string[],timeout?:number)=>budget.read(ms=>this.shell(args,ms),timeout);
  try{
  const before=await linuxAppLogIdentity(shell,appId,false),since=await harmonyAppLogWindow(shell,before.pid,options.mode==='follow'?0:options.seconds);
  const file=await budget.read(()=>hdcPath());
  const captured=await budget.read((timeoutMs,signal)=>captureLogProcess(file,['-t',this.device.id,'shell',`hilog ${options.mode==='follow'?'':'-x '}-P ${before.pid} -v epoch -v nsec`],{...options,timeoutMs},signal));
  const after=await linuxAppLogIdentity(shell,appId,false);if(JSON.stringify(after)!==JSON.stringify(before))throw new ActionRejectedError('日志读取期间 App 进程已更换');
  return decodeAppLogs(captured,appId,before.pid,'harmony-hilog',since,options);
  }finally{budget.close();}
 }
 async appIdentity(appId:string){
  if(!/^[A-Za-z0-9_.-]+$/.test(appId))throw Error('Invalid bundle ID');
  return{appId,...harmonyEntry(await this.shell(['bm','dump','-n',appId]),appId)};
 }
 async runtimeContext(){
  return{os:(await this.shell(['param','get','const.ohos.fullname'])).trim(),uitest:(await this.shell(['uitest','--version'])).trim(),model:(await this.shell(['param','get','const.product.model'])).trim(),backend:this.control.source};
 }
 async launch(appId:string,coldStart=false){
  const app=await this.appIdentity(appId);
  // Establish the native control before launching the target.
  await this.control.ready();
  // A rejected promise is still truthy, so a plain `??=` would cache the first
  // open failure forever and re-throw it on every later observe/launch until
  // close()/reconnect(). Clear the slot on rejection so a recovered device can
  // re-open, while the awaiting caller still sees this attempt's error.
  if(harmonyScreenConfigured())await(this.screenshotFrames??=this.signedFrameSource(app).catch(error=>{this.screenshotFrames=undefined;throw error;}));
  if(!coldStart){try{const current=await this.observe({screenshot:false});if(current.appId===appId)return{mode:'reused' as const};}catch(error){if(!(error instanceof ObservationUnavailableError))throw error;}}
  if(coldStart)await this.shell(['aa','force-stop',appId]);
  const output=await this.shell(['aa','start','-b',appId,'-a',app.ability,'-m',app.module]);
  if(!/start ability successfully/.test(output))throw Error('Ability launch failed: '+output);
  return{mode:coldStart?'restarted' as const:'activated' as const};
 }
 private async readTree(complete:boolean){
  const raw=await this.control.tree(),before=harmonyTree(raw);
  if(!complete)return before;
  const full=await this.control.tree({unfiltered:true}),after=await this.control.tree(),current=harmonyTree(after);
  if(treeSignature(before)!==treeSignature(current))throw new ObservationUnavailableError('UiTest App changed during full scope capture');
  return harmonyTree(after,full);
 }
 async observe(options:{screenshot?:boolean;tree?:boolean;completeTree?:boolean}={}):Promise<Observation>{
  const started=performance.now(),timings:Record<string,number>={},semantic=options.tree!==false;
  const complete=semantic&&options.completeTree===true;
  let tree=await this.readTree(complete);timings.treeMs=performance.now()-started;
  let png:Buffer|undefined;const warnings:string[]=[];
  if(options.screenshot!==false){
   const t=performance.now();
   if(harmonyScreenConfigured()){
    const source=await(this.screenshotFrames??=this.openFrameSource().catch(error=>{this.screenshotFrames=undefined;throw error;}));
    if(!source.captureFresh)throw Error('Selected Harmony source does not prove capture after the observation request');
    const frame=await source.captureFresh({timeoutMs:15000});
    if(frame.mimeType!=='image/png')throw Error('Selected Harmony screenshot source did not return PNG');
    png=frame.bytes;
   }else png=await this.control.screenshot();
   timings.screenshotMs=performance.now()-t;
   const consistencyStarted=performance.now(),next=await this.readTree(complete);timings.consistencyTreeMs=performance.now()-consistencyStarted;
   const changed=semantic?treeSignature(tree)!==treeSignature(next):tree.appId!==next.appId||tree.width!==next.width||tree.height!==next.height;
   if(changed||png.readUInt32BE(16)!==next.width||png.readUInt32BE(20)!==next.height){
    png=undefined;warnings.push('UI changed during screenshot; image discarded');
   }
   tree=next;
  }
  timings.totalMs=performance.now()-started;
  return{...tree,elements:semantic?tree.elements:[],treeComplete:semantic&&tree.treeComplete===true,id:id('obs'),deviceId:this.device.id,at:new Date().toISOString(),captureStartedAt:new Date(Date.now()-timings.totalMs).toISOString(),captureEndedAt:new Date().toISOString(),tree:semantic?JSON.stringify({elements:tree.elements}):'',treeFormat:'json',treeSource:this.control.source,treeScope:semantic?complete?'all-unfiltered-windows':'visible-merged-windows':'screenshot-only',visibilityModel:'per-node',screenshot:png?.toString('base64'),screenshotWidth:png?.readUInt32BE(16),screenshotHeight:png?.readUInt32BE(20),warnings,timings};
 }
 async openFrameSource(){
  if(harmonyScreenConfigured())return this.signedFrameSource();
  return this.frameSources.open(()=>new SnapshotFrameSource(this.device.id,'harmony-uitest-snapshot',async()=>{const observation=await this.observe({screenshot:true,tree:false});if(!observation.screenshot)throw new ObservationUnavailableError('Screenshot changed during capture');return{bytes:Buffer.from(observation.screenshot,'base64'),mimeType:'image/png'};}));
 }
 private signedFrameSource(entry?:{appId:string;module:string;ability:string}){
  return this.frameSources.open(async()=>{
   const target=entry??await this.appIdentity((await this.foreground()).appId);
   return HarmonyScreenSource.open(this.device.id,this.ownership,target);
  });
 }
 private async fill(target:Element,fresh:Observation,text:string,sensitive=false){
  if(sensitive)throw new ActionRejectedError('Harmony sensitive fill is unsupported until a native secret input contract is available');
  if(!sensitive&&target.textAvailable===false)throw new ActionRejectedError('Harmony native input value is unavailable');
  if(target.editable===false||!(target.editable===true||['TextInput','TextArea','Search'].includes(target.className)))throw new ActionRejectedError('Input requires an editable field');
  if(target.password&&!sensitive)throw new ActionRejectedError('Password fields require an explicitly sensitive fill');
  if(sensitive&&target.password!==true)throw new ActionRejectedError('Sensitive fill requires a platform-confirmed password field');
  const unique=fresh.elements.filter(e=>e.className===target.className&&e.resourceId===target.resourceId);
  if(unique.length!==1)throw new ActionRejectedError('Input requires a unique stable field identity');
  const rect=targetRect(target,fresh,'touch');
  if(!rect)throw new ActionRejectedError('Input target is no longer actionable');
  if(!sensitive&&target.text===text)return;
  await this.control.inputText(target,Math.round((rect[0]+rect[2])/2),Math.round((rect[1]+rect[3])/2),text);
  if(sensitive)return;
  const after=await this.observe({screenshot:false});
  const result=after.elements.filter(e=>e.className===target.className&&e.resourceId===target.resourceId);
  if(after.appId!==fresh.appId||result.length!==1||result[0]!.textAvailable===false||result[0]!.text!==text)throw Error('Harmony input readback mismatch; no replay');
 }
 async act(input:Action,observed:Observation){
  let action=ActionSchema.parse(input);
  if(action.type==='open_url'&&action.androidActivity!==undefined)throw new ActionRejectedError('androidActivity is only supported on Android');
  if(action.type==='observe')return;
  if(action.type==='wait'){const milliseconds=action.milliseconds;await new Promise(r=>setTimeout(r,milliseconds));return;}
  if(action.observationId!==observed.id||observed.deviceId!==this.device.id||Date.now()-Date.parse(observed.at)>30000)throw new ActionRejectedError('Stale or foreign observation');
  let fresh:Observation;
  try{fresh=await this.observe({screenshot:action.type==='tap_point'});}
  catch(error){if(error instanceof ObservationUnavailableError)throw new TargetChangedError(error.message);throw error;}
  if(action.type==='switch_context'){if(fresh.appId!==action.appId)throw new ActionRejectedError('Requested App is not foreground');return;}
  if(fresh.appId!==observed.appId||fresh.width!==observed.width||fresh.height!==observed.height)throw new TargetChangedError(`App or display geometry changed: ${observed.appId} ${observed.width}x${observed.height} -> ${fresh.appId} ${fresh.width}x${fresh.height}`);
  if(action.type==='scroll')action=resolveScroll(action,observed,fresh);
  if(action.type==='background'){const receipt=await this.shell(['uitest','uiInput','keyEvent','Home']);if(/\[Fail\]|Error:/.test(receipt))throw new Error('Harmony home transition failed');await new Promise(resolve=>setTimeout(resolve,action.milliseconds));await this.launch(observed.appId,false);if((await this.foreground()).appId!==observed.appId)throw new Error('Harmony did not restore the expected App');return;}
  if(action.type==='pinch')throw new ActionRejectedError('Harmony UiTest CLI does not expose a pinch operation');
  if(action.type==='press'){const output=await this.shell(['uitest','uiInput','keyEvent',harmonyKeys[action.key]]);if(/^\s*(?:\[Fail\]|Error:|Failed\b|Missing parameter\b)/im.test(output))throw new Error('Harmony key input failed');return;}
  if(action.type==='drag'){const from=gestureTarget(action.elementId,observed,fresh),to=gestureTarget(action.targetId,observed,fresh),velocity=Math.round(Math.hypot(to.x-from.x,to.y-from.y)*1000/action.durationMs);if(velocity<200||velocity>40000)throw new ActionRejectedError('Drag duration is unsupported for this distance');const output=await this.shell(['uitest','uiInput','drag',...[from.x,from.y,to.x,to.y,velocity].map(value=>String(Math.round(value)))]);if(/^\s*(?:\[Fail\]|Error:|Failed\b|Missing parameter\b)/im.test(output))throw new Error('Harmony drag failed');return;}
  if('elementId' in action){
   const target=observed.elements.find(e=>e.id===action.elementId);if(!target)throw new ActionRejectedError('Unknown element');
   const chosen=resolveFresh(target,observed,fresh),rect=targetRect(chosen,fresh,'touch');
   if(!rect)throw new ActionRejectedError('Target has no independent touch region');
   const x=Math.round((rect[0]+rect[2])/2),y=Math.round((rect[1]+rect[3])/2);
   if(action.type==='fill')return this.fill(chosen,fresh,action.text,action.sensitive===true);
   if(action.type==='append'){if(chosen.password||chosen.textAvailable===false)throw new ActionRejectedError('Append requires a readable non-password field');const combined=chosen.text+action.text;if(combined.length>10000)throw new ActionRejectedError('Combined input exceeds 10000 characters');return this.fill(chosen,fresh,combined);}
   if(action.type==='long_press')return this.control.longClick(fresh.appId,x,y,action.durationMs,fresh.width,fresh.height);
   if(action.type==='double_tap')return this.control.doubleClick(fresh.appId,x,y,fresh.width,fresh.height);
   return this.control.click(fresh.appId,x,y,fresh.width,fresh.height);
  }
  if(action.type==='swipe'){
   const point=(x:number,y:number)=>[Math.min(fresh.width-1,Math.round(x*fresh.width)),Math.min(fresh.height-1,Math.round(y*fresh.height))] as const;
   const from=point(action.fromX,action.fromY),to=point(action.toX,action.toY);
   await this.control.swipe(fresh.appId,...from,...to,action.durationMs,fresh.width,fresh.height);
  }else if(action.type==='back')await this.control.back(fresh.appId);
  else if(action.type==='type'){
   const fields=fresh.elements.filter(e=>(e.editable===true||(e.editable===undefined&&['TextInput','TextArea','Search'].includes(e.className)))&&e.focused&&!e.password&&e.enabled!==false);
   if(fields.length!==1)throw new ActionRejectedError('Typing requires one focused field');
   await this.fill(fields[0]!,fresh,fields[0]!.text+action.text);
  }else if(action.type==='tap_point'){
   if(!observed.screenshot||!fresh.screenshot||!(action.region?sameImageRegion(Buffer.from(observed.screenshot,'base64'),Buffer.from(fresh.screenshot,'base64'),action.region):sameTargetRegion(Buffer.from(observed.screenshot,'base64'),Buffer.from(fresh.screenshot,'base64'),action.x,action.y)))throw new ActionRejectedError('Pixel target changed or missing');
   await this.control.click(fresh.appId,Math.min(fresh.width-1,Math.round(action.x*fresh.width)),Math.min(fresh.height-1,Math.round(action.y*fresh.height)),fresh.width,fresh.height);
  }else if(action.type==='open_url'){
   const out=await this.shell(['aa','start','-b',fresh.appId,'-U',action.url]);
   if(!/start ability successfully/.test(out))throw Error('URL launch failed: '+out);
  }else throw new ActionRejectedError('Unsupported Harmony action');
 }
 createRecording(sink:CaptureSink,runId:string){return new FrameRecording(sink,runId,()=>this.openFrameSource(),this.ownership);}

}

function defaultHarmonyControl(device:Device):HarmonyControl{return new HarmonyCliControl(device.id);}
