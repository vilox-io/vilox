import {bindChecks} from './check-bindings.js';
import {videoFrameWindow} from '@vela/device/integration';
import {checkWindow,windowFlows} from './check-window.js';
import {setTimeout as delay} from 'node:timers/promises';
import {TargetChangedError} from '@vela/device/integration';
import {scrollToTarget} from '@vela/device/integration';
import {WebViewAction} from '@vela/device/integration';
import {waitForTarget} from '@vela/device/selectors';
import {BatchStepsSchema} from './batch.js';
import type { Element, Action, Check, CheckResult, Device, Observation, Project, RunRecord, TestCase, Scenario } from './contracts.js';
import { aggregate } from './contracts.js';
import { ActionRejectedError, DeviceLock, driverFor, type Driver } from './devices.js';
import { Store, digest, id } from './store.js';
import { evaluate } from './oracles.js';
import { NetworkWorker } from './network.js';
import { createScenario } from './scenarios.js';
import { AndroidProxyLease } from './proxy-lease.js';

interface Session { debug?:boolean; recoveryRequired?:boolean; batchToken?:symbol; done:Promise<RunRecord>; resolveDone:(run:RunRecord)=>void; actions:number; timer?:ReturnType<typeof setTimeout>; cancelReason?:string; network?:NetworkWorker; proxy?:AndroidProxyLease; scenario?:Scenario; run:RunRecord; project:Project; driver:Driver; lock:DeviceLock; observation:Observation; checks:Check[]; checkResults:CheckResult[]; stopCapture:()=>Promise<string[]>; busy:boolean; }
export class HostSessions {
  private items=new Map<string,Session>();
  constructor(readonly store:Store,private visual?:(runId:string,project:Project,check:Check,obs:Observation)=>Promise<CheckResult>,private makeDriver:(device:Device)=>Driver=driverFor){}
  private async capture(runId:string,driver:Driver,screenshotRequested=false,treeRequested=true){
    const obs=await driver.observe({screenshot:screenshotRequested,tree:treeRequested});const screenshot=obs.screenshot?await this.store.blob(runId,obs.id+'.png',Buffer.from(obs.screenshot,'base64')):undefined;
    const tree=await this.store.blob(runId,obs.id+(obs.treeFormat==='json'?'.json':'.xml'),obs.tree);
    await this.store.event(runId,'observation',{...obs,screenshot,tree});return obs;
  }
  publicObservation(obs:Observation,runId:string){const elements=obs.elements.filter(e=>(!e.packageName||e.packageName===obs.appId)&&(e.clickable||e.scrollable||e.text||e.description));return{...obs,totalElements:obs.elements.length,elements,screenshot:obs.screenshot?`runs/${runId}/${obs.id}.png`:undefined,tree:`runs/${runId}/${obs.id}.${obs.treeFormat==='json'?'json':'xml'}`};}
  async create(project:Project,device:Device,checks:Check[]=[],binding?:{suiteId:string;testCase:TestCase},networkSetup?:{scenario?:Scenario;configureDeviceProxy:boolean},coldStart=false,debug=false){
    if(project.platform!==device.platform)throw new Error('设备平台与项目不匹配');
    if(networkSetup&&device.platform!=='android')throw new Error('iOS 模拟器暂不支持网络代理与 Mock；请关闭网络采集后执行界面用例');
    if(networkSetup&&!networkSetup.configureDeviceProxy)throw new Error('需要明确选择为本次测试配置并恢复设备代理');
    if(networkSetup?.scenario&&networkSetup.scenario.projectId!==project.id)throw new Error('Mock 场景不属于当前项目');
    const scene=networkSetup?(networkSetup.scenario??createScenario(project.id,'全程网络采集',[])):undefined;
    const resolvedChecks=bindChecks(checks,scene);
    const driver=this.makeDriver(device),lock=new DeviceLock();await lock.acquire(this.store,device.id);
    const frozen=structuredClone({project,checks,resolvedChecks,case:binding?.testCase,scenario:scene,executionMode:'host-driven',coldStart,debug});
    const run:RunRecord={id:id('session'),projectId:project.id,suiteId:binding?.suiteId??(debug?'debug-session':'host-session'),caseId:binding?.testCase.id,executionMode:'host',device,startedAt:new Date().toISOString(),status:'running',verdict:'inconclusive',contractHash:digest(frozen),results:[]};
    let network:NetworkWorker|undefined,proxy:AndroidProxyLease|undefined;
    let stopCapture:(()=>Promise<string[]>)|undefined;
    try{
      const appIdentity=driver.appIdentity?await driver.appIdentity(project.appId):{status:'not_provided'};const runtimeContext=driver.runtimeContext?await driver.runtimeContext():null;run.contractHash=digest({...frozen,appIdentity,runtimeContext});
      await this.store.put('runs',run.id,run);await this.store.put(`runs/${run.id}`,'contract',{...frozen,appIdentity,runtimeContext},true);await this.store.event(run.id,'app_identity',appIdentity);
      if(networkSetup){
        network=new NetworkWorker(this.store,run.id);await network.activate(scene!,project.schemaPath);
        proxy=new AndroidProxyLease(this.store,device);await proxy.attach(run.id,network.info!.proxy);
        await this.store.event(run.id,'scenario_activated',{id:scene!.id,hash:scene!.hash});
      }
      if(debug){stopCapture=async()=>[];await this.store.event(run.id,'debug_capture_started',{appId:project.appId,launchPerformed:false});}
      else{
        stopCapture=await driver.startCapture(this.store,run.id);await this.store.event(run.id,'app_launch_requested',{appId:project.appId,coldStart,clearsData:false});
        const launch=await driver.launch(project.appId,coldStart);await this.store.event(run.id,'app_launched',{appId:project.appId,coldStart,mode:launch?.mode??'driver_completed',clearsData:false,driverCommandCompleted:launch?.mode!=='reused'});
      }
      // Cold launch can leave the UI thread busy. Preserve an initial frame;
      // source-directed waits happen before a fresh semantic action/check read.
      const observation=await this.capture(run.id,driver,coldStart,!coldStart);
      let resolveDone!:(run:RunRecord)=>void;const done=new Promise<RunRecord>(resolve=>{resolveDone=resolve;});
      this.items.set(run.id,{debug,done,resolveDone,run,project,driver,lock,checks:resolvedChecks,network,proxy,scenario:scene,checkResults:[],observation,stopCapture,busy:false,actions:0});
      if(!debug)this.get(run.id).timer=setTimeout(()=>{void this.cancel(run.id,'运行超过时间预算').catch(()=>{});},project.timeoutSeconds*1000);
      await this.store.event(run.id,'host_session_started',{appId:project.appId,checks});
      return{run,observation:this.publicObservation(observation,run.id)};
    }catch(e:any){
      await stopCapture?.().catch(()=>{});await proxy?.restore().catch(async err=>{await this.store.event(run.id,'cleanup_error',{message:String(err)});});network?.stop();await driver.close?.().catch(()=>{});await lock.release();run.status='blocked';run.verdict='blocked';run.error=e.message;run.endedAt=new Date().toISOString();await this.store.put('runs',run.id,run);throw e;
    }
  }
  debugSessions(projectId:string){return [...this.items.values()].filter(s=>s.debug&&s.project.id===projectId).map(s=>({run:s.run,scenario:s.scenario,busy:s.busy,observation:this.publicObservation(s.observation,s.run.id)}));}
  async applyDebug(id:string,scenario:Scenario){
    const s=this.get(id);if(!s.debug)throw Error('只能修改实时调试会话，不能修改固定测试');
    if(s.busy||s.cancelReason)throw Error('会话正在处理操作或结束，请稍后重试');
    if(!s.network||!s.proxy)throw Error('该会话没有网络采集');
    if(s.project.id!==scenario.projectId)throw Error('场景不属于当前项目');
    s.busy=true;
    try{
      await s.proxy.verify();
      await this.store.event(id,'debug_apply_requested',{scenarioId:scenario.id,hash:scenario.hash});
      try{await s.network.activate(scenario,s.project.schemaPath)}catch(e){if(e instanceof Error&&/requests still active/.test(e.message))throw Error('仍有请求未结束，已保留当前 Mock；请求结束后可重新应用');throw e}
      s.scenario=scenario;
      await this.store.event(id,'debug_scenario_applied',{scenarioId:scenario.id,hash:scenario.hash});
      return{scenarioId:scenario.id,hash:scenario.hash};
    }finally{this.release(id,s);}
  }
  get(id:string){const s=this.items.get(id);if(!s)throw new Error('会话不存在或已结束');return s;}
  async observe(id:string,screenshot=true,owner?:symbol){const s=this.get(id);this.assertOwner(s,owner);if(s.busy)throw new Error('设备正在执行动作');s.busy=true;try{s.observation=await this.capture(id,s.driver,screenshot);return this.publicObservation(s.observation,id);}finally{this.release(id,s);}}
  async act(id:string,action:Action,owner?:symbol){
    const s=this.get(id);this.assertOwner(s,owner);if(s.busy)throw new Error('设备正在执行动作');s.busy=true;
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
      try{s.observation=await this.capture(id,s.driver);}catch(error){s.recoveryRequired=true;await this.store.event(id,'post_action_observation_error',{dispatched:true,error:String(error)});throw error;}return this.publicObservation(s.observation,id);
    }finally{this.release(id,s);}
  }
  private release(id:string,s:Session){s.busy=false;if(s.cancelReason&&!s.batchToken)void this.finish(id).catch(()=>{});}
  async cancel(id:string,reason='用户停止执行'){const s=this.get(id);s.cancelReason=reason;if(!s.busy&&!s.batchToken)return this.finish(id);return s.done;}
  async finish(id:string,owner?:symbol){
    const s=this.get(id);this.assertOwner(s,owner);if(s.busy)throw new Error('设备正在执行动作');s.busy=true;
    try{
      if(s.recoveryRequired)s.cancelReason??='设备连接或动作结果尚未核对';
      if(!s.debug)s.observation=await this.capture(id,s.driver,true);
      const traffic=await this.traffic(s);
      const checks=[...s.checkResults];
      for(const c of s.checks.filter(c=>c.phase==='final'))checks.push(await this.judge(s,c,traffic));
      if(s.scenario&&!s.debug){
        for(const rule of s.scenario.rules.filter(r=>r.required))checks.push(evaluate({id:'required_'+rule.id,kind:'mock_hit',direction:'response',description:'必需 Mock 命中 '+rule.id,target:rule.id,operator:'gte',expected:1,field:'',phase:'final',sourceIds:[],ruleId:rule.id},s.observation,traffic));
      }
      for(const c of s.checks)if(!checks.some(r=>r.checkId===c.id))checks.push({checkId:c.id,description:c.description,verdict:'blocked',evidenceIds:[],reason:'未执行要求的检查点'});
      for(const result of checks)await this.store.event(id,'check',result);
      s.run.results=[{caseId:s.run.caseId??'host-session',scenarioId:s.scenario?.id??null,status:'completed',checks,verdict:aggregate(checks)}];
      s.run.status=s.cancelReason?'cancelled':'completed';s.run.verdict=aggregate(checks);
      if(s.cancelReason){s.run.error=s.cancelReason;if(s.run.verdict!=='failed')s.run.verdict='blocked';}
    }catch(e:any){s.run.status='blocked';s.run.verdict=s.checkResults.some(c=>c.verdict==='failed')?'failed':'blocked';s.run.error=e.message;}
    finally{
      clearTimeout(s.timer);
      const cleanupFailure=(e:unknown)=>{s.run.status='blocked';if(s.run.verdict!=='failed')s.run.verdict='blocked';s.run.error=String(e);};
      const record=async(type:string,data:unknown)=>{try{await this.store.event(id,type,data);}catch(e){cleanupFailure(e);}};
      // Each release must run even when evidence storage itself is unavailable.
      const files=await s.stopCapture().catch(async e=>{cleanupFailure(e);await record('capture_error',{message:String(e)});return[];});
      await record('capture_finished',{files});
      try{await s.proxy?.restore();}catch(e){cleanupFailure(e);await record('cleanup_error',{message:String(e)});}
      s.network?.stop();
      try{await s.driver.close?.();}catch(e){cleanupFailure(e);await record('cleanup_error',{message:String(e)});}
      try{await s.lock.release();}catch(e){cleanupFailure(e);await record('cleanup_error',{message:String(e)});}
      this.items.delete(id);
      if(s.cancelReason){s.run.status='cancelled';s.run.error=s.cancelReason;if(s.run.verdict!=='failed')s.run.verdict='blocked';}
      s.run.endedAt=new Date().toISOString();try{await this.store.put('runs',id,s.run);await this.store.event(id,'run_finished',s.run);}finally{s.resolveDone(s.run);}
    }
    return s.run;
  }
  async checkpoint(id:string,checkId:string,owner?:symbol){
    const s=this.get(id);this.assertOwner(s,owner);if(s.busy)throw new Error('设备正在执行动作');
    const check=s.checks.find(c=>c.id===checkId);if(!check)throw new Error('检查项没有在会话开始前冻结');
    if(check.phase!=='after_step')throw new Error('最终检查在会话结束时执行');
    s.busy=true;try{s.observation=await this.capture(id,s.driver,check.kind==='visual');const result=await this.judge(s,check,await this.traffic(s));s.checkResults.push(result);await this.store.event(id,'check',result);if(result.verdict!=='passed'&&!s.observation.screenshot){const evidence=await this.capture(id,s.driver,true).catch(()=>undefined);if(evidence)await this.store.event(id,'failure_context',{checkId:check.id,observationId:evidence.id,note:'判定后的补充现场，不替代原判定时刻的证据'});}return result;}finally{this.release(id,s);}
  }
  private async judge(s:Session,check:Check,traffic:Awaited<ReturnType<HostSessions['traffic']>>){
    try{
      let visualObservedAt=s.observation.at;
      const outgoing=['network_field','network_count','event_count'].includes(check.kind)&&check.direction==='request';
      const needsInput=check.requiresMock===true||check.requiresMock!==false&&check.phase==='final'&&!outgoing&&check.kind!=='mock_hit';
      if(needsInput&&s.scenario?.rules.some(rule=>rule.required&&!traffic?.flows.some(flow=>flow.ruleId===rule.id&&flow.complete&&!flow.error)))return{checkId:check.id,description:check.description,expected:check.expected,verdict:'blocked' as const,evidenceIds:[],reason:'所需 Mock 尚未实际命中，不能把未建立的数据条件当作界面验收；请求参数检查仍独立保留。'};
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
        }else{traffic=await this.traffic(s);if(traffic)traffic={...traffic,flows:windowFlows(traffic.flows,window.start)};}
        await this.store.event(s.run.id,'check_window',{checkId:check.id,...window});
      }
      const observedAt=check.kind==='visual'?visualObservedAt:check.kind.startsWith('ui_')||check.kind==='foreground'?s.observation.at:new Date().toISOString();
      const result=check.kind==='visual'&&this.visual?await this.visual(s.run.id,s.project,check,s.observation):evaluate(check,s.observation,traffic);
      return{...result,observedAt};
    }catch(error){return{checkId:check.id,description:check.description,expected:check.expected,verdict:'inconclusive' as const,evidenceIds:[],reason:error instanceof Error?error.message:String(error)};}
  }
  private assertOwner(s:Session,owner?:symbol){if(s.batchToken&&s.batchToken!==owner)throw new Error('受控步骤正在执行，请先等待完成或取消');}
  async batch(id:string,input:unknown,finish=false){
    const steps=BatchStepsSchema.parse(input),s=this.get(id);this.assertOwner(s);if(s.busy)throw new Error('设备正在执行动作');
    for(const step of steps)if(step.type==='check'&&!s.checks.some(c=>c.id===step.checkId&&c.phase==='after_step'))throw new Error('步骤引用了未冻结的检查点');
    const lastAction=steps.findLastIndex(step=>['tap','type','fill','long_press','double_tap','back','swipe','scroll_to'].includes(step.type));
    if(finish&&lastAction>=0&&!steps.slice(lastAction+1).some(step=>step.type==='wait_for'))throw new Error('自动结束前必须包含动作后的 wait_for 页面就绪条件；应选择能识别目标页面的元素，不是点击前已有的相同文案。未知时先执行动作并返回观察，再决定就绪条件。');
    const token=Symbol('batch');s.batchToken=token;let completedSteps=0;const started=performance.now();
    const results:{index:number;type:string;check?:CheckResult}[]=[];
    try{
      await this.store.event(id,'batch_started',{steps,finish});
      for(const [index,step] of steps.entries()){
        if(s.cancelReason)throw new Error(s.cancelReason);
        if(performance.now()-started>45000)throw new Error('本次批量执行超过45秒预算');
        if(step.type==='check'){
          const check=await this.checkpoint(id,step.checkId,token);results.push({index,type:step.type,check});
          if(check.verdict!=='passed')throw new Error('冻结检查未通过：'+check.checkId+'（'+check.verdict+'）');
        }else if(step.type==='scroll_to'){
          await scrollToTarget(async()=>{await this.observe(id,false,token);return s.observation;},async action=>this.act(id,action,token),step.selector,{...step,timeoutMs:Math.min(step.timeoutMs,Math.max(1,45000-(performance.now()-started))),cancelled:()=>Boolean(s.cancelReason),progress:async data=>{await this.store.event(id,'scroll_progress',data);}});results.push({index,type:step.type});
        }else if(step.type==='wait'){await this.act(id,{type:'wait',milliseconds:step.milliseconds},token);results.push({index,type:step.type});
        }else if(step.type==='observe'){
          await this.observe(id,step.screenshot,token);results.push({index,type:step.type});
        }else{
          const targetDeadline=performance.now()+('timeoutMs'in step?step.timeoutMs:0);
          let target:Element|undefined;
          if('selector'in step){
            const resolved=await waitForTarget(async()=>{await this.observe(id,false,token);return s.observation;},step.selector,{timeoutMs:step.timeoutMs,actionable:step.type!=='wait_for',cancelled:()=>Boolean(s.cancelReason),appId:s.observation.appId});
            target=resolved.element;
          }else{
            await this.observe(id,false,token);
            if(![s.project.appId,...(s.project.allowedAppIds??[])].includes(s.observation.appId))throw new Error('已离开允许的测试 App 范围');
          }
          if(step.type==='tap'||step.type==='type'){
            try{await this.act(id,{type:'tap',observationId:s.observation.id,elementId:target!.id},token);}
            catch(error){
              const remaining=targetDeadline-performance.now();
              if(step.type!=='tap'||s.driver.device.platform!=='android'||!(error instanceof TargetChangedError)||remaining<=0)throw error;
              await this.store.event(id,'target_relocation',{selector:step.selector,reason:error.message,dispatched:false,remainingMs:Math.floor(remaining)});
              const resolved=await waitForTarget(async()=>{await this.observe(id,false,token);return s.observation;},step.selector,{timeoutMs:remaining,actionable:true,cancelled:()=>Boolean(s.cancelReason),appId:s.observation.appId});
              await this.act(id,{type:'tap',observationId:s.observation.id,elementId:resolved.element.id},token);
            }
            if(step.type==='type')await this.act(id,{type:'type',observationId:s.observation.id,text:step.text},token);
          }else if(step.type==='fill'||step.type==='long_press'||step.type==='double_tap')await this.act(id,{...step,observationId:s.observation.id,elementId:target!.id},token);
          else if(step.type==='background')await this.act(id,{...step,observationId:s.observation.id},token);
          else if(step.type==='back')await this.act(id,{type:'back',observationId:s.observation.id},token);
          else if(step.type==='swipe')await this.act(id,{...step,observationId:s.observation.id},token);
          results.push({index,type:step.type});
        }
        completedSteps++;
      }
      await this.store.event(id,'batch_completed',{completedSteps,elapsedMs:Math.round(performance.now()-started)});
      const run=finish?await this.finish(id,token):undefined;
      return{status:'completed',completedSteps,results,run,observation:run?undefined:this.publicObservation(s.observation,id)};
    }catch(e:any){
      await this.store.event(id,'batch_paused',{completedSteps,reason:e.message,elapsedMs:Math.round(performance.now()-started)});
      return{status:'paused',completedSteps,reason:e.message,results,observation:this.publicObservation(s.observation,id)};
    }finally{
      delete s.batchToken;
      if(s.cancelReason&&this.items.has(id))await this.finish(id).catch(()=>{});
    }
  }
  async recover(id:string){
    const s=this.get(id);this.assertOwner(s);if(s.busy)throw new Error('设备正在执行动作');s.busy=true;
    try{
      if(s.cancelReason)throw new Error(s.cancelReason);
      const frozen=await this.store.get<any>(`runs/${id}`,'contract');
      if(!s.driver.reconnect)throw new Error('该驱动不支持受控重连');
      s.recoveryRequired=true;await this.store.event(id,'recovery_started',{replaysActions:false});
      const before=await s.driver.appIdentity?.(s.project.appId);
      if(before&&digest(before)!==digest(frozen.appIdentity))throw new Error('被测 App 版本发生变化；必须创建新运行');
      await s.driver.reconnect(s.project.appId);await s.proxy?.verify();
      const fresh=await this.capture(id,s.driver,true);
      if(![s.project.appId,...(s.project.allowedAppIds??[])].includes(fresh.appId)||fresh.treeError)throw new Error('重连后页面身份或界面树无法确认');
      const after=await s.driver.appIdentity?.(s.project.appId);
      if(after&&digest(after)!==digest(frozen.appIdentity))throw new Error('重连期间 App 版本变化；必须创建新运行');
      s.observation=fresh;await this.store.event(id,'recovery_observed',{observationId:fresh.id,replaysActions:false,needsPostconditionCheck:true});s.recoveryRequired=false;
      return{observation:this.publicObservation(fresh,id),needsPostconditionCheck:true,message:'仅恢复连接并重新取证。检查上次动作结果，再决定后续步骤；没有重放动作。'};
    }catch(e){await this.store.event(id,'recovery_failed',{error:String(e),replaysActions:false});throw e;}finally{this.release(id,s);}
  }
  async webview(id:string,input:unknown){
    const s=this.get(id);this.assertOwner(s);if(s.busy)throw new Error('设备正在执行动作');
    const action=WebViewAction.parse(input);if(!s.driver.webview)throw new Error('该设备没有可用的 WebView DOM 通道');
    s.busy=true;const mutation=action.type==='click'||action.type==='fill';
    try{if(mutation&&s.recoveryRequired)throw new ActionRejectedError('先恢复连接并核对上次动作结果');if(s.cancelReason)throw new Error(s.cancelReason);if(mutation&&s.actions>=s.project.maxActions)throw new Error('达到动作预算');
      s.observation=await this.capture(id,s.driver);if(s.observation.appId!==s.project.appId)throw new Error('WebView 不属于当前被测 App');
      if(mutation)s.actions++;await this.store.event(id,'webview_intent',{action});
      const result=await s.driver.webview(s.project.appId,action);await this.store.event(id,'webview_result',{action,result});return result;
    }catch(e){if(mutation&&!(e instanceof ActionRejectedError))s.recoveryRequired=true;await this.store.event(id,'webview_error',{action,error:String(e),dispatched:mutation&&!(e instanceof ActionRejectedError)?'unknown':false});throw e;}finally{this.release(id,s);}
  }
  async traffic(s:Session){
    if(!s.network)return undefined;
    await s.proxy!.verify();
    const traffic=await s.network.snapshot();
    if(traffic.scenarioId!==s.scenario!.id)throw new Error('网络场景身份发生变化');
    await this.store.blob(s.run.id,id('traffic')+'.json',JSON.stringify(traffic,null,2));
    // Unmatched requests are evidence too: a wrong request parameter can explain a missed Mock.
    // Input-dependent checks and the required-hit checks enforce the scene separately.
    if(!traffic.flows.length)return undefined;
    return traffic;
  }
  async close(){for(const id of this.items.keys())await this.cancel(id,'应用退出，运行被中断').catch(()=>{});}
}
