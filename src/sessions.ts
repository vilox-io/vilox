import {BatchStepsSchema,selectElements} from './batch.js';
import type { Element, Action, Check, CheckResult, Device, Observation, Project, RunRecord, TestCase, Scenario } from './contracts.js';
import { aggregate } from './contracts.js';
import { ActionRejectedError, DeviceLock, driverFor, type Driver } from './devices.js';
import { Store, digest, id } from './store.js';
import { evaluate } from './oracles.js';
import { NetworkWorker } from './network.js';
import { createScenario } from './scenarios.js';
import { AndroidProxyLease } from './proxy-lease.js';

interface Session { batchToken?:symbol; done:Promise<RunRecord>; resolveDone:(run:RunRecord)=>void; actions:number; timer?:ReturnType<typeof setTimeout>; cancelReason?:string; network?:NetworkWorker; proxy?:AndroidProxyLease; scenario?:Scenario; run:RunRecord; project:Project; driver:Driver; lock:DeviceLock; observation:Observation; checks:Check[]; checkResults:CheckResult[]; stopCapture:()=>Promise<string[]>; busy:boolean; }
export class HostSessions {
  private items=new Map<string,Session>();
  constructor(readonly store:Store,private visual?:(runId:string,project:Project,check:Check,obs:Observation)=>Promise<CheckResult>,private makeDriver:(device:Device)=>Driver=driverFor){}
  private async capture(runId:string,driver:Driver,screenshotRequested=false,treeRequested=true){
    const obs=await driver.observe({screenshot:screenshotRequested,tree:treeRequested});const screenshot=obs.screenshot?await this.store.blob(runId,obs.id+'.png',Buffer.from(obs.screenshot,'base64')):undefined;
    const tree=await this.store.blob(runId,obs.id+(obs.treeFormat==='json'?'.json':'.xml'),obs.tree);
    await this.store.event(runId,'observation',{...obs,screenshot,tree});return obs;
  }
  publicObservation(obs:Observation,runId:string){const elements=obs.elements.filter(e=>(!e.packageName||e.packageName===obs.appId)&&(e.clickable||e.scrollable||e.text||e.description));return{...obs,totalElements:obs.elements.length,elements,screenshot:obs.screenshot?`runs/${runId}/${obs.id}.png`:undefined,tree:`runs/${runId}/${obs.id}.${obs.treeFormat==='json'?'json':'xml'}`};}
  async create(project:Project,device:Device,checks:Check[]=[],binding?:{suiteId:string;testCase:TestCase},networkSetup?:{scenario?:Scenario;configureDeviceProxy:boolean},coldStart=false){
    if(project.platform!==device.platform)throw new Error('设备平台与项目不匹配');
    if(networkSetup&&!networkSetup.configureDeviceProxy)throw new Error('需要明确选择为本次测试配置并恢复设备代理');
    if(networkSetup?.scenario&&networkSetup.scenario.projectId!==project.id)throw new Error('Mock 场景不属于当前项目');
    const driver=this.makeDriver(device),lock=new DeviceLock();await lock.acquire(this.store,device.id);
    const scene=networkSetup?(networkSetup.scenario??createScenario(project.id,'全程网络采集',[])):undefined;
    const frozen=structuredClone({project,checks,case:binding?.testCase,scenario:scene,executionMode:'host-driven',coldStart});
    const run:RunRecord={id:id('session'),projectId:project.id,suiteId:binding?.suiteId??'host-session',caseId:binding?.testCase.id,executionMode:'host',device,startedAt:new Date().toISOString(),status:'running',verdict:'inconclusive',contractHash:digest(frozen),results:[]};
    let network:NetworkWorker|undefined,proxy:AndroidProxyLease|undefined;
    let stopCapture:(()=>Promise<string[]>)|undefined;
    try{
      await this.store.put('runs',run.id,run);await this.store.put(`runs/${run.id}`,'contract',frozen,true);
      if(networkSetup){
        network=new NetworkWorker(this.store,run.id);await network.activate(scene!,project.schemaPath);
        proxy=new AndroidProxyLease(this.store,device);await proxy.attach(run.id,network.info!.proxy);
        await this.store.event(run.id,'scenario_activated',{id:scene!.id,hash:scene!.hash});
      }
      stopCapture=await driver.startCapture(this.store,run.id);await this.store.event(run.id,'app_launch_requested',{appId:project.appId,coldStart,clearsData:false});
      await driver.launch(project.appId,coldStart);await this.store.event(run.id,'app_launched',{appId:project.appId,coldStart,clearsData:false,driverCommandCompleted:true});
      // Cold launch can leave the UI thread busy. Preserve an initial frame;
      // source-directed waits happen before a fresh semantic action/check read.
      const observation=await this.capture(run.id,driver,true,!coldStart);
      let resolveDone!:(run:RunRecord)=>void;const done=new Promise<RunRecord>(resolve=>{resolveDone=resolve;});
      this.items.set(run.id,{done,resolveDone,run,project,driver,lock,checks:structuredClone(checks),network,proxy,scenario:scene,checkResults:[],observation,stopCapture,busy:false,actions:0});
      this.get(run.id).timer=setTimeout(()=>{void this.cancel(run.id,'运行超过时间预算').catch(()=>{});},project.timeoutSeconds*1000);
      await this.store.event(run.id,'host_session_started',{appId:project.appId,checks});
      return{run,observation:this.publicObservation(observation,run.id)};
    }catch(e:any){
      await stopCapture?.().catch(()=>{});await proxy?.restore().catch(async err=>{await this.store.event(run.id,'cleanup_error',{message:String(err)});});network?.stop();await driver.close?.().catch(()=>{});await lock.release();run.status='blocked';run.verdict='blocked';run.error=e.message;run.endedAt=new Date().toISOString();await this.store.put('runs',run.id,run);throw e;
    }
  }
  get(id:string){const s=this.items.get(id);if(!s)throw new Error('会话不存在或已结束');return s;}
  async observe(id:string,screenshot=true,owner?:symbol){const s=this.get(id);this.assertOwner(s,owner);if(s.busy)throw new Error('设备正在执行动作');s.busy=true;try{s.observation=await this.capture(id,s.driver,screenshot);return this.publicObservation(s.observation,id);}finally{this.release(id,s);}}
  async act(id:string,action:Action,owner?:symbol){
    const s=this.get(id);this.assertOwner(s,owner);if(s.busy)throw new Error('设备正在执行动作');s.busy=true;
    try{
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
      try{await s.driver.act(action,s.observation);await this.store.event(id,'action',{action,status:'dispatched'});}
      catch(e:any){await this.store.event(id,e instanceof ActionRejectedError?'action_rejected':'action_error',{action,error:e.message,dispatched:e instanceof ActionRejectedError?false:'unknown'});
        if(!(e instanceof ActionRejectedError))await this.capture(id,s.driver,true).catch(()=>{});throw e;}
      s.observation=await this.capture(id,s.driver);return this.publicObservation(s.observation,id);
    }finally{this.release(id,s);}
  }
  private release(id:string,s:Session){s.busy=false;if(s.cancelReason&&!s.batchToken)void this.finish(id).catch(()=>{});}
  async cancel(id:string,reason='用户停止执行'){const s=this.get(id);s.cancelReason=reason;if(!s.busy&&!s.batchToken)return this.finish(id);return s.done;}
  async finish(id:string,owner?:symbol){
    const s=this.get(id);this.assertOwner(s,owner);if(s.busy)throw new Error('设备正在执行动作');s.busy=true;
    try{
      s.observation=await this.capture(id,s.driver,true);
      const traffic=await this.traffic(s);
      const checks=[...s.checkResults];
      for(const c of s.checks.filter(c=>c.phase==='final'))checks.push(c.kind==='visual'&&this.visual?await this.visual(id,s.project,c,s.observation):evaluate(c,s.observation,traffic));
      if(s.scenario){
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
      const files=await s.stopCapture().catch(async e=>{await this.store.event(id,'capture_error',{message:e.message});return[];});
      await this.store.event(id,'capture_finished',{files});
      try{await s.proxy?.restore();}catch(e:any){s.run.status='blocked';if(s.run.verdict!=='failed')s.run.verdict='blocked';s.run.error=e.message;await this.store.event(id,'cleanup_error',{message:e.message});}
      s.network?.stop();
      await s.driver.close?.().catch(async e=>{s.run.status='blocked';if(s.run.verdict!=='failed')s.run.verdict='blocked';await this.store.event(id,'cleanup_error',{message:String(e)});});
      await s.lock.release().catch(async e=>{s.run.status='blocked';if(s.run.verdict!=='failed')s.run.verdict='blocked';await this.store.event(id,'cleanup_error',{message:String(e)});});this.items.delete(id);
      if(s.cancelReason){s.run.status='cancelled';s.run.error=s.cancelReason;if(s.run.verdict!=='failed')s.run.verdict='blocked';}
      s.run.endedAt=new Date().toISOString();try{await this.store.put('runs',id,s.run);await this.store.event(id,'run_finished',s.run);}finally{s.resolveDone(s.run);}
    }
    return s.run;
  }
  async checkpoint(id:string,checkId:string,owner?:symbol){
    const s=this.get(id);this.assertOwner(s,owner);if(s.busy)throw new Error('设备正在执行动作');
    const check=s.checks.find(c=>c.id===checkId);if(!check)throw new Error('检查项没有在会话开始前冻结');
    if(check.phase!=='after_step')throw new Error('最终检查在会话结束时执行');
    s.busy=true;try{s.observation=await this.capture(id,s.driver,check.kind==='visual');const result=check.kind==='visual'&&this.visual?await this.visual(id,s.project,check,s.observation):evaluate(check,s.observation,await this.traffic(s));s.checkResults.push(result);await this.store.event(id,'check',result);if(result.verdict!=='passed'&&!s.observation.screenshot){const evidence=await this.capture(id,s.driver,true).catch(()=>undefined);if(evidence)await this.store.event(id,'failure_context',{checkId:check.id,observationId:evidence.id,note:'判定后的补充现场，不替代原判定时刻的证据'});}return result;}finally{this.release(id,s);}
  }
  private assertOwner(s:Session,owner?:symbol){if(s.batchToken&&s.batchToken!==owner)throw new Error('受控步骤正在执行，请先等待完成或取消');}
  async batch(id:string,input:unknown,finish=false){
    const steps=BatchStepsSchema.parse(input),s=this.get(id);this.assertOwner(s);if(s.busy)throw new Error('设备正在执行动作');
    for(const step of steps)if(step.type==='check'&&!s.checks.some(c=>c.id===step.checkId&&c.phase==='after_step'))throw new Error('步骤引用了未冻结的检查点');
    const lastAction=steps.findLastIndex(step=>['tap','type','back','swipe'].includes(step.type));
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
        }else if(step.type==='observe'){
          await this.observe(id,step.screenshot,token);results.push({index,type:step.type});
        }else{
          let target:Element|undefined;
          if('selector'in step){
            const deadline=performance.now()+step.timeoutMs;
            while(true){
              if(s.cancelReason)throw new Error(s.cancelReason);
              await this.observe(id,false,token);
              if(s.observation.treeError)throw new Error('取树失败，无法证明目标身份');
              if(s.observation.appId!==s.project.appId)throw new Error('已离开当前被测 App，交回执行者确认');
              const matches=selectElements(s.observation.elements,step.selector);
              if(matches.length>1)throw new Error('目标不唯一，交回执行者选择');
              if(matches.length===1){target=matches[0];break;}
              if(performance.now()>=deadline)throw new Error('等待目标超时，交回执行者处理');
              await new Promise(r=>setTimeout(r,150));
            }
          }else{
            await this.observe(id,false,token);
            if(s.observation.appId!==s.project.appId)throw new Error('已离开当前被测 App，交回执行者确认');
          }
          if(step.type==='tap'||step.type==='type'){
            await this.act(id,{type:'tap',observationId:s.observation.id,elementId:target!.id},token);
            if(step.type==='type')await this.act(id,{type:'type',observationId:s.observation.id,text:step.text},token);
          }else if(step.type==='back')await this.act(id,{type:'back',observationId:s.observation.id},token);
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
  async traffic(s:Session){
    if(!s.network)return undefined;
    await s.proxy!.verify();
    const traffic=await s.network.snapshot();
    if(traffic.scenarioId!==s.scenario!.id)throw new Error('网络场景身份发生变化');
    await this.store.blob(s.run.id,id('traffic')+'.json',JSON.stringify(traffic,null,2));
    // An installed route is not proof of App traffic. Missing the required fixtures blocks all network assertions.
    const required=s.scenario!.rules.filter(r=>r.required);
    if(!traffic.flows.length||required.some(r=>!traffic.flows.some(f=>f.ruleId===r.id&&f.complete&&!f.error)))return undefined;
    return traffic;
  }
  async close(){for(const id of this.items.keys())await this.cancel(id,'应用退出，运行被中断').catch(()=>{});}
}
