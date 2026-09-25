import {Store,id} from './store.js';
import {aggregate,type Device,type Suite,type Project,type Scenario,type RunRecord} from './contracts.js';
import type {Analysis} from './research.js';
export interface Mission {
 id:string;projectId:string;sourceId:string;request:string;createdAt:string;ownerPid:number;endedAt?:string;
 status:'running'|'waiting_device'|'needs_input'|'partial'|'completed'|'blocked'|'cancelled';
 stage:'understanding'|'designing'|'exploring'|'data'|'verifying'|'report';
 device?:Device;autoData:boolean;captureNetwork:boolean;allowAccountActions:boolean;maxCases:number;
 analysisId?:string;suiteId?:string;executionSuiteId?:string;activeTaskId?:string;
 taskIds:string[];discoveryRunIds:string[];runIds:string[];scenarioIds:string[];
 verdict:string;summary?:string;gaps:string[];timeline:{stage:string;at:string;message:string}[];
}
interface Executor {prepare(input:any):Promise<any>;start(id:string):Promise<any>;wait(id:string):Promise<void>;cancel(id:string):void;devices():Promise<Device[]>;}
export class Missions {
 private active=new Map<string,{cancelled:boolean;done:Promise<void>;taskId?:string}>();
 private starting=new Set<string>();
 constructor(private store:Store,private executor:Executor){}
 async recover(){for(const m of await this.store.list<Mission>('missions'))if(m.status==='running'&&m.ownerPid!==process.pid){try{process.kill(m.ownerPid,0);}catch(e:any){if(e.code==='ESRCH'){m.status='blocked';m.summary='执行进程中断，已有证据保留；未声明通过。';await this.save(m);}}}}
 async start(input:Omit<Mission,'id'|'createdAt'|'ownerPid'|'status'|'stage'|'taskIds'|'discoveryRunIds'|'runIds'|'scenarioIds'|'verdict'|'gaps'|'timeline'>){
  const project=await this.store.get<Project>('projects',input.projectId);if(project.model.kind!=='host')throw new Error('智能任务使用已接入的编码入口，请将项目执行方式设为 Codex');
  if(input.device&&this.starting.has(input.device.id))throw new Error('设备任务正在启动');
  if(input.device)this.starting.add(input.device.id);
  try{
   if(input.device&&(await this.store.list<Mission>('missions')).some(m=>m.status==='running'&&m.device?.id===input.device!.id))throw new Error('设备已有智能测试任务');
   const m:Mission={...input,id:id('mission'),createdAt:new Date().toISOString(),ownerPid:process.pid,status:'running',stage:'understanding',taskIds:[],discoveryRunIds:[],runIds:[],scenarioIds:[],verdict:'inconclusive',gaps:[],timeline:[]};
   await this.store.put('missions',m.id,m,true);this.launch(m);return structuredClone(m);
  }finally{if(input.device)this.starting.delete(input.device.id);}
 }
 private launch(m:Mission){const state={cancelled:false,done:Promise.resolve(),taskId:undefined as string|undefined};this.active.set(m.id,state);state.done=this.execute(m,state).finally(()=>this.active.delete(m.id));}
 private save(m:Mission){return this.store.put('missions',m.id,m);}
 private async stage(m:Mission,stage:Mission['stage'],message:string){m.stage=stage;m.timeline.push({stage,at:new Date().toISOString(),message});await this.save(m);}
 async resume(key:string,device:Device){
  if(this.starting.has('resume:'+key)||this.starting.has(device.id))throw new Error('任务或设备正在恢复');this.starting.add('resume:'+key);this.starting.add(device.id);
  try{
  const m=await this.store.get<Mission>('missions',key);if(this.active.has(key)||m.status!=='waiting_device')throw new Error('仅等待设备的任务可以继续');
  const connected=(await this.executor.devices()).find(d=>d.id===device.id&&d.status==='device'&&d.platform==='android');if(!connected)throw new Error('所选 Android 设备未连接');if(m.allowAccountActions&&m.device?.id!==connected.id)throw new Error('账号操作授权绑定原测试设备，不能自动转移到另一台手机；请为新设备单独建立任务范围');
  if((await this.store.list<Mission>('missions')).some(x=>x.id!==key&&x.status==='running'&&x.device?.id===connected.id))throw new Error('设备已有智能测试任务');
  m.device=connected;m.status='running';m.ownerPid=process.pid;delete m.endedAt;await this.save(m);this.launch(m);return m;
  }finally{this.starting.delete('resume:'+key);this.starting.delete(device.id);}
 }
 private async execute(m:Mission,state:{cancelled:boolean;taskId?:string}){
  const guard=()=>{if(state.cancelled)throw new Error('用户停止了本次测试');};
  const phase=async(kind:string,request:string,extra:any={})=>{
   guard();const t=await this.executor.prepare({projectId:m.projectId,sourceId:m.sourceId,missionId:m.id,device:m.device,kind,request,analysisId:m.analysisId,maxCases:m.maxCases,allowAccountActions:m.allowAccountActions,...extra});
   m.taskIds.push(t.id);m.activeTaskId=t.id;state.taskId=t.id;await this.save(m);if(state.cancelled){await this.store.put('tasks',t.id,{...t,status:'blocked',summary:'任务在启动前已取消',endedAt:new Date().toISOString()});guard();}await this.executor.start(t.id);if(state.cancelled)this.executor.cancel(t.id);await this.executor.wait(t.id);
   const result=await this.store.get<any>('tasks',t.id);
   if(kind==='discover')m.discoveryRunIds.push(...(result.ownedRunIds??[]));if(kind==='run')m.runIds.push(...(result.ownedRunIds??[]));
   delete m.activeTaskId;delete state.taskId;await this.save(m);guard();if(result.status!=='completed')throw new Error(result.summary||result.error||'执行阶段没有提交结果');return result;
  };
  try{
   if(!m.analysisId){await this.stage(m,'understanding','阅读需求与所选代码，区分明确要求、测试风险和待确认问题');const t=await phase('analyze',m.request);m.analysisId=t.analysisId;await this.save(m);}
   const analysis=await this.store.get<Analysis>('analyses',m.analysisId!);
   if(!m.suiteId){
    await this.stage(m,'designing','从需求设计正常、边界、异常和状态切换测试；为每项检查保留依据');
    const t=await phase('plan',`${m.request}\n分析已完成。结合 task.analysis 设计至多 ${m.maxCases} 个有价值的用例。不是改写现有脚本。用 design 标记分类、依据及 live/generated 数据策略。推测预期保持 unresolved。接口和 Mock 的发现属于后续阶段，不应因尚无 Mock 而阻塞。`);
    if(t.suiteIds?.length!==1)throw new Error('需要一个完整、来源可追溯的测试设计');m.suiteId=t.suiteIds[0];await this.save(m);
   }
   const suite=await this.store.get<Suite>('suites',m.suiteId!);
   const ready=suite.cases.filter(c=>!c.unresolved.length&&!c.preconditions.length&&c.design?.basis!=='hypothesis');
   const deferred=suite.coverage.filter(c=>c.disposition==='deferred');
   m.gaps=[...(deferred.length?['本轮未覆盖：'+deferred.length+' 个来源节点，完整范围清单保留在测试设计中。']:[]),...analysis.questions.map(q=>q.question),...suite.cases.filter(c=>!ready.includes(c)).map(c=>c.title+'：'+[...c.unresolved,...c.preconditions,c.design?.basis==='hypothesis'?'验收预期仍是假设':''].filter(Boolean).join('；'))];
   if(!ready.length){m.status='needs_input';m.summary='已完成测试设计；目前没有验收依据完整的用例。请补充待确认要求。';return;}
   if(!m.executionSuiteId){
    const execution={...suite,id:id('suite'),title:suite.title+' · 可执行部分',cases:ready,coverage:suite.coverage.map(c=>({...c,caseIds:c.caseIds.filter(k=>ready.some(r=>r.id===k)),reason:c.caseIds.some(k=>!ready.some(r=>r.id===k))?'部分要求待确认；完整设计保留在 '+suite.id:c.reason}))};
    await this.store.put('suites',execution.id,execution,true);m.executionSuiteId=execution.id;
   }
   const connected=m.device?(await this.executor.devices()).find(d=>d.id===m.device!.id&&d.status==='device'&&d.platform==='android'):undefined;
   if(!connected){m.status='waiting_device';m.summary=`已设计 ${suite.cases.length} 项测试，其中 ${ready.length} 项可进入执行准备。连接 Android 设备后继续探索、准备数据和验证。`;await this.save(m);return;}
   m.device=connected;
   if(m.autoData&&!m.discoveryRunIds.length){
    await this.stage(m,'exploring','探索实际功能，观察页面与接口，采集构造测试数据所需的真实响应');
    await phase('discover',m.request+'\n围绕可执行设计探索一条代表性路径，记录真实页面、请求和响应。用 mtest_session_start 开始无验收结论的探索会话，最多 20 次操作。不要将当前实现当作预期。结束所有会话并提交 runIds。',{suiteId:m.executionSuiteId,captureNetwork:m.captureNetwork,configureDeviceProxy:m.captureNetwork});
   }
   const generated=ready.filter(c=>c.design?.dataStrategy==='generated');
   if(generated.length&&!m.scenarioIds.length){
    if(!m.captureNetwork||!m.discoveryRunIds.length)m.gaps.push('边界数据尚未准备：需要本任务的实测响应基准');
    else{
     await this.stage(m,'data','从实测响应提取基准，按字段依赖生成独立数据；正常流程保留真实请求');
     try{
      const t=await phase('variants',m.request+'\n仅为 design.dataStrategy=generated 的用例生成场景。读取探索流量，调用 mtest_baseline_from_flow 固定实际响应，再用 mtest_read_baseline 查看相关字段。播放页 View/AIRelateAsync 只在完整 gRPC 请求、成功响应、已绑定描述符及明确视频身份时支持 PB 字段补丁；场景保留上游原始 PB 的其他字段。广告位无需刷线上广告：框下无广告 View 用 mtest_underplayer_fixture 注入具备字段来源的 PB 卡；天马已抓到的 feed 请求用 mtest_feed_ad_fixture 在无广告卡位注入单卡并保留当前分页 idx；Story 已抓到的 pull=1、aid/cid 视频身份请求用 mtest_story_ad_fixture 在无广告 item 注入，不伪造 idx。每个字段变体独立成场景，绑定冻结用例；其他场景可用 mtest_create_scenario 的最小字段补丁。无法证明字段关系或缺少合格素材时记录具体缺口。live 用例不要绑定场景。',{suiteId:m.executionSuiteId,evidenceRunIds:m.discoveryRunIds});
      m.scenarioIds=t.scenarioIds??[];
     }catch(e:any){guard();m.gaps.push('数据准备受阻：'+e.message);}
    }
   }
   const scenes=await Promise.all(m.scenarioIds.map(k=>this.store.get<Scenario>('scenarios',k)));
   const executable=ready.filter(c=>c.design?.dataStrategy!=='generated'||scenes.some(s=>s.caseIds.includes(c.id)));
   for(const c of ready.filter(c=>!executable.includes(c)))m.gaps.push(c.title+'：未准备出符合契约的数据，本轮未执行');
   if(!executable.length){m.status='blocked';m.verdict='blocked';m.summary='测试设计已保存，所需数据尚未准备完成。';return;}
   if(executable.length!==ready.length){
    const partial={...suite,id:id('suite'),title:suite.title+' · 已具备执行条件',cases:executable,coverage:suite.coverage.map(c=>({...c,caseIds:c.caseIds.filter(k=>executable.some(r=>r.id===k)),reason:c.caseIds.some(k=>!executable.some(r=>r.id===k))?'原设计保留；部分数据准备受阻':c.reason}))};
    await this.store.put('suites',partial.id,partial,true);m.executionSuiteId=partial.id;await this.save(m);
   }
   await this.stage(m,'verifying','执行冻结要求；在界面、请求与事件之间交叉检查，异常保留原始证据');
   const done=await phase('run',m.request+'\n执行所有可执行用例和生成场景。有歧义时重新观察并基于当前证据恢复，不重复未知结果的账号操作。缺少基准图不妨碍检查明确的文案、遮挡、截断和功能要求；不猜测精确设计参数。',{suiteId:m.executionSuiteId,scenarioIds:m.scenarioIds,evidenceRunIds:m.discoveryRunIds,captureNetwork:m.captureNetwork,configureDeviceProxy:m.captureNetwork,coldStart:true});
   await this.stage(m,'report','汇总测试覆盖、问题、未决条件及可复现证据');
   m.verdict=done.verdict??'inconclusive';if(m.gaps.length&&m.verdict==='passed')m.verdict='inconclusive';m.status=m.gaps.length?'partial':'completed';m.summary=done.summary;
  }catch(e:any){m.status=state.cancelled?'cancelled':'blocked';m.summary=e.message??String(e);m.verdict='blocked';
   if(m.activeTaskId){const t=await this.store.get<any>('tasks',m.activeTaskId);const ids=t.ownedRunIds??[];if(t.kind==='discover')m.discoveryRunIds=[...new Set([...m.discoveryRunIds,...ids])];else m.runIds=[...new Set([...m.runIds,...ids])];}
   const runs=await Promise.all(m.runIds.map(k=>this.store.get<RunRecord>('runs',k)));if(aggregate(runs)==='failed')m.verdict='failed';
  }finally{if(m.status!=='waiting_device')m.endedAt=new Date().toISOString();delete m.activeTaskId;await this.save(m);}
 }
 async cancel(key:string){const state=this.active.get(key);if(!state)throw new Error('该任务没有正在运行的执行者');state.cancelled=true;if(state.taskId)try{this.executor.cancel(state.taskId);}catch{}await state.done;return this.store.get<Mission>('missions',key);}
 async wait(key:string){await this.active.get(key)?.done;}
 async close(){await Promise.all([...this.active.keys()].map(k=>this.cancel(k)));}
}
