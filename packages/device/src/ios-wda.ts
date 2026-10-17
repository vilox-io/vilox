import {collectObservation,requireActionableImage,type ObservationOptions} from './observation-contract.js';
import {pendingWdaRecovery} from './ios-recovery-inventory.js';
import {physicalIosReadiness} from './ios-coredevice.js';
import {savedDeviceConnections,iosTransportFlag,deviceTransport} from './device-connection.js';
import {verifyIosConnection} from './platform-connections.js';
import {ActionSchema} from './contracts.js';
import {NativeActionScope} from './action-execution.js';
import type {ActionExecutionOptions} from './driver.js';
import {IosWebViews} from './ios-webview.js';
import type {WebViewAction} from './webview.js';
import {FrameSourcePool} from './frames.js';
import {FrameRecording} from './frame-recording.js';
import type {SystemRequest} from './system-operations.js';
import {OwnedNativeProcess,type DeviceOwnership} from './native-process.js';
import {AppLogRequest,AppLogBudget,captureLogProcess,decodeAppLogs,type AppLogOptions} from './app-logs.js';
import {nativeAsset} from './native-assets.js';
import {captureIosConsole} from './ios-console.js';
import {installedBundleContent} from './app-content.js';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';import {createServer} from 'node:net';
import {mkdtemp,readFile,writeFile,access,mkdir,chmod,rm,lstat,realpath,readdir,cp,open as openFile} from 'node:fs/promises';
import {existsSync,openSync,closeSync,constants} from 'node:fs';import path from 'node:path';import os from 'node:os';import {randomUUID,createHash} from 'node:crypto';import {fileURLToPath} from 'node:url';
import {roleFor} from './roles.js';
import {resolveScroll} from './scroll.js';
import {targetRect} from './viewport.js';
import {gestureTarget,pinchPoints,iosKeys} from './gestures.js';
import {IOS_TEXT_INPUT_FREQUENCY,iosTextInputTimeoutMs} from './text-input.js';
import type {Device,Element,Observation,Action,CaptureSink} from './contracts.js';import type {Driver} from './driver.js';import {ActionRejectedError,ObservationUnavailableError,TargetChangedError,UnknownActionOutcomeError} from './errors.js';import {resolveFresh,sharedTouchRegion} from './target.js';import {sameTargetRegion,sameImageRegion} from './pixels.js';import {id} from './identity.js';import {iosSimulatorAppIdentity,iosSimulatorRuntimeContext} from './ios-simulator.js';import {MjpegFrameSource,type DeviceFrameSource} from './frames.js';
const exec=promisify(execFile),sleep=(ms:number)=>new Promise(r=>setTimeout(r,ms));
// These attributes require extra native queries and are not consumed by the adapter.
const observationSource='/source?format=json&excluded_attributes=accessible,nativeAccessibilityElement,traits,minValue,maxValue,frame,nativeFrame,customActions';
const fullValueSnapshotSource='xctest-paired-raw-values-v2';
/** Simulator products ship with Device; iPhone products are signed locally for the operator. */
export function iosWdaProducts(kind:Device['kind']){return path.join(process.env.VILOX_IOS_WDA_ROOT??(kind==='physical'?path.join(os.homedir(),'.vilox','ios-wda'):nativeAsset('ios-wda')),kind);}
function products(device:Pick<Device,'kind'>){return iosWdaProducts(device.kind);}
function validateWdaManifest(manifest:any,kind:Device['kind']){
 if(manifest.backend!=='vilox-vendored-wda'||manifest.kind!==kind||manifest.frameStream!=='authenticated-loopback-mjpeg'||manifest.snapshotSource!==fullValueSnapshotSource||typeof manifest.xctestrun!=='string'||!/^[A-Za-z0-9_.-]+\.xctestrun$/.test(manifest.xctestrun))throw new Error('Rebuild the selected Vilox WDA product with authenticated loopback MJPEG and full raw-value snapshot support');
}
type WdaProductFiles=Record<string,{bytes:number;sha256:string}>;
export interface WdaNativeIdentity {
 readonly name:'vilox-vendored-wda';readonly kind:Device['kind'];readonly bundleId:string;readonly upstreamCommit:string;readonly sourceDigest:string;
 readonly contentIdentity:{readonly algorithm:'sha256';readonly scope:'wda-products';readonly digest:string;readonly files:number;readonly bytes:number};
}
const orderedJson=(value:Record<string,unknown>)=>JSON.stringify(Object.entries(value).sort(([a],[b])=>a<b?-1:a>b?1:0));
const sha256=(bytes:Buffer|string)=>createHash('sha256').update(bytes).digest('hex');
const wdaStamp=(stat:import('node:fs').BigIntStats)=>[stat.dev,stat.ino,stat.size,stat.mtimeNs,stat.ctimeNs,stat.mode].join(':');
function wdaRelativeFile(name:string,prefix?:string){
 return typeof name==='string'&&name.length>0&&!/[\\\0\r\n]/.test(name)&&!path.posix.isAbsolute(name)&&name.split('/').every(part=>part&&part!=='.'&&part!=='..')&&(!prefix||name.startsWith(prefix+'/'));
}
async function readWdaRegular(file:string){
 const initial=await lstat(file,{bigint:true});if(!initial.isFile()||initial.isSymbolicLink())throw Error('WDA input must be a regular file: '+path.basename(file));
 const handle=await openFile(file,constants.O_RDONLY|constants.O_NOFOLLOW);
 try{if(wdaStamp(await handle.stat({bigint:true}))!==wdaStamp(initial))throw Error('WDA input changed before reading');const bytes=await handle.readFile();if(wdaStamp(await handle.stat({bigint:true}))!==wdaStamp(initial)||wdaStamp(await lstat(file,{bigint:true}))!==wdaStamp(initial))throw Error('WDA input changed during reading');return{bytes,stamp:wdaStamp(initial)};}
 finally{await handle.close();}
}
function wdaProductManifest(manifest:any):WdaProductFiles{
 const files=manifest.productFiles,normalized:WdaProductFiles={};if(!files||typeof files!=='object'||Array.isArray(files)||!Object.keys(files).length)throw Error('WDA product inventory is unavailable');
 for(const [name,value]of Object.entries(files)){
  const item=value as any;if(!wdaRelativeFile(name,'Products')||!item||typeof item!=='object'||Array.isArray(item)||Object.keys(item).sort().join(',')!=='bytes,sha256'||!Number.isSafeInteger(item.bytes)||item.bytes<0||!/^[a-f0-9]{64}$/.test(item.sha256??''))throw Error('WDA product inventory contains an invalid member');
  normalized[name]={bytes:item.bytes,sha256:item.sha256};
 }
 if(!Object.hasOwn(files,'Products/'+manifest.xctestrun))throw Error('WDA run file is outside the verified product inventory');
 return normalized;
}
async function wdaInventory(root:string,hashFiles:boolean){
 const files:WdaProductFiles={},stamps:Record<string,string>={};let count=0;
 const visit=async(file:string,name:string)=>{
  const stat=await lstat(file,{bigint:true});if(++count>50000||stat.isSymbolicLink()||!stat.isDirectory()&&!stat.isFile())throw Error('WDA product has an unsafe or oversized inventory');stamps[name]=wdaStamp(stat);
  if(stat.isDirectory()){for(const child of (await readdir(file)).sort())await visit(path.join(file,child),name+'/'+child);return;}
  if(!hashFiles)return;
  const handle=await openFile(file,constants.O_RDONLY|constants.O_NOFOLLOW);
  try{if(wdaStamp(await handle.stat({bigint:true}))!==stamps[name])throw Error('WDA product changed before byte verification');const hash=createHash('sha256');let bytes=0;for await(const chunk of handle.createReadStream({autoClose:false})){bytes+=chunk.length;hash.update(chunk);}if(wdaStamp(await handle.stat({bigint:true}))!==stamps[name]||wdaStamp(await lstat(file,{bigint:true}))!==stamps[name])throw Error('WDA product changed during byte verification');files[name]={bytes,sha256:hash.digest('hex')};}
  finally{await handle.close();}
 };
 await visit(root,'Products');return{files,stamps};
}
async function verifyWdaInventory(root:string,expected:WdaProductFiles){
 const before=await wdaInventory(root,true),after=await wdaInventory(root,false);
 if(orderedJson(before.stamps)!==orderedJson(after.stamps))throw Error('WDA product changed during inventory verification');
 if(orderedJson(before.files)!==orderedJson(expected))throw Error('WDA product bytes or complete membership differ from the selected inventory');return before;
}
/** Freeze the bytes actually used by XCTest, independently of the mutable installation directory. */
export async function snapshotIosWdaProducts(root:string,work:string,kind:Device['kind']){
 const directory=await lstat(root);if(!directory.isDirectory()||directory.isSymbolicLink())throw Error('WDA product root must be a regular directory');
 const privateInfo=await lstat(work,{bigint:true});if(!privateInfo.isDirectory()||privateInfo.isSymbolicLink())throw Error('WDA private workspace must be a regular directory');const privateRoot=await realpath(work);
 const selected=await readWdaRegular(path.join(root,'manifest.json')),manifest=JSON.parse(selected.bytes.toString());validateWdaManifest(manifest,kind);
 const expected=wdaProductManifest(manifest),sources=manifest.sourceFiles;
 if(!/^[a-f0-9]{40}$/.test(manifest.upstreamCommit??'')||!sources||typeof sources!=='object'||Array.isArray(sources)||!Object.keys(sources).length||Object.entries(sources).some(([name,hash])=>!wdaRelativeFile(name)||typeof hash!=='string'||!/^[a-f0-9]{64}$/.test(hash)))throw Error('WDA source provenance is unavailable or invalid');
 const sourceRoot=path.join(root,'Products'),before=await verifyWdaInventory(sourceRoot,expected),productRoot=path.join(privateRoot,'Products');
 await mkdir(productRoot,{mode:0o700});
 for(const child of (await readdir(sourceRoot)).sort())await cp(path.join(sourceRoot,child),path.join(productRoot,child),{recursive:true,force:false,errorOnExist:true,dereference:false});
 const copied=await verifyWdaInventory(productRoot,expected),after=await verifyWdaInventory(sourceRoot,expected),current=await readWdaRegular(path.join(root,'manifest.json'));
 if(orderedJson(before.stamps)!==orderedJson(after.stamps)||selected.stamp!==current.stamp||!selected.bytes.equals(current.bytes))throw Error('Selected WDA products changed while creating the private snapshot');
 const run=JSON.parse((await exec('plutil',['-convert','json','-o','-',path.join(productRoot,manifest.xctestrun)])).stdout);
 const rewrite=(value:any):any=>typeof value==='string'?value.replaceAll('__TESTROOT__',productRoot):Array.isArray(value)?value.map(rewrite):value&&typeof value==='object'?Object.fromEntries(Object.entries(value).map(([key,item])=>[key,rewrite(item)])):value;
 const config=rewrite(run),hosts:string[]=[];
 const inside=(file:unknown,host?:string)=>{if(typeof file!=='string'||/[\0\r\n]/.test(file))throw Error('WDA run references an invalid product path');const absolute=host?file.replaceAll('__TESTHOST__',host):file,resolved=path.resolve(absolute);if(!path.isAbsolute(absolute)||!resolved.startsWith(productRoot+path.sep))throw Error('WDA run references products outside the private snapshot');const member='Products/'+path.relative(productRoot,resolved).split(path.sep).join('/');if(!Object.hasOwn(expected,member)&&!Object.keys(expected).some(name=>name.startsWith(member+'/')))throw Error('WDA run references products absent from its verified inventory');return resolved;};
 const visit=(value:any)=>{if(!value||typeof value!=='object')return;if(value.TestBundlePath){const host=inside(value.TestHostPath);hosts.push(host);const bundle=typeof value.TestBundlePath==='string'&&value.TestBundlePath.startsWith('__TESTHOST__')?value.TestBundlePath.replaceAll('__TESTHOST__',host):value.TestBundlePath;inside(bundle);if(value.UITargetAppPath)inside(value.UITargetAppPath,host);if(value.DependentProductPaths){if(!Array.isArray(value.DependentProductPaths))throw Error('WDA dependent product paths are invalid');for(const file of value.DependentProductPaths)inside(file,host);}}Object.values(value).forEach(visit);};visit(config);
 if(hosts.length!==1)throw Error('Expected one verified WDA runner');
 const runnerBundleId=(await exec('plutil',['-extract','CFBundleIdentifier','raw','-o','-',path.join(hosts[0]!,'Info.plist')])).stdout.trim();if(!/^[A-Za-z0-9_.-]+$/.test(runnerBundleId))throw Error('Invalid verified WDA runner identity');
 const verifyWork=async()=>{const current=await lstat(work,{bigint:true});if(await realpath(work)!==privateRoot||current.ino!==privateInfo.ino||current.dev!==privateInfo.dev||current.isSymbolicLink())throw Error('WDA private workspace changed during product selection');};await verifyWork();
 if(orderedJson(copied.stamps)!==orderedJson((await verifyWdaInventory(productRoot,expected)).stamps))throw Error('Private WDA snapshot changed while reading its launch configuration');
 const nativeIdentity:WdaNativeIdentity=Object.freeze({name:'vilox-vendored-wda',kind,bundleId:runnerBundleId,upstreamCommit:manifest.upstreamCommit,sourceDigest:sha256(orderedJson(sources)),contentIdentity:Object.freeze({algorithm:'sha256',scope:'wda-products',digest:sha256(orderedJson(copied.files)),files:Object.keys(copied.files).length,bytes:Object.values(copied.files).reduce((sum,file)=>sum+file.bytes,0)})});
 return{productRoot,config,runnerBundleId,nativeIdentity,verify:async()=>{await verifyWork();const result=await verifyWdaInventory(productRoot,expected);await verifyWork();return result;}};
}
export async function wdaAvailable(kind:Device['kind']){try{const root=products({kind}),m=JSON.parse(await readFile(path.join(root,'manifest.json'),'utf8'));validateWdaManifest(m,kind);await access(path.join(root,'Products',m.xctestrun));return true;}catch{return false;}}
export function physicalIosDevices(data:any,available:boolean):Device[]{return(data?.result?.devices??[]).filter((d:any)=>d.hardwareProperties?.reality==='physical'&&d.hardwareProperties?.platform==='iOS'&&d.hardwareProperties?.udid).map((d:any)=>({id:d.hardwareProperties.udid,name:d.deviceProperties?.name??'iPhone',model:d.hardwareProperties?.marketingName,osVersion:d.deviceProperties?.osVersionNumber,platform:'ios',kind:'physical',status:d.connectionProperties?.tunnelState==='connected'&&d.connectionProperties?.pairingState==='paired'?(available?'device':'driver_unavailable'):'offline'}));}
export async function resolvePhysicalIos(data:any,available:boolean,details:(id:string)=>Promise<any>):Promise<Device[]>{
 const devices=physicalIosDevices(data,available);
 await Promise.all(devices.map(async device=>{
  const entry=data.result.devices.find((d:any)=>d.hardwareProperties?.udid===device.id);
  if(device.status!=='offline'||entry.connectionProperties?.pairingState!=='paired'||entry.connectionProperties?.transportType!=='wired')return;
  try{
   const probe=await details(device.id),result=probe?.result;
   if(probe?.info?.outcome!=='success'||result?.hardwareProperties?.udid!==device.id)return;
   const verified=physicalIosDevices({result:{devices:[result]}},available)[0];
   if(verified&&verified.status!=='offline')Object.assign(device,verified);
  }catch{/* An unreachable device remains offline; never infer readiness from pairing alone. */}
 }));
 return devices;
}
async function physicalIosDetails(id:string){
 const directory=await mkdtemp(path.join(os.tmpdir(),'vilox-ios-discovery-')),file=path.join(directory,'details.json');
 try{
  // Details emits human-readable progress on stdout even with JSON output enabled.
  await exec('xcrun',['devicectl','device','info','details','--device',id,'--json-output',file],{timeout:10000,maxBuffer:4*1024*1024});
  return JSON.parse(await readFile(file,'utf8'));
 }finally{await rm(directory,{recursive:true,force:true});}
}
async function physicalIosAppIdentity(id:string,appId:string){
 if(!/^[A-Za-z0-9_.-]+$/.test(appId))throw Error('Invalid bundle ID');
 const directory=await mkdtemp(path.join(os.tmpdir(),'vilox-ios-apps-')),file=path.join(directory,'apps.json');
 try{
  await exec('xcrun',['devicectl','device','info','apps','--device',id,'--json-output',file],{timeout:20000,maxBuffer:4*1024*1024});
  const data=JSON.parse(await readFile(file,'utf8')),apps=data?.result?.apps;
  if(!Array.isArray(apps))throw Error('CoreDevice did not return an installed App list');
  const app=apps.find((candidate:any)=>candidate.bundleIdentifier===appId||candidate.applicationIdentifier===appId);
  if(!app)throw Error(`App is not installed on the selected iPhone: ${appId}`);
  return{appId,bundleIdentifier:app.bundleIdentifier??app.applicationIdentifier,version:app.version??app.shortVersionString,buildVersion:app.buildVersion??app.bundleVersion,url:app.url,source:'coredevice-installed-app'};
 }finally{await rm(directory,{recursive:true,force:true});}
}
export async function discoverPhysicalIos(options:{inventoryOnly?:boolean;deviceId?:string;deadline?:number}={}){
 const timeout=(maximum:number)=>{const remaining=options.deadline===undefined?maximum:Math.min(maximum,options.deadline-Date.now());if(remaining<=0)throw Error('iOS inventory deadline reached');return remaining;};
 const data=JSON.parse((await exec('xcrun',['devicectl','list','devices','--json-output','-'],{timeout:timeout(15000),maxBuffer:4*1024*1024})).stdout);
 if(options.deviceId!==undefined&&data?.result?.devices)data.result.devices=data.result.devices.filter((entry:any)=>entry.hardwareProperties?.udid===options.deviceId);
 let available=await wdaAvailable('physical');try{await exec('iproxy',['--version'],{timeout:timeout(2000)});}catch{available=false;}
 const devices=options.inventoryOnly?physicalIosDevices(data,available):await resolvePhysicalIos(data,available,physicalIosDetails),saved=await savedDeviceConnections('ios');
 for(const device of devices){const connection=saved.find(value=>value.deviceId===device.id),entry=data.result.devices.find((value:any)=>value.hardwareProperties?.udid===device.id),nativeTransport=entry?.connectionProperties?.transportType;if(connection){device.connection=connection;if(nativeTransport!==undefined&&(connection.transport==='network'?!['network','localNetwork'].includes(nativeTransport):nativeTransport!=='wired'))device.status='offline';}else if(['network','localNetwork'].includes(nativeTransport))device.status='needs_enrollment';}
 return devices;
}
const optionalBool=(x:any):boolean|undefined=>x===true||x===1||x==='1'||x==='true'?true:x===false||x===0||x==='0'||x==='false'?false:undefined;
const iosType=(value:unknown)=>String(value??'').replace(/^XCUIElementType/,'');
const isIosPassword=(node:any)=>iosType(node?.type)==='SecureTextField'||optionalBool(node?.password??node?.isPassword)===true;
const canFillIos=(element:Pick<Element,'className'|'editable'>)=>element.editable===true||(element.editable===undefined&&['TextField','SecureTextField','SearchField','TextView'].includes(iosType(element.className)));
function redactWdaTree(tree:any):any{
 const visit=(node:any,inPassword=false):any=>{
  if(Array.isArray(node))return node.map(value=>visit(value,inPassword));
  if(!node||typeof node!=='object')return node;
  const password=inPassword||isIosPassword(node);
  return Object.fromEntries(Object.entries(node).map(([key,value])=>[key,password&&/^(text|label|description|contentDescription|content-desc|value|rawValue|hint|placeholder(?:Value)?)$/i.test(key)?'':key==='children'&&Array.isArray(value)?value.map(child=>visit(child,password)):value]));
 };
 return visit(tree);
}
export function wdaElements(tree:any):Element[]{
 const out:Element[]=[],fullValues=tree?.viloxSnapshot?.rawValueSource===fullValueSnapshotSource&&tree?.viloxSnapshot?.rawValuesComplete===true;
 function visit(n:any,parentId?:string,inPassword=false){
  if(Array.isArray(n)){n.forEach(child=>visit(child,parentId,inPassword));return;}
  if(!n||typeof n!=='object')return;
  const password=inPassword||isIosPassword(n),r=n.rect;let parent=parentId;
  if(r&&[r.x,r.y,r.width,r.height].every(Number.isFinite)&&r.width>=0&&r.height>=0){
   const type=iosType(n.type),editable=optionalBool(n.isEditable??n.editable);
   parent=String(out.length);
   const value=Object.hasOwn(n,'rawValue')?n.rawValue:n.value,input=['TextField','SecureTextField','TextView','SearchField'].includes(type),text=password?'':String(input?value??'':n.label??value??'');
   out.push({id:parent,parentId,nativeId:typeof n.nativeId==='string'?n.nativeId:undefined,role:roleFor('ios',type),className:type,resourceId:n.rawIdentifier??'',description:password?'':n.label??'',text,textAvailable:!password&&(!input||fullValues&&Object.hasOwn(n,'rawValue')&&(n.rawValue===null||typeof n.rawValue==='string')),password,checkable:['Switch','CheckBox','Checkbox'].includes(type),checked:['Switch','CheckBox','Checkbox'].includes(type)?optionalBool(value):undefined,selected:optionalBool(n.isSelected),placeholder:password?'':n.placeholderValue??n.placeholder,hint:password?'':n.hint,enabled:optionalBool(n.isEnabled),visible:optionalBool(n.isVisible),focused:optionalBool(input?n.hasKeyboardFocus:n.isFocused??n.focused),editable,scrollable:['ScrollView','Table','CollectionView'].includes(type),clickable:['Button','Cell','Link','Tab','Switch','TextField','TextView','SearchField','Image'].includes(type),bounds:[r.x,r.y,r.x+r.width,r.y+r.height]});
  }
  if(Array.isArray(n.children))n.children.forEach((child:any)=>visit(child,parent,password));
 }
 visit(tree);return out;
}
export function wdaSnapshotComplete(tree:any){
 const proof=tree?.viloxSnapshot;
 if(proof?.scope!=='app-accessibility-snapshot'||proof.complete!==true||![proof.depthLimit,proof.childLimit,proof.nodeCount].every(value=>Number.isSafeInteger(value)&&value>0)||proof.nodeCount>12000)return false;
 let count=0;const pending=[{node:tree,depth:0}];
 while(pending.length){
  const {node,depth}=pending.pop()!,r=node?.rect,children=node?.children??[];
  if(!node||typeof node!=='object'||!r||![r.x,r.y,r.width,r.height].every(Number.isFinite)||r.width<0||r.height<0||!Array.isArray(children)||depth>=proof.depthLimit||depth>128||children.length>=proof.childLimit||++count>12000)return false;
  for(const child of children)pending.push({node:child,depth:depth+1});
 }
 return count===proof.nodeCount;
}
function requireFullValueSnapshot(tree:any){
 if(tree?.viloxSnapshot?.visibilityComplete===false){const reason=tree.viloxSnapshot.visibilityError;throw new ObservationUnavailableError('Native bulk visibility snapshot is unavailable; no mixed UI evidence returned'+(typeof reason==='string'&&/^bulk_(read_failed|snapshot_missing|identity_changed|frame_invalid|visibility_missing)$/.test(reason)?' ('+reason+')':''));}
 if(tree?.viloxSnapshot?.rawValueSource===fullValueSnapshotSource&&tree.viloxSnapshot.rawValueError==='snapshot_pair_changed')throw new ObservationUnavailableError('Native standard/custom raw-value snapshot pair changed; no value evidence available');
 if(tree?.viloxSnapshot?.scope!=='app-accessibility-snapshot'||tree.viloxSnapshot.rawValueSource!==fullValueSnapshotSource||tree.viloxSnapshot.rawValuesComplete!==true)throw new ActionRejectedError('Native iOS snapshot has no declared full raw-value channel; rebuild the selected WDA product');
}
export interface WdaTransport {readonly runnerBundleId?:string;readonly nativeIdentity?:WdaNativeIdentity;openFrameSource?(deviceId:string,onClose:()=>void):DeviceFrameSource;call(method:string,route:string,body?:unknown,signal?:AbortSignal,timeoutMs?:number):Promise<any>;close():Promise<void>}
/** Shared live/cold proof contract; host exit and a bare closed flag prove neither. */
export function iosWdaRemoteStopped(record:any,kind:Device['kind']){
 const proof=record?.remoteStopProof;
 const operatorManual=kind==='physical'&&proof?.source==='operator-manual-reboot'&&proof.deviceId===record.deviceId&&typeof proof.requestId==='string'&&typeof proof.supersedesRequestId==='string'&&proof.commandOutcome==='operator-attested'&&proof.readbackDeviceId===record.deviceId&&typeof proof.coreDeviceId==='string'&&proof.hostCleanupConfirmed===true&&proof.deviceBootState==='booted'&&proof.developerMode==='enabled'&&proof.pairingState==='paired'&&proof.transportType==='wired'&&proof.passcodeRequired===false&&proof.unlockedSinceBoot===true&&proof.noRunnerProcessObserved===true&&proof.operatorConfirmed===true;
 return record?.remoteStopped===true&&(proof==='authenticated-shutdown'||kind==='physical'&&proof?.source==='coredevice-full-reboot'&&proof.deviceId===record.deviceId&&typeof proof.requestId==='string'&&proof.commandOutcome==='success'&&proof.readbackDeviceId===record.deviceId&&proof.hostCleanupConfirmed===true||operatorManual||kind==='simulator'&&proof?.stopped===true&&proof.source==='simulator-launchctl'&&typeof proof.bundleId==='string'&&/^[A-Za-z0-9_.-]+\.xctrunner$/.test(proof.bundleId));
}
export function iosWdaClosureConfirmed(record:any,kind:Device['kind']){
 return record?.state==='closed'&&(iosWdaRemoteStopped(record,kind)||record.closeProof==='not-dispatched'&&record.installationAttempted===false&&record.runnerDispatched===false);
}
type IosInputIdentity=Pick<Element,'nativeId'|'className'|'resourceId'|'placeholder'|'packageName'|'windowId'>;
interface IosInputBinding {appId:string;width:number;height:number;rotation?:number;identity:IosInputIdentity&{nativeId:string};ancestors:IosInputIdentity[];password:boolean}
// Labels may derive from the editable value; neither text nor label is an input identity.
const inputIdentity=(element:Element):IosInputIdentity=>({nativeId:element.nativeId,className:element.className,resourceId:element.resourceId,placeholder:element.placeholder,packageName:element.packageName,windowId:element.windowId});
function inputAncestry(element:Element,observation:Observation):IosInputIdentity[]|undefined{
 const byId=new Map(observation.elements.map(node=>[node.id,node])),seen=new Set([element.id]),ancestors:IosInputIdentity[]=[];let parent=element.parentId;
 while(parent){if(seen.has(parent))return;seen.add(parent);const node=byId.get(parent);if(!node)return;ancestors.push(inputIdentity(node));parent=node.parentId;}
 return ancestors;
}
class WdaStartupError extends Error{constructor(cause:unknown,cleanup:unknown,readonly transport:WdaTransport){super('WDA startup and cleanup failed: '+(cause instanceof Error?cause.message:String(cause)),{cause:new AggregateError([cause,cleanup])});}}
class ManagedWda implements WdaTransport{
 private retainDiagnostics=false;
 private remoteStopped=false;private closed=false;private closing?:Promise<void>;
 constructor(private url:string,private frameUrl:string,private token:string,private runner:OwnedNativeProcess,private forwards:OwnedNativeProcess[],readonly diagnostics:string,private work:string,private ownership?:DeviceOwnership,readonly runnerBundleId?:string,readonly nativeIdentity?:WdaNativeIdentity){}
 preserveDiagnostics(){this.retainDiagnostics=true;}
 openFrameSource(deviceId:string,onClose:()=>void){return new MjpegFrameSource(deviceId,this.frameUrl,this.token,{onClose});}
 async call(method:string,route:string,body?:unknown,signal?:AbortSignal,timeoutMs?:number){
  if(this.runner.child.exitCode!==null||this.runner.child.signalCode!==null){this.retainDiagnostics=true;throw Error('iOS runner exited; no replay; diagnostics: '+this.diagnostics);}
  const input=body as {text?:unknown;frequency?:unknown}|undefined;
  const nativeTyping=method==='POST'&&/\/element\/[^/]+\/value$/.test(route)&&typeof input?.text==='string'&&input.frequency===IOS_TEXT_INPUT_FREQUENCY;
  let response:Response,raw:string;const timeout=timeoutMs??(nativeTyping?iosTextInputTimeoutMs((input!.text as string).length):method==='POST'&&route==='/session'?90000:route.endsWith('/wda/deactivateApp')?45000:25000);
  if(!Number.isSafeInteger(timeout)||timeout<1||timeout>700000)throw new ActionRejectedError('Invalid native request deadline');
  try{response=await fetch(this.url+route,{method,headers:{'Content-Type':'application/json','X-Vilox-Token':this.token},...(body!==undefined?{body:JSON.stringify(body)}:{}),signal:signal?AbortSignal.any([signal,AbortSignal.timeout(timeout)]):AbortSignal.timeout(timeout)});raw=await response.text();}
  catch(cause){this.retainDiagnostics=true;throw new Error('iOS transport outcome unknown; no automatic replay; diagnostics: '+this.diagnostics,{cause});}
  let data:any;try{data=JSON.parse(raw);}catch{this.retainDiagnostics=true;throw Error(`iOS HTTP ${response.status}: invalid response; diagnostics: ${this.diagnostics}`);}
  if(!response.ok||data.value?.error)throw Error('iOS '+(data.value?.error??response.status)+': '+(data.value?.message??'request failed'));return data;
 }
 close(){
  if(this.closed)return Promise.resolve();if(this.closing)return this.closing;
  const closing=this.closeOwned();this.closing=closing;void closing.then(()=>{this.closing=undefined;},()=>{this.closing=undefined;});return closing;
 }
 private async closeOwned(){
  // The host XCTest process exiting is not proof that the device Runner stopped.
  // Keep its forwarding channels until the owned remote shutdown is acknowledged.
  if(!this.remoteStopped)try{const response=await fetch(this.url+'/wda/shutdown',{headers:{'X-Vilox-Token':this.token},signal:AbortSignal.timeout(2000)});if(!response.ok||(await response.text()).trim()!=='Shutting down')throw Error('WDA rejected owned shutdown');this.remoteStopped=true;}
  catch(error){this.retainDiagnostics=true;throw new Error('WDA remote shutdown is unconfirmed; Driver, forwarding channels and device ownership retained; diagnostics: '+this.diagnostics,{cause:error});}
  let record:any;
  if(this.ownership){record=await this.ownership.store.get('native-drivers',this.ownership.sessionId);if(record.id!==this.ownership.sessionId||record.ownerPid!==process.pid||record.deviceId!==this.ownership.deviceId||record.url!==this.url||record.token!==this.token)throw Error('WDA cleanup ownership differs');await this.ownership.store.put('native-drivers',this.ownership.sessionId,{...record,remoteStopped:true,remoteStopProof:'authenticated-shutdown'});}
  const errors:unknown[]=[];
  for(const owned of [this.runner,...this.forwards])try{await owned.stop();}catch(error){errors.push(error);}
  if(!errors.length&&!this.retainDiagnostics)try{await rm(this.work,{recursive:true,force:true});}catch(error){errors.push(error);}
  if(errors.length)throw new AggregateError(errors,'iOS runner cleanup failed');
  if(this.ownership)await this.ownership.store.put('native-drivers',this.ownership.sessionId,{...record,state:'closed',remoteStopped:true,remoteStopProof:'authenticated-shutdown'});
  this.closed=true;
 }

}
async function freePorts(count:number){
 const servers:Array<ReturnType<typeof createServer>>=[],ports:number[]=[];
 try{
  for(let index=0;index<count;index++)await new Promise<void>((resolve,reject)=>{const server=createServer();servers.push(server);server.once('error',reject);server.listen(0,'127.0.0.1',()=>{ports.push((server.address() as import('node:net').AddressInfo).port);resolve();});});
  return ports;
 }finally{await Promise.all(servers.map(server=>server.listening?new Promise<void>(resolve=>server.close(()=>resolve())):Promise.resolve()));}
}
async function installationInfo(device:Device,app:string){
 const info=JSON.parse((await exec('plutil',['-convert','json','-o','-',path.join(app,'Info.plist')])).stdout);
 const hash=(await installedBundleContent(app)).digest;
 const directory=await mkdtemp(path.join(os.tmpdir(),'vilox-ios-installed-')),output=path.join(directory,'apps.json');
 try{
  await exec('xcrun',['devicectl','device','info','apps','--device',device.id,'--json-output',output],{timeout:20000,maxBuffer:4*1024*1024});
  const apps=JSON.parse(await readFile(output,'utf8'));
  return{bundleId:info.CFBundleIdentifier,hash,url:apps.result?.apps?.find((a:any)=>a.bundleIdentifier===info.CFBundleIdentifier)?.url};
 }finally{await rm(directory,{recursive:true,force:true});}
}
function installationFile(device:Device){return path.join(process.env.VILOX_IOS_INSTALL_STATE??path.join(os.homedir(),'.vilox/ios-runner-installations'),createHash('sha256').update(device.id).digest('hex')+'.json');}
/** Records a runner installed and verified by an explicit preparation workflow. */
export async function recordIosInstallation(device:Device,app:string){const info=await installationInfo(device,app);if(!info.url)throw Error('Runner is not installed');const file=installationFile(device);await mkdir(path.dirname(file),{recursive:true,mode:0o700});await writeFile(file,JSON.stringify(info),{mode:0o600});return{bundleId:info.bundleId,recorded:true};}
async function preparePhysicalRunner(device:Device,app:string,onInstall?:()=>void|Promise<void>){const actual=await installationInfo(device,app);const saved=await readFile(installationFile(device),'utf8').then(x=>JSON.parse(x)).catch(()=>undefined);
 if(saved&&actual.url&&saved.url===actual.url&&saved.hash===actual.hash&&saved.bundleId===actual.bundleId)return actual.bundleId;
 await onInstall?.();
 await exec('xcrun',['devicectl','device','install','app','--device',device.id,app],{timeout:90000,maxBuffer:2*1024*1024});await recordIosInstallation(device,app);return actual.bundleId;
}
export function iosWdaWorkRoot(ownership:Pick<DeviceOwnership,'store'|'sessionId'>){
 if(!/^[A-Za-z0-9_-]+$/.test(ownership.sessionId))throw Error('Invalid iOS session identity');
 return ownership.store.file('runtime','wda',ownership.sessionId);
}
export async function verifyIosWdaWorkspace(ownership:Pick<DeviceOwnership,'store'|'sessionId'>,work:string){
 const root=iosWdaWorkRoot(ownership),canonicalRoot=path.join(await realpath(ownership.store.file()),'runtime','wda',ownership.sessionId);
 if(path.dirname(path.resolve(work))!==root||!path.basename(work).startsWith('run-')||await realpath(root)!==canonicalRoot)throw Error('WDA workspace is outside its private session directory');
 const info=await lstat(work),resolved=await realpath(work);
 if(!info.isDirectory()||info.isSymbolicLink()||path.dirname(resolved)!==canonicalRoot)throw Error('WDA workspace cannot be a symbolic link');
 const run=path.join(work,'run.xctestrun'),file=await lstat(run);
 if(!file.isFile()||file.isSymbolicLink()||path.dirname(await realpath(run))!==resolved)throw Error('WDA run file cannot be a symbolic link');
}
export async function createIosWdaWorkspace(ownership?:DeviceOwnership){
 const root=ownership?iosWdaWorkRoot(ownership):os.tmpdir();
 if(ownership){
  let current=await realpath(ownership.store.file());
  for(const part of ['runtime','wda',ownership.sessionId]){current=path.join(current,part);try{await mkdir(current,{mode:0o700});}catch(error:any){if(error.code!=='EEXIST')throw error;}const info=await lstat(current);if(!info.isDirectory()||info.isSymbolicLink())throw Error('WDA private runtime cannot contain symbolic links');}
 }else await mkdir(root,{recursive:true,mode:0o700});
 const work=await mkdtemp(path.join(root,ownership?'run-':'vilox-wda-'));await chmod(work,0o700);return work;
}
export async function startWda(device:Device,ownership?:DeviceOwnership):Promise<WdaTransport>{
 const work=await createIosWdaWorkspace(ownership);
 let installationAttempted=false,runnerDispatched=false,startupRecorded=false;
 try{
 const selected=await snapshotIosWdaProducts(path.resolve(products(device)),work,device.kind);
 if(ownership){const pending=(await pendingWdaRecovery(ownership.store,device.id)).filter(record=>record.id!==ownership.sessionId);if(pending.length)throw new ActionRejectedError('Native WDA recovery is required before starting another Runner: '+pending.map(record=>record.id).join(', '));}
 if(device.kind==='physical'){deviceTransport(device);if(device.connection)await verifyIosConnection(device.connection);await physicalIosReadiness(device.id,undefined,device.connection?.transport??'usb');}
 const [port,mjpegPort]=await freePorts(2);if(!port||!mjpegPort)throw Error('Unable to reserve iOS transport ports');const token=randomUUID()+randomUUID(),{config,runnerBundleId,nativeIdentity}=selected;
 const url=`http://127.0.0.1:${port}`,frameUrl=`http://127.0.0.1:${mjpegPort}`;
 const recordStartup=async()=>{if(ownership){await ownership.store.put('native-drivers',ownership.sessionId,{id:ownership.sessionId,ownerPid:process.pid,deviceId:device.id,connection:device.connection,kind:'wda',state:'starting',url,token,work,nativeIdentity,installationAttempted,runnerDispatched,processes:[`${ownership.sessionId}_wda_runner`,...(device.kind==='physical'?[`${ownership.sessionId}_wda_forward`,`${ownership.sessionId}_wda_mjpeg_forward`]:[])]});startupRecorded=true;}};
 const processOwnership=ownership?{...ownership,retainProcess:async(reference:string,cleanup:()=>Promise<void>)=>ownership.retainProcess?.(reference,cleanup,'driver')}:undefined;
 let targets=0;const setEnv=(v:any)=>{if(!v||typeof v!=='object')return;if(v.TestBundlePath){v.EnvironmentVariables={...v.EnvironmentVariables,USE_PORT:String(port),USE_IP:'127.0.0.1',VILOX_WDA_TOKEN:token,VILOX_ENABLE_MJPEG:'YES',MJPEG_SERVER_PORT:String(mjpegPort)};targets++;}Object.values(v).forEach(x=>{if(x&&typeof x==='object')setEnv(x)});};setEnv(config);if(!targets)throw Error('No XCTest target found in WDA build');
 if(device.kind==='physical'){
   const prepare=async(v:any):Promise<void>=>{if(!v||typeof v!=='object')return;if(v.TestBundlePath){
     const app=v.TestHostPath,bundlePath=v.TestBundlePath;
     if(typeof app!=='string'||typeof bundlePath!=='string')throw Error('Missing physical test products');
     const bundleId=await preparePhysicalRunner(device,app,async()=>{await recordStartup();installationAttempted=true;await recordStartup();});
     v.UseDestinationArtifacts=true;v.TestHostBundleIdentifier=bundleId;v.UITargetAppBundleIdentifier=bundleId;
     v.TestBundleDestinationRelativePath=bundlePath.startsWith('__TESTHOST__')?bundlePath:'__TESTHOST__/PlugIns/'+path.basename(bundlePath);
     delete v.TestBundlePath;delete v.TestHostPath;delete v.UITargetAppPath;delete v.DependentProductPaths;
     return;
   }for(const child of Object.values(v))if(child&&typeof child==='object')await prepare(child);};await prepare(config);
 }
 const local=path.join(work,'run.xctestrun');await writeFile(local,JSON.stringify(config),{mode:0o600});await exec('plutil',['-convert','xml1',local]);
 await selected.verify();
 await recordStartup();
 const diagnostics=path.join(work,'xcodebuild.log'),fd=openSync(diagnostics,'a',0o600);
 let runner:OwnedNativeProcess;
 try{await recordStartup();runnerDispatched=true;await recordStartup();runner=await OwnedNativeProcess.start('xcodebuild',['test-without-building','-xctestrun',local,'-destination',`platform=${device.kind==='physical'?'iOS':'iOS Simulator'},id=${device.id}`,'-only-testing:WebDriverAgentRunner/UITestingUITests/testRunner','-parallel-testing-enabled','NO','-test-timeouts-enabled','NO','-resultBundlePath',path.join(work,'test.xcresult')],{stdio:['ignore',fd,fd]},processOwnership,'wda_runner');}finally{closeSync(fd);}
 let error:Error|undefined;runner.child.on('error',e=>{error=e;});const forwards:OwnedNativeProcess[]=[];
 try{if(device.kind==='physical')for(const [name,forwardPort] of [['wda_forward',port],['wda_mjpeg_forward',mjpegPort]] as const){const forward=await OwnedNativeProcess.start('iproxy',['-u',device.id,iosTransportFlag(device.connection),'-s','127.0.0.1',`${forwardPort}:${forwardPort}`],{stdio:'ignore'},processOwnership,name);forward.child.on('error',e=>{error=e;});forwards.push(forward);}}
 catch(cause){const partial=new ManagedWda(url,frameUrl,token,runner,forwards,diagnostics,work,ownership,runnerBundleId,nativeIdentity);partial.preserveDiagnostics();try{await partial.close();}catch(cleanup){throw new WdaStartupError(cause,cleanup,partial);}throw cause;}
 const transport=new ManagedWda(url,frameUrl,token,runner,forwards,diagnostics,work,ownership,runnerBundleId,nativeIdentity);

 try{const deadline=Date.now()+90000;while(Date.now()<deadline){if(error||runner.child.exitCode!==null||runner.child.signalCode!==null||forwards.some(forward=>forward.child.exitCode!==null||forward.child.signalCode!==null))break;try{const r=await fetch(`http://127.0.0.1:${port}/status`,{headers:{'X-Vilox-Token':token},signal:AbortSignal.timeout(1500)});const json:any=await r.json();if(r.ok&&json.value?.ready===true)return transport;}catch{}await sleep(300);}throw Error('iOS runner not ready: '+(error?.message??(await readFile(diagnostics,'utf8')).slice(-2000)));}catch(e){transport.preserveDiagnostics();try{await transport.close();}catch(cleanup){throw new WdaStartupError(e,cleanup,transport);}throw e;}
 }catch(error){
  if(!installationAttempted&&!runnerDispatched){try{await rm(work,{recursive:true,force:true});if(ownership&&startupRecorded){const record:any=await ownership.store.get('native-drivers',ownership.sessionId);if(record.id!==ownership.sessionId||record.ownerPid!==process.pid||record.deviceId!==device.id||record.work!==work)throw Error('WDA preparation cleanup ownership differs');await ownership.store.put('native-drivers',ownership.sessionId,{...record,state:'closed',closeProof:'not-dispatched',installationAttempted:false,runnerDispatched:false});}}catch(cleanup){throw new AggregateError([error,cleanup],'WDA preparation and private snapshot cleanup failed');}throw error;}
  if(error instanceof WdaStartupError)throw error;
  const file=path.join(work,'startup-error.log');
  try{await writeFile(file,JSON.stringify({installationAttempted,runnerDispatched,reason:'Native startup was admitted; its outcome requires review'})+'\n'+String(error instanceof Error?error.stack:error)+'\n',{mode:0o600});}
  catch(diagnostics){throw new AggregateError([error,diagnostics],'WDA startup failed and owned diagnostics could not be retained');}
  throw new Error('WDA startup outcome requires review; diagnostics: '+file,{cause:error});
 }
}
/** XCTest exposes a SwiftUI Toggle as a labelled Switch containing its anonymous native Switch.
 * That descendant is the control's hit surface, not an independently selected child button. */
function iosTouchTarget(target:Element,observation:Observation):Element{
 if(target.className!=='Switch')return target;
 const children=new Map<string,Element[]>();for(const element of observation.elements)if(element.parentId){const siblings=children.get(element.parentId)??[];siblings.push(element);children.set(element.parentId,siblings);}
 const controls:Element[]=[],descendants=[...(children.get(target.id)??[])],seen=new Set([target.id]);
 for(const element of descendants){if(seen.has(element.id))throw new ActionRejectedError('Composite iOS Switch ancestry is ambiguous');seen.add(element.id);if(element.clickable===true||element.checkable===true||element.editable===true)controls.push(element);descendants.push(...(children.get(element.id)??[]));}
 if(!controls.length)return target;
 const leaf=controls[0];
 if(controls.length!==1||!leaf||(!target.resourceId&&!target.description)||leaf.className!=='Switch'||leaf.resourceId||leaf.description||!leaf.nativeId||leaf.nativeId===target.nativeId||leaf.checkable!==true||typeof target.checked!=='boolean'||leaf.checked!==target.checked||target.enabled!==true||leaf.enabled!==true||target.visible!==true||leaf.visible!==true)
  throw new ActionRejectedError('Composite iOS Switch has ambiguous or independently identified native controls');
 return leaf;
}
const quoted=(s:string)=>'"'+s.replaceAll('\\','\\\\').replaceAll('"','\\"').replaceAll('\n','\\n')+'"';
export class IosDriver implements Driver{
 readonly recordingSupported=true;
 readonly validatesCurrentContext=true as const;
 private transport?:WdaTransport;private startupFailure?:unknown;private session='';private appId='';private frameSources=new FrameSourcePool();
 private readonly actions=new NativeActionScope();
 private readonly webviews:IosWebViews;
 readonly appIdentity?:Driver['appIdentity'];readonly runtimeContext?:Driver['runtimeContext'];
 constructor(readonly device:Device,private factory:(device:Device)=>Promise<WdaTransport>=(device)=>startWda(device,ownership),private ownership?:DeviceOwnership){
  this.webviews=new IosWebViews(device,this);
  if(device.kind==='simulator'){this.appIdentity=(appId,options)=>iosSimulatorAppIdentity(device.id,appId,options);this.runtimeContext=async()=>({...await iosSimulatorRuntimeContext(device.id),nativeBackend:this.transport?.nativeIdentity??null});}
  else{this.appIdentity=appId=>physicalIosAppIdentity(device.id,appId);this.runtimeContext=async()=>{const data=await physicalIosDetails(device.id),value=data?.result;return{os:value?.deviceProperties?.osVersionNumber,build:value?.deviceProperties?.osBuildUpdate,model:value?.hardwareProperties?.marketingName,developerMode:value?.deviceProperties?.developerModeStatus,source:'coredevice',nativeBackend:this.transport?.nativeIdentity??null};};}
 }
 async webview(appId:string,action:WebViewAction){return this.webviews.execute(appId,action);}
 private async call(method:string,route:string,body?:unknown,signal?:AbortSignal,timeoutMs?:number){if(!this.transport)throw Error('iOS session not opened');return(await this.actions.step(()=>this.transport!.call(method,route,body,signal,timeoutMs),method!=='GET'&&!route.endsWith('/elements'))).value;}
 private route(suffix:string){if(!this.session)throw Error('iOS session missing');return'/session/'+encodeURIComponent(this.session)+suffix;}
 async logs(appId:string,input:AppLogOptions,signal?:AbortSignal){
  await this.preparedControlSession();
  const options=AppLogRequest.parse(input);if(this.device.kind!=='simulator')throw new ActionRejectedError('当前 iOS 日志通道仅支持明确选择的模拟器');
  const budget=new AppLogBudget(options.timeoutMs,signal);
  try{
  const active=()=>budget.read((_,signal)=>this.call('GET',this.route('/wda/activeAppInfo'),undefined,signal));
  const before=await active();
  if(before.bundleId!==appId||!Number.isSafeInteger(before.pid)||before.pid<=0)throw new ActionRejectedError('iOS App 主进程归属不可用');
  const processStart=()=>budget.read((timeout,signal)=>exec('ps',['-p',String(before.pid),'-o','lstart='],{timeout,signal}),3000);
  const start=(await processStart()).stdout.trim(),epoch=Date.parse(start)/1000;
  if(!Number.isFinite(epoch))throw new ActionRejectedError('iOS 主进程启动时间不可用');
  const since=Math.max(Date.now()/1000-(options.mode==='follow'?0:options.seconds),epoch+1);
  const captured=await budget.read((timeoutMs,signal)=>captureLogProcess('xcrun',['simctl','spawn',this.device.id,'log',...(options.mode==='follow'?['stream','--style','ndjson','--level','debug']:['show','--style','ndjson','--last',options.seconds+'s','--info','--debug']),'--predicate','processID == '+before.pid],{...options,timeoutMs},signal));
  const after=await active(),end=(await processStart()).stdout.trim();
  if(after.bundleId!==appId||after.pid!==before.pid||end!==start)throw new ActionRejectedError('日志读取期间 iOS App 主进程已更换');
  return decodeAppLogs(captured,appId,before.pid,options.mode==='follow'?'ios-log-stream':'ios-log-show',since,options);
  }finally{budget.close();}
 }
 private async connect(){if(this.startupFailure)throw this.startupFailure;if(!this.transport)try{this.transport=await this.factory(this.device);}catch(error){this.startupFailure=error;if(error instanceof WdaStartupError)this.transport=error.transport;throw error;}}
 async prepare(){await this.connect();await this.transport!.call('GET','/status');}
 async preparationIdentity(){if(!this.transport?.nativeIdentity)throw new ActionRejectedError('WDA installation identity is unavailable');await this.transport.call('GET','/status');return{nativeBackend:this.transport.nativeIdentity};}
 private async controlSession(){await this.connect();await this.preparedControlSession();}
 private async preparedControlSession(){
  if(this.startupFailure)throw this.startupFailure;
  if(!this.transport)throw new ActionRejectedError('iOS read requires an explicitly prepared control session; use prepare or attach before reading; no Runner was started');
  if(!this.session){const created=await this.transport!.call('POST','/session',{capabilities:{alwaysMatch:{shouldTerminateApp:false}}});this.session=created.sessionId??created.value?.sessionId;if(!this.session)throw Error('iOS control session was not established');}
 }
 async terminate(appId:string){
  await this.controlSession();
  await this.call('POST',this.route('/wda/apps/terminate'),{bundleId:appId});
  if(await this.call('POST',this.route('/wda/apps/state'),{bundleId:appId})!==1)throw Error('iOS App termination was not confirmed');
 }
 async foreground(){await this.preparedControlSession();const value=await this.call('GET',this.route('/wda/activeAppInfo'));if(typeof value?.bundleId!=='string'||!value.bundleId)throw new ActionRejectedError('Foreground App is unavailable');return{appId:value.bundleId};}
 attach(appId:string):Promise<void>;
 attach(appId:string,options:ObservationOptions):Promise<Observation>;
 async attach(appId:string,options?:ObservationOptions):Promise<Observation|void>{
  if(!/^[A-Za-z0-9_.-]+$/.test(appId))throw new ActionRejectedError('Invalid bundle ID');
  await this.connect();if((await this.transport!.call('GET','/wda/locked')).value===true)throw new ActionRejectedError('iPhone 已锁屏，请由持有人解锁后继续');
  // A bundle-less WDA session connects to the current App; it cannot launch a target.
  await this.controlSession();
  await this.call('POST',this.route('/appium/settings'),{settings:{respectSystemAlerts:true,animationCoolOffTimeout:0,waitForIdleTimeout:0}});
  const current=options?await this.observe(options):await this.foreground();
  if(current.appId!==appId)throw new ActionRejectedError(`Foreground App is ${current.appId||'(unknown)'}, expected ${appId}`);
  this.appId=appId;
  if(options)return current as Observation;
 }
 private async clipboard(request:Extract<SystemRequest,{operation:'clipboard.read'|'clipboard.write'}>){
  if(request.foreground!==true)throw new ActionRejectedError('Physical iOS clipboard requires explicit foreground:true');
  const runner=this.transport?.runnerBundleId;if(!runner)throw new ActionRejectedError('Owned WDA runner identity is unavailable');
  const original=await this.foreground();if(!original.appId)throw new ActionRejectedError('Original foreground App is unavailable');
  const read=async()=>{
   const encoded=await this.call('POST','/wda/getPasteboard',{contentType:'plaintext'});
   if(typeof encoded!=='string'||encoded.length>349528||!(/^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$/).test(encoded))throw Error('Native pasteboard response is invalid');
   const bytes=Buffer.from(encoded,'base64');if(bytes.toString('base64')!==encoded)throw Error('Native pasteboard base64 is invalid');
   const text=new TextDecoder('utf-8',{fatal:true}).decode(bytes);if(text.length>65536)throw Error('Native pasteboard text exceeds the limit');return text;
  };
  let value:unknown,failure:unknown;
  try{
   await this.call('POST',this.route('/wda/apps/activate'),{bundleId:runner});
   if((await this.foreground()).appId!==runner)throw Error('WDA runner foreground was not confirmed');
   if(request.operation==='clipboard.write'){
    await this.call('POST','/wda/setPasteboard',{contentType:'plaintext',content:Buffer.from(request.text,'utf8').toString('base64')});
    if(await read()!==request.text)throw Error('Clipboard text readback differs');value={verified:true};
   }else value={text:await read()};
  }catch(error){failure=error;}
  try{
   if(original.appId!==runner)await this.call('POST',this.route('/wda/apps/activate'),{bundleId:original.appId});
   if((await this.foreground()).appId!==original.appId)throw Error('Original foreground App restoration was not confirmed');
  }catch(error){throw new AggregateError(failure?[failure,error]:[error],'Clipboard operation or foreground restoration failed');}
  if(failure)throw failure;return value;
 }
 async system(request:SystemRequest,signal?:AbortSignal){
  if(request.operation==='logs.launch'){
   if(this.device.kind!=='physical'||request.deviceId!==this.device.id||request.restartApp!==true)throw new ActionRejectedError('CoreDevice console requires the selected physical iPhone and explicit App restart');
   return captureIosConsole(this.device.id,request.appId,request.options,signal,this.ownership);
  }
  if((request.operation==='clipboard.read'||request.operation==='clipboard.write')&&this.device.kind==='physical'&&request.foreground!==true)throw new ActionRejectedError('Physical iOS clipboard requires foreground:true before preparing native control');
  if(request.operation==='keyboard.read'||request.operation==='orientation.read')await this.preparedControlSession();else await this.controlSession();
  if(request.operation==='clipboard.read'||request.operation==='clipboard.write')return this.clipboard(request);
  if(request.operation==='buttons.press'){await this.call('POST',this.route('/wda/pressButton'),{name:{home:'home',volume_up:'volumeup',volume_down:'volumedown'}[request.button]});return{button:request.button,receipt:'native-input-acknowledged'};}
  if(request.operation==='orientation.read')return{orientation:await this.call('GET',this.route('/orientation'))};
  if(request.operation==='orientation.set'){const orientation=request.orientation.toUpperCase();await this.call('POST',this.route('/orientation'),{orientation});const actual=await this.call('GET',this.route('/orientation'));if(actual!==orientation)throw Error('Interface orientation did not match requested orientation');return{orientation:actual,verified:true};}
  const state=async()=>{const elements=wdaElements(await this.call('GET',this.route(observationSource)));return{elements,keyboards:elements.filter(element=>element.className==='Keyboard'&&element.visible!==false)};};
  if(request.operation==='keyboard.read')return{visible:(await state()).keyboards.length>0};
  if(request.operation==='keyboard.hide'){
   const before=await state();if(!before.keyboards.length)return{visible:false,changed:false};
   if(!request.dismissKey)throw new ActionRejectedError('iOS keyboard dismissal requires an explicitly selected dismissKey from the observed keyboard');
   const byId=new Map(before.elements.map(element=>[element.id,element]));
   const insideKeyboard=(element:Element)=>{const seen=new Set<string>();let parent=element.parentId;while(parent&&!seen.has(parent)){seen.add(parent);if(before.keyboards.some(keyboard=>keyboard.id===parent))return true;parent=byId.get(parent)?.parentId;}return false;};
   const keys=before.elements.filter(element=>['Key','Button'].includes(element.className)&&element.visible!==false&&element.enabled!==false&&(element.resourceId===request.dismissKey||element.description===request.dismissKey)&&insideKeyboard(element));
   if(keys.length!==1)throw new ActionRejectedError('Keyboard dismissKey is missing or ambiguous');
   await this.call('POST',this.route('/wda/keyboard/dismiss'),{keyNames:[request.dismissKey]});if((await state()).keyboards.length)throw Error('Keyboard remains visible');return{visible:false,changed:true,dismissKey:request.dismissKey};
  }
  throw new ActionRejectedError('iOS control operation is unavailable');
 }
 async launch(appId:string,coldStart=false){
  await this.connect();if((await this.transport!.call('GET','/wda/locked')).value===true)throw new ActionRejectedError('iPhone 已锁屏，请由持有人解锁后继续');
  const r=await this.transport!.call('POST','/session',{capabilities:{alwaysMatch:{bundleId:appId,forceAppLaunch:coldStart,shouldTerminateApp:false,shouldWaitForQuiescence:false,waitForIdleTimeout:0}}});
  this.session=r.sessionId??r.value?.sessionId;if(!this.session)throw Error('iOS session not established');this.appId=appId;
  // Wright waits for stable targets and independently verifies resulting state.
  // Do not add a second fixed idle/animation wait to each native dispatch.
  await this.call('POST',this.route('/appium/settings'),{settings:{respectSystemAlerts:true,animationCoolOffTimeout:0}});
  // WDA session creation confirms that the process runs, not that the launch
  // transition has finished. Read native state; never replay the launch.
  const deadline=performance.now()+10000;
  for(;;){
   if(await this.call('GET','/wda/locked')===true)throw new ActionRejectedError('iPhone 已锁屏，请由持有人解锁后继续');
   const state=await this.call('POST',this.route('/wda/apps/state'),{bundleId:appId}),active=await this.call('GET',this.route('/wda/activeAppInfo'));
   if(!Number.isInteger(state)||state<0||state>4)throw Error('iOS native App state is invalid');
   if(state===4&&active?.bundleId===appId)return{mode:coldStart?'restarted' as const:'activated' as const};
   if(state<2)throw new ActionRejectedError('iOS App exited before foreground readiness: '+appId);
   if(performance.now()>=deadline)throw new ActionRejectedError('iOS launch foreground readiness timed out: '+String(active?.bundleId));
   await sleep(100);
  }
 }
 async observe(options:ObservationOptions={}){return collectObservation(options,request=>this.captureObservation(request));}
 private async captureObservation(options:ObservationOptions={}):Promise<Observation>{
  const wallStartedAt=new Date().toISOString(),started=performance.now(),timings:Record<string,number>={},timed=async<T>(name:string,work:()=>Promise<T>)=>{const before=performance.now();try{return await work();}finally{timings[name]=performance.now()-before;}};
  if(await timed('lockStateMs',()=>this.call('GET','/wda/locked'))===true)throw new ActionRejectedError('iPhone 已锁屏，请由持有人解锁后继续');
  const active=await timed('activeAppMs',()=>this.call('GET',this.route('/wda/activeAppInfo')));
  const contextImage=options.screenshot!==false&&['context','screen'].includes(options.request?.image??''),orientation=contextImage?await timed('orientationMs',()=>this.call('GET',this.route('/orientation'))):undefined;
  const before=options.tree===false?undefined:await timed('treeMs',()=>this.call('GET',this.route(observationSource)));if(before)requireFullValueSnapshot(before);
  let size=before?.rect?.width>0&&before?.rect?.height>0?before.rect:await timed('windowMs',()=>this.call('GET',this.route('/window/size')));
  let screenshot:string|undefined=options.screenshot===false?undefined:await timed('screenshotMs',()=>this.call('GET',this.route('/screenshot'))),tree=before;const warnings:string[]=[];
  if(screenshot&&before&&options.request?.image==='aligned'){tree=await timed('consistencyTreeMs',()=>this.call('GET',this.route(observationSource)));requireFullValueSnapshot(tree);if(JSON.stringify(tree)!==JSON.stringify(before)){screenshot=undefined;if(tree?.rect?.width>0&&tree?.rect?.height>0)size=tree.rect;warnings.push('Native UI changed during screenshot capture; image discarded, latest native tree retained');}}
  if(contextImage){
   // A context image does not assert semantic alignment. Verify its App,
   // orientation and logical geometry without taking a second full tree.
   const finalSize=await timed('consistencyWindowMs',()=>this.call('GET',this.route('/window/size'))),finalOrientation=await timed('consistencyOrientationMs',()=>this.call('GET',this.route('/orientation')));
   if(typeof orientation!=='string'||!orientation||orientation!==finalOrientation||!Number.isFinite(size.width)||!Number.isFinite(size.height)||size.width<=0||size.height<=0||finalSize.width!==size.width||finalSize.height!==size.height)throw new ObservationUnavailableError('iOS screenshot orientation or window geometry changed during capture');
   const pixels=Buffer.from(screenshot??'','base64');
   if(pixels.length<24||pixels.toString('hex',0,8)!=='89504e470d0a1a0a')throw Error('Invalid iOS screenshot');
   const width=pixels.readUInt32BE(16),height=pixels.readUInt32BE(20);
   if(!width||!height||Math.abs(width*size.height-height*size.width)>Math.max(size.width,size.height))throw new ObservationUnavailableError('iOS screenshot pixels do not match the current logical window geometry');
  }
  const finalApp=await timed('finalAppMs',()=>this.call('GET',this.route('/wda/activeAppInfo')));if(finalApp.bundleId!==active.bundleId)throw new ObservationUnavailableError('Foreground changed during observation');const png=screenshot?Buffer.from(screenshot,'base64'):undefined;
  const safeTree=redactWdaTree(tree??{});
  timings.totalMs=performance.now()-started;return{visibilityModel:'per-node',id:id('obs'),deviceId:this.device.id,appId:active.bundleId,at:new Date().toISOString(),captureStartedAt:wallStartedAt,captureEndedAt:new Date().toISOString(),...(contextImage&&['PORTRAIT','LANDSCAPE','PORTRAIT_UPSIDEDOWN','LANDSCAPE_RIGHT'].includes(orientation)?{rotation:['PORTRAIT','LANDSCAPE','PORTRAIT_UPSIDEDOWN','LANDSCAPE_RIGHT'].indexOf(orientation),rotationSource:'ios-xctest-orientation' as const}:{}),width:size.width,height:size.height,tree:tree?JSON.stringify(safeTree):'',treeFormat:'json',treeSource:'vilox-wda',treeComplete:Boolean(tree&&wdaSnapshotComplete(safeTree)),treeScope:tree?'target-app-xctest-snapshot':'screenshot-only',elements:tree?wdaElements(safeTree):[],screenshot,screenshotWidth:png?.readUInt32BE(16),screenshotHeight:png?.readUInt32BE(20),warnings,timings};
 }
 async openFrameSource(){
  await this.connect();if(!this.transport!.openFrameSource)throw new ActionRejectedError('The iOS transport has no owned frame stream');
  return this.frameSources.open(()=>this.transport!.openFrameSource!(this.device.id,()=>{}));
 }
 private async find(target:Element,touch=false,requiredNativeId=target.nativeId){const type='XCUIElementType'+target.className;const terms=[`type == ${quoted(type)}`];if(!target.password&&requiredNativeId===undefined)terms.push(`label == ${quoted(target.description)}`);if(target.resourceId)terms.push(`name == ${quoted(target.resourceId)}`);const candidates=await this.call('POST',this.route('/elements'),{using:'predicate string',value:terms.join(' AND ')});const matched:{uuid:string;bounds:Element['bounds']}[]=[];
  for(const candidate of candidates){const uuid=candidate['element-6066-11e4-a52e-4f735466cecf']??candidate.ELEMENT;if(!uuid||requiredNativeId!==undefined&&uuid!==requiredNativeId)continue;const r=await this.call('GET',this.route(`/element/${uuid}/rect`)),bounds:Element['bounds']=[r.x,r.y,r.x+r.width,r.y+r.height];if(bounds.every((n,i)=>Math.abs(n-target.bounds[i]!)<4)||touch&&target.nativeId===uuid&&bounds.every(Number.isFinite)&&bounds[2]>bounds[0]&&bounds[3]>bounds[1])matched.push({uuid,bounds});}
  if(matched.length!==1)throw new ActionRejectedError('iOS target changed or ambiguous');return matched[0]!;
 }
 private bindInput(target:Element,observation:Observation):IosInputBinding{
  if(!target.nativeId?.trim())throw new ActionRejectedError('Input requires a native WDA identity before mutation');
  const ancestors=inputAncestry(target,observation);if(!ancestors)throw new ActionRejectedError('Input ancestry is incomplete or cyclic');
  const binding:IosInputBinding={appId:observation.appId,width:observation.width,height:observation.height,rotation:observation.rotation,identity:{...inputIdentity(target),nativeId:target.nativeId},ancestors,password:target.password===true};
  if(!binding.appId||binding.appId!==this.appId||this.boundInput(binding,observation)?.id!==target.id)throw new ActionRejectedError('Input requires one unique native field identity before mutation');return binding;
 }
 private boundInput(binding:IosInputBinding,observation:Observation):Element|undefined{
  if(observation.appId!==binding.appId||observation.width!==binding.width||observation.height!==binding.height||observation.rotation!==binding.rotation)return;
  const matches=observation.elements.filter(node=>node.nativeId===binding.identity.nativeId);if(matches.length!==1)return;
  const target=matches[0]!;
  if(JSON.stringify(inputIdentity(target))!==JSON.stringify(binding.identity)||JSON.stringify(inputAncestry(target,observation))!==JSON.stringify(binding.ancestors)||(target.password===true)!==binding.password)return;
  return target;
 }
 private async findInput(binding:IosInputBinding,target:Element){
  // Labels can be null or derive from editable content; input is already bound to a native instance.
  const found=await this.find(target,false,binding.identity.nativeId);
  // WDA snapshot nativeId and element-response UUID both come from wdUIDWithSnapshot.
  if(found.uuid!==binding.identity.nativeId)throw new ActionRejectedError('Input native instance changed before typing');return found;
 }
 private async confirm(binding:IosInputBinding,expected:string){
  const deadline=Date.now()+7000;
  do{const observation=await this.observe({screenshot:false});if(observation.appId!==binding.appId)throw Error('iOS system interruption during text confirmation; observe before any further action');const target=this.boundInput(binding,observation);
   if(!target||!canFillIos(target)||target.enabled===false||target.password||target.textAvailable===false)throw Error('Input native binding changed during confirmation; no replay');
   if(target.text===expected)return target;
   await sleep(80);
  }while(Date.now()<deadline);throw Error('iOS text readback mismatch; no replay');
 }
 private async afterInput<T>(operation:()=>Promise<T>):Promise<T>{
  try{return await operation();}
  catch(error){if(error instanceof UnknownActionOutcomeError)throw error;throw new UnknownActionOutcomeError('Acknowledged iOS input could not confirm its outcome: '+(error instanceof Error?error.message:String(error)),{cause:error});}
 }


 private async enterText(action:Extract<Action,{type:'fill'|'append'}>,target:Element,binding:IosInputBinding,uuid:string){
  if(!canFillIos(target)||target.enabled===false)throw new ActionRejectedError('Not an editable target');
  if(action.type==='fill'&&target.password&&action.sensitive!==true)throw new ActionRejectedError('Password fields require an explicitly sensitive fill');
  if(action.type==='fill'&&action.sensitive===true&&target.password!==true)throw new ActionRejectedError('Sensitive fill requires a platform-confirmed password field');
  if(action.type==='fill'&&target.password!==true&&target.textAvailable===false)throw new ActionRejectedError('Readable fill requires an available native input value before mutation');
  if(action.type==='append'&&(target.password||target.textAvailable===false))throw new ActionRejectedError('Append requires a readable non-password field');
  if(action.type==='append'){
   const expected=target.text+action.text;
   if(expected.length>10000)throw new ActionRejectedError('Combined input exceeds 10000 characters');
   await this.call('POST',this.route(`/element/${uuid}/value`),{text:action.text,frequency:IOS_TEXT_INPUT_FREQUENCY});
   await this.afterInput(()=>this.confirm(binding,expected));return;
  }
  // A fresh full native value proves emptiness. Preserve the same-instance
  // lookup and final exact readback, without clearing and rebinding it again.
  if(!target.password&&target.text===''){
   if(action.text){await this.call('POST',this.route(`/element/${uuid}/value`),{text:action.text,frequency:IOS_TEXT_INPUT_FREQUENCY});await this.afterInput(()=>this.confirm(binding,action.text));}
   return;
  }
  // The native clear shortcut is normally immediate. Its fallback synthesizes
  // two delete keys per existing code unit and needs the same typing allowance.
  const clearTimeout=target.password?25000:iosTextInputTimeoutMs(target.text.length*2);
  await this.call('POST',this.route(`/element/${uuid}/clear`),{},undefined,clearTimeout);
  await this.afterInput(async()=>{
  if(target.password){
   if(action.text){
    let currentUuid:string;
    try{const after=await this.observe({screenshot:false}),current=this.boundInput(binding,after);if(!current||!canFillIos(current)||current.enabled===false||current.password!==true)throw Error('Password native binding changed after clear');currentUuid=(await this.findInput(binding,current)).uuid;}
    catch(error){throw new Error('Password input was cleared but its native instance is no longer bound; no password value dispatched',{cause:error});}
    await this.call('POST',this.route(`/element/${currentUuid}/value`),{text:action.text,frequency:IOS_TEXT_INPUT_FREQUENCY});
   }
   return;
  }
  const cleared=await this.confirm(binding,'');
  if(action.text){
   let currentUuid:string;
   try{currentUuid=(await this.findInput(binding,cleared)).uuid;}
   catch(error){throw new Error('Input was cleared but its native instance is no longer bound; no replacement input dispatched',{cause:error});}
   await this.call('POST',this.route(`/element/${currentUuid}/value`),{text:action.text,frequency:IOS_TEXT_INPUT_FREQUENCY});
   await this.confirm(binding,action.text);
  }
  });
 }

 async act(action:Action,obs:Observation,execution?:ActionExecutionOptions){return this.actions.run(execution,()=>this.performAction(action,obs));}
 private async performAction(action:Action,obs:Observation){action=ActionSchema.parse(action);if(action.type==='open_url'&&action.androidActivity!==undefined)throw new ActionRejectedError('androidActivity is only supported on Android');if(action.type==='observe')return;if(action.type==='wait'){await sleep(action.milliseconds);return;}if(action.type==='switch_context'){const current=await this.call('GET',this.route('/wda/activeAppInfo'));if(current.bundleId!==action.appId)throw new ActionRejectedError('Requested App is not foreground');this.appId=action.appId;return;}
  if(action.type==='back')throw new ActionRejectedError('iOS requires an explicit page navigation control');
  if(action.observationId!==obs.id||obs.deviceId!==this.device.id||Date.now()-Date.parse(obs.at)>30000)throw new ActionRejectedError('Stale iOS observation');
  if(action.type==='tap_point')requireActionableImage(obs);
  let fresh:Observation;try{fresh=await this.observe(action.type==='tap_point'?{request:{image:'screen'}}:{screenshot:false});}catch(error){if(error instanceof ObservationUnavailableError)throw new TargetChangedError(error.message);throw error;}
  if(fresh.appId!==obs.appId||fresh.width!==obs.width||fresh.height!==obs.height)throw new TargetChangedError(`App or display geometry changed: ${obs.appId} ${obs.width}x${obs.height} -> ${fresh.appId} ${fresh.width}x${fresh.height}`);
  if(action.type==='background'){await this.call('POST',this.route('/wda/deactivateApp'),{duration:action.milliseconds/1000});if((await this.foreground()).appId!==obs.appId)throw new Error('iOS did not restore the expected App');return;}
  const scrolling=action.type==='scroll';if(action.type==='scroll')action=resolveScroll(action,obs,fresh);
  if(action.type==='press'){const key=iosKeys[action.key];if(key===undefined)throw new ActionRejectedError('This key is unsupported by the iOS input backend');if(!fresh.elements.some(e=>e.className==='Keyboard'&&e.visible!==false))throw new ActionRejectedError('Key input requires an observed iOS keyboard');await this.call('POST',this.route('/wda/keys'),{value:[key]});return;}
  if(action.type==='pinch'||action.type==='drag'){
   const from=gestureTarget(action.elementId,obs,fresh);
   const duration=action.durationMs;
   const pointer=(id:string,x:number,y:number,x2:number,y2:number,hold=0)=>({type:'pointer',id,parameters:{pointerType:'touch'},actions:[{type:'pointerMove',duration:0,origin:'viewport',x:Math.round(x),y:Math.round(y)},{type:'pointerDown',button:0},...(hold?[{type:'pause',duration:hold}]:[]),{type:'pointerMove',duration,origin:'viewport',x:Math.round(x2),y:Math.round(y2)},{type:'pointerUp',button:0}]});
   if(action.type==='pinch'){const p=pinchPoints(from.rect,action.scale);await this.call('POST',this.route('/actions'),{actions:[pointer('vilox-left',p.center.x-p.start,p.center.y,p.center.x-p.end,p.center.y),pointer('vilox-right',p.center.x+p.start,p.center.y,p.center.x+p.end,p.center.y)]});}
   else{const to=gestureTarget(action.targetId,obs,fresh);await this.call('POST',this.route('/actions'),{actions:[pointer('vilox-drag',from.x,from.y,to.x,to.y,1500)]});}return;
  }
  if(['tap','fill','append','long_press','double_tap'].includes(action.type)){
   if(!('elementId'in action))throw new ActionRejectedError('Missing element');const original=obs.elements.find(e=>e.id===action.elementId);if(!original)throw new ActionRejectedError('Unknown element');const touch=action.type!=='fill'&&action.type!=='append',target=resolveFresh(original,obs,fresh,touch?'touch':undefined);let touchTarget=target;
   if(action.type!=='fill'&&action.type!=='append'){const previousTouch=iosTouchTarget(original,obs),currentTouch=iosTouchTarget(target,fresh);touchTarget=previousTouch.id===original.id?target:resolveFresh(previousTouch,obs,fresh,'touch');if(touchTarget.id!==currentTouch.id)throw new TargetChangedError('Composite iOS Switch native control changed before dispatch');}
   const binding=action.type==='fill'||action.type==='append'?this.bindInput(target,fresh):undefined;
   const {uuid,bounds}=binding?await this.findInput(binding,target):await this.find(target,true);
   if(action.type==='fill'||action.type==='append')await this.enterText(action,target,binding!,uuid);
   else{
    const previousTouch=iosTouchTarget(original,obs),rect=sharedTouchRegion(previousTouch,touchTarget,obs,fresh);if(!rect)throw new ActionRejectedError('Target has no shared independent touch region');
    const x=Math.round((rect[0]+rect[2])/2),y=Math.round((rect[1]+rect[3])/2);
    if(x<bounds[0]||x>=bounds[2]||y<bounds[1]||y>=bounds[3])throw new TargetChangedError('Native target moved outside its independent touch region');
    // WDA offsets are relative to the element's current native rect, not the viewport.
    const offset={x:x-bounds[0],y:y-bounds[1]};
    if(action.type==='tap')await this.call('POST',this.route(`/wda/element/${uuid}/tap`),offset);
    else await this.call('POST',this.route(`/wda/element/${uuid}/${action.type==='double_tap'?'doubleTap':'touchAndHold'}`),{...offset,...(action.type==='long_press'?{duration:action.durationMs/1000}:{})});
   }
  }else if(action.type==='swipe'){
   // WDA's dragfromtoforduration holds first, then drags at XCTest's speed.
   // A W3C pointer move makes durationMs the actual motion duration instead.
   const point=(x:number,y:number)=>({x:Math.min(fresh.width-1,Math.round(x*fresh.width)),y:Math.min(fresh.height-1,Math.round(y*fresh.height))});
   await this.call('POST',this.route('/actions'),{actions:[{type:'pointer',id:'vilox-touch',parameters:{pointerType:'touch'},actions:[
    {type:'pointerMove',duration:0,origin:'viewport',...point(action.fromX,action.fromY)},
    {type:'pointerDown',button:0},
    {type:'pointerMove',duration:action.durationMs,origin:'viewport',...point(action.toX,action.toY)},
    ...(scrolling?[{type:'pause',duration:150}]:[]),
    {type:'pointerUp',button:0},
   ]}]});
  }
  else if(action.type==='type'){const fields=fresh.elements.filter(element=>canFillIos(element)&&element.focused===true&&!element.password&&element.textAvailable!==false&&element.enabled!==false);if(fields.length!==1)throw new ActionRejectedError('Typing requires one readable focused iOS field');const target=fields[0]!,expected=target.text+action.text;if(expected.length>10000)throw new ActionRejectedError('Combined input exceeds 10000 characters');const binding=this.bindInput(target,fresh),uuid=(await this.findInput(binding,target)).uuid;await this.call('POST',this.route(`/element/${uuid}/value`),{text:action.text,frequency:IOS_TEXT_INPUT_FREQUENCY});await this.afterInput(()=>this.confirm(binding,expected));}
  else if(action.type==='open_url'){await this.call('POST',this.route('/url'),{url:action.url,bundleId:obs.appId});}
  else if(action.type==='tap_point'){if(!obs.screenshot||!fresh.screenshot||!(action.region?sameImageRegion(Buffer.from(obs.screenshot,'base64'),Buffer.from(fresh.screenshot,'base64'),action.region):sameTargetRegion(Buffer.from(obs.screenshot,'base64'),Buffer.from(fresh.screenshot,'base64'),action.x,action.y)))throw new ActionRejectedError('Pixel target changed');await this.call('POST',this.route('/wda/tap'),{x:Math.min(fresh.width-1,action.x*fresh.width),y:Math.min(fresh.height-1,action.y*fresh.height)});}
  else throw new ActionRejectedError('Unsupported iOS action');
 }
 async reconnect(appId:string){if(!this.transport||!this.session)throw Error('iOS runner unavailable; open a new session');await this.transport!.call('GET','/status');this.appId=appId;}
 async close(){
  const errors:unknown[]=[];try{await this.frameSources.close();}catch(error){errors.push(error);}
  try{await this.webviews.close();}catch(error){errors.push(error);}
  if(!this.transport){if(this.ownership){let recorded:unknown;try{recorded=await this.ownership.store.get('native-drivers',this.ownership.sessionId);}catch(error:any){if(error.code!=='ENOENT')errors.push(error);}if(recorded&&!iosWdaClosureConfirmed(recorded,this.device.kind))errors.push(new Error('WDA startup resource cleanup is unconfirmed; ownership retained'));}}
  else try{await this.transport.close();this.transport=undefined;this.session='';}catch(error){errors.push(error);}
  if(errors.length===1)throw errors[0];if(errors.length>1)throw new AggregateError(errors,'iOS driver cleanup failed');
 }
 createRecording(sink:CaptureSink,runId:string){return new FrameRecording(sink,runId,()=>this.openFrameSource(),this.ownership);}
}
