import {ActionRejectedError} from './errors.js';
import {roleFor} from './roles.js';
import {randomUUID} from 'node:crypto';
import {createConnection} from 'node:net';
import type {Element} from './contracts.js';

interface Transport {adb(args:string[],timeout?:number):Promise<Buffer>;shell(args:string[],timeout?:number):Promise<Buffer>}
export interface TreeSnapshot {unlocked?:boolean;visibilityModel?:'per-node'|'ancestor-clipped';collectorTimings?:Record<string,number>;treeComplete?:boolean;treeScope?:string;raw:string;format:'xml'|'json';source:string;elements?:Element[];warnings:string[];deviceState?:{appId:string;width:number;height:number;rotation:number;snapshotId:string;capturedAtMs:number}}
function bounds(value:any):Element['bounds']|undefined{
 let v:any=value;
 if(typeof v==='string')v=v.match(/-?\d+/g)?.map(Number);
 else if(v&&typeof v==='object'&&!Array.isArray(v))v='right'in v?[v.left,v.top,v.right,v.bottom]:[v.x,v.y,v.x+v.width,v.y+v.height];
 return Array.isArray(v)&&v.length===4&&v.every(Number.isFinite)&&v[2]>v[0]&&v[3]>v[1]?v as Element['bounds']:undefined;
}
export function normalizeTree(input:any):Element[]{
 const result:Element[]=[];
 const flag=(v:unknown):boolean|undefined=>v===true||v==='true'?true:v===false||v==='false'?false:undefined;
 const visit=(node:any,parentId?:string,windowType?:number,windowId?:number,windowLayer?:number)=>{
  if(Array.isArray(node)){node.forEach(n=>visit(n,parentId,windowType,windowId,windowLayer));return;}
  if(!node||typeof node!=='object')return;
  windowType=node.windowType??windowType;windowId=node.windowId??node.window_id??windowId;windowLayer=node.window_layer??windowLayer;
  const b=bounds(node.bounds??node.boundsInScreen??node.rect);
  let nodeId=parentId;
  if(b){nodeId=String(result.length);result.push({windowId,windowLayer,stateDescription:node.state_description,hint:node.hint,errorText:node.error,paneTitle:node.pane_title,heading:flag(node.is_heading),rawBounds:bounds(node.rawBounds),drawingOrder:Number.isInteger(node.drawingOrder??node['drawing-order'])?(node.drawingOrder??node['drawing-order']):undefined,windowType,password:flag(node.password),role:roleFor(String(node.className??node.class??'')),nativeId:node.nodeId,parentId,id:nodeId,enabled:flag(node.enabled??node.isEnabled),visible:flag(node.visible??node.isVisibleToUser??node['visible-to-user']),selected:flag(node.selected),checked:flag(node.checked),focused:flag(node.focused),editable:flag(node.editable),packageName:String(node.package??node.packageName??''),scrollable:flag(node.scrollable??node.isScrollable),text:String(node.text??''),description:String(node.contentDescription??node['content-desc']??''),resourceId:String(node.resourceId??node['resource-id']??''),className:String(node.className??node.class??''),clickable:flag(node.clickable??node.isClickable)===true,bounds:b});}
  if(node.children)visit(node.children,nodeId,windowType,windowId,windowLayer);
 };
 visit(input);return result;
}
export function portalTree(text:string):any{
 for(const line of text.split('\n')){
  const raw=line.includes('result=')?line.slice(line.indexOf('result=')+7).trim():line.trim();
  try{const envelope=JSON.parse(raw);let data=envelope.data??(envelope.status==='success'?envelope.result:undefined)??envelope;if(typeof data==='string')data=JSON.parse(data);if(envelope.degraded===true||data?.degraded===true)throw new Error('Portal returned a stale degraded snapshot');if(Array.isArray(data.a11y_tree)||data.a11y_tree&&typeof data.a11y_tree==='object')return data.a11y_tree;}catch{}
 }
 throw new Error('Portal response has no valid accessibility tree');
}
export function validateMtestSnapshot(value:any,requestId:string){
 if(value?.ok===false&&value?.requestId===requestId&&['READ_TIMEOUT','READ_BUSY','NO_ACTIVE_WINDOW','STALE_ACTIVE_ROOT','WINDOW_CHANGED','READ_FAILED','RESPONSE_TOO_LARGE','DEVICE_LOCKED','CACHE_CLEAR_FAILED','DISPLAY_CHANGED'].includes(value.error))throw new Error('MTest helper: '+value.error);
 if(!value||value.ok!==true||value.protocol!==1||value.requestId!==requestId||value.degraded===true||!Array.isArray(value.hierarchy)||typeof value.appId!=='string'||!value.appId||typeof value.snapshotId!=='string'||!value.snapshotId||!Number.isFinite(value.capturedAtMs)||!Number.isFinite(value.captureStartedElapsedMs)||!Number.isFinite(value.captureFinishedElapsedMs)||value.captureFinishedElapsedMs<value.captureStartedElapsedMs||value.captureFinishedElapsedMs-value.captureStartedElapsedMs>1500)throw new Error('MTest helper did not return a fresh matching snapshot');
 if(!Number.isInteger(value.activeWindowId)||!value.hierarchy.some((root:any)=>root?.windowId===value.activeWindowId&&root?.package===value.appId))throw new Error('MTest helper tree does not cover the current active App');
 if(value.treeComplete===true&&(value.truncated===true||value.incomplete===true))throw new Error('Contradictory helper completeness');
 if(value.collector==='artemis'&&(value.collectorRevision<7||value.unlocked!==true||value.visibilityModel!=='ancestor-clipped'||value.treeScope!=='visible-interactive-windows'))throw new Error('Unsupported ARTEMIS helper contract');
 const screen=value.screen;
 if(!screen||!Number.isInteger(screen.width)||!Number.isInteger(screen.height)||screen.width<=0||screen.height<=0||screen.width>20000||screen.height>20000||![0,1,2,3].includes(screen.rotation))throw new Error('Invalid MTest display state');
 return value;
}
export class AndroidTreeReader{
 private actionsAvailable=false;private mtestEnabled=false;private forwardSocket?:string;private streamUnavailable=false;private packages?:Set<string>;private uri?:string;private goblinEnabled=false;private forward?:string;
 constructor(private transport:Transport,private serial:string,private externalCollectors=false,private backend:'helper'|'legacy-system'='helper'){}
 private async discover(){
  if(this.packages)return;
  this.packages=new Set((await this.transport.shell(['pm','list','packages'])).toString().split('\n').map(s=>s.replace(/^package:/,'').trim()));
  if(this.packages.has('dev.mtest.helper')||this.externalCollectors&&this.packages.has('com.bilibili.goblinx')){
   const enabled=(await this.transport.shell(['settings','get','secure','enabled_accessibility_services'])).toString();
   this.mtestEnabled=enabled.includes('dev.mtest.helper/.TreeService')||enabled.includes('dev.mtest.helper/dev.mtest.helper.TreeService');
   this.goblinEnabled=enabled.includes('com.bilibili.goblinx/.ViewTreeAccessibilityService')||enabled.includes('com.bilibili.goblinx/com.bilibili.goblinx.ViewTreeAccessibilityService');
  }
 }
 private async exchange(socketName:string,request:string){
  if(this.forward&&this.forwardSocket!==socketName)await this.close();
  if(!this.forward){const port=(await this.transport.adb(['forward','tcp:0','localabstract:'+socketName])).toString().trim();if(!/^\d+$/.test(port)||+port<1||+port>65535)throw new Error('Invalid helper forward port');this.forward='tcp:'+port;this.forwardSocket=socketName;}
  const response=await new Promise<string>((resolve,reject)=>{
   const socket=createConnection({host:'127.0.0.1',port:Number(this.forward!.slice(4))});socket.setEncoding('utf8');let text='',done=false;
   const finish=(error?:Error)=>{if(done)return;done=true;socket.destroy();error?reject(error):resolve(text.split('\n')[0]!)};
   socket.setTimeout(6500,()=>finish(new Error('Helper response timeout')));socket.on('error',e=>finish(e));socket.on('connect',()=>socket.write(request+'\n'));socket.on('data',b=>{text+=b.toString();if(Buffer.byteLength(text)>8*1024*1024)finish(new Error('Helper tree too large'));else if(text.includes('\n'))finish();});socket.on('end',()=>finish(new Error('Incomplete helper response')));
  });
  return JSON.parse(response);
 }
 private async mtest(){
  const requestId=randomUUID();const envelope=await this.exchange('mtest_a11y_v1',JSON.stringify({protocol:1,requestId,command:'snapshot'}));
  const result=validateMtestSnapshot(envelope,requestId);this.actionsAvailable=result.actionsAvailable===true;return result;
 }
 async health(){
  const requestId=randomUUID();
  const value=await this.exchange('mtest_a11y_v1',JSON.stringify({protocol:1,requestId,command:'health'}));
  if(value.protocol!==1||value.requestId!==requestId||value.ok!==true||value.connected!==true||typeof value.busy!=='boolean'||typeof value.instance!=='string'||!Number.isInteger(value.collectorRevision))throw new Error('MTest helper health unavailable');
  const collectorTimings:Record<string,number>={};
  for(const key of ['rootMs','traversalMs','validationMs']){const ms=value.collectorTimings?.[key];if(Number.isFinite(ms)&&ms>=0)collectorTimings[key]=ms;}
  return {collectorRevision:value.collectorRevision as number,instance:value.instance as string,busy:value.busy as boolean,phase:String(value.phase),operationAgeMs:Number(value.operationAgeMs),lastFailurePhase:String(value.lastFailurePhase??''),lastOperationDurationMs:Number(value.lastOperationDurationMs??0),collectorTimings};
 }
 async action(payload:Record<string,unknown>){
  if(!this.actionsAvailable)return false;
  const requestId=randomUUID();
  const value=await this.exchange('mtest_a11y_v1',JSON.stringify({protocol:1,requestId,command:'action',...payload}));
  if(value.requestId!==requestId||value.protocol!==1)throw new Error('Helper action outcome unavailable: mismatched response');
  if(value.actionStatus==='rejected'&&value.dispatched===false)throw new ActionRejectedError('Helper rejected gesture before dispatch');
  if(value.ok!==true||value.actionStatus&&value.actionStatus!=='completed')throw new Error('Helper action outcome '+String(value.actionStatus??value.error??'unknown')+'; never replay automatically');
  return true;
 }
 private async goblin(){
  const envelope=await this.exchange('goblinx_a11y','');if(envelope.error||typeof envelope.json!=='string')throw new Error('Helper returned no tree');
  const tree=JSON.parse(envelope.json);if(!Array.isArray(tree.hierarchy))throw new Error('Helper hierarchy unavailable');return tree;
 }
 async read():Promise<TreeSnapshot>{
  this.actionsAvailable=false;
  const warnings:string[]=[];
  try{await this.discover();}catch(error){if(this.backend==='helper')throw error;warnings.push('辅助服务探测失败，使用显式指定的旧系统取树');}
  if(!this.mtestEnabled&&!this.externalCollectors&&this.backend==='helper')throw new Error('MTest Helper unavailable: install and enable accessibility; no automatic backend switch');
  if(this.mtestEnabled){
   try{
    let tree:any;
    try{tree=await this.mtest();}
    catch(error){
     // A new observation is safe after a completed read timed out during a UI
     // transition. Never retry actions, and never queue behind a wedged reader.
     if(!(error instanceof Error)||!/MTest helper: (READ_TIMEOUT|WINDOW_CHANGED|NO_ACTIVE_WINDOW)$/.test(error.message))throw error;
     const health=await this.health();if(health.busy)throw error;
     warnings.push('界面变化期间首次取树未完成；助手空闲后重新采集一次，未重放操作');
     tree=await this.mtest();
    }
    return{unlocked:tree.unlocked===true,visibilityModel:tree.visibilityModel,collectorTimings:tree.collectorTimings,treeComplete:tree.treeComplete===true,treeScope:tree.treeScope??'unknown',raw:JSON.stringify(tree),format:'json',source:tree.collector==='artemis'?'artemis-helper':'mtest-helper',elements:normalizeTree(tree.hierarchy.map((root:any)=>({...root,windowType:tree.windows?.find((w:any)=>w.id===root.windowId)?.type}))),deviceState:{appId:tree.appId,width:tree.screen.width,height:tree.screen.height,rotation:tree.screen.rotation,snapshotId:tree.snapshotId,capturedAtMs:tree.capturedAtMs},warnings};
   }catch(e){
    if(e instanceof Error&&/READ_BUSY|READ_TIMEOUT|Helper response timeout/.test(e.message))throw new Error('MTest 助手取树未完成；本次不叠加系统慢速取树，请检查助手健康状态：'+e.message);
    if(this.backend==='helper')throw e;
    warnings.push('MTest 助手未返回有效新快照，显式旧系统模式取树：'+(e instanceof Error?e.message:'unknown'));await this.close();
   }
  }
  if(this.externalCollectors&&this.goblinEnabled){try{const tree=await this.goblin();return{raw:JSON.stringify(tree),format:'json',source:'goblin-a11y',elements:normalizeTree(tree.hierarchy),warnings};}catch{warnings.push('已启用的 Goblin 无障碍通道不可用，降级取树');this.goblinEnabled=false;await this.close();}}
  const uris=this.externalCollectors?(this.uri?[this.uri]:['com.mobilerun.portal','com.droidrun.portal'].filter(p=>this.packages?.has(p)).flatMap(p=>['state_full','state'].map(s=>`content://${p}/${s}`))):[];
  for(const uri of uris){try{const raw=(await this.transport.shell(['content','query','--uri',uri],2500)).toString();const tree=portalTree(raw);this.uri=uri;return{raw:JSON.stringify(tree),format:'json',source:'portal',elements:normalizeTree(tree),warnings};}catch{warnings.push('Portal '+uri.split('/').at(-1)+' 不可用');}}
  if(!this.streamUnavailable){try{const raw=(await this.transport.shell(['uiautomator','dump','--compressed','/dev/tty'],6000)).toString();const start=raw.indexOf('<?xml'),end=raw.lastIndexOf('</hierarchy>');if(start<0||end<start){if(/dumped to:.*\/dev\/tty/.test(raw))this.streamUnavailable=true;throw new Error('No XML');}return{raw:raw.slice(start,end+'</hierarchy>'.length),format:'xml',source:'uiautomator-stream',warnings};}catch(e){if(!this.streamUnavailable)throw new Error([...warnings,'系统取树失败，本次不重复启动第二次取树：'+(e instanceof Error?e.message:String(e))].join('；'));warnings.push('系统流式取树不可用，使用文件取树');}}else warnings.push('当前会话已确认不返回流式 XML，直接使用文件取树');
  const file=`/sdcard/mtest-ui-${process.pid}.xml`;
  try{await this.transport.shell(['uiautomator','dump','--compressed',file],6000);const raw=(await this.transport.adb(['exec-out','cat',file])).toString();if(!raw.includes('<hierarchy'))throw new Error('UI hierarchy unavailable');return{raw,format:'xml',source:'uiautomator-file',warnings};}
  catch(e){throw new Error([...warnings,e instanceof Error?e.message:'UI hierarchy unavailable'].join('；'));}
  finally{await this.transport.shell(['rm','-f',file]).catch(()=>{});}
 }
 async close(){
  if(!this.forward)return;
  const port=this.forward;
  const entries=(await this.transport.adb(['forward','--list'])).toString().split('\n').map(l=>l.trim().split(/\s+/));
  if(entries.some(p=>p[0]===this.serial&&p[1]===port&&p[2]==='localabstract:'+this.forwardSocket))await this.transport.adb(['forward','--remove',port]);this.forward=undefined;this.forwardSocket=undefined;
 }
}
