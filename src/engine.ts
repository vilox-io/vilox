import {coldStartForCase} from './case-startup.js';
import { EventEmitter } from 'node:events';
import { aggregate, type CheckResult, type Device, type Observation, type Project, type RunRecord, type Scenario, type Suite, type TestCase } from './contracts.js';
import { Store, digest, id } from './store.js';
import { DeviceLock, driverFor, type Driver } from './devices.js';
import { ModelGateway } from './model.js';
import { NetworkWorker } from './network.js';
import { AndroidProxyLease } from './proxy-lease.js';
import { createScenario } from './scenarios.js';
import { evaluate } from './oracles.js';

export class Engine extends EventEmitter {
  private active=new Map<string,AbortController>();
  private pending=new Map<string,Promise<void>>();
  constructor(readonly store:Store,readonly model:ModelGateway,private driverFactory:(d:Device)=>Driver=driverFor){super();}
  cancel(runId:string){const c=this.active.get(runId);if(!c)throw new Error('运行未处于执行中');c.abort(new Error('用户取消'));}
  async close(){for(const c of this.active.values())c.abort(new Error('应用正在退出'));await Promise.allSettled(this.pending.values());}
  async record(runId:string,type:string,data:unknown){const e=await this.store.event(runId,type,data);this.emit('event',{runId,event:e});return e;}
  async capture(runId:string,driver:Driver):Promise<Observation>{
    const obs=await driver.observe();
    const screenshot=obs.screenshot?await this.store.blob(runId,obs.id+'.png',Buffer.from(obs.screenshot,'base64')):undefined;
    const tree=await this.store.blob(runId,obs.id+(obs.treeFormat==='json'?'.json':'.xml'),obs.tree);
    await this.record(runId,'observation',{...obs,screenshot,tree});return obs;
  }
  async start(project:Project,suite:Suite,device:Device,scenarios:Scenario[]=[],options:{configureDeviceProxy?:boolean;captureNetwork?:boolean}={}):Promise<RunRecord>{
    if(project.id!==suite.projectId||scenarios.some(s=>s.projectId!==project.id))throw new Error('项目与用例 / 场景不匹配');
    if(project.platform!==device.platform)throw new Error('所选设备平台不匹配');
    if((scenarios.length||options.captureNetwork)&&!options.configureDeviceProxy)throw new Error('需要授权配置并恢复设备代理，networkAttached 标记不是接入证据。');
    if(scenarios.some(s=>!s.caseIds.length||s.caseIds.some(id=>!suite.cases.some(c=>c.id===id))))throw new Error('每个 Mock 场景必须显式绑定已冻结的用例');
    const contract=structuredClone({project,suite,scenarios});
    const run:RunRecord={id:id('run'),projectId:project.id,suiteId:suite.id,executionMode:'model',device,startedAt:new Date().toISOString(),status:'running',verdict:'inconclusive',contractHash:digest(contract),results:[]};
    await this.store.put('runs',run.id,run);await this.store.put(`runs/${run.id}`,'contract',contract,true);
    const abort=new AbortController();this.active.set(run.id,abort);
    const pending=this.execute(run,contract.project,contract.suite,device,contract.scenarios,abort,options).catch(async e=>{
      run.status='blocked';run.verdict='blocked';run.error=String(e);run.endedAt=new Date().toISOString();await this.store.put('runs',run.id,run);this.active.delete(run.id);
    }).finally(()=>this.pending.delete(run.id));this.pending.set(run.id,pending);return run;
  }
  private async execute(run:RunRecord,project:Project,suite:Suite,device:Device,scenarios:Scenario[],abort:AbortController,options:{configureDeviceProxy?:boolean;captureNetwork?:boolean}){
    const lock=new DeviceLock();let driver:Driver|undefined;let locked=false;
    const timeout=setTimeout(()=>abort.abort(new Error('运行超过时间预算')),project.timeoutSeconds*1000);
    try{
      driver=this.driverFactory(device);await lock.acquire(this.store,device.id);locked=true;
      await this.record(run.id,'run_started',{device,contractHash:run.contractHash});
      for(const testCase of suite.cases){
        const applicable=scenarios.filter(s=>!s.caseIds.length||s.caseIds.includes(testCase.id));
        for(const scenario of applicable.length?applicable:[null]){
          abort.signal.throwIfAborted();
          await this.runCase(run,project,testCase,scenario,driver,abort.signal,options);
          await this.store.put('runs',run.id,run);
        }
      }
      run.status='completed';run.verdict=aggregate(run.results);
    }catch(e:any){run.status=abort.signal.aborted?'cancelled':'blocked';run.error=e.message;run.verdict=run.results.some(r=>r.verdict==='failed')?'failed':'blocked';await this.record(run.id,'run_error',{message:e.message});}
    finally{
      clearTimeout(timeout);
      await driver?.close?.().catch(async e=>{await this.record(run.id,'cleanup_error',{message:e.message});run.status='blocked';if(run.verdict!=='failed')run.verdict='blocked';});
      if(locked)await lock.release().catch(async e=>{await this.record(run.id,'cleanup_error',{message:e.message});run.status='blocked';if(run.verdict!=='failed')run.verdict='blocked';});
      run.endedAt=new Date().toISOString();await this.store.put('runs',run.id,run);this.active.delete(run.id);await this.record(run.id,'run_finished',run);
    }
  }
  private async runCase(run:RunRecord,project:Project,testCase:TestCase,scenario:Scenario|null,driver:Driver,signal:AbortSignal,options:{configureDeviceProxy?:boolean;captureNetwork?:boolean}){
    const net=new NetworkWorker(this.store,run.id);let proxy:AndroidProxyLease|undefined;
    const startedAt=new Date().toISOString();
    const scene=scenario??(options.captureNetwork?createScenario(project.id,'功能全程采集',[]):null);
    const traffic=async()=>{
      if(!scene)return undefined;
      await proxy!.verify();const live=await net.snapshot();
      if(live.scenarioId!==scene.id)throw new Error('网络场景身份发生变化');
      const flows=live.flows;
      if(!flows.length||scene.rules.filter(r=>r.required).some(r=>!flows.some(f=>f.ruleId===r.id&&f.complete&&!f.error)))return undefined;
      return live;
    };
    const checks:CheckResult[]=[];let obs:Observation|undefined;let stopCapture:(()=>Promise<string[]>)|undefined;
    await this.record(run.id,'case_started',{caseId:testCase.id,scenarioId:scenario?.id??null,title:testCase.title});
    try{
      if(testCase.unresolved.length)throw new Error('用例存在未决条件：'+testCase.unresolved.join('；'));
      if(testCase.preconditions.length)throw new Error('自由文本前置条件尚未被证明；请将可观察前提编译为初始步骤与固定检查。');
      if(scene){
        await net.activate(scene,project.schemaPath);
        proxy=new AndroidProxyLease(this.store,driver.device);await proxy.attach(run.id,net.info!.proxy);
        await this.record(run.id,'scenario_activated',{id:scene.id,hash:scene.hash,proxy:net.info?.proxy});
      }
      stopCapture=await driver.startCapture(this.store,run.id);
      await driver.launch(project.appId,coldStartForCase(testCase));obs=await this.capture(run.id,driver);
      const history:unknown[]=[];let actions=0;
      for(let step=0;step<testCase.steps.length;step++){
        let complete=false;
        while(actions<project.maxActions){
          signal.throwIfAborted();const decision=await this.model.decide(project,testCase,step,obs,history,signal);
          await this.record(run.id,'decision',{caseId:testCase.id,step,...decision});
          if(decision.type==='blocked')throw new Error(decision.message);
          if(decision.type==='complete'){complete=true;break;}
          if(!decision.action)throw new Error('模型没有给出可执行动作');
          actions++;
          try{await proxy?.verify();await driver.act(decision.action,obs);history.push({step,action:decision.action,result:'dispatched'});await this.record(run.id,'action',{step,action:decision.action,status:'dispatched'});}
          catch(e:any){history.push({step,action:decision.action,error:e.message});await this.record(run.id,'action_error',{step,error:e.message});}
          obs=await this.capture(run.id,driver);
        }
        if(!complete)throw new Error('达到动作预算，步骤未完成');
        for(const check of testCase.checks.filter(c=>c.phase==='after_step'&&c.stepIndex===step)){
          const result=check.kind==='visual'?await this.model.visual(project,check,obs,signal):evaluate(check,obs,await traffic());
          checks.push(result);await this.record(run.id,'check',result);
        }
      }
      for(const check of testCase.checks.filter(c=>c.phase==='final')){
        const result=check.kind==='visual'?await this.model.visual(project,check,obs,signal):evaluate(check,obs,await traffic());
        checks.push(result);await this.record(run.id,'check',result);
      }
      if(scenario){
        const captured=await traffic();await this.store.blob(run.id,id('traffic')+'.json',JSON.stringify(captured,null,2));
        for(const rule of scenario.rules.filter(r=>r.required))checks.push(evaluate({id:'required_'+rule.id,kind:'mock_hit',direction:'response',description:'必需 Mock 命中 '+rule.id,target:rule.id,operator:'gte',expected:1,field:'',phase:'final',sourceIds:[],ruleId:rule.id},obs,captured));
      }
      run.results.push({caseId:testCase.id,scenarioId:scenario?.id??null,status:'completed',verdict:aggregate(checks),checks});
    }catch(e:any){
      for(const check of testCase.checks)if(!checks.some(c=>c.checkId===check.id))checks.push({checkId:check.id,description:check.description,verdict:'blocked',evidenceIds:[],reason:e.message});
      run.results.push({caseId:testCase.id,scenarioId:scenario?.id??null,status:signal.aborted?'cancelled':'blocked',verdict:aggregate(checks),checks,error:e.message});
      await this.record(run.id,'case_error',{caseId:testCase.id,message:e.message});
    }finally{if(stopCapture){const files=await stopCapture().catch(async e=>{await this.record(run.id,'capture_error',{message:e.message});return[];});await this.record(run.id,'capture_finished',{files});}
      try{await proxy?.restore();}catch(e:any){const result=run.results.at(-1)!;result.status='blocked';if(result.verdict!=='failed')result.verdict='blocked';result.error=e.message;await this.record(run.id,'cleanup_error',{message:e.message});}net.stop();
      await this.record(run.id,'case_finished',run.results.at(-1));}
  }
}
