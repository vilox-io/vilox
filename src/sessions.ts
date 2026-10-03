import {AppFilePushRequest,AppFileSourceSpec,AppFileSourceChunk,AppFileSourceId} from '@vela/device/protocol';
import {AppFileSourceStore,AppFilePushLedger,validateAppFilePushOutcome} from '@vela/device/integration';
import {AppFilePullRequest,AppFileTransferId,AppFilePullChunkRequest} from '@vela/device/protocol';
import type {AppFilePullOutcome} from '@vela/device/protocol';
import {createHash} from 'node:crypto';
import {z} from 'zod';
import {validateAppFilePullOutcome,validateAppFilePullChunk,validatePendingAppFilePullOutcomes} from '@vela/device/integration';
import {AppLogRequest,AppLogCaptureId} from '@vela/device/protocol';
import {validateAppLogCapture} from '@vela/device/integration';
import {AppFileRequest,AppFilePreparationOptions,AppFilePreparation,AppFileRelease} from '@vela/device/protocol';
import {validateAppFileCapture} from '@vela/device/integration';
import {AppFileMutationRequest,AppFileMutationId} from '@vela/device/protocol';
import {validateAppFileMutationOutcome} from '@vela/device/integration';
import {resolveBuildSelection,freezeBuildSelection,validateOwnerBuild,assertInstalledBuild,assertRunBuild,buildProofScope,type BuildSelection} from './app-build-binding.js';
import {bindChecks} from './check-bindings.js';
import {executionMode,type ExecutionMode} from './external-host.js';
import {needsNetworkEvidence,needsMockInput} from './evidence-capabilities.js';
import {videoFrameWindow} from '@vela/device/integration';
import {checkWindow,windowNetwork} from './check-window.js';
import {setTimeout as delay} from 'node:timers/promises';
import {TargetChangedError} from '@vela/device/integration';
import {scrollToTarget} from '@vela/device/integration';
import {WebViewAction} from '@vela/device/integration';
import {waitForTarget,TargetWaitError} from '@vela/device/selectors';
import {BatchStepsSchema,VisualAnchorRequest,BatchVisualTargetsSchema} from './batch.js';
import {sameTargetRegion,findTargetRegion} from '@vela/device/integration';
import type { Element, Action, Check, CheckResult, Device, Observation, Project, RunRecord, TestCase, Scenario } from './contracts.js';
import { aggregate } from './contracts.js';
import { ActionRejectedError, DeviceLock, driverFor, type Driver } from './devices.js';
import { Store, digest, id } from './store.js';
import { evaluate } from './oracles.js';
import { NetworkWorker } from './network.js';
import { createScenario } from './scenarios.js';
import { AndroidProxyLease,ProxyEvidenceError } from './proxy-lease.js';

interface Session { hostExecutionMode:ExecutionMode; filePushActive?:string; filePullActive?:string; readAbort?:AbortController; logCaptureActive?:string; visualAbort:AbortController; debug?:boolean; recoveryRequired?:boolean; cleanupOnly?:boolean; adjudicated?:boolean; executionError?:string; cleanupTargetStatus?:RunRecord['status']; cleanupTargetVerdict?:RunRecord['verdict']; driverClosed?:boolean; batchToken?:symbol; finalizing?:Promise<RunRecord>; done:Promise<RunRecord>; resolveDone:(run:RunRecord)=>void; rejectDone:(error:unknown)=>void; doneSettled:boolean; actions:number; timer?:ReturnType<typeof setTimeout>; cancelReason?:string; network?:NetworkWorker; proxy?:AndroidProxyLease; scenario?:Scenario; run:RunRecord; project:Project; driver:Driver; lock:DeviceLock; observation?:Observation; checks:Check[]; checkResults:CheckResult[]; stopCapture?:()=>Promise<string[]>; busy:boolean; }
type CleanupAttempt={resources:string[];evidenceErrors:string[];files:string[]};
interface BatchStepResult {index:number;type:string;elapsedMs?:number;check?:CheckResult}
export interface BatchResult {
  status:'completed'|'paused';completedSteps:number;results:BatchStepResult[];run?:RunRecord;
  reason?:string;failure?:{code:string;dispatched:boolean;diagnostic:TargetWaitError['diagnostic']&{deviceEvidence?:Record<string,unknown>;diagnosticError?:string}};
  observation?:ReturnType<HostSessions['publicObservation']>;observationError?:string;pendingReviewCheckIds?:string[];
  preparedVisualTargets?:Array<{name:string;anchorId:string;observationId:string;validatedObservationId:string}>;targetPreparationMs?:number;
}
export type AppFilePullConsumer<T>=(outcome:Extract<AppFilePullOutcome,{state:'completed'}>,chunks:AsyncIterable<Buffer>,signal:AbortSignal)=>Promise<T>;
export class HostSessions {
  private items=new Map<string,Session>();
  private visualAnchors=new Map<string,Map<string,{observation:Observation;x:number;y:number;searchRadiusPx:number}>>();
  constructor(readonly store:Store,private visual?:(runId:string,project:Project,check:Check,obs:Observation,signal?:AbortSignal)=>Promise<CheckResult>,private makeDriver:(device:Device)=>Driver=driverFor,private makeNetwork:(store:Store,runId:string)=>NetworkWorker=(store,runId)=>new NetworkWorker(store,runId),private makeProxyLease:(store:Store,device:Device)=>AndroidProxyLease=(store,device)=>new AndroidProxyLease(store,device)){}
  private async capture(runId:string,driver:Driver,screenshotRequested=false,treeRequested=true){
    const obs=await driver.observe({screenshot:screenshotRequested,tree:treeRequested});const screenshot=obs.screenshot?await this.store.blob(runId,obs.id+'.png',Buffer.from(obs.screenshot,'base64')):undefined;
    const tree=await this.store.blob(runId,obs.id+(obs.treeFormat==='json'?'.json':'.xml'),obs.tree);
    await this.store.event(runId,'observation',{...obs,screenshot,tree});return obs;
  }
  publicObservation(obs:Observation,runId:string){const elements=obs.elements.filter(e=>(!e.packageName||e.packageName===obs.appId)&&(e.clickable||e.scrollable||e.text||e.description));return{...obs,totalElements:obs.elements.length,elements,screenshot:obs.screenshot?`runs/${runId}/${obs.id}.png`:undefined,tree:`runs/${runId}/${obs.id}.${obs.treeFormat==='json'?'json':'xml'}`};}
  async create(project:Project,device:Device,checks:Check[]=[],binding?:{suiteId:string;testCase:TestCase},networkSetup?:{scenario?:Scenario;configureDeviceProxy:boolean},coldStart=false,debug=false,options:BuildSelection&{executionMode?:ExecutionMode}={}){
    const selected=await resolveBuildSelection(this.store,project,options.buildId,options.buildBinding);
    if(project.platform!==device.platform)throw new Error('设备平台与项目不匹配');
    if(binding&&(binding.testCase.unresolved.length||binding.testCase.preconditions.length))throw new Error('存在未验证的前提：应由 AI 将可观察前提编译为初始步骤与固定检查，无法证明的条件保持阻塞。');
    if(networkSetup&&device.platform!=='android')throw new Error(`${device.platform} 当前不支持网络代理与 Mock；请关闭网络采集后执行界面用例`);
    if(!networkSetup&&checks.some(needsNetworkEvidence))throw new Error('用例需要网络证据，当前会话没有抓包；不能以空流量判定通过');
    if(networkSetup&&!networkSetup.configureDeviceProxy)throw new Error('需要明确选择为本次测试配置并恢复设备代理');
    if(networkSetup?.scenario&&networkSetup.scenario.projectId!==project.id)throw new Error('Mock 场景不属于当前项目');
    const scene=networkSetup?(networkSetup.scenario??createScenario(project.id,'全程网络采集',[])):undefined;
    const resolvedChecks=bindChecks(checks,scene),driver=this.makeDriver(device),lock=new DeviceLock();
    const hostExecutionMode=executionMode(options.executionMode);
    const frozen=structuredClone({...selected,project,checks,resolvedChecks,case:binding?.testCase,scenario:scene,executionMode:'host-driven',hostExecutionMode,coldStart,debug});
    const run:RunRecord&BuildSelection&{hostExecutionMode:ExecutionMode}={...selected,hostExecutionMode,id:id('session'),projectId:project.id,suiteId:binding?.suiteId??(debug?'debug-session':'host-session'),caseId:binding?.testCase.id,executionMode:'host',device,startedAt:new Date().toISOString(),status:'running',verdict:'inconclusive',contractHash:digest(frozen),results:[]};
    let resolveDone!:(run:RunRecord)=>void,rejectDone!:(error:unknown)=>void;const done=new Promise<RunRecord>((resolve,reject)=>{resolveDone=resolve;rejectDone=reject;});void done.catch(()=>{});
    const s:Session={hostExecutionMode,visualAbort:new AbortController(),debug,cleanupOnly:true,adjudicated:true,done,resolveDone,rejectDone,doneSettled:false,run,project,driver,lock,checks:resolvedChecks,checkResults:[],busy:true,actions:0,scenario:scene};
    let nativeResourcesAcquired=false;
    try{
      await freezeBuildSelection(this.store,run.id,selected);
      await this.store.put('runs',run.id,run);
      await lock.acquire(this.store,device.id);
      // Admission is read-only under the device lease. In particular, do not
      // recover/close preexisting native file tools until the bytes are accepted.
      let appIdentity:Record<string,unknown>={status:'not_provided'},identityError:unknown;
      try{
        if(driver.appIdentity)appIdentity=await driver.appIdentity(project.appId,selected.buildBinding?{strong:true}:undefined)??{status:'not_provided'};
        if(selected.buildBinding)assertInstalledBuild(selected.buildBinding,device,appIdentity);
      }catch(error){identityError=error;if(appIdentity.status==='not_provided')appIdentity={status:'unavailable',appId:project.appId,error:String(error)};}
      const buildAdmission=selected.buildBinding?{accepted:identityError===undefined,proofScope:buildProofScope(selected.buildBinding),...(identityError===undefined?{}:{reason:String(identityError)})}:undefined;
      const runtimeContext=identityError===undefined&&driver.runtimeContext?await driver.runtimeContext(project.appId):null;
      const contract={...frozen,appIdentity,runtimeContext,...(selected.buildBinding?{intendedAppIdentity:selected.buildBinding,buildAdmission}:{})};
      run.contractHash=digest(contract);
      await this.store.put('runs',run.id,run);await this.store.put(`runs/${run.id}`,'contract',contract,true);
      if(buildAdmission)await this.store.put('build-admissions',run.id,{...selected,runId:run.id,contractHash:run.contractHash,appIdentity,...buildAdmission},true);
      await this.store.event(run.id,'app_identity',appIdentity);
      if(identityError!==undefined)throw identityError;
      if(driver.recoverFileResources){nativeResourcesAcquired=true;await driver.recoverFileResources();}
      driver.assertQuiescent?.();
      if(networkSetup){
        s.network=this.makeNetwork(this.store,run.id);await s.network.activate(scene!,project.schemaPath);
        s.proxy=this.makeProxyLease(this.store,device);await s.proxy.attach(run.id,s.network.info!.proxy);
        await this.store.event(run.id,'scenario_activated',{id:scene!.id,hash:scene!.hash});
      }
      if(debug){
        if(driver.startPreview)nativeResourcesAcquired=true;
        const stopPreview=await driver.startPreview?.(run.id);
        s.stopCapture=async()=>{await stopPreview?.();return[];};
        await this.store.event(run.id,'debug_capture_started',{appId:project.appId,launchPerformed:false,preview:stopPreview?'on-demand':'unavailable',recording:false});
      }
      else{
        nativeResourcesAcquired=true;
        s.stopCapture=await driver.startCapture(this.store,run.id);await this.store.event(run.id,'app_launch_requested',{appId:project.appId,coldStart,clearsData:false});
        const launch=await driver.launch(project.appId,coldStart);await this.store.event(run.id,'app_launched',{appId:project.appId,coldStart,mode:launch?.mode??'driver_completed',clearsData:false,driverCommandCompleted:launch?.mode!=='reused'});
      }
      // Cold launch can leave the UI thread busy. Preserve an initial frame;
      // source-directed waits happen before a fresh semantic action/check read.
      // observe may acquire native resources even for a debug driver without
      // recoverFileResources/startPreview. A throwing read still owns cleanup.
      nativeResourcesAcquired=true;
      s.observation=await this.capture(run.id,driver,coldStart,!coldStart);
      s.cleanupOnly=false;s.adjudicated=false;s.busy=false;
      if(!debug)s.timer=setTimeout(()=>{void this.cancel(run.id,'运行超过时间预算').catch(()=>{});},project.timeoutSeconds*1000);
      await this.store.event(run.id,'host_session_started',{appId:project.appId,checks});
      this.items.set(run.id,s);
      return{run,observation:this.publicObservation(s.observation!,run.id)};
    }catch(error){
      // A lease/identity read is not native-resource ownership. Closing this
      // driver after rejected admission would revoke preexisting device tools.
      if(!nativeResourcesAcquired)s.driverClosed=true;
      const original=error instanceof Error?error.message:String(error);
      s.cleanupOnly=true;s.adjudicated=true;s.executionError=original;s.run.status='blocked';s.run.verdict='blocked';s.run.error=original;
      const result=await this.cleanupResources(run.id,s);
      this.applyCleanupResult(s,result);
      s.busy=false;
      if(result.resources.length)this.items.set(run.id,s);
      else s.run.endedAt=new Date().toISOString();
      try{await this.store.put('runs',run.id,s.run);}catch(saveError){result.evidenceErrors.push(String(saveError));s.run.cleanup={...s.run.cleanup!,evidenceError:result.evidenceErrors.join('; ')};}
      this.settleDone(s);
      const reported=Object.assign(new Error(result.resources.length?`${original}; resource cleanup requires retry (${run.id}): ${result.resources.join('; ')}`:`${original} [runId: ${run.id}]`,{cause:error}),{runId:run.id,run:structuredClone(s.run)});
      throw reported;
    }
  }
  debugSessions(projectId:string){return [...this.items.values()].filter(s=>s.debug&&s.project.id===projectId&&s.observation).map(s=>({run:s.run,scenario:s.scenario,busy:s.busy,observation:this.publicObservation(s.observation!,s.run.id)}));}
  async debugInputState(id:string){
    const s=this.get(id);this.assertObservable(s);
    if(!s.debug||!s.network||!s.proxy)throw Error('没有可核对的实时抓包代理');
    await s.proxy.verify();
    const state=await s.network.flows();
    // The worker owns actual activation. A lost apply reply or evidence-write
    // failure can leave the host's last acknowledged scenario out of date.
    return{scenarioId:state.scenarioId,observedAt:new Date().toISOString()};
  }
  async applyDebug(id:string,scenario:Scenario){
    const s=this.get(id);this.assertObservable(s);if(!s.debug)throw Error('只能修改实时调试会话，不能修改固定测试');
    if(s.busy||s.cancelReason)throw Error('会话正在处理操作或结束，请稍后重试');
    if(!s.network||!s.proxy)throw Error('该会话没有网络采集');
    if(s.project.id!==scenario.projectId)throw Error('场景不属于当前项目');
    s.busy=true;
    try{
      await s.proxy.verify();
      await this.store.event(id,'debug_apply_requested',{scenarioId:scenario.id,hash:scenario.hash});
      try{await s.network.activate(scenario,s.project.schemaPath)}catch(e){
        // Read back once while holding the session owner. A lost response is
        // not proof of rejection, and must never cause an activation replay.
        let retained=false;
        try{
          const actual=await s.network.flows();
          if(actual.scenarioId===scenario.id){
            s.scenario=scenario;
            await this.store.event(id,'debug_scenario_readback',{scenarioId:scenario.id,hash:scenario.hash,replyFailed:true,replayed:false});
          }else if(actual.scenarioId===s.scenario?.id)retained=true;
          else throw Error('代理返回了未确认的场景身份');
        }catch(readback){throw new AggregateError([e,readback],`Mock 切换回执异常，状态核对未完成：${String(e)}；${String(readback)}`);}
        if(retained&&e instanceof Error&&/requests still active/.test(e.message))throw Error('仍有请求未结束，已保留当前 Mock；请求结束后可重新应用');throw e;
      }
      s.scenario=scenario;
      await this.store.event(id,'debug_scenario_applied',{scenarioId:scenario.id,hash:scenario.hash});
      return{scenarioId:scenario.id,hash:scenario.hash};
    }finally{this.release(id,s);}
  }
  has(id:string){return this.items.has(id);}
  assertRetainedCleanup(id:string){const s=this.get(id);this.assertOwner(s);if(!s.cleanupOnly||s.run.cleanup?.status!=='failed')throw Error('Only a retained cleanup owner may recover resources after shutdown failure');}
  get(id:string){const s=this.items.get(id);if(!s)throw new Error('会话不存在或已结束');return s;}
  private assertObservable(s:Session):asserts s is Session&{observation:Observation}{s.driver.assertQuiescent?.();if(s.cleanupOnly||!s.observation)throw new Error(`Session ${s.run.id} has no live observation; retry cleanup instead of replaying actions`);}
  async observe(id:string,screenshot=true,owner?:symbol,tree=true){const s=this.get(id);this.assertOwner(s,owner);this.assertObservable(s);if(!tree&&!screenshot)throw new Error('截图观察必须请求 screenshot=true');if(s.busy)throw new Error('设备正在执行动作');s.busy=true;try{const observation=await this.capture(id,s.driver,screenshot,tree);s.observation=observation;return this.publicObservation(observation,id);}finally{this.release(id,s);}}
  async act(id:string,action:Action,owner?:symbol){
    return (await this.actOwned(id,action,owner,true))!;
  }
  /** Only an owned batch may defer its intermediate read to the next evidence boundary. */
  private async actOwned(id:string,action:Action,owner:symbol|undefined,observeAfter:boolean){
    const s=this.get(id);this.assertOwner(s,owner);this.assertObservable(s);if(s.busy)throw new Error('设备正在执行动作');s.busy=true;
    try{
      if(s.recoveryRequired)throw new ActionRejectedError('设备连接或上次动作结果不确定；先恢复连接并核对现场');
      if(s.cancelReason)throw new ActionRejectedError(s.cancelReason);
      const allowed=[s.project.appId,...(s.project.allowedAppIds??[])];
      if(action.type==='switch_context'&&!allowed.includes(action.appId))throw new ActionRejectedError('目标 App 未在测试项目允许的跳转范围内');
      if(!['observe','wait','switch_context'].includes(action.type)&&!allowed.includes(s.observation.appId))throw new ActionRejectedError('当前为其他 App 或系统弹窗；请先核对已允许的上下文');
      if(s.actions>=s.project.maxActions)throw new Error('达到动作预算');
      s.actions++;
      if('observationId' in action && action.observationId===s.observation.id && Date.now()-Date.parse(s.observation.at)>25000 && ['back','swipe','tap'].includes(action.type)){
        const previous=s.observation;const fresh=await this.capture(id,s.driver);
        if(!fresh.appId||fresh.appId!==previous.appId||fresh.width!==previous.width||fresh.height!==previous.height)throw new Error('界面上下文已变化，请查看刷新后的画面再操作');
        if(action.type==='tap'){
          const elementId=action.elementId;
          const target=previous.elements.find(e=>e.id===elementId);
          if(!target)throw new Error('目标不存在');
          const matches=fresh.elements.filter(e=>e.resourceId===target.resourceId&&e.text===target.text&&e.description===target.description&&e.className===target.className);
          if(matches.length!==1)throw new Error('目标不唯一，请重新选择');
          action={...action,elementId:matches[0]!.id,observationId:fresh.id};
        }else action={...action,observationId:fresh.id};
        s.observation=fresh;
      }
      await s.proxy?.verify();
      await this.store.event(id,'action_intent',{action,observationId:s.observation.id});
      try{const started=performance.now();await s.driver.act(action,s.observation);await this.store.event(id,'action',{action,status:'dispatched',timings:{actionMs:Math.round(performance.now()-started)}});}
      catch(e:any){if(!(e instanceof ActionRejectedError))s.recoveryRequired=true;await this.store.event(id,e instanceof ActionRejectedError?'action_rejected':'action_error',{action,error:e.message,dispatched:e instanceof ActionRejectedError?false:'unknown'});
        if(!(e instanceof ActionRejectedError))await this.capture(id,s.driver,true).catch(()=>{});throw e;}
      if(!observeAfter)return;
      try{s.observation=await this.capture(id,s.driver);}catch(error){s.recoveryRequired=true;await this.store.event(id,'post_action_observation_error',{dispatched:true,error:String(error)});throw error;}return this.publicObservation(s.observation,id);
    }finally{this.release(id,s);}
  }
  private release(id:string,s:Session){s.busy=false;if(s.cancelReason&&!s.batchToken)void this.finish(id).catch(()=>{});}
  private settleDone(s:Session,error?:unknown){if(s.doneSettled)return;s.doneSettled=true;if(error!==undefined)s.rejectDone(error);else s.resolveDone(s.run);}
  cancel(id:string,reason='用户停止执行'):Promise<RunRecord>{
    const s=this.get(id);s.cancelReason=reason;s.visualAbort.abort();s.readAbort?.abort();
    if(s.finalizing)return s.finalizing;
    if(!s.busy&&!s.batchToken)return this.finish(id);
    return s.done;
  }
  finish(id:string,owner?:symbol):Promise<RunRecord>{
    const s=this.get(id);this.assertOwner(s,owner);
    if(s.finalizing)return s.finalizing;
    if(s.busy)throw new Error('设备正在执行动作');
    s.busy=true;
    const attempt=this.finalize(s);s.finalizing=attempt;return attempt;
  }
  private async finalize(s:Session):Promise<RunRecord>{
    const id=s.run.id,evidenceErrors:string[]=[];
    if(!s.adjudicated&&!s.cleanupOnly){
      s.cleanupOnly=true;s.adjudicated=true;
      const checks=[...s.checkResults];let adjudicationError:unknown;
      if(s.recoveryRequired)s.cancelReason??='设备连接或动作结果尚未核对';
      try{
        const finalChecks=s.checks.filter(c=>c.phase==='final');
        const needsVisual=finalChecks.some(c=>c.kind==='visual');
        // Semantic verdicts must not depend on a second tree read for screenshot alignment.
        if(!s.debug&&finalChecks.some(c=>c.kind.startsWith('ui_')||c.kind==='foreground'||c.kind==='visual'))
          s.observation=await this.capture(id,s.driver,needsVisual);
        const observation=s.observation;
        if(!observation)throw new Error('Run ended before an observation was available');
        const traffic=await this.trafficForChecks(s,finalChecks,true);
        for(const c of finalChecks)checks.push(await this.judge(s,c,traffic));
        if(s.scenario&&!s.debug){
          for(const rule of s.scenario.rules.filter(r=>r.required))checks.push(evaluate({id:'required_'+rule.id,kind:'mock_hit',direction:'response',description:'必需 Mock 命中 '+rule.id,target:rule.id,operator:'gte',expected:1,field:'',phase:'final',sourceIds:[],ruleId:rule.id},observation,traffic));
        }
        if(!s.debug&&!needsVisual){
          // A later frame is context only, never substituted for the adjudicated tree.
          try{
            const context=await this.capture(id,s.driver,true,false);
            await this.store.event(id,'final_context',{observationId:context.id,checkObservationId:observation.id,note:'判定后的辅助画面，不替代各检查引用的原始证据'});
          }catch(error){await this.store.event(id,'capture_warning',{message:String(error),evidenceMissing:'final_context',checksRetained:true});}
        }
      }catch(error){adjudicationError=error;}
      if(adjudicationError){
        const reason=adjudicationError instanceof Error?adjudicationError.message:String(adjudicationError);
        for(const c of s.checks)if(!checks.some(r=>r.checkId===c.id))checks.push({checkId:c.id,description:c.description,verdict:'blocked',evidenceIds:[],reason:'最终检查未完成：'+reason});
        s.cleanupTargetStatus='blocked';s.cleanupTargetVerdict=checks.some(c=>c.verdict==='failed')?'failed':'blocked';s.executionError=reason;
      }else{
        for(const c of s.checks)if(!checks.some(r=>r.checkId===c.id))checks.push({checkId:c.id,description:c.description,verdict:'blocked',evidenceIds:[],reason:'未执行要求的检查点'});
        s.cleanupTargetStatus=s.cancelReason?'cancelled':'completed';s.cleanupTargetVerdict=aggregate(checks);
        if(s.cancelReason&&s.cleanupTargetVerdict!=='failed')s.cleanupTargetVerdict='blocked';
        s.executionError=s.cancelReason;
      }
      s.run.results=[{caseId:s.run.caseId??'host-session',scenarioId:s.scenario?.id??null,status:adjudicationError?'blocked':'completed',checks,verdict:aggregate(checks),error:adjudicationError instanceof Error?adjudicationError.message:adjudicationError===undefined?undefined:String(adjudicationError)}];
      s.run.verdict=s.cleanupTargetVerdict??aggregate(checks);
      // Preserve computed checks/verdict even if appending their event evidence fails.
      for(const result of checks)try{await this.store.event(id,'check',result);}catch(error){evidenceErrors.push(`check ${result.checkId}: ${String(error)}`);}
    }
    clearTimeout(s.timer);
    const cleanup=await this.cleanupResources(id,s);cleanup.evidenceErrors.unshift(...evidenceErrors);evidenceErrors.splice(0,evidenceErrors.length,...cleanup.evidenceErrors);
    this.applyCleanupResult(s,cleanup);
    if(evidenceErrors.length){
      s.run.cleanup={...s.run.cleanup!,evidenceError:evidenceErrors.join('; ')};
      s.cleanupTargetStatus='blocked';if(s.cleanupTargetVerdict!=='failed')s.cleanupTargetVerdict='blocked';
      s.executionError=[s.executionError,evidenceErrors.join('; ')].filter(Boolean).join('; ');
      s.run.status='blocked';if(s.run.verdict!=='failed')s.run.verdict='blocked';s.run.error=s.executionError;
    }
    if(cleanup.resources.length){
      s.run.status='blocked';if(s.run.verdict!=='failed')s.run.verdict='blocked';
      s.run.error=[s.executionError,`Resource cleanup requires retry: ${cleanup.resources.join('; ')}`].filter(Boolean).join('; ');
      delete s.run.endedAt;
    }else{
      s.run.status=s.cleanupTargetStatus??'blocked';s.run.verdict=s.cleanupTargetVerdict??'blocked';s.run.error=s.executionError;
      s.run.endedAt=new Date().toISOString();this.items.delete(id);this.visualAnchors.delete(id);
    }
    const persistErrors:string[]=[];
    try{await this.store.event(id,cleanup.resources.length?'run_cleanup_required':'run_finished',s.run);}catch(error){persistErrors.push(String(error));s.run.status='blocked';if(s.run.verdict!=='failed')s.run.verdict='blocked';s.run.error=[s.run.error,String(error)].filter(Boolean).join('; ');if(s.run.cleanup){s.run.cleanup.evidenceError=[s.run.cleanup.evidenceError,String(error)].filter(Boolean).join('; ');}}
    try{await this.store.put('runs',id,s.run);}catch(error){persistErrors.push(String(error));}
    s.busy=false;s.finalizing=undefined;
    if(cleanup.resources.length){
      const error=Object.assign(new Error(`Run ${id} cleanup requires retry: ${cleanup.resources.join('; ')}`),{runId:id});this.settleDone(s,error);throw error;
    }
    if(persistErrors.length){const error=new AggregateError(persistErrors,`Run ${id} cleanup evidence could not be fully persisted: ${persistErrors.map(item=>String(item)).join('; ')}`);this.settleDone(s,error);throw error;}
    this.settleDone(s);return s.run;
  }
  private async cleanupResources(id:string,s:Session):Promise<CleanupAttempt>{
    const attempt:CleanupAttempt={resources:[],evidenceErrors:[],files:[]};
    const evidence=async(type:string,data:unknown)=>{try{await this.store.event(id,type,data);}catch(error){attempt.evidenceErrors.push(`${type}: ${String(error)}`);}};
    if(s.stopCapture){
      try{attempt.files=await s.stopCapture();s.stopCapture=undefined;await evidence('capture_finished',{files:attempt.files});}
      catch(error){attempt.resources.push(`capture: ${String(error)}`);await evidence('capture_error',{message:String(error)});}
    }
    if(s.proxy){
      try{await s.proxy.restore();s.proxy=undefined;}
      catch(error){if(error instanceof ProxyEvidenceError){attempt.evidenceErrors.push(String(error));s.proxy=undefined;}else{attempt.resources.push(`proxy: ${String(error)}`);await evidence('cleanup_error',{resource:'proxy',message:String(error)});}}
    }
    // Keep the worker alive while a failed proxy restore could still route device traffic through it.
    if(s.network&&!s.proxy){
      try{await s.network.stop();s.network=undefined;}
      catch(error){attempt.resources.push(`network: ${String(error)}`);await evidence('cleanup_error',{resource:'network',message:String(error)});}
    }
    if(!s.driverClosed){
      try{await s.driver.close?.();s.driverClosed=true;}
      catch(error){attempt.resources.push(`driver: ${String(error)}`);await evidence('cleanup_error',{resource:'driver',message:String(error)});}
    }
    if(!attempt.resources.length&&!s.stopCapture&&!s.proxy&&!s.network&&s.driverClosed){
      try{await s.lock.release();}
      catch(error){attempt.resources.push(`device_lock: ${String(error)}`);await evidence('cleanup_error',{resource:'device_lock',message:String(error)});}
    }
    return attempt;
  }
  private applyCleanupResult(s:Session,attempt:CleanupAttempt){
    const reason=attempt.resources.join('; '),evidenceError=attempt.evidenceErrors.join('; ');
    s.run.cleanup={status:attempt.resources.length?'failed':'complete',resources:attempt.resources.length?attempt.resources:undefined,reason:reason||undefined,evidenceError:evidenceError||undefined,updatedAt:new Date().toISOString()};
    if(attempt.resources.length){s.run.status='blocked';if(s.run.verdict!=='failed')s.run.verdict='blocked';s.run.error=[s.executionError,`Resource cleanup requires retry: ${reason}`].filter(Boolean).join('; ');}
  }
  private async saveVisualAnchor(runId:string,observation:Observation,target:{x:number;y:number;searchRadiusPx:number},validatedObservationId?:string){
    const anchorId=id('anchor'),scope=target.searchRadiusPx?'same-run-bounded-search':'same-run-fixed-position',anchors=this.visualAnchors.get(runId)??new Map();
    await this.store.event(runId,'visual_anchor_saved',{anchorId,observationId:observation.id,...(validatedObservationId?{validatedObservationId}:{}),appId:observation.appId,width:observation.width,height:observation.height,rotation:observation.rotation,x:target.x,y:target.y,searchRadiusPx:target.searchRadiusPx,scope});
    anchors.set(anchorId,{observation,x:target.x,y:target.y,searchRadiusPx:target.searchRadiusPx});this.visualAnchors.set(runId,anchors);
    return{anchorId,observationId:observation.id,scope,...(target.searchRadiusPx?{searchRadiusPx:target.searchRadiusPx}:{}),screenshot:this.publicObservation(observation,runId).screenshot};
  }
  async rememberVisualTarget(runId:string,input:unknown){
    const request=VisualAnchorRequest.parse(input),s=this.get(runId);this.assertOwner(s);this.assertObservable(s);
    if(s.busy||s.cancelReason||s.recoveryRequired)throw new ActionRejectedError('会话正在操作、停止或等待恢复，不能记录目标');
    if(s.driver.device.platform!=='android')throw new ActionRejectedError('视觉锚点暂仅支持 Android');
    const observation=s.observation,age=Date.now()-Date.parse(observation.at);
    if(request.observationId!==observation.id||!observation.screenshot||!Number.isFinite(age)||age<0||age>30000)throw new ActionRejectedError('视觉目标需要当前会话30秒内的真实截图');
    if(![s.project.appId,...(s.project.allowedAppIds??[])].includes(observation.appId))throw new ActionRejectedError('目标不属于允许的 App');
    if(observation.rotation===undefined)throw new ActionRejectedError('截图缺少明确的显示旋转状态，不能记录复用目标');
    const anchors=this.visualAnchors.get(runId)??new Map();
    if(anchors.size>=12)throw new ActionRejectedError('当前会话最多记录12个视觉目标');
    const image=Buffer.from(observation.screenshot,'base64');
    if(!sameTargetRegion(image,Buffer.from(image),request.x,request.y)||image.readUInt32BE(16)!==observation.width||image.readUInt32BE(20)!==observation.height)throw new ActionRejectedError('视觉目标截图编码不受支持');
    if(request.searchRadiusPx&&!findTargetRegion(image,image,request.x,request.y,request.searchRadiusPx))throw new ActionRejectedError('范围内视觉目标不唯一或靠近截图边缘，不能记录移动目标');
    s.busy=true;
    try{
      return await this.saveVisualAnchor(runId,observation,request);
    }finally{this.release(runId,s);}
  }
  async checkpoint(id:string,checkId:string,owner?:symbol,reuseObservationId?:string){
    const s=this.get(id);this.assertOwner(s,owner);this.assertObservable(s);if(s.busy)throw new Error('设备正在执行动作');
    const check=s.checks.find(c=>c.id===checkId);if(!check)throw new Error('检查项没有在会话开始前冻结');
    if(check.phase!=='after_step')throw new Error('最终检查在会话结束时执行');
    s.busy=true;try{const age=Date.now()-Date.parse(s.observation.at);const reusable=reuseObservationId===s.observation.id&&Number.isFinite(age)&&age>=0&&age<=1000&&(check.kind==='visual'?Boolean(s.observation.screenshot):!s.observation.treeError);const observation=reusable?s.observation:await this.capture(id,s.driver,check.kind==='visual',!(check.kind==='visual'&&s.hostExecutionMode==='external'));s.observation=observation;const result=await this.judge(s,check,await this.trafficForChecks(s,[check]));s.checkResults.push(result);await this.store.event(id,'check',result);if(result.verdict!=='passed'&&!observation.screenshot){const evidence=await this.capture(id,s.driver,true).catch(()=>undefined);if(evidence)await this.store.event(id,'failure_context',{checkId:check.id,observationId:evidence.id,note:'判定后的补充现场，不替代原判定时刻的证据'});}return result;}finally{this.release(id,s);}
  }
  private async judge(s:Session,check:Check,traffic:Awaited<ReturnType<HostSessions['traffic']>>){
    const observation=s.observation;
    if(!observation)return{checkId:check.id,description:check.description,expected:check.expected,verdict:'blocked' as const,evidenceIds:[],reason:'缺少设备观察'};
    try{
      let visualObservedAt=observation.at;
      if(needsMockInput(check)&&s.scenario?.rules.some(rule=>rule.required&&!traffic?.flows.some(flow=>flow.ruleId===rule.id&&flow.complete&&!flow.error)))return{checkId:check.id,description:check.description,expected:check.expected,verdict:'blocked' as const,evidenceIds:[],reason:'所需 Mock 尚未实际命中，不能把未建立的数据条件当作界面验收；请求参数检查仍独立保留。'};
      if(check.window){
        let window=checkWindow(check,s.run.startedAt,await this.store.events(s.run.id))!;
        const boundary=window.start+check.window.minDurationMs;
        while(Date.now()<boundary+(check.kind==='visual'?500:0)){if(s.cancelReason)throw Error(s.cancelReason);await delay(Math.min(250,Math.max(1,boundary+500-Date.now())));}
        window=checkWindow(check,s.run.startedAt,await this.store.events(s.run.id))!;
        if(check.kind==='visual'){
          const series=videoFrameWindow(s.run.device.id,s.run.id,window.start,boundary);
          if(!series.available||!series.frames)throw Error(series.reason??'缺少连续画面证据');
          const frames=[];
          for(const f of series.frames){const path=await this.store.blob(s.run.id,id('frame')+(f.mime==='image/png'?'.png':'.jpg'),f.image);frames.push({path,at:f.at,offsetMs:Date.parse(f.at)-window.start,epoch:f.epoch});}
          visualObservedAt=frames.at(-1)!.at;
          await this.store.event(s.run.id,'visual_window',{checkId:check.id,start:window.start,end:boundary,anchorId:window.anchorId,frames,maxGapMs:series.maxGapMs,timestampSource:series.timestampSource,sampled:true});
        }else{traffic=await this.traffic(s);if(traffic)traffic=windowNetwork(traffic,window.start);}
        await this.store.event(s.run.id,'check_window',{checkId:check.id,...window});
      }
      const observedAt=check.kind==='visual'?visualObservedAt:check.kind.startsWith('ui_')||check.kind==='foreground'?observation.at:new Date().toISOString();
      if(check.kind==='visual'&&!check.window&&!observation.screenshot){
        return{checkId:check.id,description:check.description,expected:check.expected,verdict:'blocked' as const,evidenceIds:[observation.id],observedAt,reason:'Visual evidence missing: no screenshot was captured for this check; a UI tree cannot establish appearance. A later contextual screenshot does not replace this checkpoint.'};
      }
      if(check.kind==='visual'&&s.hostExecutionMode==='external'){
        const result:CheckResult={checkId:check.id,description:check.description,expected:check.expected,verdict:'inconclusive',reviewRequired:true,evidenceIds:[observation.id],observedAt,reason:'External visual review required: evidence captured; no authorized same-host verdict interface, no managed reviewer invoked'};
        await this.store.event(s.run.id,'visual_review_required',result);return result;
      }
      const result=check.kind==='visual'&&this.visual?await this.visual(s.run.id,s.project,check,observation,s.visualAbort.signal):evaluate(check,observation,traffic);
      return{...result,observedAt};
    }catch(error){return{checkId:check.id,description:check.description,expected:check.expected,verdict:'inconclusive' as const,evidenceIds:[],reason:error instanceof Error?error.message:String(error)};}
  }
  private assertOwner(s:Session,owner?:symbol){if(s.batchToken&&s.batchToken!==owner)throw new Error('受控步骤正在执行，请先等待完成或取消');}
  async batch(id:string,input:unknown,finish=false,options:{continueOnVisualReview?:boolean;visualTargets?:unknown}={}):Promise<BatchResult>{
    const steps=BatchStepsSchema.parse(input),s=this.get(id);this.assertOwner(s);this.assertObservable(s);if(s.busy)throw new Error('设备正在执行动作');
    const visualTargets=options.visualTargets===undefined?[]:BatchVisualTargetsSchema.parse(options.visualTargets),targetNames=new Set(visualTargets.map(target=>target.name));
    if(options.continueOnVisualReview&&s.hostExecutionMode!=='external')throw new Error('仅当前会话的外部视觉待审证据可继续采集');
    for(const step of steps)if((step.type==='tap_visual'||step.type==='wait_for_visual')&&!targetNames.has(step.anchorId)&&!this.visualAnchors.get(id)?.has(step.anchorId))throw new ActionRejectedError('视觉锚点不属于当前运行；请先从当前截图记录目标');
    for(const step of steps)if(step.type==='check'){
      const check=s.checks.find(c=>c.id===step.checkId);
      if(!check)throw new Error(`步骤引用了未冻结的检查点 ${step.checkId}；可用步骤检查：${s.checks.filter(c=>c.phase==='after_step').map(c=>c.id).join(', ')||'无'}`);
      if(check.phase!=='after_step')throw new Error(`检查点 ${step.checkId} 是结束检查，不可作为步骤执行；请保留检查并使用 finish=true，由结束流程执行。`);
    }
    const lastAction=steps.findLastIndex(step=>['tap','tap_visual','open_url','type','fill','long_press','double_tap','back','swipe','scroll_to'].includes(step.type));
    if(finish&&lastAction>=0&&!steps.slice(lastAction+1).some(step=>step.type==='wait_for'||step.type==='wait_for_visual'))throw new Error('自动结束前必须包含动作后的 wait_for 页面就绪条件；应选择能识别目标页面的元素，不是点击前已有的相同文案。未知时先执行动作并返回观察，再决定就绪条件。');
    const reference=s.observation;
    if(visualTargets.length){
      if(s.driver.device.platform!=='android'||s.cancelReason||s.recoveryRequired)throw new ActionRejectedError('视觉目标准备需要可操作的 Android 会话');
      const age=Date.now()-Date.parse(reference.at);
      if(!reference.screenshot||reference.rotation===undefined||!Number.isFinite(age)||age<0||![s.project.appId,...(s.project.allowedAppIds??[])].includes(reference.appId))throw new ActionRejectedError('视觉目标准备需要当前运行中已观察的截图、App 和明确旋转');
      if((this.visualAnchors.get(id)?.size??0)+visualTargets.length>12)throw new ActionRejectedError('当前会话最多记录12个视觉目标');
      const image=Buffer.from(reference.screenshot,'base64');
      for(const target of visualTargets){
        if(target.observationId!==reference.id)throw new ActionRejectedError('视觉目标参考不是当前运行持有的观察；请核对当前截图');
        if(this.visualAnchors.get(id)?.has(target.name)||!steps.some(step=>(step.type==='tap_visual'||step.type==='wait_for_visual')&&step.anchorId===target.name))throw new ActionRejectedError('视觉目标名称必须被本批次使用，且不能覆盖已有锚点');
        if(!sameTargetRegion(image,image,target.x,target.y)||image.readUInt32BE(16)!==reference.width||image.readUInt32BE(20)!==reference.height)throw new ActionRejectedError('视觉目标参考截图编码不受支持');
        if(target.searchRadiusPx&&!findTargetRegion(image,image,target.x,target.y,target.searchRadiusPx))throw new ActionRejectedError('范围内视觉目标不唯一或靠近截图边缘，不能记录移动目标');
      }
    }
    const token=Symbol('batch');s.batchToken=token;let completedSteps=0;const started=performance.now();
    let pendingObservationId:string|undefined;
    const readEvidence=async<T>(operation:()=>Promise<T>)=>{
      try{const result=await operation();pendingObservationId=undefined;return result;}
      catch(error){
        if(pendingObservationId&&s.observation.id===pendingObservationId){s.recoveryRequired=true;await this.store.event(id,'post_action_observation_error',{dispatched:true,error:String(error)});}
        else if(pendingObservationId)pendingObservationId=undefined;
        throw error;
      }
    };
    const read=(screenshot=false,tree=true)=>readEvidence(async()=>{await this.observe(id,screenshot,token,tree);return s.observation;});
    const act=async(action:Action,observeAfter:boolean)=>{
      pendingObservationId=s.observation.id;
      const result=await this.actOwned(id,action,token,observeAfter);
      if(result)pendingObservationId=undefined;
    };
    const results:BatchStepResult[]=[];
    const pendingReviewCheckIds:string[]=[];
    const aliases=new Map<string,string>(),preparedVisualTargets:NonNullable<BatchResult['preparedVisualTargets']>=[];
    let targetPreparationMs:number|undefined;
    const readVisual=async(anchorId:string)=>{
      const anchor=this.visualAnchors.get(id)!.get(anchorId)!;
      const fresh=await read(true,false),reference=anchor.observation;
      if(fresh.appId!==reference.appId||fresh.width!==reference.width||fresh.height!==reference.height||fresh.rotation!==reference.rotation)throw new ActionRejectedError('视觉目标上下文变化；未重放旧坐标');
      const target=fresh.screenshot?(anchor.searchRadiusPx?findTargetRegion(Buffer.from(reference.screenshot!,'base64'),Buffer.from(fresh.screenshot,'base64'),anchor.x,anchor.y,anchor.searchRadiusPx):sameTargetRegion(Buffer.from(reference.screenshot!,'base64'),Buffer.from(fresh.screenshot,'base64'),anchor.x,anchor.y)?{x:anchor.x,y:anchor.y}:undefined):undefined;
      return{fresh,anchor,target};
    };
    try{
      await this.store.event(id,'batch_started',{steps,finish,...(visualTargets.length?{visualTargets}:{})});
      if(visualTargets.length){
        const preparationStarted=performance.now(),fresh=await read(true,false);
        if(s.cancelReason)throw new ActionRejectedError(s.cancelReason);
        const age=Date.now()-Date.parse(fresh.at);
        if(!fresh.screenshot||!Number.isFinite(age)||age<0||age>30000||fresh.appId!==reference.appId||fresh.width!==reference.width||fresh.height!==reference.height||fresh.rotation!==reference.rotation)throw new ActionRejectedError('视觉目标准备时上下文或截图新鲜度变化；未派发动作');
        const original=Buffer.from(reference.screenshot!,'base64'),current=Buffer.from(fresh.screenshot,'base64');
        for(const target of visualTargets){
          const matches=target.searchRadiusPx?findTargetRegion(original,current,target.x,target.y,target.searchRadiusPx):sameTargetRegion(original,current,target.x,target.y);
          if(!matches)throw new ActionRejectedError('视觉目标准备时像素变化、匹配不唯一或超出位置范围；未派发动作');
        }
        if(performance.now()-started>45000)throw new ActionRejectedError('视觉目标准备已超过45秒批次预算；未派发动作');
        for(const target of visualTargets){
          if(s.cancelReason)throw new ActionRejectedError(s.cancelReason);
          const {anchorId}=await this.saveVisualAnchor(id,reference,target,fresh.id);aliases.set(target.name,anchorId);
          preparedVisualTargets.push({name:target.name,anchorId,observationId:reference.id,validatedObservationId:fresh.id});
        }
        targetPreparationMs=Math.round(performance.now()-preparationStarted);
        await this.store.event(id,'batch_visual_targets_prepared',{targets:preparedVisualTargets,elapsedMs:targetPreparationMs});
      }
      for(const [index,requestedStep] of steps.entries()){
        const step=(requestedStep.type==='tap_visual'||requestedStep.type==='wait_for_visual')&&aliases.has(requestedStep.anchorId)?{...requestedStep,anchorId:aliases.get(requestedStep.anchorId)!}:requestedStep;
        if(s.cancelReason)throw new Error(s.cancelReason);
        if(performance.now()-started>45000)throw new Error('本次批量执行超过45秒预算');
        const stepStarted=performance.now(),observeAfter=index===steps.length-1;
        if(step.type==='check'){
          const reuseId=!pendingObservationId&&step.reuseObservation?s.observation.id:undefined;
          const check=await readEvidence(()=>this.checkpoint(id,step.checkId,token,reuseId));results.push({index,type:step.type,check});
          if(options.continueOnVisualReview&&check.reviewRequired===true&&check.verdict==='inconclusive'&&check.evidenceIds.length){
            pendingReviewCheckIds.push(check.checkId);
          }else if(check.verdict!=='passed')throw new Error('冻结检查未通过：'+check.checkId+'（'+check.verdict+'）');
        }else if(step.type==='tap_visual'||step.type==='wait_for_visual'){
          const deadline=performance.now()+(step.type==='wait_for_visual'?step.timeoutMs:0);
          while(true){
            if(s.cancelReason)throw new ActionRejectedError(s.cancelReason);
            const {fresh,anchor,target}=await readVisual(step.anchorId);
            if(step.type==='wait_for_visual'&&performance.now()>=deadline)throw new ActionRejectedError('视觉目标等待已超过预算；未继续派发动作');
            if(target){
              if(step.type==='tap_visual'){
                if(target.x!==anchor.x||target.y!==anchor.y)await this.store.event(id,'visual_target_relocated',{anchorId:step.anchorId,referenceObservationId:anchor.observation.id,observationId:fresh.id,searchRadiusPx:anchor.searchRadiusPx,x:target.x,y:target.y});
                await act({type:'tap_point',observationId:fresh.id,...target},observeAfter);
              }
              break;
            }
            if(performance.now()>=deadline)throw new ActionRejectedError('视觉目标像素变化、匹配不唯一或超出位置范围；请重新观察定位');
            await delay(Math.min(100,Math.max(1,deadline-performance.now())));
          }
          results.push({index,type:step.type});
        }else if(step.type==='open_url'){
          await read();await act({type:'open_url',url:step.url,observationId:s.observation.id},observeAfter);results.push({index,type:step.type});
        }else if(step.type==='scroll_to'){
          await scrollToTarget(()=>read(),action=>act(action,false),step.selector,{...step,timeoutMs:Math.min(step.timeoutMs,Math.max(1,45000-(performance.now()-started))),cancelled:()=>Boolean(s.cancelReason),progress:async data=>{await this.store.event(id,'scroll_progress',data);}});results.push({index,type:step.type});
        }else if(step.type==='wait'){await act({type:'wait',milliseconds:step.milliseconds},observeAfter);results.push({index,type:step.type});
        }else if(step.type==='observe'){
          await read(step.screenshot,step.tree);results.push({index,type:step.type});
        }else{
          const targetDeadline=performance.now()+('timeoutMs'in step?step.timeoutMs:0);
          let target:Element|undefined;
          if('selector'in step){
            const resolved=await waitForTarget(()=>read(),step.selector,{timeoutMs:step.timeoutMs,actionable:step.type!=='wait_for',cancelled:()=>Boolean(s.cancelReason),appId:s.observation.appId,...(!pendingObservationId&&!s.recoveryRequired?{initialObservation:s.observation}:{})});
            target=resolved.element;
          }else{
            await read();
            if(![s.project.appId,...(s.project.allowedAppIds??[])].includes(s.observation.appId))throw new Error('已离开允许的测试 App 范围');
          }
          if(step.type==='tap'||step.type==='type'){
            try{await act({type:'tap',observationId:s.observation.id,elementId:target!.id},step.type==='type'||observeAfter);}
            catch(error){
              const remaining=targetDeadline-performance.now();
              if(step.type!=='tap'||s.driver.device.platform!=='android'||!(error instanceof TargetChangedError)||remaining<=0)throw error;
              await this.store.event(id,'target_relocation',{selector:step.selector,reason:error.message,dispatched:false,remainingMs:Math.floor(remaining)});
              const resolved=await waitForTarget(()=>read(),step.selector,{timeoutMs:remaining,actionable:true,cancelled:()=>Boolean(s.cancelReason),appId:s.observation.appId});
              await act({type:'tap',observationId:s.observation.id,elementId:resolved.element.id},observeAfter);
            }
            if(step.type==='type')await act({type:'type',observationId:s.observation.id,text:step.text},observeAfter);
          }else if(step.type==='fill'||step.type==='long_press'||step.type==='double_tap')await act({...step,observationId:s.observation.id,elementId:target!.id},observeAfter);
          else if(step.type==='background')await act({...step,observationId:s.observation.id},observeAfter);
          else if(step.type==='back')await act({type:'back',observationId:s.observation.id},observeAfter);
          else if(step.type==='swipe')await act({...step,observationId:s.observation.id},observeAfter);
          results.push({index,type:step.type});
        }
        completedSteps++;
        const elapsedMs=Math.round(performance.now()-stepStarted);results.at(-1)!.elapsedMs=elapsedMs;
        await this.store.event(id,'batch_step_completed',{index,type:step.type,elapsedMs,observationId:pendingObservationId?undefined:s.observation.id,observationDeferred:Boolean(pendingObservationId)});
      }
      await this.store.event(id,'batch_completed',{completedSteps,elapsedMs:Math.round(performance.now()-started)});
      const run=finish?await this.finish(id,token):undefined;
      return{status:'completed',completedSteps,results,run,pendingReviewCheckIds,observation:run?undefined:this.publicObservation(s.observation,id),...(visualTargets.length?{preparedVisualTargets,targetPreparationMs}:{})};
    }catch(e:any){
      // A paused batch must not present a pre-dispatch tree as its current state.
      if(pendingObservationId&&s.observation.id!==pendingObservationId)pendingObservationId=undefined;
      if(pendingObservationId&&!s.cancelReason&&!s.recoveryRequired)await read().catch(()=>{});
      let deviceEvidence:Record<string,unknown>|undefined,diagnosticError:string|undefined;
      if(e instanceof TargetWaitError&&e.diagnostic.reason==='foreground_changed'&&s.driver.diagnoseForeground){
        try{deviceEvidence=await s.driver.diagnoseForeground(e.diagnostic.expectedAppId??s.project.appId,s.run.startedAt);}
        catch(error){diagnosticError=String(error);}
      }
      const failure=e instanceof TargetWaitError?{code:e.code,dispatched:false,diagnostic:{...e.diagnostic,...(deviceEvidence?{deviceEvidence}:{}),...(diagnosticError?{diagnosticError}:{})}}:undefined;
      await this.store.event(id,'batch_paused',{completedSteps,reason:e.message,failure,elapsedMs:Math.round(performance.now()-started)});
      return{status:'paused',completedSteps,reason:e.message,failure,results,pendingReviewCheckIds,observation:pendingObservationId?undefined:this.publicObservation(s.observation,id),...(visualTargets.length?{preparedVisualTargets,targetPreparationMs}:{}),...(pendingObservationId?{observationError:'Post-action state unavailable; recover and observe before any further action'}:{})};
    }finally{
      delete s.batchToken;
      if(s.cancelReason&&this.items.has(id))await this.finish(id).catch(()=>{});
    }
  }
  async recover(id:string){
    const s=this.get(id);this.assertOwner(s);this.assertObservable(s);if(s.busy)throw new Error('设备正在执行动作');s.busy=true;
    try{
      if(s.cancelReason)throw new Error(s.cancelReason);
      const frozen=await this.store.get<any>(`runs/${id}`,'contract'),selected=await validateOwnerBuild(this.store,s.run as RunRecord&BuildSelection);
      if(digest(frozen)!==s.run.contractHash||frozen.project?.id!==s.project.id||frozen.project.appId!==s.project.appId)throw Error('Frozen recovery contract changed');
      await assertRunBuild(this.store,selected,s.run,frozen);
      if(!s.driver.reconnect)throw new Error('该驱动不支持受控重连');
      s.recoveryRequired=true;await this.store.event(id,'recovery_started',{replaysActions:false});
      const verifyIdentity=async()=>{
        const actual=await s.driver.appIdentity?.(s.project.appId,selected.buildBinding?{strong:true}:undefined);
        if(selected.buildBinding)assertInstalledBuild(selected.buildBinding,s.run.device,actual);
        if(actual&&digest(actual)!==digest(frozen.appIdentity))throw new Error('被测 App 身份发生变化；必须创建新运行');
      };
      await verifyIdentity();
      await s.driver.reconnect(s.project.appId);this.visualAnchors.delete(id);
      await verifyIdentity();await s.proxy?.verify();
      const fresh=await this.capture(id,s.driver,true);
      if(![s.project.appId,...(s.project.allowedAppIds??[])].includes(fresh.appId)||fresh.treeError)throw new Error('重连后页面身份或界面树无法确认');
      s.observation=fresh;await this.store.event(id,'recovery_observed',{observationId:fresh.id,replaysActions:false,needsPostconditionCheck:true});s.recoveryRequired=false;
      return{observation:this.publicObservation(fresh,id),needsPostconditionCheck:true,message:'仅恢复连接并重新取证。检查上次动作结果，再决定后续步骤；没有重放动作。'};
    }catch(e){await this.store.event(id,'recovery_failed',{error:String(e),replaysActions:false});throw e;}finally{this.release(id,s);}
  }
  async logs(id:string,input:unknown){
    const s=this.get(id);this.assertOwner(s);this.assertObservable(s);if(s.busy)throw new Error('设备正在执行操作');
    const options=AppLogRequest.parse(input);if(!s.driver.logs)throw new ActionRejectedError('当前设备没有可用的 App 日志通道');
    if(s.cancelReason)throw new Error(s.cancelReason);
    const abort=new AbortController();s.readAbort=abort;s.logCaptureActive=options.captureId;s.busy=true;
    try{await this.store.event(id,'app_logs_intent',{options});const result=validateAppLogCapture(await s.driver.logs(s.project.appId,options,abort.signal),s.project.appId,s.driver.device.platform,options);await this.store.event(id,'app_logs_result',{options,result});return result;}
    catch(error){await this.store.event(id,'app_logs_error',{error:String(error),dispatched:false});throw error;}
    finally{if(s.readAbort===abort){s.readAbort=undefined;s.logCaptureActive=undefined;}this.release(id,s);}
  }
  async cancelLogs(id:string,captureId:string){const s=this.get(id);this.assertOwner(s);AppLogCaptureId.parse(captureId);const abort=s.readAbort;if(!s.busy||s.logCaptureActive!==captureId||!abort)throw new ActionRejectedError('该编号没有活跃日志采集，未取消其他操作');await this.store.event(id,'app_logs_cancel_intent',{captureId});if(s.logCaptureActive!==captureId||s.readAbort!==abort)return{captureId,cancelRequested:false};abort.abort();return{captureId,cancelRequested:true};}
  async files(id:string,input:unknown){
    const s=this.get(id);this.assertOwner(s);this.assertObservable(s);if(s.busy)throw new Error('设备正在执行操作');
    const request=AppFileRequest.parse(input);if(!s.driver.files)throw new ActionRejectedError('当前设备没有可用的 App 文件通道');
    if(s.cancelReason)throw new Error(s.cancelReason);
    const abort=new AbortController();s.readAbort=abort;s.busy=true;
    try{await this.store.event(id,'app_files_intent',{request});const result=validateAppFileCapture(await s.driver.files(s.project.appId,request,abort.signal),s.project.appId,s.driver.device.id,s.driver.device.platform,request);await this.store.event(id,'app_files_result',{request,result});return result;}
    catch(error){await this.store.event(id,'app_files_error',{error:String(error),dispatched:false});throw error;}
    finally{if(s.readAbort===abort)s.readAbort=undefined;this.release(id,s);}
  }
  prepareFiles(id:string,input:unknown={}){return this.fileLifecycle(id,true,input);}
  async mutateFiles(id:string,input:unknown){
    const s=this.get(id);this.assertOwner(s);
    if(s.busy||s.finalizing||s.cleanupOnly||!s.observation)throw new ActionRejectedError('设备正在执行操作或结束，没有可用现场');
    if(s.cancelReason||s.recoveryRequired)throw new ActionRejectedError(s.cancelReason??'先检查上次文件修改并恢复连接，不会重放');
    const request=AppFileMutationRequest.parse(input);if(!s.driver.mutateFiles)throw new ActionRejectedError('当前设备没有 App 文件修改通道');
    const abort=new AbortController();s.readAbort=abort;s.busy=true;let invoked=false;
    try{
      await this.store.event(id,'app_files_mutation_intent',{request});invoked=true;
      const outcome=validateAppFileMutationOutcome(await s.driver.mutateFiles(s.project.appId,request,abort.signal),{deviceId:s.driver.device.id,appId:s.project.appId,platform:s.driver.device.platform},request);
      if(outcome.state==='intent'||outcome.state==='unknown')s.recoveryRequired=true;
      await this.store.event(id,'app_files_mutation_result',{outcome});return outcome;
    }catch(error){
      const uncertain=invoked&&!(error instanceof ActionRejectedError);if(uncertain)s.recoveryRequired=true;
      await this.store.event(id,'app_files_mutation_error',{mutationId:request.mutationId,error:String(error),dispatched:uncertain?'unknown':false});throw error;
    }finally{if(s.readAbort===abort)s.readAbort=undefined;this.release(id,s);}
  }
  async pendingFileMutations(id:string){
    const s=this.get(id);this.assertOwner(s);if(!s.driver.pendingFileMutations)throw new ActionRejectedError('当前设备没有持久文件修改回执');
    const outcomes=(await s.driver.pendingFileMutations(s.project.appId)).map(value=>validateAppFileMutationOutcome(value,{deviceId:s.driver.device.id,appId:s.project.appId,platform:s.driver.device.platform}));
    return{outcomes};
  }
  async fileMutationOutcome(id:string,mutationId:string){
    const s=this.get(id);this.assertOwner(s);AppFileMutationId.parse(mutationId);if(!s.driver.fileMutationOutcome)throw new ActionRejectedError('当前设备没有单项文件修改回执查询');
    const raw=await s.driver.fileMutationOutcome(s.project.appId,mutationId),outcome=raw?validateAppFileMutationOutcome(raw,{deviceId:s.driver.device.id,appId:s.project.appId,platform:s.driver.device.platform}):undefined;
    if(outcome&&outcome.request.mutationId!==mutationId)throw Error('文件修改回执不属于所查编号');return{outcome};
  }
  async acknowledgeFileMutation(id:string,mutationId:string,acceptUnknown:true){
    const s=this.get(id);this.assertOwner(s);AppFileMutationId.parse(mutationId);
    if(acceptUnknown!==true)throw new ActionRejectedError('确认需明确 acceptUnknown:true');
    if(s.busy||s.finalizing||s.cancelReason&&!s.cleanupOnly)throw new ActionRejectedError('设备正在执行操作或结束');
    if(!s.driver.acknowledgeFileMutation)throw new ActionRejectedError('当前设备没有文件修改撤销确认通道');s.busy=true;
    try{
      await this.store.event(id,'app_files_ack_intent',{mutationId,acceptUnknown});
      const outcome=validateAppFileMutationOutcome(await s.driver.acknowledgeFileMutation(s.project.appId,mutationId,acceptUnknown),{deviceId:s.driver.device.id,appId:s.project.appId,platform:s.driver.device.platform});
      if(outcome.request.mutationId!==mutationId||!outcome.acknowledgedAt)throw Error('文件确认回执不匹配或未保留原结果');
      await this.store.event(id,'app_files_ack_result',{outcome});return outcome;
    }catch(error){if(!(error instanceof ActionRejectedError))s.recoveryRequired=true;await this.store.event(id,'app_files_ack_error',{mutationId,error:String(error)});throw error;}
    finally{this.release(id,s);}
  }
  async fileSource(id:string,operation:'begin'|'write'|'seal'|'status'|'remove',input:unknown){
    const s=this.get(id);this.assertOwner(s);const scope={deviceId:s.driver.device.id,appId:s.project.appId,platform:s.driver.device.platform},store=new AppFileSourceStore(scope);
    const request=operation==='begin'?AppFileSourceSpec.parse(input):operation==='write'?AppFileSourceChunk.parse(input):z.object({sourceId:AppFileSourceId}).strict().parse(input);
    if(operation==='status')return{source:await store.status(request.sourceId)};
    if(s.busy||s.finalizing||(s.cleanupOnly||s.cancelReason)&&!(s.cleanupOnly&&operation==='remove'))throw new ActionRejectedError('设备正在执行操作或结束');s.busy=true;
    try{await this.store.event(id,'app_file_source_intent',{operation,sourceId:request.sourceId});
      const source=operation==='begin'?await store.begin(AppFileSourceSpec.parse(request)):operation==='write'?await store.write(AppFileSourceChunk.parse(request)):operation==='seal'?await store.seal(request.sourceId):await(async()=>{if((await new AppFilePushLedger(scope).pending()).some(v=>v.request.sourceId===request.sourceId))throw new ActionRejectedError('先核对并确认使用此源文件的未知上传');return store.remove(request.sourceId);})();
      await this.store.event(id,'app_file_source_result',{operation,source});return source;
    }catch(error){await this.store.event(id,'app_file_source_error',{operation,sourceId:request.sourceId,error:String(error)});throw error;}finally{this.release(id,s);}
  }
  async pushFile(id:string,input:unknown){
    const s=this.get(id);this.assertOwner(s);if(s.busy||s.finalizing||s.cleanupOnly||!s.observation)throw new ActionRejectedError('设备正在执行操作或结束，没有可用现场');if(s.cancelReason||s.recoveryRequired)throw new ActionRejectedError(s.cancelReason??'先核对原上传结果并恢复现场，不会重发');const request=AppFilePushRequest.parse(input);if(!s.driver.pushFile)throw new ActionRejectedError('当前设备没有 App 上传通道');
    const abort=new AbortController();s.readAbort=abort;s.filePushActive=request.transferId;s.busy=true;let invoked=false;
    try{await this.store.event(id,'app_file_push_intent',{request});invoked=true;const outcome=validateAppFilePushOutcome(await s.driver.pushFile(s.project.appId,request,abort.signal),{deviceId:s.driver.device.id,appId:s.project.appId,platform:s.driver.device.platform},request);if(['intent','unknown'].includes(outcome.state))s.recoveryRequired=true;await this.store.event(id,'app_file_push_result',{outcome});return outcome;}
    catch(error){const uncertain=invoked&&!(error instanceof ActionRejectedError);if(uncertain)s.recoveryRequired=true;await this.store.event(id,'app_file_push_error',{transferId:request.transferId,error:String(error),dispatched:uncertain?'unknown':false});throw error;}finally{if(s.readAbort===abort){s.readAbort=undefined;s.filePushActive=undefined;}this.release(id,s);}
  }
  async cancelFilePush(id:string,transferId:string){
    const s=this.get(id);this.assertOwner(s);AppFileTransferId.parse(transferId);const abort=s.readAbort;if(!s.busy||s.filePushActive!==transferId||!abort)throw new ActionRejectedError('本次上传当前没有可取消操作');await this.store.event(id,'app_file_push_cancel_intent',{transferId});if(s.filePushActive!==transferId||s.readAbort!==abort)return{cancelRequested:false};abort.abort(Error('用户取消上传'));return{cancelRequested:true};
  }
  async pendingFilePushes(id:string){
    const s=this.get(id);this.assertOwner(s);if(!s.driver.pendingFilePushes)throw new ActionRejectedError('当前设备没有上传回执');const outcomes=(await s.driver.pendingFilePushes(s.project.appId)).map(v=>validateAppFilePushOutcome(v,{deviceId:s.driver.device.id,appId:s.project.appId,platform:s.driver.device.platform}));if(outcomes.some(v=>!['intent','unknown'].includes(v.state)||v.acknowledgedAt)||new Set(outcomes.map(v=>v.request.transferId)).size!==outcomes.length)throw Error('上传待确认列表不合法');return{outcomes};
  }
  async filePushOutcome(id:string,transferId:string){
    const s=this.get(id);this.assertOwner(s);AppFileTransferId.parse(transferId);if(!s.driver.filePushOutcome)throw new ActionRejectedError('当前设备没有上传回执查询');const raw=await s.driver.filePushOutcome(s.project.appId,transferId),outcome=raw?validateAppFilePushOutcome(raw,{deviceId:s.driver.device.id,appId:s.project.appId,platform:s.driver.device.platform}):undefined;if(outcome&&outcome.request.transferId!==transferId)throw Error('上传回执编号不匹配');return{outcome};
  }
  async acknowledgeFilePush(id:string,transferId:string,acceptUnknown:true){
    const s=this.get(id);this.assertOwner(s);AppFileTransferId.parse(transferId);if(acceptUnknown!==true)throw new ActionRejectedError('确认需明确 acceptUnknown:true');if(s.busy||s.finalizing||s.cancelReason&&!s.cleanupOnly)throw new ActionRejectedError('设备正在执行操作或结束');if(!s.driver.acknowledgeFilePush)throw new ActionRejectedError('当前设备没有上传撤销确认');s.busy=true;
    try{await this.store.event(id,'app_file_push_ack_intent',{transferId,acceptUnknown});const outcome=validateAppFilePushOutcome(await s.driver.acknowledgeFilePush(s.project.appId,transferId,acceptUnknown),{deviceId:s.driver.device.id,appId:s.project.appId,platform:s.driver.device.platform});if(outcome.request.transferId!==transferId||!outcome.acknowledgedAt)throw Error('上传确认回执不匹配');await this.store.event(id,'app_file_push_ack_result',{outcome});return outcome;}catch(error){if(!(error instanceof ActionRejectedError))s.recoveryRequired=true;await this.store.event(id,'app_file_push_ack_error',{transferId,error:String(error)});throw error;}finally{this.release(id,s);}
  }
  async cleanupFilePush(id:string,transferId:string){
    const s=this.get(id);this.assertOwner(s);AppFileTransferId.parse(transferId);if(s.busy||s.finalizing||s.cancelReason&&!s.cleanupOnly)throw new ActionRejectedError('设备正在执行操作或结束');if(!s.driver.cleanupFilePush)throw new ActionRejectedError('当前设备没有上传产物清理');s.busy=true;
    try{await this.store.event(id,'app_file_push_cleanup_intent',{transferId});const outcome=validateAppFilePushOutcome(await s.driver.cleanupFilePush(s.project.appId,transferId),{deviceId:s.driver.device.id,appId:s.project.appId,platform:s.driver.device.platform});if(outcome.request.transferId!==transferId||!outcome.artifactsRemovedAt)throw Error('上传清理回执不匹配');await this.store.event(id,'app_file_push_cleanup_result',{outcome});return outcome;}catch(error){if(!(error instanceof ActionRejectedError))s.recoveryRequired=true;await this.store.event(id,'app_file_push_cleanup_error',{transferId,error:String(error)});throw error;}finally{this.release(id,s);}
  }
  async pullFile(id:string,input:unknown){
    const s=this.get(id);this.assertOwner(s);
    if(s.busy||s.finalizing||s.cleanupOnly||!s.observation)throw new ActionRejectedError('设备正在执行操作或结束，没有可用现场');
    if(s.cancelReason||s.recoveryRequired)throw new ActionRejectedError(s.cancelReason??'先检查原拉取结果并恢复现场，不会重放');
    const request=AppFilePullRequest.parse(input);if(!s.driver.pullFile)throw new ActionRejectedError('当前设备没有完整 App 文件拉取通道');
    const abort=new AbortController();s.readAbort=abort;s.filePullActive=request.transferId;s.busy=true;let invoked=false;
    try{
      await this.store.event(id,'app_file_pull_intent',{request});invoked=true;
      const outcome=validateAppFilePullOutcome(await s.driver.pullFile(s.project.appId,request,abort.signal),{deviceId:s.driver.device.id,appId:s.project.appId,platform:s.driver.device.platform},request);
      if(outcome.state!=='completed')s.recoveryRequired=true;await this.store.event(id,'app_file_pull_result',{outcome});return outcome;
    }catch(error){const uncertain=invoked&&!(error instanceof ActionRejectedError);if(uncertain)s.recoveryRequired=true;await this.store.event(id,'app_file_pull_error',{transferId:request.transferId,error:String(error),dispatched:uncertain?'unknown':false});throw error;}
    finally{if(s.readAbort===abort){s.readAbort=undefined;s.filePullActive=undefined;}this.release(id,s);}
  }
  async cancelFilePull(id:string,transferId:string){
    const s=this.get(id);this.assertOwner(s);AppFileTransferId.parse(transferId);const abort=s.readAbort;
    if(!s.busy||s.filePullActive!==transferId||!abort)throw new ActionRejectedError('本次完整下载当前没有可取消操作');
    await this.store.event(id,'app_file_pull_cancel_intent',{transferId});
    if(s.filePullActive!==transferId||s.readAbort!==abort)return{cancelRequested:false};abort.abort(Error('用户取消完整下载'));return{cancelRequested:true};
  }
  async pendingFilePulls(id:string){
    const s=this.get(id);this.assertOwner(s);if(!s.driver.pendingFilePulls)throw new ActionRejectedError('当前设备没有持久完整拉取回执');
    return{outcomes:validatePendingAppFilePullOutcomes(await s.driver.pendingFilePulls(s.project.appId),{deviceId:s.driver.device.id,appId:s.project.appId,platform:s.driver.device.platform})};
  }
  async filePullOutcome(id:string,transferId:string){
    const s=this.get(id);this.assertOwner(s);AppFileTransferId.parse(transferId);if(!s.driver.filePullOutcome)throw new ActionRejectedError('当前设备没有持久完整拉取回执');
    const raw=await s.driver.filePullOutcome(s.project.appId,transferId),outcome=raw?validateAppFilePullOutcome(raw,{deviceId:s.driver.device.id,appId:s.project.appId,platform:s.driver.device.platform}):undefined;
    if(outcome&&outcome.request.transferId!==transferId)throw Error('完整拉取回执不属于所查编号');return{outcome};
  }
  async readFilePullChunk(id:string,input:unknown){
    const s=this.get(id);this.assertOwner(s);const options=AppFilePullChunkRequest.parse(input);if(!s.driver.readFilePullChunk)throw new ActionRejectedError('当前设备没有有界完整文件导出通道');
    if(s.busy||s.finalizing||s.cleanupOnly||s.cancelReason)throw new ActionRejectedError('设备正在执行操作或结束');s.busy=true;
    try{const {outcome}=await this.filePullOutcome(id,options.transferId);if(!outcome||outcome.state!=='completed'||outcome.artifactRemovedAt)throw new ActionRejectedError('没有保留的完整拉取产物');
      return validateAppFilePullChunk(await s.driver.readFilePullChunk(s.project.appId,options.transferId,options.offset,options.maxBytes),options,outcome);
    }finally{this.release(id,s);}
  }
  async acknowledgeFilePull(id:string,transferId:string,acceptUnknown:true){
    const s=this.get(id);this.assertOwner(s);AppFileTransferId.parse(transferId);if(acceptUnknown!==true)throw new ActionRejectedError('确认需明确 acceptUnknown:true');
    if(s.busy||s.finalizing||s.cancelReason&&!s.cleanupOnly)throw new ActionRejectedError('设备正在执行操作或结束');if(!s.driver.acknowledgeFilePull)throw new ActionRejectedError('当前设备没有完整拉取撤销确认通道');s.busy=true;
    try{await this.store.event(id,'app_file_pull_ack_intent',{transferId,acceptUnknown});const outcome=validateAppFilePullOutcome(await s.driver.acknowledgeFilePull(s.project.appId,transferId,acceptUnknown),{deviceId:s.driver.device.id,appId:s.project.appId,platform:s.driver.device.platform});
      if(outcome.request.transferId!==transferId||!outcome.acknowledgedAt)throw Error('拉取确认回执不匹配或未保留原结果');await this.store.event(id,'app_file_pull_ack_result',{outcome});return outcome;
    }catch(error){if(!(error instanceof ActionRejectedError))s.recoveryRequired=true;await this.store.event(id,'app_file_pull_ack_error',{transferId,error:String(error)});throw error;}finally{this.release(id,s);}
  }
  async exportFilePull<T>(id:string,transferId:string,consume:AppFilePullConsumer<T>,signal?:AbortSignal):Promise<T>{
    const s=this.get(id);this.assertOwner(s);AppFileTransferId.parse(transferId);
    if(s.busy||s.finalizing||s.cleanupOnly||s.cancelReason)throw new ActionRejectedError('设备正在执行操作或结束');
    if(!s.driver.readFilePullChunk)throw new ActionRejectedError('当前设备没有完整文件导出通道');
    const abort=new AbortController(),cancel=()=>abort.abort(signal?.reason);signal?.addEventListener('abort',cancel,{once:true});if(signal?.aborted)cancel();
    s.readAbort=abort;s.busy=true;
    try{
      abort.signal.throwIfAborted();const {outcome}=await this.filePullOutcome(id,transferId);abort.signal.throwIfAborted();
      if(!outcome||outcome.state!=='completed'||outcome.artifactRemovedAt)throw new ActionRejectedError('没有保留的完整拉取产物');
      await this.store.event(id,'app_file_pull_export_intent',{transferId,artifact:outcome.artifact});
      let verified=false;const hash=createHash('sha256'),driver=s.driver,appId=s.project.appId;
      const chunks=(async function*(){
        let offset='0';for(;;){
          abort.signal.throwIfAborted();const options={transferId,offset,maxBytes:65536};
          const chunk=validateAppFilePullChunk(await driver.readFilePullChunk!(appId,transferId,offset,65536),options,outcome);abort.signal.throwIfAborted();
          const data=Buffer.from(chunk.data,'base64');hash.update(data);offset=chunk.nextOffset;if(data.length)yield data;
          abort.signal.throwIfAborted();if(chunk.eof)break;
        }
        if(offset!==outcome.artifact.bytes||hash.digest('hex')!==outcome.artifact.sha256)throw Error('完整导出字节或 SHA256 与原产物不符');verified=true;
      })();
      try{
        const result=await consume(outcome,chunks,abort.signal);abort.signal.throwIfAborted();if(!verified)throw Error('完整导出消费者未读取并核验所有字节');
        await this.store.event(id,'app_file_pull_export_result',{transferId,artifact:outcome.artifact});return result;
      }finally{await chunks.return(undefined);}
    }catch(error){await this.store.event(id,'app_file_pull_export_error',{transferId,error:String(error)});throw error;}
    finally{signal?.removeEventListener('abort',cancel);if(s.readAbort===abort)s.readAbort=undefined;this.release(id,s);}
  }
  async removeFilePullArtifact(id:string,transferId:string){
    const s=this.get(id);this.assertOwner(s);AppFileTransferId.parse(transferId);if(s.busy||s.finalizing||s.cancelReason&&!s.cleanupOnly)throw new ActionRejectedError('设备正在执行操作或结束');if(!s.driver.removeFilePullArtifact)throw new ActionRejectedError('当前设备没有完整拉取产物清理通道');s.busy=true;
    try{await this.store.event(id,'app_file_pull_remove_intent',{transferId});const outcome=validateAppFilePullOutcome(await s.driver.removeFilePullArtifact(s.project.appId,transferId),{deviceId:s.driver.device.id,appId:s.project.appId,platform:s.driver.device.platform});
      if(outcome.request.transferId!==transferId||!outcome.artifactRemovedAt)throw Error('拉取清理回执不匹配或未保留原结果');await this.store.event(id,'app_file_pull_remove_result',{outcome});return outcome;
    }catch(error){if(!(error instanceof ActionRejectedError))s.recoveryRequired=true;await this.store.event(id,'app_file_pull_remove_error',{transferId,error:String(error)});throw error;}finally{this.release(id,s);}
  }
  releaseFiles(id:string){return this.fileLifecycle(id,false,{});}
  private async fileLifecycle(id:string,preparing:boolean,input:unknown){
    const s=this.get(id);this.assertOwner(s);
    if(preparing)this.assertObservable(s);
    if(s.busy||s.finalizing)throw new ActionRejectedError('设备正在执行操作或结束');
    if(s.cancelReason&&(preparing||!s.cleanupOnly))throw new ActionRejectedError(s.cancelReason);
    if(preparing&&s.recoveryRequired)throw new ActionRejectedError('先释放文件工具，再恢复连接并核对现场');
    const options=AppFilePreparationOptions.parse(input);
    if(preparing?!s.driver.prepareFiles:!s.driver.releaseFiles)throw new ActionRejectedError('当前设备没有显式 App 文件工具生命周期');
    const abort=new AbortController(),event=preparing?'app_files_prepare':'app_files_release';s.readAbort=abort;s.busy=true;let invoked=false;
    try{
      await this.store.event(id,event+'_intent',preparing?{options}:{});invoked=true;
      const raw=preparing?await s.driver.prepareFiles!(s.project.appId,options,abort.signal):await s.driver.releaseFiles!(s.project.appId);
      const result=(preparing?AppFilePreparation:AppFileRelease).parse(raw),source=({android:'android-run-as',harmony:'harmony-debug-bundle'} as Record<string,string>)[s.driver.device.platform];
      if(result.appId!==s.project.appId||result.deviceId!==s.driver.device.id||result.source!==source)throw Error('App 文件工具结果不属于当前会话');
      await this.store.event(id,event+'_result',{result});return result;
    }catch(error){
      const uncertain=invoked&&!(error instanceof ActionRejectedError);if(uncertain)s.recoveryRequired=true;
      await this.store.event(id,event+'_error',{error:String(error),dispatched:uncertain?'unknown':false});throw error;
    }finally{if(s.readAbort===abort)s.readAbort=undefined;this.release(id,s);}
  }
  async webview(id:string,input:unknown){
    const s=this.get(id);this.assertOwner(s);this.assertObservable(s);if(s.busy)throw new Error('设备正在执行动作');
    const action=WebViewAction.parse(input);if(!s.driver.webview)throw new Error('该设备没有可用的 WebView DOM 通道');
    s.busy=true;const mutation=action.type==='click'||action.type==='fill';
    try{if(mutation&&s.recoveryRequired)throw new ActionRejectedError('先恢复连接并核对上次动作结果');if(s.cancelReason)throw new Error(s.cancelReason);if(mutation&&s.actions>=s.project.maxActions)throw new Error('达到动作预算');
      s.observation=await this.capture(id,s.driver);if(s.observation.appId!==s.project.appId)throw new Error('WebView 不属于当前被测 App');
      if(mutation)s.actions++;await this.store.event(id,'webview_intent',{action});
      const result=await s.driver.webview(s.project.appId,action);await this.store.event(id,'webview_result',{action,result});return result;
    }catch(e){if(mutation&&!(e instanceof ActionRejectedError))s.recoveryRequired=true;await this.store.event(id,'webview_error',{action,error:String(e),dispatched:mutation&&!(e instanceof ActionRejectedError)?'unknown':false});throw e;}finally{this.release(id,s);}
  }
  private async trafficForChecks(s:Session,checks:Check[],final=false){
    const requiredMock=s.scenario?.rules.some(rule=>rule.required);
    if(checks.some(needsNetworkEvidence)||requiredMock&&(final||checks.some(needsMockInput)))return this.traffic(s);
    // Keep proxy ownership validation even when no check consumes a full export.
    await s.proxy?.verify();return undefined;
  }
  async traffic(s:Session){
    if(!s.network)return undefined;
    await s.proxy!.verify();
    const traffic=await s.network.snapshot();
    if(traffic.scenarioId!==s.scenario!.id)throw new Error('网络场景身份发生变化');
    await this.store.blob(s.run.id,id('traffic')+'.json',JSON.stringify(traffic,null,2));
    // Unmatched requests are evidence too: a wrong request parameter can explain a missed Mock.
    // Input-dependent checks and the required-hit checks enforce the scene separately.
    if(!traffic.flows.length&&!traffic.interceptionFailures?.length&&!traffic.droppedInterceptionFailures)return undefined;
    return traffic;
  }
  async close(){
    const failures:string[]=[];
    for(const id of [...this.items.keys()]){
      try{const run=await this.cancel(id,'应用退出，运行被中断');if(run.cleanup?.status==='failed')failures.push(`${id}: ${run.cleanup.reason??'resource cleanup remains incomplete'}`);}
      catch(error){failures.push(`${id}: ${String(error)}`);}
    }
    if(failures.length)throw new AggregateError(failures,`Host session shutdown incomplete: ${failures.join('; ')}`);
  }
}
