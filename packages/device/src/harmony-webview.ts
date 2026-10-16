import {DeviceConnectionSchema,type DeviceConnection} from './connection-contract.js';
import {createServer} from 'node:net';
import {randomBytes} from 'node:crypto';
import {z} from 'zod';
import type {DeviceOwnership} from './native-process.js';
import {hdc,harmonyShell} from './harmony-transport.js';
import {ActionRejectedError} from './errors.js';
import {linuxAppLogIdentity} from './app-logs.js';
import {processExited} from './lease.js';
import {WebViewAction,parseWebViewResult,evaluateCdpWebView,webViewExpression} from './webview.js';

const RecordSchema=z.object({id:z.string().regex(/^[a-f0-9]{32}$/),sessionId:z.string().optional(),deviceId:z.string(),ownerPid:z.number().int().positive(),appId:z.string(),hostPort:z.number().int().min(1024).max(65535),devicePort:z.number().int().min(1025).max(65535),connection:DeviceConnectionSchema.optional(),state:z.enum(['starting','running','closed'])}).strict();
type ForwardRecord=z.infer<typeof RecordSchema>;
interface Bridge {shell(args:string[],timeout?:number):Promise<string>;hdc(args:string[],timeout:number):Promise<string>}
function routes(text:string){
  if(!text.trim()||text.trim()==='[Empty]')return[];
  return text.trim().split(/\r?\n/).flatMap(line=>{const match=/^(\S+)\s+tcp:(\d+)\s+tcp:(\d+)\s+\[(Forward|Reverse)\]\s*$/.exec(line);if(!match)throw new Error('Harmony forwarding inventory is incomplete');return match[4]==='Forward'?[{deviceId:match[1],hostPort:Number(match[2]),devicePort:Number(match[3])}]:[];});
}
async function freePort(){const server=createServer();try{await new Promise<void>((resolve,reject)=>{server.once('error',reject);server.listen(0,'127.0.0.1',resolve);});const address=server.address();if(!address||typeof address==='string')throw new Error('WebView host port unavailable');return address.port;}finally{if(server.listening)await new Promise<void>((resolve,reject)=>server.close(error=>error?reject(error):resolve()));}}
async function closeForward(record:ForwardRecord,command:(args:string[])=>Promise<string>=args=>hdc(record.deviceId,args,10000,record.connection)){
  const route=routes(await command(['fport','ls'])).find(row=>row.hostPort===record.hostPort);
  if(route&&(route.deviceId!==(record.connection?.target??record.deviceId)||route.devicePort!==record.devicePort))throw new Error('WebView forwarding owner changed; lease retained');
  if(route)await command(['fport','rm',`tcp:${record.hostPort}`,`tcp:${record.devicePort}`]);
  if(routes(await command(['fport','ls'])).some(row=>row.hostPort===record.hostPort))throw new Error('WebView forwarding cleanup is unconfirmed');
}

/** ArkWeb's explicit API 20+ TCP debug endpoint, owned by the selected App process. */
export class HarmonyWebViews {
  private record?:ForwardRecord;
  private targets=new Map<string,{id:string;title:string;url:string;path:string}>();
  constructor(private readonly deviceId:string,private readonly ownership?:DeviceOwnership,private readonly configuredPort=process.env.VILOX_HARMONY_WEBVIEW_PORT,private readonly bridge:Bridge={shell:(args,timeout)=>harmonyShell(deviceId,args,timeout),hdc:(args,timeout)=>hdc(deviceId,args,timeout)},private readonly connection?:DeviceConnection){}
  private save(){return this.record&&this.ownership?this.ownership.store.put('webview-forwards',this.record.id,this.record):Promise.resolve();}
  private async appOwnsPort(appId:string,port:number,shell:Bridge['shell']){
    const process=await linuxAppLogIdentity(shell,appId,false),table=await shell(['cat','/proc/net/tcp','/proc/net/tcp6'],3000),listeners=[];
    // The kernel reports the socket UID directly. Harmony restricts /proc/PID/fd,
    // so bind to the exact App UID, process start and unique listener inode.
    for(const line of table.trim().split('\n')){
      if(line.includes('local_address'))continue;
      const fields=line.trim().split(/\s+/),local=fields[1]?.split(':');
      if(!/^\d+:$/.test(fields[0]??'')||local?.length!==2||! /^[a-f\d]+$/i.test(local[0]!)||! /^[a-f\d]{4}$/i.test(local[1]!)||! /^[a-f\d]{2}$/i.test(fields[3]??'')||! /^\d+$/.test(fields[7]??'')||! /^\d+$/.test(fields[9]??''))throw new ActionRejectedError('Native TCP socket inventory is incomplete');
      if(Number.parseInt(local[1]!,16)===port&&fields[3]==='0A')listeners.push({uid:fields[7]!,inode:fields[9]!});
    }
    if(listeners.length!==1||listeners[0]!.uid!==process.uid||listeners[0]!.inode==='0')throw new ActionRejectedError('The selected App UID does not uniquely own the declared ArkWeb debug socket');
    return{...process,inode:listeners[0]!.inode};
  }
  async execute(appId:string,input:WebViewAction){
    const action=WebViewAction.parse(input),deadline=performance.now()+(action.type==='list'?8000:action.timeoutMs??8000),port=Number(this.configuredPort);
    const left=(limit=3000)=>{const remaining=deadline-performance.now();if(remaining<=0)throw new ActionRejectedError('WebView deadline expired; no input dispatched');return Math.max(1,Math.min(limit,Math.floor(remaining)));};
    const shell:Bridge['shell']=(args,timeout=3000)=>this.bridge.shell(args,left(timeout)),command=(args:string[])=>this.bridge.hdc(args,left());
    let evaluating=false;
    try{
    if(!Number.isInteger(port)||port<1025||port>65535)throw new ActionRejectedError('Set VILOX_HARMONY_WEBVIEW_PORT to the TCP port explicitly enabled by the selected App');
    const native=await this.appOwnsPort(appId,port,shell);
    if(this.record&&this.record.appId!==appId)throw new ActionRejectedError('WebView forwarding belongs to another App');
    if(!this.record){
      if(!this.ownership?.retainResource)throw new ActionRejectedError('ArkWeb forwarding requires a durable device session');
      const hostPort=await freePort();if(routes(await command(['fport','ls'])).some(row=>row.hostPort===hostPort))throw new ActionRejectedError('WebView forwarding host port already has an owner');
      this.record={id:randomBytes(16).toString('hex'),sessionId:this.ownership?.sessionId,deviceId:this.deviceId,ownerPid:process.pid,appId,hostPort,devicePort:port,connection:this.connection,state:'starting'};
      await this.save();await this.ownership?.retainResource?.('harmony-webview:'+this.record.id,()=>this.close(),this.record.id);
      await command(['fport',`tcp:${hostPort}`,`tcp:${port}`]);
      if(!routes(await command(['fport','ls'])).some(row=>row.deviceId===(this.connection?.target??this.deviceId)&&row.hostPort===hostPort&&row.devicePort===port))throw new Error('WebView forwarding identity was not confirmed');
      this.record.state='running';await this.save();
    }
    const response=await fetch(`http://127.0.0.1:${this.record.hostPort}/json/list`,{signal:AbortSignal.timeout(left()),redirect:'error'});
    if(!response.ok)throw new ActionRejectedError('ArkWeb debug target discovery failed; no input dispatched');
    const list=await response.json();if(!Array.isArray(list))throw new ActionRejectedError('ArkWeb returned an invalid target inventory');this.targets.clear();
    for(const entry of list){if(entry.type!=='page'||typeof entry.webSocketDebuggerUrl!=='string')continue;const remote=new URL(entry.webSocketDebuggerUrl);if(!remote.pathname.startsWith('/devtools/page/'))continue;const id=String(entry.id);this.targets.set(id,{id,title:String(entry.title??''),url:String(entry.url??''),path:remote.pathname});}
    if(action.type==='list')return parseWebViewResult(action,{targets:[...this.targets.values()].map(({id,title,url})=>({id,title,url}))});
    const target=this.targets.get(action.targetId);if(!target||target.url!==action.expectedUrl)throw new ActionRejectedError('ArkWeb target URL or App identity changed; no input dispatched');
    if(JSON.stringify(await this.appOwnsPort(appId,port,shell))!==JSON.stringify(native))throw new ActionRejectedError('Native App process or ArkWeb socket changed; no input dispatched');
    const remaining=left(8000);evaluating=true;
    return parseWebViewResult(action,await evaluateCdpWebView(this.record.hostPort,target.path,(rendererDeadline,documentId)=>webViewExpression(action,rendererDeadline,documentId),action.type!=='inspect',action.expectedDocumentId,remaining));
    }catch(error){if(error instanceof ActionRejectedError||evaluating)throw error;throw new ActionRejectedError('ArkWeb setup failed before input; no input dispatched: '+String(error).slice(0,1500),{cause:error});}
  }
  async close(){if(!this.record||this.record.state==='closed')return;await closeForward(this.record,args=>this.bridge.hdc(args,3000));const closed={...this.record,state:'closed' as const};if(this.ownership)await this.ownership.store.put('webview-forwards',closed.id,closed);this.record=closed;this.targets.clear();}
  static async restoreAbandoned(deviceId:string,reference:string,ownership:Pick<DeviceOwnership,'store'|'sessionId'>,ownerPid:number){
    if(!processExited(ownerPid))throw new ActionRejectedError('WebView recovery requires a confirmed departed owner');
    const record=RecordSchema.parse(await ownership.store.get('webview-forwards',reference));
    if(record.id!==reference||record.deviceId!==deviceId||record.sessionId!==ownership.sessionId||record.ownerPid!==ownerPid)throw new Error('WebView forward recovery ownership differs');
    if(record.state!=='closed'){await closeForward(record);await ownership.store.put('webview-forwards',reference,{...record,state:'closed'});}return true;
  }
}
