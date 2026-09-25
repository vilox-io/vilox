import {ContextBridge} from './context-bridge.js';
import {Missions} from './missions.js';
import {Campaigns} from './campaigns.js';
import {Research,AnalysisSchema} from './research.js';
import {baselineFromFlow,readBaseline,baselineSummary} from './baselines.js';
import { parseMockJson } from './mock-intake.js';
import { adExposurePage, feedAdExposurePage, compactReport, trafficPage } from './reports.js';
import { helperArtifact, installHelper } from './helper-install.js';
import { Workflows } from './workflows.js';
import { readFile } from 'node:fs/promises';
import { z } from 'zod';
import { Store, id, digest } from './store.js';
import { ProjectSchema, SuiteSchema, ScenarioSchema, DeviceSchema, aggregate, CheckSchema, RuleSchema, PatchSchema, ActionSchema, type Project, type Suite, type Scenario, type RunRecord } from './contracts.js';
import { devices } from './devices.js';
import { parseSource, readSource } from './intake.js';
import { createScenario, importHassan } from './scenarios.js';
import { createUnderPlayerScenario, createFeedAdScenario, createStoryAdScenario } from './ad-fixtures.js';
import { listAdFixtures, readAdFixture } from './ad-fixture-catalog.js';
import { ModelGateway } from './model.js';
import { Engine } from './engine.js';
import { HostSessions } from './sessions.js';
import { NetworkWorker } from './network.js';
import { prepareCertificate } from './certificates.js';
import { CodexVisualReviewer } from './visual-review.js';
import { authorizeTask } from './task-scope.js';
import { HostRunner } from './host-runner.js';
import { readTraffic, trafficReport } from './traffic.js';
import { importLocalBapis } from './local-bapis.js';
import { placements,legacyReference } from './placements.js';

export class Service {
  readonly credentials=new Map<string,string>();
  readonly context=new ContextBridge(); readonly missions:Missions; readonly campaigns:Campaigns; readonly research:Research; readonly workflows:Workflows; readonly model:ModelGateway; readonly engine:Engine; readonly sessions:HostSessions; readonly network:NetworkWorker; readonly host:HostRunner;
  constructor(readonly store:Store){this.research=new Research(store);this.missions=new Missions(store,{prepare:input=>this.call('host.prepare',input),start:taskId=>this.call('host.start',{taskId,authorizeTaskTools:true}),wait:taskId=>this.host.wait(taskId),cancel:taskId=>this.host.cancel(taskId),devices});this.model=new ModelGateway(id=>this.credentials.get(id));this.engine=new Engine(store,this.model);this.sessions=new HostSessions(store,(runId,project,check,obs)=>project.model.kind==='host'?new CodexVisualReviewer(store).judge(runId,check,obs):this.model.visual(project,check,obs));this.network=new NetworkWorker(store);this.host=new HostRunner(store,async taskId=>{const task=await store.get<any>('tasks',taskId);for(const runId of task.ownedRunIds??[])try{await this.sessions.cancel(runId,'执行者已退出');}catch{}});this.workflows=new Workflows(store,{prepare:input=>this.call('host.prepare',input),start:taskId=>this.call('host.start',{taskId,authorizeTaskTools:true}),wait:taskId=>this.host.wait(taskId),cancel:taskId=>this.host.cancel(taskId)});this.campaigns=new Campaigns(store,this.workflows,devices);}
  async init(){await this.store.init();await this.workflows.recoverInterrupted();await this.missions.recover();await this.campaigns.recover();}
  async state(compact=false){
    const [projects,suites,scenarios,runs]=await Promise.all([this.store.list<Project>('projects'),this.store.list<Suite>('suites'),this.store.list<Scenario>('scenarios'),this.store.list<RunRecord>('runs')]);
    suites.sort((a,b)=>b.createdAt.localeCompare(a.createdAt));scenarios.sort((a,b)=>b.createdAt.localeCompare(a.createdAt));runs.sort((a,b)=>b.startedAt.localeCompare(a.startedAt));
    const tasks=await this.store.list<any>('tasks');
    const workflows=await this.store.list<any>('workflows');
    for(const w of workflows){const task=tasks.find(t=>t.id===w.activeTaskId);w.runIds=[...new Set([...w.runIds,...(task?.ownedRunIds??[])])];if(w.status==='running'&&w.runIds.length){const events=await this.store.events(w.runIds.at(-1));w.latestObservation=events.filter(e=>e.type==='observation'&&(e.data as any)?.screenshot).at(-1)?.data;}}
    const missions=await this.store.list<any>('missions');for(const m of missions){
      const task=tasks.find(t=>t.id===m.activeTaskId);m.liveRunIds=task?.ownedRunIds??[];
      if(m.status==='running'&&task){const events=await this.store.events(task.id);const calls=events.filter(e=>e.type==='host_event'&&(e.data as any)?.item?.type==='mcp_tool_call');const last=calls.at(-1);const item=(last?.data as any)?.item;const labels:Record<string,string>={mtest_read_source:'阅读需求材料',mtest_source_image:'查看需求参考图',mtest_repository:'核对代码版本',mtest_search_code:'查找相关实现',mtest_read_code:'阅读代码与字段消费',mtest_save_analysis:'保存测试分析',mtest_save_suite:'保存测试设计',mtest_baseline_from_flow:'固定实测数据基准',mtest_create_scenario:'生成独立测试数据',mtest_underplayer_fixture:'注入框下广告素材',mtest_feed_ad_fixture:'注入天马广告素材',mtest_story_ad_fixture:'注入 Story 广告素材',mtest_observe:'观察当前界面',mtest_batch:'执行已明确的操作',mtest_check:'检查实际结果',mtest_ad_exposure:'关联框下展点证据',mtest_feed_ad_exposure:'关联天马展点证据'};m.activity=last?{at:last.at,label:labels[item?.tool]??'处理测试任务',completedCalls:calls.filter(e=>(e.data as any).type==='item.completed').length}:undefined;
       const currentRun=m.liveRunIds.at(-1);if(currentRun){const runEvents=await this.store.events(currentRun);m.latestObservation=(runEvents.filter(e=>e.type==='observation'&&(e.data as any)?.screenshot).at(-1)?.data);}
      }
    }
    const campaigns=(await this.store.list<any>('campaigns')).map(c=>({...c,lanes:c.lanes.map((lane:any)=>{const {rules,device,devices:assigned,...rest}=lane;return{...rest,ruleCount:rules?.length??0,devices:assigned?.map((d:any)=>({id:d.id,name:d.name,platform:d.platform,kind:d.kind,status:d.status}))??[]};})}));
    return{product:{apiVersion:4,workbench:'intelligent'},placements,legacyReference,missions,campaigns,analyses:await this.store.list('analyses'),projects:projects.map(p=>({...p,hasCredential:this.credentials.has(p.id)||Boolean(process.env[p.model.apiKeyEnv])})),suites,scenarios:compact?scenarios.map(s=>({id:s.id,projectId:s.projectId,name:s.name,hash:s.hash,caseIds:s.caseIds,ruleCount:s.rules?.length??0,createdAt:s.createdAt})):scenarios,runs,tasks,workflows,network:this.network.info??null};
  }
  async call(method:string,input:any={}):Promise<any>{
    const scope=input._taskId?await authorizeTask(this.store,z.string().parse(input._taskId),method,input):undefined;
    switch(method){
      case'service.info':return{product:{apiVersion:4,workbench:'intelligent'},pid:process.pid};
      case'mission.start':{
        if(input.authorizeTaskTools!==true)throw new Error('请授权本任务的测试工具');
        const project=await this.store.get<Project>('projects',z.string().parse(input.projectId));
        const request=z.string().min(1).max(24000).parse(input.request);if(input.allowAccountActions===true&&!input.device)throw new Error('允许账号操作前需要明确选择测试设备');
        const attachments=await Promise.all(z.array(z.string()).max(12).parse(input.sourceIds??[]).map(async key=>({key,source:await this.store.get<any>('sources',key)})));
        const topics:any[]=[{id:'request',text:request,path:['测试目标']}];const images:Record<string,string>={};
        if(project.context)topics.push({id:'project-context',text:project.context,path:['项目约束']});
        for(const {key,source} of attachments){for(const t of source.topics)topics.push({...t,id:key+'/'+t.id,path:[source.name,...t.path],...(t.image?{image:key+'/'+t.image}:{})});for(const [name,value] of Object.entries(source.images))images[key+'/'+name]=String(value);}
        const source={name:request.slice(0,60),topics,images,hash:digest({topics,images})};const sourceId=id('source');await this.store.put('sources',sourceId,source,true);
        return this.missions.start({projectId:project.id,sourceId,request,device:input.device?DeviceSchema.parse(input.device):undefined,autoData:input.autoData!==false,captureNetwork:input.captureNetwork!==false,allowAccountActions:input.allowAccountActions===true,maxCases:z.number().int().min(1).max(24).parse(input.maxCases??12)});
      }
      case'mission.get':return this.store.get('missions',z.string().parse(input.missionId));
      case'mission.cancel':return this.missions.cancel(z.string().parse(input.missionId));
      case'mission.resume':return this.missions.resume(z.string().parse(input.missionId),DeviceSchema.parse(input.device));
      case'campaign.start':{
        if(input.authorizeTaskTools!==true)throw new Error('请授权本次并发测试工具');
        const lanes=z.array(z.object({kind:z.enum(['android_regression','ios_regression','harmony_regression','daily_mock']),projectId:z.string(),sourceId:z.string(),request:z.string().min(1),device:DeviceSchema.optional(),devices:z.array(DeviceSchema).optional(),suiteIds:z.array(z.string()).optional(),expectedCaseIds:z.array(z.string()).optional(),rules:z.array(RuleSchema).optional(),scenarioId:z.string().optional()})).min(1).max(4).parse(input.lanes);
        return this.campaigns.start(lanes);
      }
      case'campaign.get':return this.store.get('campaigns',z.string().parse(input.campaignId));
      case'campaign.cancel':return this.campaigns.cancel(z.string().parse(input.campaignId));
      case'campaign.sources':return Promise.all((await this.store.keys('sources')).map(async sourceId=>{const source=await this.store.get<{hash:string;name:string;topics:{id:string}[]}>('sources',sourceId);return{sourceId,name:source.name,hash:source.hash,topics:source.topics.length,topicIds:source.topics.map(topic=>topic.id)};}));
      case'context.contract':return this.context.contract(scope??await this.store.get<any>('projects',z.string().parse(input.projectId)),z.string().parse(input.file??'skills/ad-cyborg-query/SKILL.md'));
      case'context.route':return this.context.route(scope??await this.store.get<any>('projects',z.string().parse(input.projectId)),z.object({operation:z.enum(['route','search','source','diff']),query:z.string().optional(),paths:z.array(z.string()).optional(),base:z.string().optional(),head:z.string().optional(),expand:z.boolean().optional()}).parse(input));
      case'context.knowledge':return this.context.knowledge(scope??await this.store.get<any>('projects',z.string().parse(input.projectId)),z.object({operation:z.enum(['search','outline','blocks','get','documents']),folderId:z.string().optional(),query:z.string().optional(),documentId:z.string().optional(),range:z.string().optional(),limit:z.number().int().min(1).max(10).optional(),spaceId:z.string().optional()}).parse(input));
      case'research.snapshot':return this.research.snapshot(scope??await this.store.get('tasks',z.string().parse(input.taskId)));
      case'research.search':{const task=scope??await this.store.get<any>('tasks',z.string().parse(input.taskId));this.context.assertNavigation(task);return this.research.query(task,z.string().min(1).parse(input.query),z.string().optional().parse(input.directory),this.context.searchRoots(task));}
      case'research.read':{const task=scope??await this.store.get<any>('tasks',z.string().parse(input.taskId));this.context.assertNavigation(task);return this.research.read(task,z.string().parse(input.file),z.number().int().min(1).parse(input.startLine??1),z.number().int().min(1).max(200).parse(input.count??100));}
      case'research.save':{const task=scope??await this.store.get<any>('tasks',z.string().parse(input.taskId));this.context.assertContextAttempted(task);return this.research.save(task,input.analysis,this.context.summary(task));}
      case'baseline.from_flow':return baselineFromFlow(this.store,scope??await this.store.get('tasks',z.string().parse(input.taskId)),z.string().parse(input.runId),z.string().parse(input.flowId));
      case'baseline.read':return readBaseline(this.store,scope??await this.store.get('tasks',z.string().parse(input.taskId)),z.string().parse(input.baselineId),z.string().parse(input.field??''));
      case'fixture.list':return listAdFixtures(await this.store.get<Project>('projects',scope?.projectId??z.string().parse(input.projectId)));
      case'fixture.read':return readAdFixture(await this.store.get<Project>('projects',scope?.projectId??z.string().parse(input.projectId)),z.string().parse(input.fixtureId),z.enum(['view_under_player','tianma_feed','story_feed']).parse(input.kind),z.number().int().min(0).parse(input.index));
      case'helper.info':return helperArtifact();
      case'helper.install':{if(input.allowInstall!==true)throw new Error('请确认在所选手机安装 MTest 助手');const device=DeviceSchema.parse(input.device);if(!(await devices()).some(d=>d.id===device.id&&d.platform===device.platform&&d.status==='device'))throw new Error('所选设备未连接');if((await this.store.list<RunRecord>('runs')).some(r=>r.device.id===device.id&&r.status==='running'))throw new Error('请先结束该手机的测试再安装助手');return installHelper(device,this.store);}
      case'mock.parse':return parseMockJson(z.string().parse(input.text));
      case'workflow.start':{
        if(input.authorizeTaskTools!==true)throw new Error('需要授权本任务的自动测试工具');
        const project=await this.store.get<Project>('projects',z.string().parse(input.projectId));
        const sourceId=z.string().parse(input.sourceId);const source=await this.store.get<any>('sources',sourceId);
        if(input.suiteId){const suite=await this.store.get<Suite>('suites',z.string().parse(input.suiteId));if(suite.projectId!==project.id||suite.sourceHash!==source.hash)throw new Error('保存的用例与项目或来源不匹配');}
        const selected=DeviceSchema.parse(input.device);const connected=(await devices()).find(d=>d.id===selected.id&&d.platform===selected.platform&&d.status==='device');if(!connected)throw new Error('所选设备已离线或未授权，请刷新设备列表后再开始');
        return this.workflows.start({project,sourceId,suiteId:input.suiteId,request:z.string().parse(input.request??''),device:connected,rules:z.array(RuleSchema).parse(input.rules??[]),generateVariants:input.generateVariants===true,captureNetwork:input.captureNetwork===true,coldStart:input.coldStart===true});
      }
      case'workflow.cancel':return this.workflows.cancel(z.string().parse(input.workflowId));
      case'workflow.get':return this.store.get('workflows',z.string().parse(input.workflowId));
      case'contracts':return{suite:z.toJSONSchema(SuiteSchema),scenario:z.toJSONSchema(ScenarioSchema),action:z.toJSONSchema(ActionSchema),analysis:z.toJSONSchema(AnalysisSchema),placements:placements.map(p=>({id:p.id,name:p.name,kind:p.kind,platforms:p.platforms,data:p.data})),capabilities:{planningWithoutDevice:true,codeAccess:'task-bound readonly repository',automaticBaseline:'complete HTTP GET JSON or selected unary playback gRPC with a pinned descriptor and video identity',automaticGrpcBaseline:true,viewAdExposure:'sourceContentItem View-to-wise exact positive event counts with runtime ad identity; cmUnderPlayer is separate',adFixtures:'View PB under-player, observed Tianma JSON and Story pull JSON request-class adapters inject a vetted card into an ad-free slot; other placements require an adapter',visual:'single current screenshot against an explicit requirement; no timing, audio, or unseen history proof',matching:'host/path/method and typed unary gRPC request identity',unsupportedChecks:'continuous duration, audio, pixel parity without reference, encrypted adExtra contents without a company decoder'}};
      case'state':{
        const state=await this.state(input.compact===true&&!scope);if(!scope)return state;
        return{missions:state.missions.filter(m=>m.id===scope.missionId),analyses:state.analyses.filter((a:any)=>a.id===scope.analysisId),baselines:(await this.store.list<any>('baselines')).filter(b=>b.taskId===scope.id).map(baselineSummary),projects:state.projects.filter(p=>p.id===scope.projectId),suites:state.suites.filter(s=>s.id===scope.suiteId),scenarios:state.scenarios.filter(s=>(scope.scenarioIds??[]).includes(s.id)),runs:state.runs.filter(r=>[...(scope.ownedRunIds??[]),...(scope.evidenceRunIds??[])].includes(r.id)),tasks:[scope],network:null};
      }
      case'devices':{const found=await devices();return scope?found.filter(d=>d.id===scope.device?.id&&d.platform===scope.device?.platform):found;}
      case'host.prepare':{
        const p=await this.store.get<Project>('projects',z.string().parse(input.projectId));
        const kind=z.enum(['analyze','discover','plan','run','variants']).parse(input.kind);
        const task={id:id('task'),projectId:p.id,kind,repositoryPath:p.repositoryPath,contextProvider:p.contextProvider,missionId:input.missionId,analysisId:input.analysisId,analysis:input.analysisId?await this.store.get('analyses',z.string().parse(input.analysisId)):undefined,evidenceRunIds:z.array(z.string()).parse(input.evidenceRunIds??[]),maxCases:input.maxCases,allowAccountActions:input.allowAccountActions===true,createdAt:new Date().toISOString(),status:'pending',captureNetwork:input.captureNetwork===true,configureDeviceProxy:input.configureDeviceProxy===true,sourceId:input.sourceId??null,suiteId:input.suiteId??null,request:String(input.request??''),scenarioIds:z.array(z.string()).parse(input.scenarioIds??[]),coldStart:input.coldStart===true,rules:input.rules?z.array(RuleSchema).parse(input.rules):[],device:input.device?DeviceSchema.parse(input.device):null};
        for(const sceneId of task.scenarioIds){const scene=await this.store.get<Scenario>('scenarios',sceneId);if(scene.projectId!==p.id)throw new Error('场景不属于当前项目');if(!task.captureNetwork||!task.configureDeviceProxy)throw new Error('Mock 任务需要开启抓包与临时代理');}
        if(task.sourceId)await this.store.get('sources',task.sourceId);
        if(task.analysisId&&(task.analysis as any).projectId!==p.id)throw new Error('分析不属于当前项目');
        for(const runId of task.evidenceRunIds){const run=await this.store.get<RunRecord>('runs',runId);if(run.projectId!==p.id||run.status==='running')throw new Error('探索证据尚未结束或不属于当前项目');}
        if(task.suiteId){const suite=await this.store.get<Suite>('suites',task.suiteId);if(suite.projectId!==p.id)throw new Error('用例不属于当前项目');for(const sceneId of task.scenarioIds){const scene=await this.store.get<Scenario>('scenarios',sceneId);if(!scene.caseIds.length||scene.caseIds.some(id=>!suite.cases.some(c=>c.id===id)))throw new Error('场景缺少当前计划的有效用例绑定');}}
        await this.store.put('tasks',task.id,task,true);
        return{...task,prompt:`请使用 MTest 执行任务 ${task.id}（项目：${p.name}）。先读取任务与原始来源，保留固定预期，按设备证据验收。`};
      }
      case'host.start':{if(input.authorizeTaskTools!==true)throw new Error('启动前需要同意本任务范围内的 MTest 工具调用');const taskId=z.string().parse(input.taskId);const task=await this.store.get<any>('tasks',taskId);task.toolsAuthorizedAt=new Date().toISOString();await this.store.put('tasks',taskId,task);return this.host.start(taskId);}
      case'host.cancel':this.host.cancel(z.string().parse(input.taskId));return{cancelRequested:true};
      case'host.complete':{
        const task=await this.store.get<any>('tasks',z.string().parse(input.taskId));
        if(!['running','pending'].includes(task.status))throw new Error('任务已经结束');
        if(input.outcome==='blocked'){task.status='blocked';task.summary=z.string().min(1).parse(input.summary);task.endedAt=new Date().toISOString();await this.store.put('tasks',task.id,task);return task;}
        const suiteIds=z.array(z.string()).parse(input.suiteIds??[]),scenarioIds=z.array(z.string()).parse(input.scenarioIds??[]),runIds=z.array(z.string()).parse(input.runIds??[]);
        const suites=await Promise.all(suiteIds.map(id=>this.store.get<Suite>('suites',id)));
        const scenarios=await Promise.all(scenarioIds.map(id=>this.store.get<Scenario>('scenarios',id)));
        const runs=await Promise.all(runIds.map(id=>this.store.get<RunRecord>('runs',id)));
        if([...suites,...scenarios,...runs].some(v=>v.projectId!==task.projectId))throw new Error('结果引用了其他项目');
        if(task.kind==='analyze'){const analysis=await this.store.get<any>('analyses',z.string().parse(input.analysisId));if(analysis.taskId!==task.id||analysis.sourceId!==task.sourceId)throw new Error('分析不属于本任务');task.analysisId=analysis.id;}
        if(task.kind==='discover'){if(!runIds.length||(task.ownedRunIds??[]).some((key:string)=>!runIds.includes(key))||runs.some(r=>!(task.ownedRunIds??[]).includes(r.id)||r.status==='running'))throw new Error('探索会话尚未全部结束');}
        if(task.kind==='plan'){
          const source=await this.store.get<any>('sources',task.sourceId);
          if(!suites.length||suites.some(s=>s.sourceHash!==source.hash))throw new Error('缺少与原始要求绑定的用例');
        }
        if(task.kind==='variants'&&(!scenarios.length||scenarioIds.some(key=>!(task.ownedScenarioIds??[]).includes(key))))throw new Error('没有保存属于本任务的独立 Mock 场景');
        if(task.kind==='run'){
          if((task.ownedRunIds??[]).some((key:string)=>!runIds.includes(key)))throw new Error('不得遗漏本任务已有运行结果，包括失败或重试记录');
          const suite=await this.store.get<Suite>('suites',task.suiteId);
          if(!runs.length||runs.some(r=>r.suiteId!==suite.id||r.device.id!==task.device.id||r.status==='running'))throw new Error('运行没有完成或设备/用例不匹配');
          for(const sceneId of task.scenarioIds??[]){const scene=await this.store.get<Scenario>('scenarios',sceneId);if(!scene.caseIds.length||scene.caseIds.some(id=>!suite.cases.some(c=>c.id===id)))throw new Error('场景缺少有效用例绑定');for(const caseId of scene.caseIds)if(!runs.some(r=>r.results.some(result=>result.caseId===caseId&&result.scenarioId===sceneId)))throw new Error('仍有 Mock 场景未执行');}
          if(suite.cases.some(c=>!runs.some(r=>r.results.some(result=>result.caseId===c.id))))throw new Error('仍有用例没有执行结果');
        }
        task.status='completed';task.endedAt=new Date().toISOString();task.suiteIds=suiteIds;task.scenarioIds=scenarioIds;task.runIds=runIds;task.summary=z.string().parse(input.summary);
        task.verdict=runs.length?aggregate(runs):'inconclusive';await this.store.put('tasks',task.id,task);return task;
      }
      case'host.tasks':return this.store.list('tasks');
      case'host.task':return this.store.get('tasks',z.string().parse(input.taskId));
      case'project.save':{
        const p=ProjectSchema.parse({...input,id:input.id||id('project')});
        let previous:Project|undefined;try{previous=await this.store.get<Project>('projects',p.id);}catch(e:any){if(e.code!=='ENOENT')throw e;}
        if(previous&&previous.platform!==p.platform)throw new Error('已有项目的平台不能改写；请为另一个平台建立独立项目');
        await this.store.put('projects',p.id,p);return p;
      }
      case'credential.set':{
        const v=z.object({projectId:z.string(),apiKey:z.string().min(1)}).parse(input);await this.store.get('projects',v.projectId);this.credentials.set(v.projectId,v.apiKey);return{stored:'session-only'};
      }
      case'source.import':{
        const source=input.path?await readSource(z.string().parse(input.path)):parseSource(z.string().parse(input.name),Buffer.from(z.string().parse(input.base64),'base64'));
        const sourceId=id('source');await this.store.put('sources',sourceId,source,true);return{sourceId,...source,images:Object.keys(source.images)};
      }
      case'source.read':{
        const source=await this.store.get<any>('sources',z.string().parse(input.sourceId));
        const offset=z.number().int().min(0).parse(input.offset??0),limit=z.number().int().min(1).max(100).parse(input.limit??40);
        return{name:source.name,hash:source.hash,total:source.topics.length,topics:source.topics.slice(offset,offset+limit),images:Object.keys(source.images),nextOffset:offset+limit<source.topics.length?offset+limit:null};
      }
      case'suite.plan':{
        const p=await this.store.get<Project>('projects',z.string().parse(input.projectId));const source=await this.store.get<any>('sources',z.string().parse(input.sourceId));
        const suite=await this.model.plan(p,source);await this.store.put('suites',suite.id,suite,true);return suite;
      }
      case'suite.import':{
        const source=await this.store.get<any>('sources',z.string().parse(input.sourceId));
        const suite=SuiteSchema.parse(input.suite);if(scope?.missionId&&suite.coverage.some(c=>!c.disposition||(c.disposition==='covered'&&!c.caseIds.length)))throw new Error('来源覆盖需明确区分已覆盖、不适用和本轮未覆盖');if(scope?.missionId&&suite.cases.some(c=>!c.design||c.checks.some(ch=>!ch.sourceIds.length)))throw new Error('智能测试用例需要测试设计和逐项验收来源');if(scope?.missionId&&suite.cases.length>(scope.maxCases??12))throw new Error('测试设计超出本任务的用例预算');await this.store.get('projects',suite.projectId);
        if(suite.sourceHash!==source.hash)throw new Error('用例来源 hash 不匹配');
        const ids=new Set<string>(source.topics.map((t:any)=>t.id));
        for(const c of suite.cases){if(!c.sourceIds.length||c.sourceIds.some(s=>!ids.has(s)))throw new Error('用例包含未知来源');for(const ch of c.checks)if(ch.sourceIds.some(s=>!ids.has(s)))throw new Error('断言包含未知来源');}
        if(suite.coverage.length!==ids.size||new Set(suite.coverage.map(c=>c.sourceId)).size!==ids.size||suite.coverage.some(c=>!ids.has(c.sourceId)))throw new Error('原始要求覆盖清单不完整');
        if(new Set(suite.cases.map(c=>c.id)).size!==suite.cases.length)throw new Error('用例 ID 重复');
        for(const entry of suite.coverage)for(const key of entry.caseIds){const c=suite.cases.find(c=>c.id===key);if(!c||!c.sourceIds.includes(entry.sourceId))throw new Error('覆盖关系未对应到真实用例及来源');}
        await this.store.put('suites',suite.id,suite,true);return suite;
      }
      case'scenario.create':{
        const p=await this.store.get<Project>('projects',z.string().parse(input.projectId));
        const rules=input.hassan?importHassan(input.hassan):z.array(RuleSchema).parse(input.rules);
        const scenario=createScenario(p.id,z.string().parse(input.name),rules,input.changes??[],input.caseIds??[]);
        if(scope?.missionId)scenario.notes=JSON.stringify({taskId:scope.id,baselineIds:input.baselineIds??[],source:'captured-response-or-supplied-baseline'});
        await this.store.put('scenarios',scenario.id,scenario,true);if(scope){const task=await this.store.get<any>('tasks',scope.id);task.ownedScenarioIds=[...(task.ownedScenarioIds??[]),scenario.id];await this.store.put('tasks',task.id,task);}return scenario;
      }
      case'scenario.underplayer':{
        const project=await this.store.get<Project>('projects',z.string().parse(input.projectId));
        const baseline=await this.store.get<any>('baselines',z.string().parse(input.baselineId));
        if(baseline.projectId!==project.id || scope && baseline.taskId!==scope.id)throw new Error('View baseline does not belong to this task and project');
        if(Boolean(input.fixtureId)===Boolean(input.fixtureItem))throw new Error('Select exactly one catalog fixture or a source-backed generated fixture');
        const catalog=input.fixtureId?await readAdFixture(project,z.string().parse(input.fixtureId),'view_under_player',z.number().int().min(0).parse(input.fixtureIndex)):null;
        const scenario=createUnderPlayerScenario({projectId:project.id,name:z.string().min(1).parse(input.name),baseline:baseline.rule,fixtureItem:catalog?.item??input.fixtureItem,fixtureSource:catalog?`${catalog.source}#sha256=${catalog.sha256}`:z.string().min(1).parse(input.fixtureSource),fieldBasis:z.string().min(1).parse(input.fieldBasis),variantPatches:z.array(PatchSchema).parse(input.variantPatches??[]),caseIds:z.array(z.string()).min(1).parse(input.caseIds)});
        if(scope?.suiteId){const suite=await this.store.get<Suite>('suites',scope.suiteId);if(scenario.caseIds.some(key=>!suite.cases.some(c=>c.id===key)))throw new Error('Under-player scenario must bind to the selected suite');}
        await this.store.put('scenarios',scenario.id,scenario,true);
        if(scope){const task=await this.store.get<any>('tasks',scope.id);task.ownedScenarioIds=[...(task.ownedScenarioIds??[]),scenario.id];await this.store.put('tasks',task.id,task);}
        return scenario;
      }
      case'scenario.feed_ad':{
        const project=await this.store.get<Project>('projects',z.string().parse(input.projectId));
        const baseline=await this.store.get<any>('baselines',z.string().parse(input.baselineId));
        if(baseline.projectId!==project.id||scope&&baseline.taskId!==scope.id)throw new Error('Feed baseline does not belong to this task and project');
        const flows=await readTraffic(this.store,baseline.runId);
        const flow=flows.find(f=>f.id===baseline.flowId);if(!flow)throw new Error('Captured feed request is unavailable');
        const queryFields=z.record(z.string(),z.string()).parse(input.queryFields);
        const query=new URL(flow.url).searchParams;
        if(Object.entries(queryFields).some(([key,value])=>query.getAll(key).length!==1||query.get(key)!==value))throw new Error('Feed page selectors do not match the captured request');
        if(Boolean(input.fixtureId)===Boolean(input.fixtureItem))throw new Error('Select exactly one catalog fixture or a source-backed generated fixture');
        const catalog=input.fixtureId?await readAdFixture(project,z.string().parse(input.fixtureId),'tianma_feed',z.number().int().min(0).parse(input.fixtureIndex)):null;
        const scenario=createFeedAdScenario({projectId:project.id,name:z.string().min(1).parse(input.name),baseline:baseline.rule,fixtureItem:catalog?.item??input.fixtureItem,fixtureSource:catalog?`${catalog.source}#sha256=${catalog.sha256}`:z.string().min(1).parse(input.fixtureSource),fieldBasis:z.string().min(1).parse(input.fieldBasis),slotIndex:z.number().int().min(0).max(50).parse(input.slotIndex),queryFields,variantPatches:z.array(PatchSchema).parse(input.variantPatches??[]),caseIds:z.array(z.string()).min(1).parse(input.caseIds)});
        if(scope?.suiteId){const suite=await this.store.get<Suite>('suites',scope.suiteId);if(scenario.caseIds.some(key=>!suite.cases.some(c=>c.id===key)))throw new Error('Feed scenario must bind to the selected suite');}
        await this.store.put('scenarios',scenario.id,scenario,true);
        if(scope){const task=await this.store.get<any>('tasks',scope.id);task.ownedScenarioIds=[...(task.ownedScenarioIds??[]),scenario.id];await this.store.put('tasks',task.id,task);}
        return scenario;
      }
      case'scenario.story_ad':{
        const project=await this.store.get<Project>('projects',z.string().parse(input.projectId));
        const baseline=await this.store.get<any>('baselines',z.string().parse(input.baselineId));
        if(baseline.projectId!==project.id||scope&&baseline.taskId!==scope.id)throw new Error('Story baseline does not belong to this task and project');
        const flows=await readTraffic(this.store,baseline.runId);
        const flow=flows.find(f=>f.id===baseline.flowId);if(!flow)throw new Error('Captured Story request is unavailable');
        const queryFields=z.record(z.string(),z.string()).parse(input.queryFields);
        const query=new URL(flow.url).searchParams;
        if(Object.entries(queryFields).some(([key,value])=>query.getAll(key).length!==1||query.get(key)!==value))throw new Error('Story selectors do not match the captured request');
        if(Boolean(input.fixtureId)===Boolean(input.fixtureItem))throw new Error('Select exactly one catalog fixture or a source-backed generated fixture');
        const catalog=input.fixtureId?await readAdFixture(project,z.string().parse(input.fixtureId),'story_feed',z.number().int().min(0).parse(input.fixtureIndex)):null;
        const scenario=createStoryAdScenario({projectId:project.id,name:z.string().min(1).parse(input.name),baseline:baseline.rule,fixtureItem:catalog?.item??input.fixtureItem,fixtureSource:catalog?`${catalog.source}#sha256=${catalog.sha256}`:z.string().min(1).parse(input.fixtureSource),fieldBasis:z.string().min(1).parse(input.fieldBasis),slotIndex:z.number().int().min(0).max(50).parse(input.slotIndex),queryFields,variantPatches:z.array(PatchSchema).parse(input.variantPatches??[]),caseIds:z.array(z.string()).min(1).parse(input.caseIds)});
        if(scope?.suiteId){const suite=await this.store.get<Suite>('suites',scope.suiteId);if(scenario.caseIds.some(key=>!suite.cases.some(c=>c.id===key)))throw new Error('Story scenario must bind to the selected suite');}
        await this.store.put('scenarios',scenario.id,scenario,true);
        if(scope){const task=await this.store.get<any>('tasks',scope.id);task.ownedScenarioIds=[...(task.ownedScenarioIds??[]),scenario.id];await this.store.put('tasks',task.id,task);}
        return scenario;
      }
      case'scenario.generate':{
        const p=await this.store.get<Project>('projects',z.string().parse(input.projectId));
        const rules=z.array(RuleSchema).parse(input.rules);
        const output=await this.model.variants(p,rules,z.string().parse(input.request));
        const scenes=[];
        for(const variant of output.variants){
          const changes=variant.changes.map(c=>({ruleId:c.ruleId,patches:c.patches.map(p=>({...p,...(p.op==='remove'?{}:{value:JSON.parse(p.valueJson)})}))}));
          const scene=createScenario(p.id,variant.name,rules,changes);
          scene.notes=JSON.stringify({reason:variant.reason,expectedBehavior:variant.expectedBehavior,unresolved:variant.unresolved,status:'requires-case-binding'});
          await this.store.put('scenarios',scene.id,scene,true);scenes.push(scene);
        }
        return scenes;
      }
      case'run.start':{
        const project=await this.store.get<Project>('projects',z.string().parse(input.projectId));
        const suite=await this.store.get<Suite>('suites',z.string().parse(input.suiteId));
        const device=DeviceSchema.parse(input.device);
        const scenarios=await Promise.all(z.array(z.string()).parse(input.scenarioIds??[]).map(key=>this.store.get<Scenario>('scenarios',key)));
        return this.engine.start(project,suite,device,scenarios,{configureDeviceProxy:input.configureDeviceProxy===true,captureNetwork:input.captureNetwork===true});
      }
      case'run.cancel':this.engine.cancel(z.string().parse(input.runId));return{cancelled:true};
      case'run.summary':return compactReport(this.store,z.string().parse(input.runId));
      case'run.traffic.page':return trafficPage(this.store,z.string().parse(input.runId),z.number().int().min(0).parse(input.offset??0),z.number().int().min(1).max(50).parse(input.limit??25));
      case'run.ad-exposure':return adExposurePage(this.store,z.string().parse(input.runId),z.number().int().min(0).parse(input.offset??0),z.number().int().min(1).max(50).parse(input.limit??25));
      case'run.feed-ad-exposure':return feedAdExposurePage(this.store,z.string().parse(input.runId),z.number().int().min(0).parse(input.offset??0),z.number().int().min(1).max(50).parse(input.limit??25));
      case'run.get':return{run:await this.store.get('runs',z.string().parse(input.runId)),events:await this.store.events(input.runId)};
      case'session.start':{
        const project=await this.store.get<Project>('projects',z.string().parse(input.projectId));if(scope?.kind==='discover')project.maxActions=Math.min(20,project.maxActions);
        const network=input.captureNetwork||input.scenarioId?{scenario:input.scenarioId?await this.store.get<Scenario>('scenarios',z.string().parse(input.scenarioId)):undefined,configureDeviceProxy:input.configureDeviceProxy===true}:undefined;
        const result=await this.sessions.create(project,DeviceSchema.parse(input.device),z.array(CheckSchema).parse(input.checks??[]),undefined,network);
        if(scope){const task=await this.store.get<any>('tasks',scope.id);task.ownedRunIds=[...(task.ownedRunIds??[]),result.run.id];await this.store.put('tasks',task.id,task);if(task.status!=='running')await this.sessions.cancel(result.run.id,'执行者已结束');}return result;
      }
      case'session.case':{
        const suite=await this.store.get<Suite>('suites',z.string().parse(input.suiteId));
        const project=await this.store.get<Project>('projects',suite.projectId);
        const c=suite.cases.find(c=>c.id===input.caseId);if(!c)throw new Error('用例不存在');
        if(c.unresolved.length||c.preconditions.length)throw new Error('存在未验证的前提：应由 AI 将可观察前提编译为初始步骤与固定检查，无法证明的条件保持阻塞。');
        const network=input.captureNetwork||input.scenarioId?{scenario:input.scenarioId?await this.store.get<Scenario>('scenarios',z.string().parse(input.scenarioId)):undefined,configureDeviceProxy:input.configureDeviceProxy===true}:undefined;
        if(network?.scenario&&!network.scenario.caseIds.includes(c.id))throw new Error('场景未绑定到该用例，请先固化场景与预期的对应关系');
        const result=await this.sessions.create(project,DeviceSchema.parse(input.device),c.checks,{suiteId:suite.id,testCase:c},network,input.coldStart===true);
        if(input._taskId){const task=await this.store.get<any>('tasks',input._taskId);task.ownedRunIds=[...(task.ownedRunIds??[]),result.run.id];await this.store.put('tasks',task.id,task);if(task.status!=='running')await this.sessions.cancel(result.run.id,'执行者已结束');}
        return result;
      }
      case'session.batch':return this.sessions.batch(z.string().parse(input.runId),input.steps,input.finish===true);
      case'session.observe':return this.sessions.observe(z.string().parse(input.runId),input.screenshot!==false);
      case'session.act':return this.sessions.act(z.string().parse(input.runId),ActionSchema.parse(input.action));
      case'session.cancel':return this.sessions.cancel(z.string().parse(input.runId));
      case'session.finish':return this.sessions.finish(z.string().parse(input.runId));
      case'session.check':return this.sessions.checkpoint(z.string().parse(input.runId),z.string().parse(input.checkId));
      case'bsr.references':{
        await this.network.start();return this.network.call('/bsr/references',{host:z.string().url().parse(input.host)});
      }
      case'schema.local-bapis':{
        const project=await this.store.get<Project>('projects',z.string().parse(input.projectId));
        return importLocalBapis(this.store,project,input.root===undefined?undefined:z.string().min(1).parse(input.root));
      }
      case'bsr.select':{
        const project=await this.store.get<Project>('projects',z.string().parse(input.projectId));
        await this.network.start();const snapshot:any=await this.network.call('/bsr/snapshot',{host:z.string().url().parse(input.host),owner:z.string().min(1).parse(input.owner),reference:z.string().min(1).parse(input.reference)});
        await this.store.put('schemas',id('snapshot'),{...snapshot,host:input.host,owner:input.owner,selectedAt:new Date().toISOString()},true);
        project.schemaPath=snapshot.path;project.schemaSnapshot={reference:snapshot.snapshot.reference,hash:snapshot.hash,moduleCommits:snapshot.snapshot.moduleCommits,failedModules:snapshot.snapshot.failedModules};await this.store.put('projects',project.id,project);return snapshot;
      }
      case'network.certificate':return prepareCertificate(this.store,this.network,input.device?DeviceSchema.parse(input.device):undefined);
      case'run.traffic':return trafficReport(this.store,z.string().parse(input.runId));
      case'run.flow':{
        const flows=await readTraffic(this.store,z.string().parse(input.runId));
        const flow=flows.find(f=>f.id===input.flowId);if(!flow)throw new Error('Unknown flow');return flow;
      }
      case'network.start':return this.network.start();
      case'network.activate':{
        const scenario=await this.store.get<Scenario>('scenarios',z.string().parse(input.scenarioId));
        const project=await this.store.get<Project>('projects',scenario.projectId);return this.network.activate(scenario,project.schemaPath);
      }
      case'network.flows':return this.network.flows();
      case'network.stop':this.network.stop();return{stopped:true};
      default:throw new Error('Unknown operation '+method);
    }
  }
  async close(){await this.campaigns.close();await this.missions.close();await this.workflows.close();await this.host.close();await this.engine.close();await this.sessions.close();this.network.stop();}
}
