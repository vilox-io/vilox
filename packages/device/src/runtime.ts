import {AppFileSourceStore} from './app-file-sources.js';
import {AppFilePushLedger,validateAppFilePushOutcome} from './app-file-push-ledger.js';
import {NativeAppFilePushRejected} from './app-file-push-contract.js';
import {validateAppFilePullOutcome,validateAppFilePullChunk,validatePendingAppFilePullOutcomes} from './app-file-pull-store.js';
import {validateAppFileMutationOutcome} from './app-file-mutation-ledger.js';
import {NativeAppFileMutationRejected} from './app-file-mutations.js';
import {AppLogRequest,AppLogCancelledError,validateAppLogCapture,AppLogCaptureId} from './app-logs.js';
import {AppFileCancelledError,validateAppFileCapture} from './app-files.js';
import {AppFilePreparation,AppFileRelease} from './app-files-contract.js';
import {createHash} from 'node:crypto';
import {z} from 'zod';
import {devices,driverFor} from './index.js';
import type {Driver} from './driver.js';
import type {Action,Device,Element,Observation} from './contracts.js';
import {DeviceLock} from './lease.js';
import {DeviceJournal} from './runtime-store.js';
import {ActionRejectedError,ObservationUnavailableError} from './errors.js';
import {operationInputs} from './operations.js';
import {parseWebViewResult} from './webview.js';
import {selectElements} from './locator.js';
import {evaluateCondition} from './condition.js';
import {bytesHash,id,stableJson} from './identity.js';
import {BatchRequest,DeviceRuntimeError,OpenDeviceSession,SnapshotOptions,WaitCondition,toNativeAction,
  type DeviceSessionInfo,type OperationReceipt,type RuntimeElement,type RuntimeSnapshot} from './runtime-contract.js';

const hash=(v:unknown)=>createHash('sha256').update(stableJson(v)).digest('hex');
const timestamp=()=>new Date().toISOString();
class BatchInterrupted extends Error {
  constructor(readonly failure:unknown,readonly partial:{steps:unknown[];nextStep:number}){super(`批次在第 ${partial.nextStep+1} 步停止：${String(failure)}`);}
}
interface SnapshotRecord {native:Observation;public:RuntimeSnapshot;refs:Map<string,Element>}
interface RuntimeSession {
  info:DeviceSessionInfo;driver:Driver;lock:DeviceLock;tail:Promise<unknown>;
  snapshots:Map<string,SnapshotRecord>;current?:SnapshotRecord;nextRef:number;
  readAbort?:AbortController;activeLogCapture?:string;cancelled:boolean;cancelEpoch:number;closing:boolean;dispatchStarted:boolean;pendingNative:Set<Promise<unknown>>;nativeCalls:number;deadline?:number;closingPromise?:Promise<DeviceSessionInfo>;
}
export interface RuntimeOptions {
  discover?:()=>Promise<Device[]>;
  makeDriver?:(device:Device)=>Driver;
  nativeTimeoutMs?:number;
}

/** One execution path for CLI, MCP and SDK. Contains no advertising or model logic. */
export class DeviceRuntime {
  readonly journal:DeviceJournal;
  private sessions=new Map<string,RuntimeSession>();
  private requests=new Map<string,{hash:string;promise:Promise<OperationReceipt>}>();
  private discover:()=>Promise<Device[]>;
  private makeDriver:(device:Device)=>Driver;
  private nativeTimeoutMs:number;
  private runtimeOwner=new DeviceLock();
  private initialization?:Promise<void>;
  private stopping=false;
  constructor(root:string,options:RuntimeOptions={}) {
    this.journal=new DeviceJournal(root);
    this.discover=options.discover??devices;this.makeDriver=options.makeDriver??driverFor;
    this.nativeTimeoutMs=options.nativeTimeoutMs??30000;
  }

  async initialize() {
    if(this.stopping)throw new DeviceRuntimeError('RUNTIME_CLOSED','运行时正在结束；需要建立新运行时实例');
    if(this.initialization)return this.initialization;
    this.initialization=(async()=>{
      await this.runtimeOwner.acquire(this.journal,'runtime:'+await this.journal.canonicalRoot());
      try{
        await this.journal.init();
        for(const saved of await this.journal.sessions()) {
          if(saved.state!=='closed') {
          saved.state='needs_recovery';saved.error='原运行时已退出；旧控件引用无效。请建立新会话并重新观察，不自动重放未确认动作。';
          saved.updatedAt=timestamp();await this.journal.session(saved);
          }
          // Closing a session can succeed after its terminal receipt write failed.
          // The durable intent remains uncertain even when its device lease is released.
          for(const receipt of await this.journal.operations(saved.id))if(receipt.status==='started'){
            receipt.status='unknown';receipt.error='原运行时已结束，未确认动作派发结果；没有自动重放';receipt.endedAt=timestamp();
            await this.journal.operation(receipt);
          }
        }
      }catch(error){await this.runtimeOwner.release();throw error;}
    })();
    try{await this.initialization;}catch(error){this.initialization=undefined;throw error;}
  }
  async listDevices(){return this.discover();}
  async listSessions(){return(await this.journal.sessions()).map(s=>({...s,active:this.sessions.has(s.id)}));}
  session(sessionId:string){const s=this.sessions.get(sessionId);if(!s)throw new DeviceRuntimeError('SESSION_NOT_ACTIVE','设备会话不属于当前运行时，旧会话不能恢复旧控件引用');return s;}
  private guard(s:RuntimeSession){if(this.stopping||s.cancelled||s.closing)throw new DeviceRuntimeError('CANCELLED','操作已取消',s.dispatchStarted);}
  private context(s:RuntimeSession,observation:Observation){
    if(observation.deviceId!==s.info.device.id)throw new DeviceRuntimeError('FOREIGN_OBSERVATION','观察来自其他设备');
    if(!s.info.allowedAppIds.includes(observation.appId))throw new DeviceRuntimeError('FOREGROUND_CHANGED','前台已离开会话允许的应用范围');
  }
  private async native<T>(s:RuntimeSession,name:string,fn:()=>Promise<T>,readDeadline=Infinity,timeoutLimit=this.nativeTimeoutMs):Promise<T> {
    this.guard(s);
    const deadline=Math.min(s.deadline??Infinity,readDeadline);
    if(performance.now()>=deadline)throw new DeviceRuntimeError('BUDGET_EXHAUSTED','操作预算已耗尽，未派发新的设备指令',s.dispatchStarted);
    const timeout=Math.min(timeoutLimit,Math.max(1,deadline-performance.now()));
    let timer:ReturnType<typeof setTimeout>|undefined;
    s.nativeCalls++;
    const pending=Promise.resolve().then(fn);
    s.pendingNative.add(pending);
    void pending.finally(()=>s.pendingNative.delete(pending)).catch(()=>{});
    try{return await Promise.race([pending,new Promise<never>((_,reject)=>{timer=setTimeout(()=>reject(new DeviceRuntimeError('NATIVE_TIMEOUT',`${name} 超过执行预算；底层结果未确认，不会重试动作`,s.dispatchStarted)),timeout);})]);}
    finally{if(timer)clearTimeout(timer);}
  }

  async open(input:unknown):Promise<DeviceSessionInfo> {
    await this.initialize();
    if(this.stopping)throw new DeviceRuntimeError('RUNTIME_CLOSED','运行时已停止，未发现或操作设备');
    const v=OpenDeviceSession.parse(input),found=(await this.discover()).filter(d=>d.id===v.deviceId);
    if(this.stopping)throw new DeviceRuntimeError('RUNTIME_CLOSED','运行时已停止，未连接设备');
    if(found.length!==1||found[0]!.status!=='device')throw new DeviceRuntimeError('DEVICE_UNAVAILABLE','指定设备未唯一连接或驱动不可用');
    if(found[0]!.platform==='ios'&&v.launch==='none')throw new DeviceRuntimeError('UNSUPPORTED_LAUNCH_MODE','iOS 需要先建立 XCTest 会话；当前不支持 --launch none，请选择 reuse 或 restart');
    const device=found[0]!;
    const driver=this.makeDriver(device),lock=new DeviceLock();
    if(v.launch==='none'&&driver.requiresLaunchForSession)throw new DeviceRuntimeError('UNSUPPORTED_LAUNCH_MODE','设备测试组件启动时可能改变前台；请选择 reuse 或 restart 来恢复目标 App');
    await lock.acquire(this.journal,device.id);
    if(this.stopping){await lock.release();throw new DeviceRuntimeError('RUNTIME_CLOSED','运行时已停止，未启动设备操作');}
    const now=timestamp(),info:DeviceSessionInfo={id:id('device_session'),device,appId:v.appId,allowedAppIds:[...new Set([v.appId,...v.allowedAppIds])],owner:v.owner,createdAt:now,updatedAt:now,state:'opening'};
    const s:RuntimeSession={info,driver,lock,tail:Promise.resolve(),snapshots:new Map(),nextRef:0,cancelled:false,cancelEpoch:0,closing:false,dispatchStarted:false,pendingNative:new Set(),nativeCalls:0};
    this.sessions.set(info.id,s);
    try {
      await this.journal.session(info);
      if(driver.recoverFileResources)await this.native(s,'清理原文件工具',()=>driver.recoverFileResources!());
      driver.assertQuiescent?.();
      if(v.launch!=='none'){s.dispatchStarted=true;await this.native(s,'启动应用',()=>driver.launch(v.appId,v.launch==='restart'));}
      const observation=await this.readyObservation(s,v.startupTimeoutMs);
      info.state='ready';info.updatedAt=timestamp();await this.journal.session(info);return{...structuredClone(info),observation};
    }catch(error){
      info.error=String(error);info.state='needs_recovery';await this.journal.session(info).catch(()=>{});
      if(!s.pendingNative.size){
        try{await driver.close?.();await lock.release();this.sessions.delete(info.id);}
        catch(cleanup){info.error+='; cleanup unconfirmed: '+String(cleanup);await this.journal.session(info).catch(()=>{});}
      }
      throw new DeviceRuntimeError('OPEN_FAILED',`建立设备会话失败（${info.id}）：${String(error)}`,s.dispatchStarted);
    }
  }

  private async readyObservation(s:RuntimeSession,timeoutMs:number){
    const deadline=performance.now()+timeoutMs;let lastError='尚无有效控件树';
    while(performance.now()<deadline){
      let obs:Observation;
      try{obs=await this.native(s,'就绪观察',()=>s.driver.observe({screenshot:false}),deadline);}
      catch(error){if(!(error instanceof ObservationUnavailableError))throw error;lastError=error.message;await new Promise(r=>setTimeout(r,Math.min(80,Math.max(0,deadline-performance.now()))));continue;}
      if(!s.info.allowedAppIds.includes(obs.appId)){
        lastError='启动期间前台尚未进入指定应用：'+obs.appId;
        await new Promise(r=>setTimeout(r,Math.min(80,Math.max(0,deadline-performance.now()))));continue;
      }
      this.context(s,obs);
      const observation=await this.publish(s,obs,SnapshotOptions.parse({}));
      if(!obs.treeError&&obs.elements.length>0&&performance.now()<deadline)return observation;
      lastError=obs.treeError??'控件树为空';
      await new Promise(r=>setTimeout(r,Math.min(100,Math.max(0,deadline-performance.now()))));
    }
    throw new DeviceRuntimeError('STARTUP_NOT_READY','启动观察未在预算内就绪：'+lastError);
  }

  private async publish(s:RuntimeSession,obs:Observation,options:z.infer<typeof SnapshotOptions>):Promise<RuntimeSnapshot> {
    obs=structuredClone(obs);
    this.context(s,obs);
    const snapshotId=id('snapshot'),previous=options.since?s.snapshots.get(options.since):s.current;
    if(options.since&&!previous)throw new DeviceRuntimeError('SNAPSHOT_EXPIRED','用于比较的观察已过期，请读取完整快照');
    const identity=(e:Element,nodes:Map<string,Element>)=>{
      const ancestors:unknown[]=[];let parent=e.parentId;const seen=new Set<string>();
      while(parent&&ancestors.length<12&&!seen.has(parent)){seen.add(parent);const p=nodes.get(parent);if(!p)break;ancestors.push([p.resourceId,p.text,p.description,p.className,p.bounds]);parent=p.parentId;}
      return JSON.stringify([e.resourceId,e.text,e.description,e.className,e.packageName,e.bounds,ancestors]);
    };
    const currentNodes=new Map(obs.elements.map(e=>[e.id,e])),oldNodes=new Map(previous?.native.elements.map(e=>[e.id,e])??[]);
    const oldKeys=new Map<string,string[]>();
    if(previous)for(const [ref,e] of previous.refs){const key=identity(e,oldNodes);oldKeys.set(key,[...(oldKeys.get(key)??[]),ref]);}
    const counts=new Map<string,number>();for(const e of obs.elements){const key=identity(e,currentNodes);counts.set(key,(counts.get(key)??0)+1);}
    const refs=new Map<string,Element>(),nativeRefs=new Map<string,string>();const all:RuntimeElement[]=obs.elements.map(e=>{
      const key=identity(e,currentNodes),candidates=oldKeys.get(key),ref=counts.get(key)===1&&candidates?.length===1?candidates[0]!:`@e${++s.nextRef}`;
      refs.set(ref,e);nativeRefs.set(e.id,ref);const {nativeId,...safe}=e;
      return{...safe,id:ref,ref,...(e.password?{text:'',description:''}:{})};
    });
    for(const e of all)if(e.parentId)e.parentId=nativeRefs.get(e.parentId);
    const visible=options.compact?all.filter(e=>e.clickable||e.scrollable||e.editable||e.text||e.description):all;
    const result:RuntimeSnapshot={absenceProof:obs.absenceProof,visibilityModel:obs.visibilityModel,id:snapshotId,sessionId:s.info.id,deviceId:obs.deviceId,appId:obs.appId,at:obs.at,width:obs.width,height:obs.height,rotation:obs.rotation,
      treeComplete:obs.treeComplete===true,treeScope:obs.treeScope??'unknown',source:obs.treeSource,treeError:obs.treeError,warnings:obs.warnings??[],
      captureStartedAt:obs.captureStartedAt,captureEndedAt:obs.captureEndedAt,deviceCapturedAtMs:obs.deviceCapturedAtMs,view:options.compact?'compact':'full',filteredElements:all.length-visible.length,
      elements:visible.slice(0,options.maxElements),totalElements:obs.elements.length,omittedElements:visible.length-Math.min(visible.length,options.maxElements),durationMs:obs.timings?.totalMs??0,
      screenshotState:!options.screenshot?'not_requested':obs.screenshot?'available':'unavailable'};
    if(options.screenshot&&obs.screenshot){const bytes=Buffer.from(obs.screenshot,'base64');result.screenshot={path:await this.journal.blob(s.info.id,snapshotId+'.png',bytes),sha256:bytesHash(bytes),width:obs.screenshotWidth??obs.width,height:obs.screenshotHeight??obs.height};}
    // Raw trees may include password values on some backends. Preserve only the
    // redacted semantic snapshot for such observations.
    if(!obs.elements.some(e=>e.password))await this.journal.blob(s.info.id,snapshotId+(obs.treeFormat==='json'?'.tree.json':'.xml'),obs.tree);
    if(options.since&&previous){
      const old=new Map(previous.public.elements.map(e=>[e.ref,e])),fresh=new Map(result.elements.map(e=>[e.ref,e]));
      result.delta={from:options.since,added:result.elements.filter(e=>!old.has(e.ref)),changed:result.elements.filter(e=>old.has(e.ref)&&hash(old.get(e.ref))!==hash(e)),removed:[...old.keys()].filter(ref=>!fresh.has(ref))};
    }
    const record={native:obs,public:result,refs};s.current=record;s.snapshots.set(snapshotId,record);
    while(s.snapshots.size>16)s.snapshots.delete(s.snapshots.keys().next().value!);
    s.info.lastSnapshotId=snapshotId;
    await this.journal.blob(s.info.id,snapshotId+'.json',JSON.stringify(result));
    return result;
  }

  private async observe(s:RuntimeSession,input:unknown){
    const options=SnapshotOptions.parse(input),start=performance.now();
    const obs=await this.native(s,'观察页面',()=>s.driver.observe({screenshot:options.screenshot}));
    const result=await this.publish(s,obs,options);result.durationMs=performance.now()-start;return result;
  }

  private async wait(s:RuntimeSession,input:unknown,outerDeadline=Infinity):Promise<RuntimeSnapshot> {
    const condition=WaitCondition.parse(input),deadline=Math.min(performance.now()+condition.timeoutMs,outerDeadline);
    let stableSince=0,lastKey='';s.current=undefined;
    while(performance.now()<deadline){
      this.guard(s);
      let obs:Observation;
      try{obs=await this.native(s,'等待目标状态',()=>s.driver.observe({screenshot:false,...(condition.state==='absent'?{query:condition.selector}:{})}),deadline);}
      catch(error){
        if(error instanceof ObservationUnavailableError){lastKey='';stableSince=0;await new Promise(r=>setTimeout(r,Math.min(80,Math.max(0,deadline-performance.now()))));continue;}
        // The budget may expire between the loop guard and the native guard.
        // No new read was dispatched in this case; retain a wait timeout, not an unknown mutation.
        if(error instanceof DeviceRuntimeError&&error.code==='BUDGET_EXHAUSTED'&&!s.pendingNative.size&&performance.now()>=deadline)break;
        throw error;
      }
      this.context(s,obs);
      if(performance.now()>=deadline)break;
      const evaluation=evaluateCondition(obs,condition);
      if(evaluation.status==='ambiguous')throw new DeviceRuntimeError('AMBIGUOUS_TARGET','目标不唯一，请限定所在卡片或容器');
      const matched=evaluation.status==='matched',key=evaluation.key??'';
      if(matched){if(lastKey!==key)stableSince=performance.now();lastKey=key;
        if(performance.now()-stableSince>=condition.stableMs)return this.publish(s,obs,SnapshotOptions.parse({compact:false,maxElements:3000}));
      }else{lastKey='';stableSince=0;}
      await new Promise(r=>setTimeout(r,Math.min(80,Math.max(1,deadline-performance.now()))));
    }
    throw new DeviceRuntimeError('WAIT_TIMEOUT','在明确等待预算内未证明目标状态；不会继续点击');
  }

  private async act(s:RuntimeSession,input:any){
    const v=operationInputs.act.parse(input);
    const record=s.snapshots.get(v.snapshotId);
    if(!record||s.current!==record)throw new DeviceRuntimeError('STALE_SNAPSHOT','控件引用必须来自本会话当前快照，页面已重新观察');
    const age=Date.now()-Date.parse(record.native.at);
    if(!Number.isFinite(age)||age< -1000||age>30000)throw new DeviceRuntimeError('SNAPSHOT_EXPIRED','观察时间不可信或已过期，请重新观察后操作');
    const target='ref'in v.action?record.refs.get(v.action.ref):undefined;
    const targetRef='ref'in v.action?v.action.ref:undefined;
    if(targetRef&&!record.public.elements.some(e=>e.ref===targetRef))throw new DeviceRuntimeError('REF_NOT_EXPOSED','该引用未包含在提供给调用者的快照中');
    if(v.action.type==='fill'&&v.action.selector){const matches=selectElements(record.native.elements,v.action.selector);if(matches.length!==1||matches[0]!.id!==target?.id)throw new DeviceRuntimeError('LOCATOR_REF_MISMATCH','输入定位器与快照目标不一致');}
    const native=toNativeAction(v.action,record.native,target);
    s.dispatchStarted=true;
    await this.native(s,'执行动作',()=>s.driver.act(native,structuredClone(record.native)));s.current=undefined;
    const dispatched=true;
    this.guard(s);
    const observation=v.observeAfter?await this.observe(s,{}):undefined;
    return{dispatched,observation,verification:'action-dispatched; business assertions are separate'};
  }

  private async webview(s:RuntimeSession,input:unknown){
    const {action}=operationInputs.webview.parse(input);
    if(!s.driver.webview)throw new DeviceRuntimeError('UNSUPPORTED_OPERATION','当前驱动没有可用的 WebView DOM 通道，未派发修改');
    const foreground=await this.native(s,'WebView 前台验证',()=>s.driver.observe({screenshot:false}));
    this.context(s,foreground);s.current=undefined;
    if(foreground.appId!==s.info.appId)throw new DeviceRuntimeError('FOREGROUND_CHANGED','WebView 必须属于当前前台会话 App，未派发修改');
    this.guard(s);
    const mutation=action.type==='click'||action.type==='fill';
    s.dispatchStarted=mutation;
    const result=await this.native(s,'WebView DOM 操作',()=>s.driver.webview!(s.info.appId,action));
    this.guard(s);
    return parseWebViewResult(action,result);
  }

  private async batch(s:RuntimeSession,input:unknown){
    const v=BatchRequest.parse(input),deadline=performance.now()+v.timeoutMs,steps:unknown[]=[];
    s.deadline=deadline;
    try{
    for(const [index,step] of v.steps.entries()){
      this.guard(s);if(performance.now()>=deadline)throw new DeviceRuntimeError('BATCH_TIMEOUT',`批量操作在第 ${index+1} 步前超时`,s.dispatchStarted);
      let result:unknown;
      if(step.kind==='observe')result=await this.observe(s,{screenshot:step.screenshot});
      else if(step.kind==='wait')result=await this.wait(s,step.condition,deadline);
      else if(step.kind==='tap'||step.kind==='fill'){
        // Drivers with current-context validation take another fresh observation
        // before dispatch. Repeating a stability observation here adds latency
        // without protecting the action against a later UI change.
        const snapshot=await this.wait(s,{selector:step.selector,state:'actionable',timeoutMs:step.timeoutMs,stableMs:s.driver.validatesCurrentContext?0:150},deadline);
        const target=selectElements(s.current!.native.elements,step.selector)[0]!;
        const ref=[...s.current!.refs].find(([,e])=>e.id===target.id)?.[0];if(!ref)throw new DeviceRuntimeError('TARGET_LOST','目标已变化');
        if(performance.now()>=deadline)throw new DeviceRuntimeError('BATCH_TIMEOUT','批次预算已耗尽，未派发下一动作');
        result=await this.act(s,{snapshotId:snapshot.id,action:{type:step.kind,ref,...(step.kind==='fill'?{text:step.text,selector:step.selector}:{})},observeAfter:false});
      }else{
        // Back/swipe/open-url have no element selector. A driver that validates
        // current context itself need not be preceded by another identical read.
        const current=s.current,age=current?Date.now()-Date.parse(current.native.at):Infinity;
        const snapshot=s.driver.validatesCurrentContext&&current&&!current.public.treeError&&age>=0&&age<5000
          ?current.public:await this.observe(s,{});const {kind,...args}=step;
        if(performance.now()>=deadline)throw new DeviceRuntimeError('BATCH_TIMEOUT','批次预算已耗尽，未派发下一动作');
        result=await this.act(s,{snapshotId:snapshot.id,action:{type:kind,...args},observeAfter:false});
      }
      const receipt={index,kind:step.kind,result};steps.push(receipt);
      await this.journal.blob(s.info.id,id('batch_step')+'.json',JSON.stringify(receipt));
    }
    return{steps,observation:await this.observe(s,{})};
    }catch(error){throw new BatchInterrupted(error,{steps,nextStep:steps.length});}
  }

  async execute(sessionId:string,requestId:string,method:keyof typeof operationInputs,input:unknown={}):Promise<OperationReceipt>{
    if(!/^[A-Za-z0-9_][A-Za-z0-9_.-]{0,159}$/.test(requestId))throw new DeviceRuntimeError('INVALID_REQUEST_ID','每次操作需要有效的唯一请求编号');
    const key=sessionId+'/'+requestId,requestHash=hash({method,input}),pending=this.requests.get(key);
    if(pending){if(pending.hash!==requestHash)throw new DeviceRuntimeError('REQUEST_REUSED','同一请求编号不能更换操作内容');return pending.promise;}
    const s=this.session(sessionId),cancelEpoch=s.cancelEpoch;
    const run=s.tail.catch(()=>{}).then(async()=>{
      const previous=await this.journal.receipt(sessionId,requestId);
      if(previous){if(previous.requestHash!==requestHash)throw new DeviceRuntimeError('REQUEST_REUSED','同一请求编号不能更换操作内容');return previous;}
      if(cancelEpoch!==s.cancelEpoch)throw new DeviceRuntimeError('CANCELLED','排队操作已取消，未派发新的设备指令');
      if(s.closing||s.info.state==='closed'||s.info.state==='closing')throw new DeviceRuntimeError('SESSION_CLOSED','设备会话正在结束或已结束');
      if(s.pendingNative.size&&!['files_pending','files_outcome','files_push_pending','files_push_outcome','files_source_status','files_pull_pending','files_pull_outcome','files_pull_chunk'].includes(method))throw new DeviceRuntimeError('NATIVE_PENDING','上次底层操作尚未返回，禁止发起新的设备指令');
      if(!['files_release','files_mutate','files_pending','files_outcome','files_ack','files_pull','files_push_pending','files_push_outcome','files_source_status','files_pull_pending','files_pull_outcome','files_pull_chunk','files_pull_ack','files_pull_remove','files_push','files_push_ack','files_push_cleanup','files_source_begin','files_source_write','files_source_seal','files_source_remove'].includes(method))s.driver.assertQuiescent?.();
      if(s.info.state==='needs_recovery'&&!['recover','files_release','files_pending','files_outcome','files_ack','files_push_pending','files_push_outcome','files_source_status','files_pull_pending','files_pull_outcome','files_pull_chunk','files_pull_ack','files_pull_remove','files_push_ack','files_push_cleanup','files_source_begin','files_source_write','files_source_seal','files_source_remove'].includes(method))throw new DeviceRuntimeError('RECOVERY_REQUIRED','上次结果未确认，请先恢复并重新观察');
      const previousRecovery=['files_release','files_pending','files_outcome','files_ack','files_push_pending','files_push_outcome','files_source_status','files_pull_pending','files_pull_outcome','files_pull_chunk','files_pull_ack','files_pull_remove','files_push_ack','files_push_cleanup','files_source_begin','files_source_write','files_source_seal','files_source_remove'].includes(method)&&s.info.state==='needs_recovery',previousError=s.info.error;
      s.cancelled=false;s.dispatchStarted=false;s.nativeCalls=0;s.deadline=undefined;s.info.state='busy';s.info.operation=method;s.info.updatedAt=timestamp();
      const receipt:OperationReceipt={id:requestId,sessionId,method,requestHash,status:'started',startedAt:timestamp()};
      try{await this.journal.session(s.info);await this.journal.operation(receipt);}
      catch(error){s.info.state='needs_recovery';s.info.error=String(error);throw new DeviceRuntimeError('JOURNAL_UNAVAILABLE','无法记录操作意图，未派发设备动作');}
      const start=performance.now();
      try {
        if(method==='snapshot')receipt.result=await this.observe(s,input);
        else if(method==='act')receipt.result=await this.act(s,input);
        else if(method==='wait')receipt.result=await this.wait(s,input);
        else if(method==='batch')receipt.result=await this.batch(s,input);
        else if(method==='webview')receipt.result=await this.webview(s,input);
        else if(method==='logs'){
          const options=AppLogRequest.parse(input);if(!s.driver.logs)throw new ActionRejectedError('当前驱动没有 App 日志通道');
          const abort=new AbortController();s.readAbort=abort;s.activeLogCapture=options.captureId;
          try{receipt.result=await this.native(s,'App 日志读取',async()=>{
            try{return validateAppLogCapture(await s.driver.logs!(s.info.appId,options,abort.signal),s.info.appId,s.info.device.platform,options);}
            finally{if(s.readAbort===abort){s.readAbort=undefined;s.activeLogCapture=undefined;}}
          },performance.now()+options.timeoutMs,options.mode==='follow'?options.timeoutMs:this.nativeTimeoutMs);}
          catch(error){abort.abort();if(!s.pendingNative.size&&s.readAbort===abort)s.readAbort=undefined;if(error instanceof AppLogCancelledError)throw new DeviceRuntimeError('CANCELLED',error.message);throw error;}
        }
        else if(method==='files'){
          const {request}=operationInputs.files.parse(input);if(!s.driver.files)throw new ActionRejectedError('当前驱动没有 App 文件通道');
          const abort=new AbortController();s.readAbort=abort;
          try{receipt.result=await this.native(s,'App 文件读取',async()=>{
            try{return validateAppFileCapture(await s.driver.files!(s.info.appId,request,abort.signal),s.info.appId,s.info.device.id,s.info.device.platform,request);}
            finally{if(s.readAbort===abort)s.readAbort=undefined;}
          });}
          catch(error){abort.abort();if(!s.pendingNative.size&&s.readAbort===abort)s.readAbort=undefined;if(error instanceof AppFileCancelledError)throw new DeviceRuntimeError('CANCELLED',error.message);throw error;}
        }
        else if(method==='files_mutate'||method==='files_pending'||method==='files_outcome'||method==='files_ack'){
          const scope={deviceId:s.info.device.id,appId:s.info.appId,platform:s.info.device.platform as 'android'|'ios'|'harmony'};
          if(method==='files_pending'){
            operationInputs.files_pending.parse(input);if(!s.driver.pendingFileMutations)throw new ActionRejectedError('当前驱动没有持久文件修改回执');
            receipt.result={outcomes:(await s.driver.pendingFileMutations(s.info.appId)).map(value=>validateAppFileMutationOutcome(value,scope))};
          }else if(method==='files_outcome'){
            const {mutationId}=operationInputs.files_outcome.parse(input);if(!s.driver.fileMutationOutcome)throw new ActionRejectedError('当前驱动没有单项文件修改回执查询');
            const outcome=await s.driver.fileMutationOutcome(s.info.appId,mutationId);
            receipt.result={outcome:outcome?validateAppFileMutationOutcome(outcome,scope):undefined};
            if(outcome&&outcome.request.mutationId!==mutationId)throw new Error('File outcome does not match the requested mutation ID');
          }else if(method==='files_ack'){
            const options=operationInputs.files_ack.parse(input);if(!s.driver.acknowledgeFileMutation)throw new ActionRejectedError('当前驱动没有文件修改确认与撤销通道');
            receipt.result=validateAppFileMutationOutcome(await this.native(s,'确认文件修改资源撤销',()=>s.driver.acknowledgeFileMutation!(s.info.appId,options.mutationId,options.acceptUnknown)),scope);
            if((receipt.result as any).request.mutationId!==options.mutationId||!(receipt.result as any).acknowledgedAt)throw new Error('File acknowledgment did not retain the requested outcome');
          }else{
            const {request}=operationInputs.files_mutate.parse(input);if(!s.driver.mutateFiles)throw new ActionRejectedError('当前驱动没有 App 文件修改通道');
            const abort=new AbortController();s.readAbort=abort;s.dispatchStarted=true;
            try{
              const outcome=validateAppFileMutationOutcome(await this.native(s,'App 文件修改',async()=>{
                try{return await s.driver.mutateFiles!(s.info.appId,request,abort.signal);}finally{if(s.readAbort===abort)s.readAbort=undefined;}
              }),scope,request);receipt.result=outcome;
              if(outcome.state==='rejected')throw new NativeAppFileMutationRejected(outcome.nativeCode);
              if(outcome.state!=='completed')throw new DeviceRuntimeError('FILE_MUTATION_OUTCOME_UNKNOWN','文件修改结果未确认，持久回执保留；检查 pending 后显式确认，不会重放',true);
            }catch(error){abort.abort();if(!s.pendingNative.size&&s.readAbort===abort)s.readAbort=undefined;throw error;}
          }
        }
        else if(['files_pull','files_pull_pending','files_pull_outcome','files_pull_chunk','files_pull_ack','files_pull_remove'].includes(method)){
          const scope={deviceId:s.info.device.id,appId:s.info.appId,platform:s.info.device.platform as 'android'|'ios'|'harmony'};
          const outcome=async(transferId:string)=>{
            if(!s.driver.filePullOutcome)throw new ActionRejectedError('当前驱动没有持久完整拉取回执');
            const raw=await s.driver.filePullOutcome(s.info.appId,transferId),value=raw?validateAppFilePullOutcome(raw,scope):undefined;
            if(value&&value.request.transferId!==transferId)throw Error('Pull outcome belongs to another transfer ID');return value;
          };
          if(method==='files_pull_pending'){
            operationInputs.files_pull_pending.parse(input);if(!s.driver.pendingFilePulls)throw new ActionRejectedError('当前驱动没有持久完整拉取回执');
            receipt.result={outcomes:validatePendingAppFilePullOutcomes(await s.driver.pendingFilePulls(s.info.appId),scope)};
          }else if(method==='files_pull_outcome'){
            const {transferId}=operationInputs.files_pull_outcome.parse(input);receipt.result={outcome:await outcome(transferId)};
          }else if(method==='files_pull_chunk'){
            const options=operationInputs.files_pull_chunk.parse(input);if(!s.driver.readFilePullChunk)throw new ActionRejectedError('当前驱动没有有界完整文件导出通道');
            const retained=await outcome(options.transferId);if(!retained||retained.state!=='completed'||retained.artifactRemovedAt)throw new ActionRejectedError('没有保留的完整拉取产物');
            receipt.result=validateAppFilePullChunk(await this.native(s,'读取完整拉取产物分块',()=>s.driver.readFilePullChunk!(s.info.appId,options.transferId,options.offset,options.maxBytes)),options,retained);
          }else if(method==='files_pull_ack'||method==='files_pull_remove'){
            const options=method==='files_pull_ack'?operationInputs.files_pull_ack.parse(input):operationInputs.files_pull_remove.parse(input);
            if(method==='files_pull_ack'?!s.driver.acknowledgeFilePull:!s.driver.removeFilePullArtifact)throw new ActionRejectedError('当前驱动没有完整拉取撤销确认或产物清理通道');
            s.dispatchStarted=true;
            const raw=await this.native(s,'确认完整拉取资源或清理私有产物',()=>method==='files_pull_ack'?s.driver.acknowledgeFilePull!(s.info.appId,options.transferId,true):s.driver.removeFilePullArtifact!(s.info.appId,options.transferId));
            const value=validateAppFilePullOutcome(raw,scope);if(value.request.transferId!==options.transferId||method==='files_pull_ack'&&!value.acknowledgedAt||method==='files_pull_remove'&&!value.artifactRemovedAt)throw Error('Pull acknowledgment/cleanup did not retain the requested outcome');receipt.result=value;
          }else{
            const {request}=operationInputs.files_pull.parse(input);if(!s.driver.pullFile)throw new ActionRejectedError('当前驱动没有完整 App 文件拉取通道');
            const abort=new AbortController();s.readAbort=abort;s.dispatchStarted=true;
            try{
              const value=validateAppFilePullOutcome(await this.native(s,'完整 App 文件拉取',async()=>{
                try{return await s.driver.pullFile!(s.info.appId,request,abort.signal);}finally{if(s.readAbort===abort)s.readAbort=undefined;}
              },performance.now()+request.timeoutMs,request.timeoutMs),scope,request);receipt.result=value;
              if(value.state!=='completed')throw new DeviceRuntimeError('FILE_PULL_OUTCOME_UNKNOWN','完整拉取结果未确认；按原编号检查回执，撤销确认前不得重新拉取',true);
            }catch(error){abort.abort();if(!s.pendingNative.size&&s.readAbort===abort)s.readAbort=undefined;throw error;}
          }
        }
        else if(method.startsWith('files_source_')){
          const scope={deviceId:s.info.device.id,appId:s.info.appId,platform:s.info.device.platform as 'android'|'ios'|'harmony'},store=new AppFileSourceStore(scope);
          if(method==='files_source_begin')receipt.result=await store.begin(operationInputs.files_source_begin.parse(input));
          else if(method==='files_source_write')receipt.result=await store.write(operationInputs.files_source_write.parse(input));
          else if(method==='files_source_seal')receipt.result=await store.seal(operationInputs.files_source_seal.parse(input).sourceId);
          else if(method==='files_source_status')receipt.result={source:await store.status(operationInputs.files_source_status.parse(input).sourceId)};
          else if(method==='files_source_remove'){
            const {sourceId}=operationInputs.files_source_remove.parse(input);if((await new AppFilePushLedger(scope).pending()).some(v=>v.request.sourceId===sourceId))throw new ActionRejectedError('A retained upload still owns this source; inspect and acknowledge first');receipt.result=await store.remove(sourceId);
          }
        }
        else if(['files_push','files_push_pending','files_push_outcome','files_push_ack','files_push_cleanup'].includes(method)){
          const scope={deviceId:s.info.device.id,appId:s.info.appId,platform:s.info.device.platform as 'android'|'ios'|'harmony'};
          if(method==='files_push_pending'){
            operationInputs.files_push_pending.parse(input);if(!s.driver.pendingFilePushes)throw new ActionRejectedError('当前驱动没有上传回执');const values=(await s.driver.pendingFilePushes(s.info.appId)).map(v=>validateAppFilePushOutcome(v,scope));if(values.some(v=>!['intent','unknown'].includes(v.state)||v.acknowledgedAt)||new Set(values.map(v=>v.request.transferId)).size!==values.length)throw Error('Invalid pending upload inventory');receipt.result={outcomes:values};
          }else if(method==='files_push_outcome'){
            const {transferId}=operationInputs.files_push_outcome.parse(input);if(!s.driver.filePushOutcome)throw new ActionRejectedError('当前驱动没有上传回执查询');const raw=await s.driver.filePushOutcome(s.info.appId,transferId),outcome=raw?validateAppFilePushOutcome(raw,scope):undefined;if(outcome&&outcome.request.transferId!==transferId)throw Error('Foreign upload outcome');receipt.result={outcome};
          }else if(method==='files_push_cleanup'){
            const {transferId}=operationInputs.files_push_cleanup.parse(input);if(!s.driver.cleanupFilePush)throw new ActionRejectedError('当前驱动没有上传产物清理');s.dispatchStarted=true;const value=validateAppFilePushOutcome(await this.native(s,'清理原上传产物',()=>s.driver.cleanupFilePush!(s.info.appId,transferId)),scope);if(value.request.transferId!==transferId||!value.artifactsRemovedAt)throw Error('Upload cleanup did not retain original outcome');receipt.result=value;
          }else if(method==='files_push_ack'){
            const {transferId,acceptUnknown}=operationInputs.files_push_ack.parse(input);if(!s.driver.acknowledgeFilePush)throw new ActionRejectedError('当前驱动没有上传撤销确认');s.dispatchStarted=true;const value=validateAppFilePushOutcome(await this.native(s,'确认原上传资源撤销',()=>s.driver.acknowledgeFilePush!(s.info.appId,transferId,acceptUnknown)),scope);if(value.request.transferId!==transferId||!value.acknowledgedAt)throw Error('Upload acknowledgment did not retain original result');receipt.result=value;
          }else{
            const {request}=operationInputs.files_push.parse(input);if(!s.driver.pushFile)throw new ActionRejectedError('当前驱动没有 App 上传通道');const abort=new AbortController();s.readAbort=abort;s.dispatchStarted=true;
            try{const outcome=validateAppFilePushOutcome(await this.native(s,'主机到 App 文件上传',async()=>{try{return await s.driver.pushFile!(s.info.appId,request,abort.signal);}finally{if(s.readAbort===abort)s.readAbort=undefined;}},performance.now()+request.timeoutMs,request.timeoutMs),scope,request);receipt.result=outcome;if(outcome.state==='rejected')throw new NativeAppFilePushRejected(outcome.nativeCode);if(outcome.state!=='completed')throw new DeviceRuntimeError('FILE_PUSH_OUTCOME_UNKNOWN','上传结果未确认；按原编号查回并确认，不会重复上传',true);}
            catch(error){abort.abort();if(!s.pendingNative.size&&s.readAbort===abort)s.readAbort=undefined;throw error;}
          }
        }
        else if(method==='files_prepare'||method==='files_release'){
          const preparing=method==='files_prepare',options=operationInputs[method].parse(input);
          if(preparing?!s.driver.prepareFiles:!s.driver.releaseFiles)throw new ActionRejectedError('当前驱动没有显式 App 文件工具生命周期');
          const abort=new AbortController();s.readAbort=abort;s.dispatchStarted=true;
          try{receipt.result=await this.native(s,preparing?'准备 App 文件工具':'释放 App 文件工具',async()=>{
            try{
              const result=preparing?await s.driver.prepareFiles!(s.info.appId,options,abort.signal):await s.driver.releaseFiles!(s.info.appId);
              const value=(preparing?AppFilePreparation:AppFileRelease).parse(result);
              const expected=({android:'android-run-as',harmony:'harmony-debug-bundle'} as Record<string,string>)[s.info.device.platform];
              if(value.appId!==s.info.appId||value.deviceId!==s.info.device.id||value.source!==expected)throw new Error('App file lifecycle result belongs to another App/device');return value;
            }finally{if(s.readAbort===abort)s.readAbort=undefined;}
          });}catch(error){abort.abort();if(!s.pendingNative.size&&s.readAbort===abort)s.readAbort=undefined;if(error instanceof AppFileCancelledError)throw new DeviceRuntimeError('CANCELLED',error.message);throw error;}
        }
        else if(method==='recover'){
          s.current=undefined;s.snapshots.clear();if(s.driver.reconnect)await this.native(s,'恢复连接',()=>s.driver.reconnect!(s.info.appId));
          receipt.result={observation:await this.readyObservation(s,operationInputs.recover.parse(input).timeoutMs),replayedActions:0};
        }else throw new DeviceRuntimeError('UNKNOWN_METHOD','不支持的设备操作');
        receipt.status='completed';receipt.dispatched=s.dispatchStarted;s.info.state=previousRecovery?'needs_recovery':'ready';if(previousRecovery)s.info.error=previousError;else delete s.info.error;
      }catch(error){
        const failure=error instanceof BatchInterrupted?error.failure:error;
        if(error instanceof BatchInterrupted)receipt.result=error.partial;
        const rejected=failure instanceof z.ZodError&&!s.nativeCalls||failure instanceof ActionRejectedError||failure instanceof DeviceRuntimeError&&!failure.dispatched&&failure.code!=='NATIVE_TIMEOUT';
        const cancelled=failure instanceof DeviceRuntimeError&&failure.code==='CANCELLED';
        receipt.status=cancelled?'cancelled':rejected?'rejected':'unknown';receipt.dispatched=failure instanceof ActionRejectedError&&!(error instanceof BatchInterrupted)?false:s.dispatchStarted;
        receipt.error=String(error);if(failure instanceof DeviceRuntimeError)receipt.errorCode=failure.code;s.info.error=receipt.error;
        s.info.state=method==='recover'||receipt.status==='unknown'||receipt.dispatched?'needs_recovery':'ready';
        if(previousRecovery){s.info.state='needs_recovery';s.info.error=previousError;}
        if(s.nativeCalls||s.dispatchStarted)s.current=undefined;
      }
      if(s.closing)s.info.state='closing';
      receipt.nativeCalls=s.nativeCalls;receipt.endedAt=timestamp();receipt.durationMs=performance.now()-start;delete s.info.operation;s.info.updatedAt=timestamp();
      try{await this.journal.operation(receipt);await this.journal.session(s.info);}
      catch(error){s.info.state='needs_recovery';s.info.error=String(error);throw new DeviceRuntimeError('RECEIPT_UNAVAILABLE','操作回执未能持久化，请先检查现场；不能重试动作',s.dispatchStarted);}
      return JSON.parse(JSON.stringify(receipt)) as OperationReceipt;
    });
    s.tail=run;this.requests.set(key,{hash:requestHash,promise:run});
    try{return await run;}finally{this.requests.delete(key);}
  }

  cancelLogs(sessionId:string,captureId:string){const s=this.session(sessionId);AppLogCaptureId.parse(captureId);if(s.info.operation!=='logs'||s.activeLogCapture!==captureId||!s.readAbort)throw new DeviceRuntimeError('LOG_CAPTURE_NOT_ACTIVE','该编号没有活跃日志采集，未取消其他操作');s.readAbort.abort();return{captureId,cancelRequested:true};}
  cancel(sessionId:string){const s=this.session(sessionId);s.cancelEpoch++;s.cancelled=true;s.readAbort?.abort();return{sessionId,cancelRequested:true,operation:s.info.operation,note:'已派发的系统动作不能撤销；后续步骤停止'};}
  async close(sessionId:string){
    if(!this.sessions.has(sessionId)){
      const saved=(await this.journal.sessions()).find(s=>s.id===sessionId);
      if(saved?.state==='closed')return saved;
    }
    const s=this.session(sessionId);
    if(s.closingPromise)return s.closingPromise;
    s.closingPromise=(async()=>{
      s.cancelled=true;s.closing=true;s.readAbort?.abort();s.info.state='closing';await s.tail.catch(()=>{});
    s.info.state='closing';
    if(s.pendingNative.size){
      let timer:NodeJS.Timeout|undefined;
      try{await Promise.race([Promise.allSettled([...s.pendingNative]),new Promise<void>(resolve=>{timer=setTimeout(resolve,1000);})]);}
      finally{if(timer)clearTimeout(timer);}
    }
    if(s.pendingNative.size){await this.journal.session(s.info);throw new DeviceRuntimeError('NATIVE_PENDING','底层调用尚未结束，设备占用保持，不能让另一任务接管');}
    try{await s.driver.close?.();await s.lock.release();s.info.state='closed';delete s.info.error;}
    catch(error){s.info.state='needs_recovery';s.info.error=String(error);await this.journal.session(s.info);throw error;}
    s.info.updatedAt=timestamp();await this.journal.session(s.info);this.sessions.delete(sessionId);return structuredClone(s.info);
    })();
    try{return await s.closingPromise;}finally{if(this.sessions.has(sessionId))s.closingPromise=undefined;}
  }
  get activeSessionCount(){return this.sessions.size;}
  async shutdown(releaseOwner=true){
    this.stopping=true;
    await this.initialization?.catch(()=>{});
    const errors:unknown[]=[];for(const key of [...this.sessions.keys()])try{await this.close(key);}catch(e){errors.push(String(e));}
    if(!this.sessions.size&&releaseOwner){await this.runtimeOwner.release();this.initialization=undefined;}
    return{closed:this.sessions.size===0,errors};
  }
}
