import type {AppFilePushOptions} from './app-file-upload-contract.js';
import type {AppFilePullOptions} from './app-file-pull-contract.js';
import type {AppFileMutationOptions} from './app-file-mutations.js';
import {AppLogRequest,AppLogBudget,captureLogProcess,decodeAppLogs,linuxAppLogIdentity,harmonyAppLogWindow,type AppLogOptions} from './app-logs.js';
import {HarmonyAppFiles} from './harmony-app-files.js';
import type {AppFileOptions} from './app-files-contract.js';
import {hdcPath,harmonyShell} from './harmony-transport.js';
import {HarmonyCliControl} from './harmony-cli-control.js';
import type {HarmonyControl} from './harmony-control.js';
import type {Driver} from './driver.js';
import {ActionSchema,type Device,type Element,type Observation,type Action,type CaptureSink} from './contracts.js';
import {ActionRejectedError,ObservationUnavailableError} from './errors.js';
import {resolveFresh,type Selector} from './locator.js';
import {targetRect} from './viewport.js';
import {roleFor} from './roles.js';
import {sameTargetRegion} from './pixels.js';
import {id} from './identity.js';
const bool=(value:unknown)=>value===true||value==='true'||value===1||value==='1';
const optionalBool=(value:unknown):boolean|undefined=>value===true||value==='true'||value===1||value==='1'?true:value===false||value==='false'||value===0||value==='0'?false:undefined;
const bounds=(value:unknown):[number,number,number,number]|undefined=>{const match=typeof value==='string'?/^\[(-?\d+),(-?\d+)\]\[(-?\d+),(-?\d+)\]$/.exec(value):null;if(!match)return;return match.slice(1).map(Number) as [number,number,number,number];};
/** Preserve window ancestry and raw identities; redact passwords before host publication. */
export function harmonyTree(raw:any){
 const geometry=bounds(raw?.attributes?.bounds);if(!geometry||geometry[0]!==0||geometry[1]!==0||geometry[2]<=0||geometry[3]<=0)throw Error('UiTest screen geometry unavailable');
 const windows=(raw.children??[]).filter((n:any)=>bool(n.attributes?.focused)&&n.attributes?.bundleName);
 const apps=[...new Set<string>(windows.map((n:any)=>n.attributes.bundleName))];if(apps.length!==1)throw new ObservationUnavailableError('UiTest foreground window is missing or ambiguous');
 const elements:Element[]=[];let complete=true;
 function visit(n:any,parentId?:string,packageName='',depth=0,drawingOrder=0){
  if(depth>128||elements.length>=12000){complete=false;return;}if(!n||typeof n!=='object'){complete=false;return;}
  const a=n.attributes??{},rect=bounds(a.bounds);packageName=a.bundleName||packageName;let parent=parentId;
  if(rect&&rect[2]>rect[0]&&rect[3]>rect[1]){
   parent=String(elements.length);const password=optionalBool(a.password)===true||optionalBool(a.isPassword)===true,type=String(a.type??''),editable=optionalBool(a.editable??a.isEditable);
   const windowId=Number(a.hostWindowId),zIndex=Number(a.zIndex);
   elements.push({id:parent,parentId,nativeId:a.hashcode||a.hierarchy,packageName,className:type,resourceId:a.id??'',text:password?'':typeof a.text==='string'?a.text:'',textAvailable:!password&&typeof a.text==='string',description:password?'':String(a.description??''),password,role:roleFor('harmony',type),bounds:rect,visible:a.visible===undefined?undefined:bool(a.visible),enabled:a.enabled===undefined?undefined:bool(a.enabled),focused:bool(a.focused),checked:a.checked===undefined?undefined:bool(a.checked),selected:a.selected===undefined?undefined:bool(a.selected),editable,clickable:bool(a.clickable),scrollable:bool(a.scrollable),drawingOrder,...(Number.isFinite(windowId)&&a.hostWindowId!==undefined?{windowId}:{}),...(Number.isFinite(zIndex)&&a.zIndex!==undefined?{zIndex}:{})});  }
  for(const [index,child] of (n.children??[]).entries())visit(child,parent,packageName,depth+1,index);
 }
 // Official dumpLayout filters invisible nodes and merges windows by default.
 // Exhausting the returned JSON does not prove that an absent target does not exist.
 visit(raw);return{elements,treeComplete:false,reportedTreeComplete:complete,width:geometry[2],height:geometry[3],appId:apps[0]!};
}
export function harmonyEntry(output:string,appId:string){
 const start=output.indexOf('{');if(start<0)throw Error(`目标鸿蒙 App ${appId} 未安装，或系统无法读取其身份`);
 const data=JSON.parse(output.slice(start));if(data.name!==appId)throw Error('Bundle identity mismatch');
 const module=data.hapModuleInfos?.find((m:any)=>m.moduleName===data.entryModuleName);const ability=module?.mainElementName||module?.mainAbility;
 if(!module?.moduleName||!ability)throw Error('Bundle has no explicit launch entry');return{module:module.moduleName as string,ability:ability as string,versionCode:data.versionCode,versionName:data.versionName};
}
export class HarmonyDriver implements Driver {
 readonly validatesCurrentContext=true as const;
 private control:HarmonyControl;
 private fileOwner:HarmonyAppFiles;
 get requiresLaunchForSession(){return this.control.source==='harmony-testkit';}
 constructor(readonly device:Device,private controlFactory:(device:Device)=>HarmonyControl=defaultHarmonyControl){
  this.control=controlFactory(device);
  this.fileOwner=new HarmonyAppFiles(device);
 }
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
 async close(){await this.fileOwner.close();await this.control.close();}
 async reconnect(appId:string){await this.close();this.control=this.controlFactory(this.device);await this.launch(appId);}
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
  // Starting a TestKit Ability can take foreground focus. Do it before the target launch.
  await this.control.ready();
  if(!coldStart){try{const current=await this.observe({screenshot:false});if(current.appId===appId)return{mode:'reused' as const};}catch(error){if(!(error instanceof ObservationUnavailableError))throw error;}}
  if(coldStart)await this.shell(['aa','force-stop',appId]);
  const output=await this.shell(['aa','start','-b',appId,'-a',app.ability,'-m',app.module]);
  if(!/start ability successfully/.test(output))throw Error('Ability launch failed: '+output);
  return{mode:coldStart?'restarted' as const:'activated' as const};
 }
 async observe(options:{screenshot?:boolean;tree?:boolean;query?:Selector}={}):Promise<Observation>{
  const started=performance.now(),timings:Record<string,number>={};
  let tree=harmonyTree(await this.control.tree());timings.treeMs=performance.now()-started;
  let png:Buffer|undefined;const warnings:string[]=[];
  if(options.screenshot!==false){
   const t=performance.now();png=await this.control.screenshot();timings.screenshotMs=performance.now()-t;
   const next=harmonyTree(await this.control.tree());
   if(JSON.stringify(tree)!==JSON.stringify(next)||png.readUInt32BE(16)!==next.width||png.readUInt32BE(20)!==next.height){
    png=undefined;warnings.push('UI changed during screenshot; image discarded');
   }
   tree=next;
  }
  let absenceProof:Observation['absenceProof'];
  if(options.query&&this.control.absent&&await this.control.absent(tree.appId,options.query)){
   const after=harmonyTree(await this.control.tree());
   if(after.appId===tree.appId&&after.width===tree.width&&after.height===tree.height)absenceProof={selector:options.query,source:'uitest-native-query'};
   else throw new ObservationUnavailableError('App or display changed during native absence query');
  }
  timings.totalMs=performance.now()-started;
  return{...tree,absenceProof,id:id('obs'),deviceId:this.device.id,at:new Date().toISOString(),captureStartedAt:new Date(Date.now()-timings.totalMs).toISOString(),captureEndedAt:new Date().toISOString(),tree:JSON.stringify({elements:tree.elements}),treeFormat:'json',treeSource:this.control.source,treeScope:'visible-merged-windows',visibilityModel:'per-node',screenshot:png?.toString('base64'),screenshotWidth:png?.readUInt32BE(16),screenshotHeight:png?.readUInt32BE(20),warnings,timings};
 }
 private async fill(target:Element,fresh:Observation,text:string){
  if(target.textAvailable===false)throw new ActionRejectedError('Harmony native input value is unavailable');
  if(target.editable===false||target.password||!(target.editable===true||['TextInput','TextArea','Search'].includes(target.className)))throw new ActionRejectedError('Input requires a non-password editable field');
  const unique=fresh.elements.filter(e=>e.className===target.className&&e.resourceId===target.resourceId);
  if(unique.length!==1)throw new ActionRejectedError('Input requires a unique stable field identity');
  const rect=targetRect(target,fresh);
  if(!rect)throw new ActionRejectedError('Input target is no longer actionable');
  if(target.text===text)return;
  await this.control.inputText(target,Math.round((rect[0]+rect[2])/2),Math.round((rect[1]+rect[3])/2),text);
  const after=await this.observe({screenshot:false});
  const result=after.elements.filter(e=>e.className===target.className&&e.resourceId===target.resourceId);
  if(after.appId!==fresh.appId||result.length!==1||result[0]!.textAvailable===false||result[0]!.text!==text)throw Error('Harmony input readback mismatch; no replay');
 }
 async act(input:Action,observed:Observation){
  const action=ActionSchema.parse(input);
  if(action.type==='observe')return;
  if(action.type==='wait'){await new Promise(r=>setTimeout(r,action.milliseconds));return;}
  if(action.observationId!==observed.id||observed.deviceId!==this.device.id||Date.now()-Date.parse(observed.at)>30000)throw new ActionRejectedError('Stale or foreign observation');
  const fresh=await this.observe({screenshot:action.type==='tap_point'});
  if(action.type==='switch_context'){if(fresh.appId!==action.appId)throw new ActionRejectedError('Requested App is not foreground');return;}
  if(fresh.appId!==observed.appId||fresh.width!==observed.width||fresh.height!==observed.height)throw new ActionRejectedError('App or display geometry changed');
  if('elementId' in action){
   const target=observed.elements.find(e=>e.id===action.elementId);if(!target)throw new ActionRejectedError('Unknown target');
   const chosen=resolveFresh(target,observed,fresh),rect=targetRect(chosen,fresh)!;
   const x=Math.round((rect[0]+rect[2])/2),y=Math.round((rect[1]+rect[3])/2);
   if(action.type==='fill')return this.fill(chosen,fresh,action.text);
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
   if(!observed.screenshot||!fresh.screenshot||!sameTargetRegion(Buffer.from(observed.screenshot,'base64'),Buffer.from(fresh.screenshot,'base64'),action.x,action.y))throw new ActionRejectedError('Pixel target changed or missing');
   await this.control.click(fresh.appId,Math.min(fresh.width-1,Math.round(action.x*fresh.width)),Math.min(fresh.height-1,Math.round(action.y*fresh.height)),fresh.width,fresh.height);
  }else if(action.type==='open_url'){
   const out=await this.shell(['aa','start','-b',fresh.appId,'-U',action.url]);
   if(!/start ability successfully/.test(out))throw Error('URL launch failed: '+out);
  }else throw new ActionRejectedError('Harmony background transition is not supported');
 }
 async startCapture(sink:CaptureSink,runId:string){
  await sink.event(runId,'capture_warning',{message:'Harmony video/log recording is unavailable; snapshots and action receipts remain available',evidenceMissing:'video'});
  return async()=>[];
 }
}

function defaultHarmonyControl(device:Device):HarmonyControl{return new HarmonyCliControl(device.id);}
