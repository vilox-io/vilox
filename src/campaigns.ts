import {aggregate, type Device, type MockRule, type Project, type Scenario, type Suite, type Verdict} from './contracts.js';
import {Store, id} from './store.js';
import type {Workflow, Workflows} from './workflows.js';

export type CampaignLaneKind='android_regression'|'ios_regression'|'harmony_regression'|'daily_mock';
export interface CampaignLaneInput {
  kind:CampaignLaneKind;projectId:string;sourceId:string;request:string;
  device?:Device;devices?:Device[];suiteIds?:string[];expectedCaseIds?:string[];rules?:MockRule[];scenarioId?:string;
}
export interface CampaignLane extends CampaignLaneInput {
  status:'running'|'waiting_device'|'waiting_driver'|'completed'|'partial'|'blocked'|'cancelled';
  workflowIds:string[];batchSuiteIds:string[];completedCaseIds:string[];workers:{deviceId:string;workflowIds:string[];completedCaseIds:string[]}[];missingDeviceIds:string[];
  verdict:Verdict;summary?:string;startedAt?:string;endedAt?:string;
}
export interface Campaign {
  id:string;createdAt:string;endedAt?:string;ownerPid:number;
  status:'running'|'partial'|'completed'|'blocked'|'cancelled';
  verdict:Verdict;
  lanes:CampaignLane[];
}
interface ResourceGate {active:{keys:string[]}[];waiters:(()=>void)[];}
interface ActiveCampaign {cancelled:boolean;done:Promise<void>;workflowIds:Set<string>;resources:ResourceGate;}

const BATCH_SIZE=24;
const regressionPlatform=(kind:CampaignLaneKind)=>kind==='android_regression'?'android':kind==='ios_regression'?'ios':kind==='harmony_regression'?'harmony':undefined;
const unfinished=(lane:CampaignLane)=>['running','waiting_device','waiting_driver'].includes(lane.status);
const resources=(c:Suite['cases'][number])=>c.resourceKeys===undefined?['*']:[...new Set(c.resourceKeys)].sort();

/** Platform-specific regressions are sharded across all selected, distinct devices. */
export class Campaigns {
  private active=new Map<string,ActiveCampaign>();
  private writes=new Map<string,Promise<void>>();
  private starting=false;
  constructor(private store:Store,private workflows:Workflows,private discover:()=>Promise<Device[]>){}

  async recover(){
    for(const campaign of await this.store.list<Campaign>('campaigns')){
      if(campaign.status!=='running'||campaign.ownerPid===process.pid)continue;
      try{process.kill(campaign.ownerPid,0);continue;}catch(e:any){if(e.code!=='ESRCH')continue;}
      for(const lane of campaign.lanes)if(lane.status==='running'){
        lane.status='blocked';lane.verdict='blocked';lane.summary='执行进程中断；已有批次和证据保留，尚未完成全量回归';lane.endedAt=new Date().toISOString();
      }
      await this.finish(campaign);
    }
  }

  async start(inputs:CampaignLaneInput[]):Promise<Campaign>{
    if(this.starting)throw new Error('并发回归正在启动');this.starting=true;
    try{
      if(!inputs.length||inputs.length>4||new Set(inputs.map(x=>x.kind)).size!==inputs.length)throw new Error('可配置 Android、iOS、鸿蒙回归与日常 Mock；每个平台可选择多台独立设备');
      if((await this.store.list<Campaign>('campaigns')).some(c=>c.status==='running'))throw new Error('已有并发回归在进行，请先完成或停止');
      const chosen=inputs.flatMap(x=>(x.devices??(x.device?[x.device]:[])).map(d=>d.id));
      if(new Set(chosen).size!==chosen.length)throw new Error('同一设备不能同时运行两个工作槽；日常 Mock 可另选设备或等待');
      const occupied=new Set([
        ...(await this.store.list<{status:string;device?:Device}>('missions')).filter(m=>m.status==='running').map(m=>m.device?.id),
        ...(await this.store.list<{status:string;device:Device}>('workflows')).filter(w=>w.status==='running').map(w=>w.device.id),
        ...(await this.store.list<{status:string;device:Device}>('runs')).filter(r=>r.status==='running').map(r=>r.device.id),
      ]);
      if(chosen.some(key=>occupied.has(key)))throw new Error('所选设备已有正在运行的测试任务');
      const connected=await this.discover();
      const lanes:CampaignLane[]=[];
      for(const input of inputs){
        const project=await this.store.get<Project>('projects',input.projectId);
        if(project.model.kind!=='host')throw new Error('并发测试需要已接入的编码入口');
        const platform=regressionPlatform(input.kind);
        if(platform&&project.platform!==platform)throw new Error(`${input.kind} 的项目平台不匹配`);
        if(platform&&input.scenarioId)throw new Error('全量回归不能把一份日常 Mock 场景套到全部用例；请提供该平台逐用例数据规则');
        const selected=input.devices??(input.device?[input.device]:[]);
        if(selected.some(d=>project.platform!==d.platform))throw new Error('项目与设备平台不匹配');
        if(input.kind==='daily_mock'&&selected.length>1)throw new Error('一份日常 Mock 只绑定一台设备；多设备回归请选择平台回归槽');
        const source=await this.store.get<{hash:string;topics:{id:string}[]}>('sources',input.sourceId);
        const suiteIds=input.suiteIds??[];
        if(platform&&!suiteIds.length)throw new Error('全量回归必须指定冻结的测试套件');
        if(input.kind==='daily_mock'&&suiteIds.length>1)throw new Error('日常 Mock 一次只能选择一个测试套件');
        const suites=await Promise.all(suiteIds.map(key=>this.store.get<Suite>('suites',key)));
        if(suites.some(s=>s.projectId!==project.id||s.sourceHash!==source.hash))throw new Error('测试套件与项目或需求版本不匹配');
        if(suites.some(s=>s.campaignBatchOf))throw new Error('回归批次是执行产物，不能再次作为全量来源');
        const scenario=input.scenarioId?await this.store.get<Scenario>('scenarios',input.scenarioId):undefined;
        if(scenario&&(scenario.projectId!==project.id||!suiteIds.length||scenario.caseIds.some(key=>!suites.some(s=>s.cases.some(c=>c.id===key)))))throw new Error('日常 Mock 场景与本平台测试套件不匹配');
        const rules=scenario?.rules??input.rules??[];
        if(platform&&suites.some(s=>s.cases.some(c=>c.design?.dataStrategy==='generated'))&&!rules.length)throw new Error('回归中有生成数据用例，但该平台没有独立的 Mock 规则');
        if(platform&&suites.some(s=>s.cases.some(c=>c.design?.dataStrategy==='generated'&&!c.fieldBindings?.some(binding=>binding.platform===platform))))throw new Error('生成数据用例缺少该平台有来源的字段消费映射');
        const actualIds=suites.flatMap(s=>s.cases.map(c=>c.id));
        if(new Set(actualIds).size!==actualIds.length)throw new Error('回归套件中有重复用例 ID');
        if(scenario&&(scenario.caseIds.length!==actualIds.length||scenario.caseIds.some(key=>!actualIds.includes(key))))throw new Error('日常 Mock 场景必须恰好绑定本次冻结用例，不能扩展到其他 case');
        if(platform){
          const expected=input.expectedCaseIds??[];
          if(!expected.length||new Set(expected).size!==expected.length||expected.some(key=>!actualIds.includes(key))||actualIds.some(key=>!expected.includes(key)))throw new Error('全量回归需提供与套件完全一致的冻结用例清单，缺失或额外用例均不能宣称全量');
          const coverage=suites.flatMap(s=>s.coverage);
          const caseSources=new Map(suites.flatMap(s=>s.cases.map(c=>[c.id,new Set(c.sourceIds)] as const)));
          const covered=new Set(coverage.filter(entry=>entry.disposition==='covered'&&entry.caseIds.some(key=>caseSources.get(key)?.has(entry.sourceId))).map(entry=>entry.sourceId));
          if(source.topics.some(topic=>!covered.has(topic.id)))throw new Error('原始测试范围仍有未覆盖节点，不能启动全量回归');
        }
        if(input.kind==='daily_mock'&&(!suiteIds.length||!rules.length))throw new Error('日常 Mock 需要冻结用例和已保存的独立场景');
        if(input.kind==='daily_mock'&&!selected.length)throw new Error('执行日常 Mock 需要专用设备；仅设计用例请使用智能任务');
        const available=selected.flatMap(device=>{const actual=connected.find(d=>d.id===device.id&&d.platform===device.platform&&(
          d.platform==='ios'?['booted','configured','device'].includes(d.status):d.platform==='harmony'?['connected','device'].includes(d.status):d.status==='device'));
          return actual?[actual]:[];});
        const missingDeviceIds=selected.filter(d=>!available.some(a=>a.id===d.id)).map(d=>d.id);
        const status:CampaignLane['status']=!available.length?'waiting_device':project.platform!=='android'?'waiting_driver':'running';
        lanes.push({...input,device:undefined,devices:available,suiteIds,expectedCaseIds:input.expectedCaseIds??[],rules,status,workflowIds:[],batchSuiteIds:[],completedCaseIds:[],workers:available.map(device=>({deviceId:device.id,workflowIds:[],completedCaseIds:[]})),missingDeviceIds,verdict:'inconclusive',summary:status==='waiting_driver'?`${project.platform} 设备驱动和代理尚未接入；保留本槽，不计为通过`:status==='waiting_device'?'等待独立测试设备':missingDeviceIds.length?`${missingDeviceIds.length} 台设备未就绪，其余设备继续执行`:undefined});
      }
      const campaign:Campaign={id:id('campaign'),createdAt:new Date().toISOString(),ownerPid:process.pid,status:'running',verdict:'inconclusive',lanes};
      await this.store.put('campaigns',campaign.id,campaign,true);this.launch(campaign);return structuredClone(campaign);
    }finally{this.starting=false;}
  }

  private launch(campaign:Campaign){
    const state:ActiveCampaign={cancelled:false,done:Promise.resolve(),workflowIds:new Set<string>(),resources:{active:[],waiters:[]}};this.active.set(campaign.id,state);
    state.done=Promise.all(campaign.lanes.filter(l=>l.status==='running').map(l=>this.runLane(campaign,l,state))).then(async()=>{await this.finish(campaign);}).finally(()=>this.active.delete(campaign.id));
  }
  private async save(campaign:Campaign){
    const snapshot=structuredClone(campaign),previous=this.writes.get(campaign.id)??Promise.resolve();
    const next=previous.then(()=>this.store.put('campaigns',campaign.id,snapshot));this.writes.set(campaign.id,next);
    try{await next;}finally{if(this.writes.get(campaign.id)===next)this.writes.delete(campaign.id);}
  }
  private async finish(campaign:Campaign){
    campaign.status=campaign.lanes.some(unfinished)||campaign.lanes.some(l=>l.status==='partial')?'partial':campaign.lanes.every(l=>l.status==='completed')?'completed':campaign.lanes.some(l=>l.status==='cancelled')?'cancelled':'blocked';
    campaign.verdict=aggregate(campaign.lanes.map(l=>({verdict:unfinished(l)?'inconclusive':l.verdict})));
    campaign.endedAt=new Date().toISOString();await this.save(campaign);
  }
  private async batches(lane:CampaignLane):Promise<string[]>{
    const ids:string[]=[];
    for(const key of lane.suiteIds??[]){
      const suite=await this.store.get<Suite>('suites',key);
      const chunks:Suite['cases'][]=[];
      for(const testCase of suite.cases){
        const last=chunks.at(-1),same=last&&JSON.stringify(resources(last[0]!))===JSON.stringify(resources(testCase));
        if(!last||last.length>=BATCH_SIZE||!same)chunks.push([testCase]);else last.push(testCase);
      }
      for(const [index,cases] of chunks.entries()){
        const caseIds=new Set(cases.map(c=>c.id));
        const batch:Suite={...suite,id:id('suite'),campaignBatchOf:suite.id,title:`${suite.title} · ${index+1}/${chunks.length}`,cases,coverage:suite.coverage.map(entry=>{
          const included=entry.caseIds.filter(x=>caseIds.has(x));
          return{...entry,caseIds:included,disposition:included.length?'covered':'deferred',reason:included.length?entry.reason:'该来源节点由其他回归批次执行'};
        })};
        await this.store.put('suites',batch.id,batch,true);ids.push(batch.id);
      }
    }
    return ids;
  }
  private async runLane(campaign:Campaign,lane:CampaignLane,state:ActiveCampaign){
    try{
      lane.status='running';lane.startedAt=new Date().toISOString();lane.batchSuiteIds=await this.batches(lane);await this.save(campaign);
      const queue=await Promise.all(lane.batchSuiteIds.map(async suiteId=>{
        const suite=await this.store.get<Suite>('suites',suiteId);
        return{suiteId,keys:[...new Set(suite.cases.flatMap(resources))]};
      }));
      const active=state.resources.active,waiters=state.resources.waiters;
      const compatible=(keys:string[])=>keys.includes('*')?active.length===0:active.every(job=>!job.keys.includes('*')&&!job.keys.some(key=>keys.includes(key)));
      const take=async():Promise<(typeof queue)[number]|undefined>=>{
        while(queue.length&&!state.cancelled){
          const index=queue.findIndex(job=>compatible(job.keys));
          if(index>=0){const job=queue.splice(index,1)[0]!;active.push(job);return job;}
          await new Promise<void>(resolve=>waiters.push(resolve));
        }
      };
      const release=(job:(typeof queue)[number])=>{active.splice(active.indexOf(job),1);waiters.splice(0).forEach(wake=>wake());};
      const failures:string[]=[];
      await Promise.all(lane.workers.map(async worker=>{
        const device=lane.devices!.find(d=>d.id===worker.deviceId)!;
        while(!state.cancelled){
          const job=await take();if(!job)break;
          try{
            const project=await this.store.get<Project>('projects',lane.projectId);
            const w=await this.workflows.start({project,sourceId:lane.sourceId,suiteId:job.suiteId,request:lane.request,device,rules:lane.rules??[],generateVariants:lane.kind!=='daily_mock'&&Boolean(lane.rules?.length),captureNetwork:true,coldStart:true});
            state.workflowIds.add(w.id);lane.workflowIds.push(w.id);worker.workflowIds.push(w.id);await this.save(campaign);
            await this.workflows.wait(w.id);state.workflowIds.delete(w.id);
            const result=await this.store.get<Workflow>('workflows',w.id);
            if(result.status!=='completed')throw new Error(result.summary??'回归批次未完成');
            const suite=await this.store.get<Suite>('suites',result.suiteIds[0]!);
            const ids=suite.cases.map(c=>c.id);lane.completedCaseIds.push(...ids);worker.completedCaseIds.push(...ids);await this.save(campaign);
          }catch(e:any){failures.push(`${device.id}: ${e.message??String(e)}`);}finally{release(job);}
        }
      }));
      const outcomes=await Promise.all(lane.workflowIds.map(async key=>(await this.store.get<Workflow>('workflows',key)).verdict));
      lane.verdict=failures.length&&outcomes.includes('failed')?'failed':failures.length?'blocked':aggregate(outcomes.map(verdict=>({verdict})));
      const expected=lane.expectedCaseIds??lane.completedCaseIds;
      lane.status=state.cancelled?'cancelled':failures.length?'blocked':expected.every(key=>lane.completedCaseIds.includes(key))?'completed':'partial';
      lane.summary=`执行 ${lane.completedCaseIds.length}/${expected.length} 项；${lane.workers.filter(w=>w.workflowIds.length).length} 台设备参与；结论 ${lane.verdict}${lane.missingDeviceIds.length?'；未就绪设备：'+lane.missingDeviceIds.join('、'):''}${failures.length?'；受阻：'+failures.slice(0,3).join('；'):''}`;
    }catch(e:any){
      lane.status=state.cancelled?'cancelled':'blocked';
      const outcomes=await Promise.all(lane.workflowIds.map(async key=>(await this.store.get<Workflow>('workflows',key)).verdict));
      lane.verdict=outcomes.includes('failed')?'failed':'blocked';lane.summary=e.message??String(e);
    }
    finally{lane.endedAt=new Date().toISOString();await this.save(campaign);}
  }
  async cancel(key:string){const state=this.active.get(key);if(!state)throw new Error('并发回归当前没有执行进程');state.cancelled=true;state.resources.waiters.splice(0).forEach(wake=>wake());await Promise.allSettled([...state.workflowIds].map(id=>this.workflows.cancel(id)));await state.done;return this.store.get<Campaign>('campaigns',key);}
  async wait(key:string){await this.active.get(key)?.done;}
  async close(){await Promise.allSettled([...this.active.keys()].map(key=>this.cancel(key)));}
}
