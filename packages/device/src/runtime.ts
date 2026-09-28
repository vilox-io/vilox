import {createHash} from 'node:crypto';
import {z} from 'zod';
import {devices,driverFor} from './index.js';
import type {Driver} from './driver.js';
import type {Action,Device,Element,Observation} from './contracts.js';
import {DeviceLock} from './lease.js';
import {DeviceJournal} from './runtime-store.js';
import {ActionRejectedError} from './errors.js';
import {operationInputs} from './operations.js';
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
  cancelled:boolean;cancelEpoch:number;closing:boolean;dispatchStarted:boolean;pendingNative:Set<Promise<unknown>>;nativeCalls:number;deadline?:number;closingPromise?:Promise<DeviceSessionInfo>;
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
        for(const saved of await this.journal.sessions())if(saved.state!=='closed') {
          saved.state='needs_recovery';saved.error='原运行时已退出；旧控件引用无效。请建立新会话并重新观察，不自动重放未确认动作。';
          saved.updatedAt=timestamp();await this.journal.session(saved);
          for(const receipt of await this.journal.operations(saved.id))if(receipt.status==='started'){
            receipt.status='unknown';receipt.error='原运行时中断，未确认动作派发结果；没有自动重放';receipt.endedAt=timestamp();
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
  private async native<T>(s:RuntimeSession,name:string,fn:()=>Promise<T>,readDeadline=Infinity):Promise<T> {
    this.guard(s);
    const deadline=Math.min(s.deadline??Infinity,readDeadline);
    if(performance.now()>=deadline)throw new DeviceRuntimeError('BUDGET_EXHAUSTED','操作预算已耗尽，未派发新的设备指令',s.dispatchStarted);
    const timeout=Math.min(this.nativeTimeoutMs,Math.max(1,deadline-performance.now()));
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
    const device=found[0]!,driver=this.makeDriver(device),lock=new DeviceLock();
    await lock.acquire(this.journal,device.id);
    if(this.stopping){await lock.release();throw new DeviceRuntimeError('RUNTIME_CLOSED','运行时已停止，未启动设备操作');}
    const now=timestamp(),info:DeviceSessionInfo={id:id('device_session'),device,appId:v.appId,allowedAppIds:[...new Set([v.appId,...v.allowedAppIds])],owner:v.owner,createdAt:now,updatedAt:now,state:'opening'};
    const s:RuntimeSession={info,driver,lock,tail:Promise.resolve(),snapshots:new Map(),nextRef:0,cancelled:false,cancelEpoch:0,closing:false,dispatchStarted:false,pendingNative:new Set(),nativeCalls:0};
    this.sessions.set(info.id,s);
    try {
      await this.journal.session(info);
      if(v.launch!=='none'){s.dispatchStarted=true;await this.native(s,'启动应用',()=>driver.launch(v.appId,v.launch==='restart'));}
      const observation=await this.readyObservation(s,v.startupTimeoutMs);
      info.state='ready';info.updatedAt=timestamp();await this.journal.session(info);return{...structuredClone(info),observation};
    }catch(error){
      info.error=String(error);info.state='needs_recovery';await this.journal.session(info).catch(()=>{});
      if(!s.pendingNative.size){try{await driver.close?.();}finally{await lock.release();this.sessions.delete(info.id);}}
      throw new DeviceRuntimeError('OPEN_FAILED',`建立设备会话失败（${info.id}）：${String(error)}`,s.dispatchStarted);
    }
  }

  private async readyObservation(s:RuntimeSession,timeoutMs:number){
    const deadline=performance.now()+timeoutMs;let lastError='尚无有效控件树';
    while(performance.now()<deadline){
      const obs=await this.native(s,'就绪观察',()=>s.driver.observe({screenshot:false}),deadline);this.context(s,obs);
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
    const result:RuntimeSnapshot={visibilityModel:obs.visibilityModel,id:snapshotId,sessionId:s.info.id,deviceId:obs.deviceId,appId:obs.appId,at:obs.at,width:obs.width,height:obs.height,rotation:obs.rotation,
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
      try{obs=await this.native(s,'等待目标状态',()=>s.driver.observe({screenshot:false}),deadline);}
      catch(error){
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
        const snapshot=await this.wait(s,{selector:step.selector,state:'actionable',timeoutMs:step.timeoutMs,stableMs:150},deadline);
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

  async execute(sessionId:string,requestId:string,method:'snapshot'|'act'|'wait'|'batch'|'recover',input:unknown={}):Promise<OperationReceipt>{
    if(!/^[A-Za-z0-9_][A-Za-z0-9_.-]{0,159}$/.test(requestId))throw new DeviceRuntimeError('INVALID_REQUEST_ID','每次操作需要有效的唯一请求编号');
    const key=sessionId+'/'+requestId,requestHash=hash({method,input}),pending=this.requests.get(key);
    if(pending){if(pending.hash!==requestHash)throw new DeviceRuntimeError('REQUEST_REUSED','同一请求编号不能更换操作内容');return pending.promise;}
    const s=this.session(sessionId),cancelEpoch=s.cancelEpoch;
    const run=s.tail.catch(()=>{}).then(async()=>{
      const previous=await this.journal.receipt(sessionId,requestId);
      if(previous){if(previous.requestHash!==requestHash)throw new DeviceRuntimeError('REQUEST_REUSED','同一请求编号不能更换操作内容');return previous;}
      if(cancelEpoch!==s.cancelEpoch)throw new DeviceRuntimeError('CANCELLED','排队操作已取消，未派发新的设备指令');
      if(s.closing||s.info.state==='closed'||s.info.state==='closing')throw new DeviceRuntimeError('SESSION_CLOSED','设备会话正在结束或已结束');
      if(s.pendingNative.size)throw new DeviceRuntimeError('NATIVE_PENDING','上次底层操作尚未返回，禁止发起新的设备指令');
      if(s.info.state==='needs_recovery'&&method!=='recover')throw new DeviceRuntimeError('RECOVERY_REQUIRED','上次结果未确认，请先恢复并重新观察');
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
        else if(method==='recover'){
          s.current=undefined;s.snapshots.clear();if(s.driver.reconnect)await this.native(s,'恢复连接',()=>s.driver.reconnect!(s.info.appId));
          receipt.result={observation:await this.readyObservation(s,operationInputs.recover.parse(input).timeoutMs),replayedActions:0};
        }else throw new DeviceRuntimeError('UNKNOWN_METHOD','不支持的设备操作');
        receipt.status='completed';receipt.dispatched=s.dispatchStarted;s.info.state='ready';delete s.info.error;
      }catch(error){
        const failure=error instanceof BatchInterrupted?error.failure:error;
        if(error instanceof BatchInterrupted)receipt.result=error.partial;
        const rejected=failure instanceof z.ZodError&&!s.nativeCalls||failure instanceof ActionRejectedError||failure instanceof DeviceRuntimeError&&!failure.dispatched&&failure.code!=='NATIVE_TIMEOUT';
        const cancelled=failure instanceof DeviceRuntimeError&&failure.code==='CANCELLED';
        receipt.status=cancelled?'cancelled':rejected?'rejected':'unknown';receipt.dispatched=failure instanceof ActionRejectedError&&!(error instanceof BatchInterrupted)?false:s.dispatchStarted;
        receipt.error=String(error);if(failure instanceof DeviceRuntimeError)receipt.errorCode=failure.code;s.info.error=receipt.error;
        s.info.state=method==='recover'||receipt.status==='unknown'||receipt.dispatched?'needs_recovery':'ready';if(s.nativeCalls||s.dispatchStarted)s.current=undefined;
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

  cancel(sessionId:string){const s=this.session(sessionId);s.cancelEpoch++;s.cancelled=true;return{sessionId,cancelRequested:true,operation:s.info.operation,note:'已派发的系统动作不能撤销；后续步骤停止'};}
  async close(sessionId:string){
    if(!this.sessions.has(sessionId)){
      const saved=(await this.journal.sessions()).find(s=>s.id===sessionId);
      if(saved?.state==='closed')return saved;
    }
    const s=this.session(sessionId);
    if(s.closingPromise)return s.closingPromise;
    s.closingPromise=(async()=>{
      s.cancelled=true;s.closing=true;s.info.state='closing';await s.tail.catch(()=>{});
    s.info.state='closing';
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
