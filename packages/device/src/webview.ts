import {DOM_ACCESSIBILITY_SOURCE} from './generated/dom-accessibility-source.js';
import {WebViewSelector,resolveWebViewSelector} from './webview-selector.js';
import {ActionRejectedError} from './errors.js';
import {AndroidForwardOwnershipError} from './android-forwards.js';
import {z} from 'zod';
import type {Buffer} from 'node:buffer';
const rootSteps=z.array(z.discriminatedUnion('kind',[z.object({kind:z.literal('shadow'),selector:z.string().min(1).max(1000)}).strict(),z.object({kind:z.literal('frame'),selector:z.string().min(1).max(1000),expectedUrl:z.string().url()}).strict()])).max(8);
const rootPath=rootSteps.optional(),binding={expectedDocumentId:z.string().min(1).optional(),expectedContextId:z.string().min(1).optional(),timeoutMs:z.number().int().min(1).max(30000).optional()};
export const WebViewAction=z.discriminatedUnion('type',[
 z.object({type:z.literal('list')}).strict(),
 z.object({type:z.literal('inspect'),...binding,selector:WebViewSelector.optional(),rootPath,targetId:z.string().min(1),expectedUrl:z.string().url()}).strict(),
 z.object({type:z.literal('click'),...binding,rootPath,targetId:z.string().min(1),selector:WebViewSelector,expectedUrl:z.string().url()}).strict(),
 z.object({type:z.literal('fill'),...binding,rootPath,targetId:z.string().min(1),selector:WebViewSelector,expectedUrl:z.string().url(),text:z.string().max(4000)}).strict(),
]);
export type WebViewAction=z.infer<typeof WebViewAction>;
export const WebViewTargets=z.object({targets:z.array(z.object({id:z.string().min(1),title:z.string(),url:z.string().url()}).strict()),reason:z.string().optional()}).strict();
export const webViewElementQuery='input,button,a,[role],textarea,select,h1,h2,h3,p,iframe';
export const WebViewInspection=z.object({documentId:z.string().min(1),contextId:z.string().min(1),scope:z.enum(['main-document','selected-root']),rootPath:rootSteps,url:z.string().url(),contextUrl:z.string().url(),title:z.string(),elementQuery:z.string().min(1).max(16384),totalElements:z.number().int().nonnegative(),complete:z.boolean(),elements:z.array(z.object({
 tag:z.string().min(1),id:z.string(),role:z.string().nullable(),text:z.string(),textComplete:z.boolean(),valueAvailable:z.boolean(),receivesEvents:z.boolean(),value:z.string().optional(),enabled:z.boolean(),readOnly:z.boolean().optional(),editable:z.boolean(),checked:z.boolean().optional(),focused:z.boolean(),visible:z.boolean(),
 bounds:z.object({x:z.number().finite(),y:z.number().finite(),width:z.number().finite(),height:z.number().finite(),top:z.number().finite(),right:z.number().finite(),bottom:z.number().finite(),left:z.number().finite()}).strict(),
}).strict()).max(1000)}).strict().refine(value=>value.elements.length===Math.min(value.totalElements,1000)&&value.complete===(value.totalElements<=1000),'WebView inventory completeness does not match its count');
export const WebViewMutation=z.object({dispatched:z.literal(true),value:z.string().optional()}).strict();
export const WebViewResult=z.union([WebViewTargets,WebViewInspection,WebViewMutation]);
export type WebViewResult=z.infer<typeof WebViewResult>;
export type WebViewResultFor<A extends WebViewAction>=A extends{type:'list'}?z.infer<typeof WebViewTargets>:A extends{type:'inspect'}?z.infer<typeof WebViewInspection>:A extends{type:'fill'}?z.infer<typeof WebViewMutation>&{value:string}:z.infer<typeof WebViewMutation>;
export function parseWebViewResult(action:WebViewAction,value:unknown):WebViewResult{
 const schema=action.type==='list'?WebViewTargets:action.type==='inspect'?WebViewInspection:WebViewMutation;
 const result=schema.parse(value);
 if(action.type==='fill'&&(!('value'in result)||result.value!==action.text))throw new Error('WebView fill value was not confirmed');
 if(action.type==='inspect'&&'rootPath'in result){
  if(result.elementQuery!==(typeof action.selector==='object'?JSON.stringify(action.selector):action.selector??webViewElementQuery)||action.expectedDocumentId&&result.documentId!==action.expectedDocumentId||action.expectedContextId&&result.contextId!==action.expectedContextId)throw new Error('WebView query or document identity was not confirmed');
  const path=action.rootPath??[],frame=[...path].reverse().find(step=>step.kind==='frame');
  if(result.url!==action.expectedUrl||result.scope!==(path.length?'selected-root':'main-document')||JSON.stringify(result.rootPath)!==JSON.stringify(path)||result.contextUrl!==(frame?.expectedUrl??result.url))throw new Error('WebView inspection root or URL was not confirmed');
 }
 return result;
}
interface Transport {adb(args:string[]):Promise<Buffer>;shell(args:string[]):Promise<Buffer>}
interface Target {id:string;title:string;url:string;socket:string;port:number;path:string}
export interface RendererDeadline {timeOrigin:number;expiresAt:number}
export async function evaluateCdpWebView(port:number,path:string,expression:(deadline:RendererDeadline|undefined,documentId:string)=>string,mutation:boolean,expectedDocumentId?:string,timeoutMs=8000){
 const expiresAt=performance.now()+Math.min(timeoutMs,8000),socket=new WebSocket(`ws://127.0.0.1:${port}${path}`);
 let nextId=0,dispatched=false;
 const pending=new Map<number,{resolve:(result:any)=>void;reject:(error:Error)=>void}>(),contexts=new Map<number,any>();
 const failure=(message:string)=>dispatched?new Error(message+'; mutation outcome unknown'):new ActionRejectedError(message+'; no mutation dispatched');
 const fail=(error:Error)=>{for(const waiter of pending.values())waiter.reject(error);pending.clear();};
 let rejectOpen!:(error:Error)=>void;
 const opened=new Promise<void>((resolve,reject)=>{rejectOpen=reject;socket.addEventListener('open',()=>resolve());});
 const abort=(message:string)=>{const error=failure(message);rejectOpen(error);fail(error);};
 const timer=setTimeout(()=>{abort('WebView response timed out');socket.close();},Math.max(1,expiresAt-performance.now()));
 socket.addEventListener('error',()=>abort('WebView connection failed'));
 socket.addEventListener('close',()=>abort('WebView disconnected'));
 socket.addEventListener('message',event=>{
  try{
   const value=JSON.parse(String(event.data));
   if(value.method==='Runtime.executionContextCreated'){const context=value.params?.context;if(context)contexts.set(context.id,context);}
   if(value.method==='Runtime.executionContextDestroyed')contexts.delete(value.params?.executionContextId);
   if(value.method==='Runtime.executionContextsCleared')contexts.clear();
   const waiter=pending.get(value.id);if(!waiter)return;pending.delete(value.id);
   if(value.error)waiter.reject(failure('WebView protocol request failed'));else waiter.resolve(value.result);
  }catch{abort('Invalid WebView response');}
 });
 const request=(method:string,params:unknown={},mutating=false)=>new Promise<any>((resolve,reject)=>{
  if(performance.now()>=expiresAt||socket.readyState!==WebSocket.OPEN){reject(failure('WebView request expired or disconnected'));return;}
  const id=++nextId;pending.set(id,{resolve,reject});
  try{const message=JSON.stringify({id,method,params});if(mutating)dispatched=true;socket.send(message);}catch{pending.delete(id);reject(failure('WebView request could not be sent'));}
 });
 try{
  await opened;
  const tree=await request('Page.getFrameTree');await request('Runtime.enable');
  const frameId=tree?.frameTree?.frame?.id;
  const main=[...contexts.values()].filter(context=>context.auxData?.frameId===frameId&&context.auxData?.isDefault===true);
  if(!frameId||main.length!==1||typeof main[0]?.uniqueId!=='string'||!main[0].uniqueId)throw new ActionRejectedError('WebView main-document context unavailable; no mutation dispatched');
  if(expectedDocumentId&&main[0].uniqueId!==expectedDocumentId)throw new ActionRejectedError('WebView document changed; no mutation dispatched');
  // A system-unique context cannot silently resolve to a replacement document after navigation.
  const params={uniqueContextId:main[0].uniqueId,returnByValue:true,awaitPromise:true,allowUnsafeEvalBlockedByCSP:false};
  let deadline:RendererDeadline|undefined;
  if(mutation){
   const sample=await request('Runtime.evaluate',{...params,expression:'({timeOrigin:performance.timeOrigin,now:performance.now()})'});
   const clock=sample?.result?.value,remaining=expiresAt-performance.now();
   if(sample?.exceptionDetails||!Number.isFinite(clock?.timeOrigin)||!Number.isFinite(clock?.now)||remaining<=0)throw new ActionRejectedError('WebView renderer clock unavailable or request expired; no mutation dispatched');
   // The sampled renderer clock precedes receipt, so this deadline conservatively shortens the host budget.
   deadline={timeOrigin:clock.timeOrigin,expiresAt:clock.now+remaining};
  }
  const source=expression(deadline,main[0].uniqueId);
  // Set uncertainty only at the actual mutation-command send boundary.
  if(performance.now()>=expiresAt||socket.readyState!==WebSocket.OPEN)throw new ActionRejectedError('WebView request expired or disconnected; no mutation dispatched');
  const result=await request('Runtime.evaluate',{...params,expression:source},mutation);
  if(result?.exceptionDetails){
   const description=String(result.exceptionDetails?.exception?.description??'');
   const reason=['Page changed','Target missing or ambiguous','Target not actionable','Target changed','Not editable','Root missing or ambiguous','Frame unavailable or URL changed','Shadow root unavailable','Target covered','Request expired','Document changed'].find(message=>description.startsWith('Error: '+message));
   throw reason?new ActionRejectedError('WebView rejected: '+reason):failure('WebView evaluation failed: '+description.slice(0,2000));
  }
  return result?.result?.value;
 }finally{clearTimeout(timer);socket.close();}
}

export function webViewExpression(action:Exclude<WebViewAction,{type:'list'}>,deadline:RendererDeadline|undefined,documentId:string,documentIdentityExpression?:string){
  const config=JSON.stringify(action);
  return `(async()=>{const accessibility=(()=>{${DOM_ACCESSIBILITY_SOURCE};return viloxAccessibility})();const a=${config},deadline=${JSON.stringify(deadline??null)};const timely=()=>{if(${documentIdentityExpression?`(${documentIdentityExpression})!==${JSON.stringify(documentId)}`:'false'})throw Error('Document changed');if(deadline&&(performance.timeOrigin!==deadline.timeOrigin||!Number.isFinite(performance.now())||performance.now()>=deadline.expiresAt))throw Error('Request expired')};timely();if(a.expectedUrl&&location.href!==a.expectedUrl)throw Error('Page changed');let roots=[];const resolveRoot=()=>{roots=[];let root=document;for(const step of a.rootPath||[]){const matches=[...root.querySelectorAll(step.selector)];if(matches.length!==1)throw Error('Root missing or ambiguous');const host=matches[0];roots.push({host,parent:root,kind:step.kind});if(step.kind==='shadow'){if(!host.shadowRoot)throw Error('Shadow root unavailable');root=host.shadowRoot;}else{if(!host.contentDocument||host.contentDocument.URL!==step.expectedUrl)throw Error('Frame unavailable or URL changed');root=host.contentDocument;}}return root};const root=resolveRoot(),query=selector=>(${resolveWebViewSelector.toString()})(root,selector,accessibility),contextId=JSON.stringify([${JSON.stringify(documentId)},...(a.rootPath||[]).map((step,i)=>step.kind==='frame'?[step.selector,roots[i].host.contentWindow.performance.timeOrigin]:[step.selector,'shadow'])]);if(a.expectedContextId&&a.expectedContextId!==contextId)throw Error('Document changed');const visible=e=>{const r=e.getBoundingClientRect(),w=e.ownerDocument.defaultView;if(!(r.width>0&&r.height>0)||r.right<=0||r.bottom<=0||r.left>=w.innerWidth||r.top>=w.innerHeight)return false;for(let node=e;node;node=node.parentElement||node.getRootNode().host){const s=node.ownerDocument.defaultView.getComputedStyle(node);if(s.visibility==='hidden'||s.display==='none'||!(Number(s.opacity)>0))return false;}return true};const enabled=e=>{if(e.matches(':disabled'))return false;for(let node=e;node;node=node.parentElement||node.getRootNode().host)if(node.inert||node.getAttribute('aria-disabled')==='true')return false;return true};const editable=e=>e instanceof e.ownerDocument.defaultView.HTMLTextAreaElement||e instanceof e.ownerDocument.defaultView.HTMLInputElement&&!['button','checkbox','color','file','hidden','image','password','radio','range','reset','submit'].includes(e.type);if(a.type==='inspect'){const all=query(a.selector||${JSON.stringify(webViewElementQuery)});return{documentId:${JSON.stringify(documentId)},contextId,scope:a.rootPath?.length?'selected-root':'main-document',rootPath:a.rootPath??[],url:location.href,contextUrl:(root.ownerDocument||root).URL,title:document.title,elementQuery:typeof a.selector==='object'?JSON.stringify(a.selector):a.selector||${JSON.stringify(webViewElementQuery)},totalElements:all.length,complete:all.length<=1000,elements:all.slice(0,1000).map(e=>({tag:e.tagName,id:e.id,role:e.getAttribute('role'),text:(e.innerText||e.textContent||'').slice(0,4000),textComplete:(e.innerText||e.textContent||'').length<=4000,valueAvailable:!['password','hidden'].includes(e.type),receivesEvents:(()=>{const r=e.getBoundingClientRect(),hit=(root.elementFromPoint?root:e.ownerDocument).elementFromPoint((r.left+r.right)/2,(r.top+r.bottom)/2);return !!hit&&(hit===e||e.contains(hit))})(),...(['password','hidden'].includes(e.type)?{value:''}:typeof e.value==='string'?{value:e.value}:{}),enabled:enabled(e),...(editable(e)?{readOnly:e.readOnly}:{}),editable:editable(e)&&enabled(e)&&!e.readOnly,...(['checkbox','radio'].includes(e.type)?{checked:e.checked}:['true','false'].includes(e.getAttribute('aria-checked'))?{checked:e.getAttribute('aria-checked')==='true'}:{}),focused:root.activeElement===e&&e.ownerDocument.visibilityState==='visible',visible:visible(e)&&roots.every(step=>visible(step.host)),bounds:e.getBoundingClientRect().toJSON()}))}}const matches=query(a.selector);if(matches.length!==1)throw Error('Target missing or ambiguous');const e=matches[0];if(e.ownerDocument.visibilityState!=='visible'||!visible(e)||roots.some(step=>!visible(step.host))||!enabled(e)||e.type==='password'||(a.type==='fill'&&e.readOnly))throw Error('Target not actionable');const r=e.getBoundingClientRect();await new Promise(requestAnimationFrame);timely();const q=e.getBoundingClientRect();if(resolveRoot()!==root||!e.isConnected||query(a.selector).length!==1||query(a.selector)[0]!==e||!visible(e)||roots.some(step=>!visible(step.host))||!enabled(e)||(a.type==='fill'&&e.readOnly)||r.x!==q.x||r.y!==q.y||r.width!==q.width||r.height!==q.height||location.href!==a.expectedUrl)throw Error('Target changed');const owner=e.ownerDocument;const cx=(q.left+q.right)/2,cy=(q.top+q.bottom)/2;const hit=(root.elementFromPoint?root:owner).elementFromPoint(cx,cy);if(!hit||!(hit===e||e.contains(hit)))throw Error('Target covered');let px=cx,py=cy;for(const step of [...roots].reverse()){if(step.kind==='frame'){const b=step.host.getBoundingClientRect();if(!step.host.offsetWidth||!step.host.offsetHeight)throw Error('Target covered');for(let node=step.host;node;node=node.parentElement){if(node.ownerDocument.defaultView.getComputedStyle(node).transform!=='none')throw Error('Target covered');}px=b.left+(px+step.host.clientLeft)*b.width/step.host.offsetWidth;py=b.top+(py+step.host.clientTop)*b.height/step.host.offsetHeight;}const top=step.parent.elementFromPoint(px,py);if(top!==step.host)throw Error('Target covered');}if(a.type==='click'){timely();try{e.click();return{dispatched:true}}catch(error){throw Error('Mutation outcome unknown: '+String(error))}}if(!editable(e))throw Error('Not editable');const current=focused=>{if(resolveRoot()!==root||!e.isConnected||query(a.selector).length!==1||query(a.selector)[0]!==e||location.href!==a.expectedUrl)throw Error('Target changed after dispatch');if(focused&&(!visible(e)||roots.some(step=>!visible(step.host))||!enabled(e)||e.readOnly||!editable(e)||root.activeElement!==e||owner.visibilityState!=='visible'))throw Error('Input state changed after focus')};timely();try{e.focus();current(true);timely();const setter=Object.getOwnPropertyDescriptor(e instanceof owner.defaultView.HTMLInputElement?owner.defaultView.HTMLInputElement.prototype:owner.defaultView.HTMLTextAreaElement.prototype,'value').set;timely();setter.call(e,a.text);current(false);timely();e.dispatchEvent(new owner.defaultView.Event('input',{bubbles:true}));current(false);timely();e.dispatchEvent(new owner.defaultView.Event('change',{bubbles:true}));current(false);if(!editable(e)||e.value!==a.text)throw Error('Value not confirmed');return{dispatched:true,value:e.value}}catch(error){throw Error('Mutation outcome unknown: '+String(error))}})()`;
}

/** Debuggable WebViews only. No app injection, no implicit first-target selection. */
export class AndroidWebViews{
 private targets=new Map<string,Target>();private forwards=new Map<string,number>();
 constructor(private transport:Transport,private serial:string){}
 async list(appId:string){
  if(!/^[A-Za-z0-9_.]+$/.test(appId))throw new Error('Invalid app');
  const pids=new Set((await this.transport.shell(['pidof',appId])).toString().trim().split(/\s+/).filter(x=>/^\d+$/.test(x)));
  // Validate isolated App subprocess names against the OS process table. Do not match loose package substrings.
  const table=(await this.transport.shell(['ps','-A','-o','PID,UID,NAME'])).toString();
  const processes=table.split('\n').flatMap(line=>{const m=/^\s*(\d+)\s+(\S+)\s+(\S+)\s*$/.exec(line);return m?[{pid:m[1]!,uid:m[2]!,name:m[3]!}]:[]});
  const ownedUids=new Set(processes.filter(p=>pids.has(p.pid)&&p.name===appId).map(p=>p.uid));
  for(const p of processes)if(ownedUids.has(p.uid)&&p.name.startsWith(appId+':'))pids.add(p.pid);
  const sockets=(await this.transport.shell(['cat','/proc/net/unix'])).toString().split('\n').flatMap(line=>{const match=/@(webview_devtools_remote_(\d+))\s*$/.exec(line);return match&&pids.has(match[2]!)?[match[1]!]:[]});
  this.targets.clear();
  for(const name of [...new Set(sockets)]){
   let port=this.forwards.get(name);if(!port){port=Number((await this.transport.adb(['forward','tcp:0','localabstract:'+name])).toString().trim());if(!Number.isInteger(port)||port<1||port>65535)throw new Error('Invalid WebView forwarding port');this.forwards.set(name,port);}
   const response=await fetch(`http://127.0.0.1:${port}/json/list`,{signal:AbortSignal.timeout(3000)});if(!response.ok)throw new Error('WebView discovery failed');
   const list=await response.json() as any[];
   for(const entry of list){if(entry.type!=='page'||!entry.webSocketDebuggerUrl)continue;const remote=new URL(entry.webSocketDebuggerUrl);if(!remote.pathname.startsWith('/devtools/page/'))continue;const id=name+':'+entry.id;this.targets.set(id,{id,title:String(entry.title??''),url:String(entry.url??''),socket:name,port,path:remote.pathname});}
  }
  return[...this.targets.values()].map(({id,title,url})=>({id,title,url}));
 }
 async execute(appId:string,input:WebViewAction){
  const action=WebViewAction.parse(input),deadline=performance.now()+(action.type==='list'?8000:action.timeoutMs??8000);let list:Awaited<ReturnType<AndroidWebViews['list']>>;
  try{list=await this.list(appId);}catch(error){if(error instanceof AndroidForwardOwnershipError)throw error;throw new ActionRejectedError('WebView target discovery failed; no mutation dispatched');}
  if(action.type==='list')return parseWebViewResult(action,{targets:list,reason:list.length?undefined:'当前 App 未暴露可调试 WebView；未注入或更改 App'});
  const target=this.targets.get(action.targetId);if(!target)throw new ActionRejectedError('WebView target changed or does not belong to this App; no mutation dispatched');
  const expression=(rendererDeadline:RendererDeadline|undefined,documentId:string)=>webViewExpression(action,rendererDeadline,documentId);
  const remaining=deadline-performance.now();if(remaining<=0)throw new ActionRejectedError('WebView discovery exceeded its deadline; no mutation dispatched');
  return parseWebViewResult(action,await evaluateCdpWebView(target.port,target.path,expression,action.type!=='inspect',action.expectedDocumentId,remaining));
 }
 async close(){const list=(await this.transport.adb(['forward','--list'])).toString().split('\n').map(l=>l.trim().split(/\s+/));for(const [socket,port] of this.forwards)if(list.some(row=>row[0]===this.serial&&row[1]===`tcp:${port}`&&row[2]===`localabstract:${socket}`))await this.transport.adb(['forward','--remove',`tcp:${port}`]);this.forwards.clear();}
}
