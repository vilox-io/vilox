import {coldStartForCase} from './case-startup.js';
import { EventEmitter } from 'node:events';
import { aggregate, type CheckResult, type Device, type Observation, type Project, type RunRecord, type Scenario, type Suite, type TestCase } from './contracts.js';
import { Store, digest, id } from './store.js';
import { DeviceLock, driverFor, type Driver } from './devices.js';
import { ModelGateway } from './model.js';
import { NetworkWorker } from './network.js';
import { AndroidProxyLease,ProxyEvidenceError } from './proxy-lease.js';
import { createScenario } from './scenarios.js';
import { evaluate } from './oracles.js';

interface CaseResources {caseId:string;network?:NetworkWorker;proxy?:AndroidProxyLease;stopCapture?:()=>Promise<string[]>;}
interface RunOwner {
  run:RunRecord;lock:DeviceLock;driver?:Driver;cases:CaseResources[];driverClosed:boolean;lockReleased:boolean;
  targetStatus?:RunRecord['status'];targetVerdict?:RunRecord['verdict'];executionError?:string;evidenceErrors:string[];retrying?:Promise<RunRecord>;
}
type CleanupAttempt={resources:string[];evidenceErrors:string[]};

export class Engine extends EventEmitter {
  private active=new Map<string,AbortController>();
  private pending=new Map<string,Promise<void>>();
  private owners=new Map<string,RunOwner>();
  constructor(readonly store:Store,readonly model:ModelGateway,private driverFactory:(d:Device)=>Driver=driverFor){super();}
  async cancel(runId:string){
    const controller=this.active.get(runId);
    if(controller){controller.abort(new Error('用户取消'));await this.pending.get(runId);return this.store.get<RunRecord>('runs',runId);}
    if(this.owners.has(runId))return this.retryCleanup(runId);
    throw new Error('运行未处于执行中，也没有待重试的资源清理');
  }
  async close(){
    for(const controller of this.active.values())controller.abort(new Error('应用正在退出'));
    await Promise.allSettled(this.pending.values());
    const failures:string[]=[];
    for(const runId of [...this.owners.keys()]){
      try{const run=await this.retryCleanup(runId);if(run.cleanup?.status==='failed')failures.push(`${runId}: ${run.cleanup.reason??'resource cleanup remains incomplete'}`);}
      catch(error){failures.push(`${runId}: ${String(error)}`);}
    }
    if(failures.length)throw new AggregateError(failures,`Engine shutdown incomplete: ${failures.join('; ')}`);
  }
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
    const pending=this.execute(run,contract.project,contract.suite,device,contract.scenarios,abort,options).catch(async error=>{
      const message=String(error);run.status='blocked';run.verdict='blocked';run.error=message;run.endedAt=new Date().toISOString();
      try{await this.store.put('runs',run.id,run);}catch{}
      this.active.delete(run.id);
    }).finally(()=>this.pending.delete(run.id));
    this.pending.set(run.id,pending);return run;
  }

  private async execute(run:RunRecord,project:Project,suite:Suite,device:Device,scenarios:Scenario[],abort:AbortController,options:{configureDeviceProxy?:boolean;captureNetwork?:boolean}){
    const owner:RunOwner={run,lock:new DeviceLock(),cases:[],driverClosed:false,lockReleased:false,evidenceErrors:[]};
    this.owners.set(run.id,owner);
    const timeout=setTimeout(()=>abort.abort(new Error('运行超过时间预算')),project.timeoutSeconds*1000);
    try{
      owner.driver=this.driverFactory(device);await owner.lock.acquire(this.store,device.id);
      await this.record(run.id,'run_started',{device,contractHash:run.contractHash});
      for(const testCase of suite.cases){
        const applicable=scenarios.filter(s=>!s.caseIds.length||s.caseIds.includes(testCase.id));
        for(const scenario of applicable.length?applicable:[null]){
          abort.signal.throwIfAborted();
          await this.runCase(owner,project,testCase,scenario,abort.signal,options);
          await this.store.put('runs',run.id,run);
        }
      }
      owner.targetStatus='completed';owner.targetVerdict=aggregate(run.results);
    }catch(error){
      const message=error instanceof Error?error.message:String(error);
      owner.executionError=message;owner.targetStatus=abort.signal.aborted?'cancelled':'blocked';
      owner.targetVerdict=run.results.some(r=>r.verdict==='failed')?'failed':'blocked';
      try{await this.record(run.id,'run_error',{message});}catch(e){owner.evidenceErrors.push(`run_error: ${String(e)}`);}
    }finally{
      clearTimeout(timeout);
      const cleanup=await this.cleanupOwner(owner,false);
      if(cleanup.evidenceErrors.length)owner.evidenceErrors.push(...cleanup.evidenceErrors);
      this.finishOwnerState(owner,cleanup.resources);
      this.active.delete(run.id);
      await this.persistOwner(owner);
    }
  }

  private async runCase(owner:RunOwner,project:Project,testCase:TestCase,scenario:Scenario|null,signal:AbortSignal,options:{configureDeviceProxy?:boolean;captureNetwork?:boolean}){
    const run=owner.run,driver=owner.driver!;
    const resources:CaseResources={caseId:testCase.id};owner.cases.push(resources);
    const startedAt=new Date().toISOString();
    const scene=scenario??(options.captureNetwork?createScenario(project.id,'功能全程采集',[]):null);
    const traffic=async()=>{
      if(!scene)return undefined;
      await resources.proxy!.verify();const live=await resources.network!.snapshot();
      if(live.scenarioId!==scene.id)throw new Error('网络场景身份发生变化');
      const flows=live.flows;
      if(!flows.length||scene.rules.filter(r=>r.required).some(r=>!flows.some(f=>f.ruleId===r.id&&f.complete&&!f.error)))return undefined;
      return live;
    };
    const checks:CheckResult[]=[];let obs:Observation|undefined;
    try{
      await this.record(run.id,'case_started',{caseId:testCase.id,scenarioId:scenario?.id??null,title:testCase.title});
      if(testCase.unresolved.length)throw new Error('用例存在未决条件：'+testCase.unresolved.join('；'));
      if(testCase.preconditions.length)throw new Error('自由文本前置条件尚未被证明；请将可观察前提编译为初始步骤与固定检查。');
      if(scene){
        resources.network=new NetworkWorker(this.store,run.id);await resources.network.activate(scene,project.schemaPath);
        resources.proxy=new AndroidProxyLease(this.store,driver.device);await resources.proxy.attach(run.id,resources.network.info!.proxy);
        await this.record(run.id,'scenario_activated',{id:scene.id,hash:scene.hash,proxy:resources.network.info?.proxy});
      }
      resources.stopCapture=await driver.startCapture(this.store,run.id);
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
          try{await resources.proxy?.verify();await driver.act(decision.action,obs);history.push({step,action:decision.action,result:'dispatched'});await this.record(run.id,'action',{step,action:decision.action,status:'dispatched'});}
          catch(error:any){history.push({step,action:decision.action,error:error.message});await this.record(run.id,'action_error',{step,error:error.message});}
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
        for(const rule of scenario.rules.filter(r=>r.required))checks.push(evaluate({id:'required_'+rule.id,kind:'mock_hit',direction:'response',description:'必需 Mock 命中 '+rule.id,target:rule.id,operator:'gte',expected:1,field:'',phase:'final',sourceIds:[],ruleId:rule.id},obs!,captured));
      }
      run.results.push({caseId:testCase.id,scenarioId:scenario?.id??null,status:'completed',verdict:aggregate(checks),checks});
    }catch(error){
      const message=error instanceof Error?error.message:String(error);
      for(const check of testCase.checks)if(!checks.some(c=>c.checkId===check.id))checks.push({checkId:check.id,description:check.description,verdict:'blocked',evidenceIds:[],reason:message});
      run.results.push({caseId:testCase.id,scenarioId:scenario?.id??null,status:signal.aborted?'cancelled':'blocked',verdict:aggregate(checks),checks,error:message});
      try{await this.record(run.id,'case_error',{caseId:testCase.id,message});}catch(e){owner.evidenceErrors.push(`case_error: ${String(e)}`);}
    }
    const cleanup=await this.cleanupCase(owner,resources);
    owner.evidenceErrors.push(...cleanup.evidenceErrors);
    const result=run.results.at(-1);
    if(result&&cleanup.resources.length){result.status='blocked';if(result.verdict!=='failed')result.verdict='blocked';result.error=[result.error,`Cleanup requires retry: ${cleanup.resources.join('; ')}`].filter(Boolean).join('; ');}
    try{await this.record(run.id,'case_finished',result);}catch(error){owner.evidenceErrors.push(`case_finished: ${String(error)}`);}
    if(cleanup.resources.length)throw new Error(`Case ${testCase.id} resource cleanup requires retry: ${cleanup.resources.join('; ')}`);
  }

  private async cleanupCase(owner:RunOwner,resources:CaseResources):Promise<CleanupAttempt>{
    const attempt:CleanupAttempt={resources:[],evidenceErrors:[]},runId=owner.run.id;
    const evidence=async(type:string,data:unknown)=>{try{await this.record(runId,type,data);}catch(error){attempt.evidenceErrors.push(`${type}: ${String(error)}`);}};
    if(resources.stopCapture){
      try{const files=await resources.stopCapture();resources.stopCapture=undefined;await evidence('capture_finished',{files,caseId:resources.caseId});}
      catch(error){attempt.resources.push(`${resources.caseId} capture: ${String(error)}`);await evidence('capture_error',{message:String(error),caseId:resources.caseId});}
    }
    if(resources.proxy){
      try{await resources.proxy.restore();resources.proxy=undefined;}
      catch(error){if(error instanceof ProxyEvidenceError){attempt.evidenceErrors.push(`${resources.caseId} proxy evidence: ${String(error)}`);resources.proxy=undefined;}else{attempt.resources.push(`${resources.caseId} proxy: ${String(error)}`);await evidence('cleanup_error',{resource:'proxy',caseId:resources.caseId,message:String(error)});}}
    }
    if(resources.network&&!resources.proxy){
      try{await resources.network.stop();resources.network=undefined;}
      catch(error){attempt.resources.push(`${resources.caseId} network: ${String(error)}`);await evidence('cleanup_error',{resource:'network',caseId:resources.caseId,message:String(error)});}
    }
    return attempt;
  }

  private async cleanupOwner(owner:RunOwner,retryCases:boolean):Promise<CleanupAttempt>{
    const attempt:CleanupAttempt={resources:[],evidenceErrors:[]};
    if(retryCases){
      for(const resources of owner.cases){const result=await this.cleanupCase(owner,resources);attempt.resources.push(...result.resources);attempt.evidenceErrors.push(...result.evidenceErrors);}
    }else{
      for(const resources of owner.cases){
        if(resources.stopCapture)attempt.resources.push(`${resources.caseId} capture`);
        if(resources.proxy)attempt.resources.push(`${resources.caseId} proxy`);
        if(resources.network)attempt.resources.push(`${resources.caseId} network`);
      }
    }
    if(owner.driver&&!owner.driverClosed){
      try{await owner.driver.close?.();owner.driverClosed=true;}
      catch(error){attempt.resources.push(`driver: ${String(error)}`);try{await this.record(owner.run.id,'cleanup_error',{resource:'driver',message:String(error)});}catch(e){attempt.evidenceErrors.push(`cleanup_error: ${String(e)}`);}}
    }else owner.driverClosed=true;
    if(!attempt.resources.length&&owner.driverClosed&&!owner.lockReleased){
      try{await owner.lock.release();owner.lockReleased=true;}
      catch(error){attempt.resources.push(`device_lock: ${String(error)}`);try{await this.record(owner.run.id,'cleanup_error',{resource:'device_lock',message:String(error)});}catch(e){attempt.evidenceErrors.push(`cleanup_error: ${String(e)}`);}}
    }
    return attempt;
  }

  private finishOwnerState(owner:RunOwner,resources:string[]){
    const run=owner.run;const evidenceError=owner.evidenceErrors.join('; ');
    run.cleanup={status:resources.length?'failed':'complete',resources:resources.length?resources:undefined,reason:resources.length?resources.join('; '):undefined,evidenceError:evidenceError||undefined,updatedAt:new Date().toISOString()};
    if(resources.length){run.status='blocked';if(run.verdict!=='failed')run.verdict='blocked';run.error=[owner.executionError,`Resource cleanup requires retry: ${resources.join('; ')}`].filter(Boolean).join('; ');delete run.endedAt;}
    else{
      run.status=owner.targetStatus??'blocked';run.verdict=owner.targetVerdict??'blocked';run.error=owner.executionError;
      if(evidenceError){run.status='blocked';if(run.verdict!=='failed')run.verdict='blocked';run.error=[run.error,evidenceError].filter(Boolean).join('; ');}
      run.endedAt=new Date().toISOString();
    }
  }

  private async persistOwner(owner:RunOwner){
    const run=owner.run;
    try{await this.record(run.id,run.cleanup?.status==='failed'?'run_cleanup_required':'run_finished',run);}
    catch(error){owner.evidenceErrors.push(`final event: ${String(error)}`);run.cleanup={...run.cleanup!,evidenceError:owner.evidenceErrors.join('; ')};run.status='blocked';if(run.verdict!=='failed')run.verdict='blocked';run.error=[run.error,String(error)].filter(Boolean).join('; ');}
    try{await this.store.put('runs',run.id,run);}
    catch(error){owner.evidenceErrors.push(`run record: ${String(error)}`);run.cleanup={...run.cleanup!,evidenceError:owner.evidenceErrors.join('; ')};run.status='blocked';if(run.verdict!=='failed')run.verdict='blocked';run.error=[run.error,String(error)].filter(Boolean).join('; ');}
    if(run.cleanup?.status==='complete')this.owners.delete(run.id);
  }

  retryCleanup(runId:string):Promise<RunRecord>{
    const owner=this.owners.get(runId);if(!owner)return this.store.get<RunRecord>('runs',runId);
    if(owner.retrying)return owner.retrying;
    const retry=(async()=>{
      const cleanup=await this.cleanupOwner(owner,true);
      owner.evidenceErrors.push(...cleanup.evidenceErrors);
      this.finishOwnerState(owner,cleanup.resources);
      await this.persistOwner(owner);
      if(owner.run.cleanup?.status==='failed')throw new Error(`Run ${runId} still owns resources requiring cleanup: ${owner.run.cleanup.reason}`);
      return owner.run;
    })();
    owner.retrying=retry;
    void retry.then(()=>{if(owner.retrying===retry)owner.retrying=undefined;},()=>{if(owner.retrying===retry)owner.retrying=undefined;});
    return retry;
  }
}
