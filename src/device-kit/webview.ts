import {ActionRejectedError} from './errors.js';
import {z} from 'zod';
const rootPath=z.array(z.discriminatedUnion('kind',[z.object({kind:z.literal('shadow'),selector:z.string().min(1).max(1000)}),z.object({kind:z.literal('frame'),selector:z.string().min(1).max(1000),expectedUrl:z.string().url()})])).max(8).optional();
export const WebViewAction=z.discriminatedUnion('type',[
 z.object({type:z.literal('list')}),
 z.object({type:z.literal('inspect'),rootPath,targetId:z.string().min(1)}),
 z.object({type:z.literal('click'),rootPath,targetId:z.string().min(1),selector:z.string().min(1).max(1000),expectedUrl:z.string().url()}),
 z.object({type:z.literal('fill'),rootPath,targetId:z.string().min(1),selector:z.string().min(1).max(1000),expectedUrl:z.string().url(),text:z.string().max(4000)}),
]);
export type WebViewAction=z.infer<typeof WebViewAction>;
interface Transport {adb(args:string[]):Promise<Buffer>;shell(args:string[]):Promise<Buffer>}
interface Target {id:string;title:string;url:string;socket:string;port:number;path:string}
async function evaluate(port:number,path:string,expression:string){
 const socket=new WebSocket(`ws://127.0.0.1:${port}${path}`);
 try{return await new Promise<unknown>((resolve,reject)=>{
  const timer=setTimeout(()=>{socket.close();reject(new Error('WebView response timed out; mutation outcome unknown'));},8000);
  const fail=(error:Error)=>{clearTimeout(timer);reject(error)};
  socket.addEventListener('error',()=>fail(new Error('WebView connection failed')));
  socket.addEventListener('close',()=>fail(new Error('WebView disconnected')));
  socket.addEventListener('open',()=>socket.send(JSON.stringify({id:1,method:'Runtime.evaluate',params:{expression,returnByValue:true,awaitPromise:true}})));
  socket.addEventListener('message',event=>{try{const value=JSON.parse(String(event.data));if(value.id!==1)return;clearTimeout(timer);if(value.error||value.result?.exceptionDetails){const description=String(value.result?.exceptionDetails?.exception?.description??'');const reason=['Page changed','Target missing or ambiguous','Target not actionable','Target changed','Not editable','Value not confirmed','Root missing or ambiguous','Frame unavailable or URL changed','Shadow root unavailable','Target covered'].find(message=>description.startsWith('Error: '+message));reject(reason&&reason!=='Value not confirmed'?new ActionRejectedError('WebView rejected: '+reason):new Error('WebView evaluation failed; mutation outcome unknown'));}else resolve(value.result?.result?.value);}catch(e){fail(new Error('Invalid WebView response'));}});
 });}finally{socket.close();}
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
  const action=WebViewAction.parse(input);const list=await this.list(appId);if(action.type==='list')return{targets:list,reason:list.length?undefined:'当前 App 未暴露可调试 WebView；未注入或更改 App'};
  const target=this.targets.get(action.targetId);if(!target)throw new Error('WebView target changed or does not belong to this App');
  const config=JSON.stringify(action);
  const expression=`(async()=>{const a=${config};if(a.expectedUrl&&location.href!==a.expectedUrl)throw Error('Page changed');let roots=[];const resolveRoot=()=>{roots=[];let root=document;for(const step of a.rootPath||[]){const matches=[...root.querySelectorAll(step.selector)];if(matches.length!==1)throw Error('Root missing or ambiguous');const host=matches[0];roots.push({host,parent:root,kind:step.kind});if(step.kind==='shadow'){if(!host.shadowRoot)throw Error('Shadow root unavailable');root=host.shadowRoot;}else{if(!host.contentDocument||host.contentDocument.URL!==step.expectedUrl)throw Error('Frame unavailable or URL changed');root=host.contentDocument;}}return root};const root=resolveRoot();const visible=e=>{const r=e.getBoundingClientRect(),s=e.ownerDocument.defaultView.getComputedStyle(e);return r.width>0&&r.height>0&&s.visibility!=='hidden'&&s.display!=='none'};if(a.type==='inspect'){const all=[...root.querySelectorAll('input,button,a,[role],textarea,select,h1,h2,h3,p,iframe')];return{scope:a.rootPath?.length?'selected-root':'main-document',rootPath:a.rootPath??[],url:location.href,contextUrl:(root.ownerDocument||root).URL,title:document.title,complete:all.length<=1000,elements:all.slice(0,1000).map(e=>({tag:e.tagName,id:e.id,role:e.getAttribute('role'),text:(e.innerText||'').slice(0,500),value:['password','hidden'].includes(e.type)?'':e.value,enabled:!e.disabled,visible:visible(e),bounds:e.getBoundingClientRect().toJSON()}))}}const matches=[...root.querySelectorAll(a.selector)];if(matches.length!==1)throw Error('Target missing or ambiguous');const e=matches[0];if(!visible(e)||e.disabled||e.getAttribute('aria-disabled')==='true'||e.type==='password'||(a.type==='fill'&&e.readOnly))throw Error('Target not actionable');const r=e.getBoundingClientRect();await new Promise(requestAnimationFrame);const q=e.getBoundingClientRect();if(resolveRoot()!==root||!e.isConnected||root.querySelectorAll(a.selector).length!==1||root.querySelector(a.selector)!==e||e.disabled||e.getAttribute('aria-disabled')==='true'||(a.type==='fill'&&e.readOnly)||r.x!==q.x||r.y!==q.y||r.width!==q.width||r.height!==q.height||location.href!==a.expectedUrl)throw Error('Target changed');const owner=e.ownerDocument;const cx=(q.left+q.right)/2,cy=(q.top+q.bottom)/2;const hit=(root.elementFromPoint?root:owner).elementFromPoint(cx,cy);if(!hit||!(hit===e||e.contains(hit)))throw Error('Target covered');let px=cx,py=cy;for(const step of [...roots].reverse()){if(step.kind==='frame'){const b=step.host.getBoundingClientRect();if(!step.host.offsetWidth||!step.host.offsetHeight)throw Error('Target covered');for(let node=step.host;node;node=node.parentElement){if(node.ownerDocument.defaultView.getComputedStyle(node).transform!=='none')throw Error('Target covered');}px=b.left+(px+step.host.clientLeft)*b.width/step.host.offsetWidth;py=b.top+(py+step.host.clientTop)*b.height/step.host.offsetHeight;}const top=step.parent.elementFromPoint(px,py);if(top!==step.host)throw Error('Target covered');}if(a.type==='click'){e.click();return{dispatched:true}}if(!(e instanceof owner.defaultView.HTMLInputElement||e instanceof owner.defaultView.HTMLTextAreaElement))throw Error('Not editable');e.focus();const setter=Object.getOwnPropertyDescriptor(e instanceof owner.defaultView.HTMLInputElement?owner.defaultView.HTMLInputElement.prototype:owner.defaultView.HTMLTextAreaElement.prototype,'value').set;setter.call(e,a.text);e.dispatchEvent(new owner.defaultView.Event('input',{bubbles:true}));e.dispatchEvent(new owner.defaultView.Event('change',{bubbles:true}));if(e.value!==a.text)throw Error('Value not confirmed');return{dispatched:true,value:e.value}})()`;
  return evaluate(target.port,target.path,expression);
 }
 async close(){const list=(await this.transport.adb(['forward','--list'])).toString().split('\n').map(l=>l.trim().split(/\s+/));for(const [socket,port] of this.forwards)if(list.some(row=>row[0]===this.serial&&row[1]===`tcp:${port}`&&row[2]===`localabstract:${socket}`))await this.transport.adb(['forward','--remove',`tcp:${port}`]);this.forwards.clear();}
}
