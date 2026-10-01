import { aggregate, type RunRecord } from './contracts.js';
import { Store, id } from './store.js';
import { createScenario } from './scenarios.js';
import {suiteNeedsNetworkEvidence} from './evidence-capabilities.js';
import type { Device, MockRule, Project, Suite, Scenario, Verdict } from './contracts.js';

export interface Workflow {
  id:string; ownerPid?:number; projectId:string; sourceId:string; request:string; device:Device;
  preparedSuiteId?:string; preparedScenarioIds?:string[]; executionPackageId?:string; queueJobId?:string; rules:MockRule[]; generateVariants:boolean; captureNetwork:boolean; coldStart:boolean;
  status:'running'|'completed'|'blocked'|'cancelled'; stage:'planning'|'preparing'|'executing'|'finished';
  createdAt:string; endedAt?:string; verdict:Verdict; summary?:string;
  taskIds:string[]; suiteIds:string[]; scenarioIds:string[]; runIds:string[]; activeTaskId?:string;
}
interface Executor {
  prepare(input:any):Promise<any>;
  start(taskId:string):Promise<unknown>;
  wait(taskId:string):Promise<void>;
  cancel(taskId:string):void;
}
export class Workflows {
  private starting=new Set<string>();
  private active=new Map<string,{cancelled:boolean;done:Promise<void>;taskId?:string}>();
  constructor(private store:Store,private executor:Executor,private deviceReserved:(deviceId:string,queueJobId?:string)=>boolean=()=>false){}
  async recoverInterrupted(){
    for(const w of await this.store.list<Workflow>('workflows')){
      if(w.status!=='running'||!w.ownerPid||w.ownerPid===process.pid)continue;
      try{process.kill(w.ownerPid,0);continue;}catch(e:any){if(e.code!=='ESRCH')continue;}
      w.status='blocked';w.verdict='blocked';w.endedAt=new Date().toISOString();w.summary='上次执行进程已中断；未声明通过。请检查运行证据和设备代理恢复状态后重新执行。';await this.save(w);
    }
  }
  async start(input:{project:Project;sourceId:string;request:string;device:Device;suiteId?:string;scenarioIds?:string[];executionPackageId?:string;queueJobId?:string;rules:MockRule[];generateVariants:boolean;captureNetwork:boolean;coldStart:boolean}){
    if(input.project.model.kind!=='host')throw new Error('一键流程当前需要项目使用现有 Codex 入口');
    if(input.project.platform!==input.device.platform)throw new Error('设备与项目平台不匹配');
    if(input.device.status!=='device'||input.device.platform==='ios'&&input.device.kind!=='simulator')throw new Error('设备未就绪');
    if(input.device.platform!=='android'&&(input.captureNetwork||input.rules.length||input.scenarioIds?.length||input.generateVariants))throw new Error(`${input.device.platform} 当前仅支持无网络采集的界面用例；网络与 Mock 尚未接通`);
    if(this.deviceReserved(input.device.id,input.queueJobId))throw new Error('所选设备已由任务队列预留');
    if(this.starting.has(input.device.id))throw new Error('该设备的验证任务正在启动');
    this.starting.add(input.device.id);
    try{
    const existing=await this.store.list<Workflow>('workflows');
    if(existing.some(w=>w.status==='running'&&w.device.id===input.device.id))throw new Error('该设备已有验证任务，请等待或取消后再开始');
    const w:Workflow={id:id('workflow'),ownerPid:process.pid,projectId:input.project.id,sourceId:input.sourceId,request:input.request,device:input.device,preparedSuiteId:input.suiteId,preparedScenarioIds:input.scenarioIds,executionPackageId:input.executionPackageId,queueJobId:input.queueJobId,rules:input.rules,generateVariants:input.generateVariants,captureNetwork:input.captureNetwork||input.rules.length>0||Boolean(input.scenarioIds?.length),coldStart:input.coldStart,status:'running',stage:'planning',createdAt:new Date().toISOString(),verdict:'inconclusive',taskIds:[],suiteIds:[],scenarioIds:[],runIds:[]};
    await this.store.put('workflows',w.id,w,true);
    const state={cancelled:false,done:Promise.resolve(),taskId:undefined as string|undefined};this.active.set(w.id,state);
    state.done=this.execute(w,state).finally(()=>this.active.delete(w.id));
    return structuredClone(w);
    }finally{this.starting.delete(input.device.id);}
  }
  private async save(w:Workflow){await this.store.put('workflows',w.id,w);}
  private async execute(w:Workflow,state:{cancelled:boolean;taskId?:string}){
    const guard=()=>{if(state.cancelled)throw new Error('用户已取消验证');};
    const task=async(kind:string,extra:any)=>{
      guard();const t=await this.executor.prepare({projectId:w.projectId,sourceId:w.sourceId,device:w.device,rules:w.rules,queueJobId:w.queueJobId,startupPolicy:'case',kind,...extra});
      w.taskIds.push(t.id);w.activeTaskId=t.id;state.taskId=t.id;await this.save(w);
      if(state.cancelled){await this.store.put('tasks',t.id,{...t,status:'blocked',summary:'启动前已取消',endedAt:new Date().toISOString()});guard();}
      await this.executor.start(t.id);if(state.cancelled)this.executor.cancel(t.id);
      await this.executor.wait(t.id);
      const result=await this.store.get<any>('tasks',t.id);
      w.runIds=[...new Set([...w.runIds,...(result.ownedRunIds??[]),...(result.runIds??[])])];
      delete w.activeTaskId;delete state.taskId;await this.save(w);guard();
      if(result.status!=='completed')throw new Error(result.summary||result.error||'执行阶段没有完成');
      return result;
    };
    try{
      const planned=w.preparedSuiteId?{suiteIds:[w.preparedSuiteId]}:await task('plan',{request:w.request+'\n这是自动验证流程的规划阶段。task.rules 是用户已提供的实际 Mock 数据，可作为输入依据。只生成一个 suite，准确保留每项预期。不要把未来场景创建和设备启动当作缺失条件。数据本身不是业务正确性的证明；没有明确预期的检查保持待确认。'});
      w.suiteIds=planned.suiteIds??[];await this.save(w);
      if(w.suiteIds.length!==1)throw new Error('自动流程需要一个包含全部用例的计划');
      const suite=await this.store.get<Suite>('suites',w.suiteIds[0]!);
      if(!w.captureNetwork&&suiteNeedsNetworkEvidence(suite))throw new Error('固定用例需要网络证据，当前执行未启用抓包；不能以空流量判定通过');
      if(w.preparedScenarioIds?.length){
        const scenes=await Promise.all(w.preparedScenarioIds.map(key=>this.store.get<Scenario>('scenarios',key)));
        if(scenes.some(scene=>scene.projectId!==suite.projectId||!scene.caseIds.length||scene.caseIds.some(key=>!suite.cases.some(testCase=>testCase.id===key))))throw new Error('冻结 Mock 场景与当前队列用例不匹配');
        if(suite.cases.some(c=>c.design?.dataStrategy==='generated'&&!scenes.some(scene=>scene.caseIds.includes(c.id))))throw new Error('队列用例缺少冻结 Mock 数据');
        w.scenarioIds=[...w.preparedScenarioIds];await this.save(w);
      }
      const gaps=suite.cases.flatMap(c=>[...c.unresolved,...c.preconditions].map(g=>c.title+'：'+g));
      if(gaps.length)throw new Error('验收条件待确认：'+gaps.join('；'));
      guard();w.stage='preparing';await this.save(w);
      if(w.rules.length&&!w.scenarioIds.length){
        if(w.generateVariants){
          const variants=await task('variants',{suiteId:suite.id,request:w.request+'\n为所有用例准备独立 Mock，并绑定对应 caseIds。只按明确要求改变字段；不得修改预期；无需变化的用例保留基准数据。'});
          w.scenarioIds=variants.scenarioIds??[];
        }else{
          const scene=createScenario(w.projectId,'本轮导入的 Mock',w.rules,[],suite.cases.map(c=>c.id));
          await this.store.put('scenarios',scene.id,scene,true);w.scenarioIds=[scene.id];
        }
        const scenes=await Promise.all(w.scenarioIds.map(key=>this.store.get<Scenario>('scenarios',key)));
        if(suite.cases.some(c=>!scenes.some(s=>s.caseIds.includes(c.id))))throw new Error('存在未绑定 Mock 的用例，未开始设备执行');
      }
      guard();w.stage='executing';await this.save(w);
      const result=await task('run',{startupPolicy:'case',suiteId:suite.id,scenarioIds:w.scenarioIds,executionPackageId:w.executionPackageId,coldStart:w.coldStart,captureNetwork:w.captureNetwork,configureDeviceProxy:w.captureNetwork,request:w.request+'\n执行所有固定用例与绑定场景。未恢复的执行错误、Mock 未命中或缺少必要验收证据不得通过。动作在发送前被拒绝时，可重新观察后选择有效目标；只要后续满足全部冻结检查，允许完成，拒绝记录必须保留。不得修改预期来适配结果。'});
      w.status='completed';w.verdict=result.verdict??'inconclusive';w.summary=result.summary;w.stage='finished';
    }catch(e:any){w.status=state.cancelled?'cancelled':'blocked';w.verdict='blocked';w.summary=e.message??String(e);
      if(w.activeTaskId){const t=await this.store.get<any>('tasks',w.activeTaskId);w.runIds=[...new Set([...w.runIds,...(t.ownedRunIds??[])])];}
      const runs=await Promise.all(w.runIds.map(key=>this.store.get<RunRecord>('runs',key)));if(aggregate(runs)==='failed')w.verdict='failed';
    }
    finally{w.endedAt=new Date().toISOString();await this.save(w);}
  }
  async cancel(key:string){const active=this.active.get(key);if(!active)throw new Error('验证任务已结束或不属于当前进程');active.cancelled=true;if(active.taskId)try{this.executor.cancel(active.taskId);}catch{}await active.done;return this.store.get<Workflow>('workflows',key);}
  async wait(key:string){await this.active.get(key)?.done;}
  async close(){await Promise.all([...this.active.keys()].map(key=>this.cancel(key)));}
}
