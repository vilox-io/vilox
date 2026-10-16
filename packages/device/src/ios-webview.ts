import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import {randomUUID} from 'node:crypto';
import {lstat} from 'node:fs/promises';
import {readFileSync} from 'node:fs';
import {createRequire} from 'node:module';
import {RemoteDebugger,RemoteDebuggerRealDevice} from 'appium-remote-debugger';

// Pinned Appium transport surface. The WebKit mutation path reaches into
// `connection.appDict[appKey].isActive`, `requireRpcClient(true).selectApp`,
// `getTarget`, and `sendToDevice` — all private helpers whose shape is not
// covered by the published type surface. A silent upstream rename would fail
// as "unknown error" mid-mutation; verify the version at module load so the
// refusal surfaces at Service.Activate instead. Use createRequire so this
// resolves through the same node_modules tree the import above used.
// Derive the expected pin from this package's own dependency declaration so
// there is exactly one place to bump. A second literal here previously had no
// link to `packages/device/package.json`, so the two could drift: editing one
// left the guard comparing against a version nothing installs, and the guard
// would still pass while a different build was present.
const declaredPin=()=>{
  const manifest=JSON.parse(readFileSync(new URL('../package.json',import.meta.url),'utf8')) as {dependencies?:Record<string,string>};
  const declared=manifest.dependencies?.['appium-remote-debugger'];
  if(typeof declared!=='string'||!/^\d+\.\d+\.\d+$/.test(declared))throw new Error('appium-remote-debugger must stay pinned to an exact version in @vilox/device');
  return declared;
};
try{
  const pin=declaredPin();
  const manifest=createRequire(import.meta.url)('appium-remote-debugger/package.json') as {version?:unknown};
  if(typeof manifest.version==='string'&&manifest.version!==pin)throw new Error(`appium-remote-debugger ${manifest.version} is loaded; Vilox iOS WebView is pinned to ${pin}. Re-pin and audit the private surface before upgrading.`);
}catch(error){
  if(error instanceof Error&&/is pinned to|must stay pinned/.test(error.message))throw error;
  // A missing manifest is reported at use time by the normal import failure.
}
import type {Device} from './contracts.js';
import type {Driver} from './driver.js';
import {iosAppProcess} from './diagnostics.js';
import {ActionRejectedError} from './errors.js';
import {verifyIosConnection} from './platform-connections.js';
import {WebViewAction,parseWebViewResult,webViewExpression} from './webview.js';

const exec=promisify(execFile);
const safeRejections=['Page changed','Target missing or ambiguous','Target not actionable','Target changed','Not editable','Root missing or ambiguous','Frame unavailable or URL changed','Shadow root unavailable','Target covered','Request expired','Document changed'];

/** WebKit Inspector transport supplied by Appium; no Appium server or WDA DOM emulation. */
export class IosWebViews {
  private readonly connections=new Map<string,RemoteDebugger>();
  private readonly connecting=new Map<string,Promise<RemoteDebugger>>();
  private closing=false;
  private readonly documentKey='__vilox_document_'+randomUUID().replaceAll('-','');
  constructor(private readonly device:Device,private readonly driver:Driver){}
  private connect(appId:string){
    if(this.closing)throw new ActionRejectedError('WebKit Inspector is closing; no input dispatched');
    const pending=this.connecting.get(appId);if(pending)return pending;
    const operation=this.openConnection(appId);this.connecting.set(appId,operation);
    const settled=()=>{if(this.connecting.get(appId)===operation)this.connecting.delete(appId);};void operation.then(settled,settled);
    return operation;
  }
  private async openConnection(appId:string){
    // The pinned upstream selects the matching UDID. Require that its only
    // available route is our selected transport, including before mutations.
    if(this.device.connection)await verifyIosConnection(this.device.connection,{exclusive:true});
    let connection=this.connections.get(appId);if(connection?.isConnected)return connection;
    if(connection)await connection.disconnect();
    const options={bundleId:appId,platformVersion:this.device.osVersion,isSafari:false,includeSafari:false,pageLoadStrategy:'none',pageReadyTimeout:3000,targetCreationTimeoutMs:3000};
    if(this.device.kind==='simulator'){
      const socketPath=(await exec('xcrun',['simctl','spawn',this.device.id,'launchctl','getenv','RWI_LISTEN_SOCKET'],{timeout:3000})).stdout.trim();
      if(!socketPath.startsWith('/')||!(await lstat(socketPath)).isSocket())throw new ActionRejectedError('Selected simulator WebKit Inspector socket is unavailable');
      if(this.closing)throw new ActionRejectedError('WebKit Inspector is closing; no input dispatched');
      connection=new RemoteDebugger({...options,socketPath});
    }else connection=new RemoteDebuggerRealDevice({...options,udid:this.device.id});
    // Retain the connection even on setup failure so driver cleanup can close it.
    this.connections.set(appId,connection);await connection.connect(3000);if(this.device.connection)await verifyIosConnection(this.device.connection,{exclusive:true});return connection;
  }
  async execute(appId:string,input:WebViewAction){
    const action=WebViewAction.parse(input),deadline=performance.now()+(action.type==='list'?8000:action.timeoutMs??8000);
    let dispatched=false;
    const bounded=<T>(operation:()=>Promise<T>)=>new Promise<T>((resolve,reject)=>{
      const left=deadline-performance.now();if(left<=0){reject(new ActionRejectedError('WebView deadline expired; no mutation dispatched'));return;}
      const pending=operation(),timer=setTimeout(()=>reject(dispatched?new Error('WebView deadline expired; mutation outcome unknown'):new ActionRejectedError('WebView deadline expired; no mutation dispatched')),left);
      pending.then(value=>{clearTimeout(timer);resolve(value);},error=>{clearTimeout(timer);reject(error);});
    });
    try{
      const native=await bounded(()=>iosAppProcess(this.device,this.driver,appId)),appKey='PID:'+native.pid;
      const connection=await bounded(()=>this.connect(appId));
      // WebKit can report process aliases instead of bundle IDs. Bind the native installed App PID.
      if(!connection.appDict[appKey]?.isActive)throw new ActionRejectedError('The selected native App PID has no active WebKit Inspector target');
      const [connectedKey,pages]=await bounded(()=>connection.requireRpcClient(true).selectApp(appKey));
      if(connectedKey!==appKey||!pages||typeof pages!=='object')throw new ActionRejectedError('WebKit redirected to another native App process');
      const targets=Object.values(pages).map((page:any)=>({id:`${appKey}/${page.WIRPageIdentifierKey}`,title:String(page.WIRTitleKey??''),url:String(page.WIRURLKey??''),appKey,pageKey:page.WIRPageIdentifierKey as string|number}));
      if(action.type==='list')return parseWebViewResult(action,{targets:targets.map(({id,title,url})=>({id,title,url})),reason:targets.length?undefined:'The selected App has no inspectable WKWebView'});
      const target=targets.find(item=>item.id===action.targetId);if(!target)throw new ActionRejectedError('WebView does not belong to the selected App; no mutation dispatched');
      await bounded(()=>connection.selectPage(target.appKey,target.pageKey,true));
      const rpc=connection.requireRpcClient(true),targetId=rpc.getTarget(target.appKey,target.pageKey);
      if(!targetId)throw new ActionRejectedError('WebView native target is unavailable; no mutation dispatched');
      const send=async(command:string,params:Record<string,unknown>,mutation=false)=>{
        if(mutation&&this.device.connection)await bounded(()=>verifyIosConnection(this.device.connection!,{exclusive:true}));
        if(performance.now()>=deadline)throw dispatched?new Error('WebView deadline expired; mutation outcome unknown'):new ActionRejectedError('WebView deadline expired; no mutation dispatched');
        // sendToDevice sends once; the library's higher-level send/execute can retry target errors.
        return bounded(()=>{if(mutation)dispatched=true;return rpc.sendToDevice(command,{...params,appIdKey:target.appKey,pageIdKey:target.pageKey,targetId});});
      };
      const identity=`document[${JSON.stringify(this.documentKey)}]`;
      const sample=await send('Runtime.evaluate',{expression:`(()=>{if(!Object.hasOwn(document,${JSON.stringify(this.documentKey)}))Object.defineProperty(document,${JSON.stringify(this.documentKey)},{value:${JSON.stringify(randomUUID())}});return{documentId:${identity},timeOrigin:performance.timeOrigin,now:performance.now(),url:location.href}})()`,returnByValue:true});
      // Appium's documented RPC handler unwraps by-value Runtime results.
      const clock=sample;
      if(!clock||typeof clock.documentId!=='string'||!Number.isFinite(clock.timeOrigin)||!Number.isFinite(clock.now)||clock.url!==action.expectedUrl||action.expectedDocumentId&&clock.documentId!==action.expectedDocumentId)throw new ActionRejectedError('WebView document changed or its native clock is unavailable; no mutation dispatched');
      const remaining=deadline-performance.now();if(remaining<=0)throw new ActionRejectedError('WebView deadline expired; no mutation dispatched');
      if(action.type!=='inspect'&&(await bounded(()=>this.driver.foreground!())).appId!==appId)throw new ActionRejectedError('Selected App is no longer foreground; no mutation dispatched');
      const fresh=await bounded(()=>iosAppProcess(this.device,this.driver,appId));if(JSON.stringify(fresh)!==JSON.stringify(native))throw new ActionRejectedError('Native App process changed; no mutation dispatched');
      const source=webViewExpression(action,{timeOrigin:clock.timeOrigin,expiresAt:clock.now+remaining},clock.documentId,identity);
      if(performance.now()>=deadline)throw new ActionRejectedError('WebView deadline expired; no mutation dispatched');
      const evaluation=send('Runtime.evaluate',{expression:`Promise.resolve(${source}).then(value=>({ok:true,value}),error=>({ok:false,error:String(error)}))`,returnByValue:false},action.type!=='inspect');
      // From this point, a lost response cannot establish whether an input reached the App.
      const evaluated=await evaluation;
      if(evaluated?.wasThrown||!evaluated?.result?.objectId)throw new Error('WebKit did not return an evaluation promise');
      const result=await send('Runtime.awaitPromise',{promiseObjectId:evaluated.result.objectId,returnByValue:true});
      if(!result||typeof result.ok!=='boolean')throw new Error('WebKit evaluation result is unavailable');
      if(!result.ok){const reason=typeof result.error==='string'?result.error:'';if(safeRejections.some(item=>reason==='Error: '+item))throw new ActionRejectedError('WebView rejected: '+reason+'; no mutation dispatched');throw new Error('WebView evaluation failed; mutation outcome unknown: '+reason.slice(0,1500));}
      return parseWebViewResult(action,result.value);
    }catch(error){
      if(error instanceof ActionRejectedError)throw error;
      if(!dispatched)throw new ActionRejectedError('WebKit Inspector failed before input; no mutation dispatched: '+(error instanceof Error?error.message.slice(0,1500):'unknown error'),{cause:error});
      throw new Error('WebKit Inspector failed; mutation outcome unknown: '+(error instanceof Error?error.message.slice(0,1500):'unknown error'),{cause:error});
    }
  }
  async close(){
    this.closing=true;
    // A timed-out setup may still be acquiring its socket. Drain it before
    // disconnecting, so cleanup cannot certify a connection that opens later.
    await Promise.allSettled(this.connecting.values());
    const errors:unknown[]=[];for(const [app,connection] of this.connections)try{await connection.disconnect();this.connections.delete(app);}catch(error){errors.push(error);}
    if(errors.length)throw new AggregateError(errors,'WebKit Inspector cleanup incomplete');
  }
}
