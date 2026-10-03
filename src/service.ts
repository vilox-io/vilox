import {RepairWorks} from './repair-work.js';
import {ObservationOutputOptions,observationToolChanges} from './model-view.js';
import {AppFilePushRequest,AppFileSourceSpec,AppFileSourceChunk,AppFileSourceId} from '@vela/device/protocol';
import {AppFilePullRequest,AppFileTransferId,AppFilePullChunkRequest} from '@vela/device/protocol';
import {AppFileMutationRequest,AppFileMutationId} from '@vela/device/protocol';
import {validateRequirementCoverage} from './requirement-coverage.js';
import {suiteNeedsNetworkEvidence} from './evidence-capabilities.js';
import {AndroidProxyLease,proxyRecoveryStatus} from './proxy-lease.js';
import {ContractSectionsSchema} from './contracts.js';
import {Lab} from './lab.js';
import {completedTaskVerdict} from './task-result.js';
import {inspectAssignedInput,generateAssignedVariants} from './input-tools.js';
import {protocolQuery} from './protocol-query.js';
import {importAppBuild} from './app-builds.js';
import {resolveBuildSelection,freezeBuildSelection,validateOwnerBuild,taskBuildSelection,sameBuildSelection,assertRunBuild,type BuildSelection} from './app-build-binding.js';
import {VersionRuns} from './version-runs.js';
import {TestWorks} from './test-work.js';
import {readDraft,saveDraft} from './drafts.js';
import {recordReplay,runReplay} from './verified-replay.js';
import {importSample,prepareFeedSample,listSamples,sampleExcerpt} from './sample-catalog.js';
import {proposeReference,approveReference,compareVersion,reviewComparisonFrame} from './version-comparison.js';
import {ensureBilibiliWorkspace,configureBilibili} from './bilibili-workspace.js';
import {saveSceneAsset,sceneAsset,libraryBundle,importLibraryBundle} from './scene-library.js';
import {capturedMock} from './debug-mock.js';
import {androidScreenState} from '@vela/device/integration';
import {coldStartForCase} from './case-startup.js';
import {createSplashScenario,splashRecipeContract} from './splash-recipes.js';
import {placementRecipes,createPlacementScenario,type RecipePlacement} from './placement-recipes.js';
import {blueLinkCycle} from './extensions/bilibili/blue-link-cycle.js';
import {PlanningBatchSchema,validatePlanningBatch} from './planning.js';
import {parseExactJSON,stringifyExactJSON} from './exact-json.js';
import {devicePreview} from '@vela/device/integration';
import {doctor,timingReport} from './diagnostics.js';
import {Missions,type Mission} from './missions.js';
import {freezeExecution,verifyExecution} from './execution-package.js';
import {missionReview} from './mission-review.js';
import {Campaigns} from './campaigns.js';
import {ExecutionQueue,workflowQueueDispatcher} from './queue.js';
import {Research,AnalysisSchema} from './research.js';
import {verifyBaselineEvidence,baselineFromFlow,readBaseline,baselineSummary} from './baselines.js';
import { parseMockJson } from './mock-intake.js';
import { adExposurePage, feedAdExposurePage, compactReport, trafficPage } from './reports.js';
import { helperArtifact, helperStatus, installHelper } from './helper-install.js';
import { Workflows } from './workflows.js';
import { readFile } from 'node:fs/promises';
import { z } from 'zod';
import { Store, id, digest, bytesHash } from './store.js';
import { ProjectSchema, SuiteSchema, ScenarioSchema, DeviceSchema, aggregate, CheckSchema, RuleSchema, PatchSchema, ActionSchema, type Project, type Suite, type Scenario, type RunRecord } from './contracts.js';
import { adbPath, devices, driverFor, runCommand } from './devices.js';
import { iosSimulatorAppInstalled } from './ios-simulator.js';
import { parseSource, readSource } from './intake.js';
import { createScenario, importHassan, getField, patchValue, validateScenario } from './scenarios.js';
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
import {executionMode,assertExecutionMode} from './external-host.js';
import { readTraffic, readInterceptionFailures, trafficReport } from './traffic.js';
import { importLocalBapis } from './local-bapis.js';
import { placements,legacyReference } from './placements.js';

const internalPlanningScope=Symbol('internal planning scope');
const internalWork=Symbol('internal work owner');
const internalQueueJob=Symbol('internal queue job');
// The server's existing bearer authentication remains the recovery boundary.
// No task claim or general admission is revived after a failed shutdown.
const shutdownRecoveryMethods=new Set(['service.info','host.task','run.get','run.inspector','run.metrics','run.summary','run.image','run.traffic','run.traffic.page','run.flow','session.files.pending','session.files.outcome','session.files.ack','session.files.source.status','session.files.source.remove','session.files.push.pending','session.files.push.outcome','session.files.push.ack','session.files.push.cleanup','session.files.pull.pending','session.files.pull.outcome','session.files.pull.ack','session.files.pull.remove','session.files.release','session.cancel','session.finish','run.cancel']);
const hasRunFailure=(run:any)=>run?.verdict==='failed'||(run?.results??[]).some((result:any)=>result.verdict==='failed'||(result.checks??[]).some((check:any)=>check.verdict==='failed'));
async function verifyTaskExecution(store:Store,task:any,project:Project){
 const pkg=await verifyExecution(store,task.executionPackageId,project);
 const scenarioIds=[...(task.scenarioIds??[])].sort();
 if(task.kind!=='run'||task.projectId!==project.id||pkg.projectId!==task.projectId||pkg.sourceId!==task.sourceId||pkg.suite.id!==task.suiteId||digest(pkg.scenarios.map(s=>s.id).sort())!==digest(scenarioIds)||pkg.captureNetwork!==(task.captureNetwork===true)||pkg.allowAccountActions!==(task.allowAccountActions===true)||scenarioIds.length>0&&(!task.captureNetwork||!task.configureDeviceProxy))throw new Error('执行任务与冻结包不一致');
 return pkg;
}

export class Service {
  private closing?:Promise<void>;private closed=false;private stopping=false;private shutdownFailed=false;
  readonly lab:Lab;
  readonly works:TestWorks;
  readonly repairs:RepairWorks;
  readonly versions:VersionRuns;
  readonly credentials=new Map<string,string>();
  readonly missions:Missions; readonly campaigns:Campaigns; readonly queue:ExecutionQueue; readonly research:Research; readonly workflows:Workflows; readonly model:ModelGateway; readonly engine:Engine; readonly sessions:HostSessions; readonly network:NetworkWorker; readonly host:HostRunner;
  constructor(readonly store:Store){this.lab=new Lab(store,(method,input)=>this.call(method,input),runId=>this.sessions.debugInputState(runId));this.works=new TestWorks(store,(method,input,workId)=>this.call(method,{...input,[internalWork]:workId}));this.research=new Research(store);this.missions=new Missions(store,{prepare:input=>this.call('host.prepare',{...input,[internalPlanningScope]:true,[internalWork]:input.workId}),start:taskId=>this.call('host.start',{taskId,authorizeTaskTools:true}),wait:taskId=>this.host.wait(taskId),cancel:taskId=>this.host.cancel(taskId),devices},(deviceId,workId)=>this.queue.isDeviceReserved(deviceId)||this.works.reserved(deviceId,workId));this.model=new ModelGateway(id=>this.credentials.get(id));this.engine=new Engine(store,this.model);this.sessions=new HostSessions(store,(runId,project,check,obs,signal)=>project.model.kind==='host'?new CodexVisualReviewer(store).judge(runId,check,obs,undefined,signal):this.model.visual(project,check,obs,signal));this.network=new NetworkWorker(store);this.host=new HostRunner(store,taskId=>this.cleanupHostTask(taskId));this.workflows=new Workflows(store,{prepare:input=>this.call('host.prepare',{...input,[internalQueueJob]:true}),start:taskId=>this.call('host.start',{taskId,authorizeTaskTools:true}),wait:taskId=>this.host.wait(taskId),cancel:taskId=>this.host.cancel(taskId)},(deviceId,queueJobId)=>this.queue.isDeviceReserved(deviceId,queueJobId));this.queue=new ExecutionQueue(store,devices,workflowQueueDispatcher(store,this.workflows));this.campaigns=new Campaigns(store,this.workflows,devices,this.queue);this.versions=new VersionRuns(store,this.missions,this.sessions);this.repairs=new RepairWorks(store,(input,key,versionKey)=>this.works.regress(input,key,versionKey),key=>this.works.get(key));}
  private async recoverInterruptedWorkflowEvidence(){
    const workflows=await this.store.list<any>('workflows'),tasks=await this.store.list<any>('tasks');
    for(const workflow of workflows)if(workflow.status==='running'){
      const taskIds=new Set([...(workflow.taskIds??[]),...(workflow.activeTaskId?[workflow.activeTaskId]:[])]),ownedTasks=tasks.filter(task=>taskIds.has(task.id));
      const runIds=new Set<string>([...(workflow.runIds??[]),...ownedTasks.flatMap(task=>[...(task.ownedRunIds??[]),...(task.runIds??[])])]);
      const runs:any[]=[];for(const runId of runIds)try{runs.push(await this.store.get<any>('runs',runId));}catch{}
      const knownFailure=workflow.verdict==='failed'||runs.some(hasRunFailure),now=new Date().toISOString(),interrupted='所属工作流因服务中断而阻塞；设备动作结果未知，不会自动重放';
      for(const run of runs)if(run.status==='running'){run.status='blocked';run.verdict=hasRunFailure(run)?'failed':'blocked';run.error??=interrupted;run.endedAt??=now;await this.store.put('runs',run.id,run);}
      for(const task of ownedTasks)if(['pending','running'].includes(task.status)){task.status='blocked';if(knownFailure)task.verdict='failed';task.summary??=interrupted;task.endedAt??=now;await this.store.put('tasks',task.id,task);}
      workflow.status='blocked';workflow.verdict=knownFailure?'failed':'blocked';workflow.summary??=interrupted;workflow.endedAt??=now;await this.store.put('workflows',workflow.id,workflow);
    }
  }
  async init(){await this.store.init();await this.host.external.recover();this.lab.recover();await this.queue.initialize(false);await this.recoverInterruptedWorkflowEvidence();await this.workflows.recoverInterrupted();await this.missions.recover();await this.campaigns.recover();await this.versions.recover();}
  async state(compact=false){
    const [projects,suites,scenarios,runs]=await Promise.all([this.store.list<Project>('projects'),this.store.list<Suite>('suites'),this.store.list<Scenario>('scenarios'),this.store.list<RunRecord>('runs')]);
    suites.sort((a,b)=>b.createdAt.localeCompare(a.createdAt));scenarios.sort((a,b)=>b.createdAt.localeCompare(a.createdAt));runs.sort((a,b)=>b.startedAt.localeCompare(a.startedAt));
    const tasks=await this.store.list<any>('tasks');
    const workflows=await this.store.list<any>('workflows');
    for(const w of workflows){const task=tasks.find(t=>t.id===w.activeTaskId);w.runIds=[...new Set([...w.runIds,...(task?.ownedRunIds??[])])];if(w.status==='running'&&w.runIds.length){const events=await this.store.events(w.runIds.at(-1));w.latestObservation=events.filter(e=>e.type==='observation'&&(e.data as any)?.screenshot).at(-1)?.data;}}
    const missions=await this.store.list<any>('missions');for(const m of missions)await this.addMissionState(m,tasks.find(t=>t.id===m.activeTaskId));
    const campaigns=(await this.store.list<any>('campaigns')).map(c=>({...c,lanes:c.lanes.map((lane:any)=>{const {rules,device,devices:assigned,...rest}=lane;return{...rest,ruleCount:rules?.length??0,devices:assigned?.map((d:any)=>({id:d.id,name:d.name,platform:d.platform,kind:d.kind,status:d.status}))??[]};})}));
    const regressionReports=(await this.store.list<any>('regression-reports')).map(({cases,...summary})=>summary).sort((a,b)=>String(b.createdAt).localeCompare(String(a.createdAt)));
    return{product:{apiVersion:4,workbench:'autonomous'},works:await this.works.list(),regressionReports,placements,legacyReference,missions,campaigns,queue:await this.queue.list(),queueAttempts:await this.queue.attempts(),queueError:this.queue.error,analyses:await this.store.list('analyses'),projects:projects.map(p=>({...p,hasCredential:this.credentials.has(p.id)||Boolean(process.env[p.model.apiKeyEnv])})),suites:suites.filter(s=>!(s as any).planningBatch),scenarios:compact?scenarios.map(s=>({id:s.id,projectId:s.projectId,name:s.name,hash:s.hash,caseIds:s.caseIds,ruleCount:s.rules?.length??0,createdAt:s.createdAt})):scenarios,runs,tasks,workflows,network:this.network.info??null};
  }
  private async addMissionState(m:any,task?:any){
    m.liveRunIds=task?.ownedRunIds??[];
    if(m.status==='running'&&task){const events=await this.store.events(task.id);const calls=events.filter(e=>e.type==='host_event'&&(e.data as any)?.item?.type==='mcp_tool_call');const last=calls.at(-1);const item=(last?.data as any)?.item;const labels:Record<string,string>={vela_read_source:'阅读需求材料',vela_source_image:'查看需求参考图',vela_repository:'核对代码版本',vela_search_code:'查找相关实现',vela_read_code:'阅读代码与字段消费',vela_save_analysis:'保存测试分析',vela_save_suite:'保存测试设计',vela_baseline_from_flow:'固定实测数据基准',vela_create_scenario:'生成独立测试数据',vela_underplayer_fixture:'注入框下广告素材',vela_feed_ad_fixture:'注入天马广告素材',vela_story_ad_fixture:'注入 Story 广告素材',vela_placement_fixture:'按广告位构造受保护数据',vela_splash_fixture:'配对开屏预加载与展示数据',vela_observe:'观察当前界面',vela_batch:'执行已明确的操作',vela_check:'检查实际结果',vela_ad_exposure:'关联框下展点证据',vela_feed_ad_exposure:'关联天马展点证据'};m.activity=last?{at:last.at,label:labels[item?.tool]??'处理测试任务',completedCalls:calls.filter(e=>(e.data as any).type==='item.completed').length}:undefined;
      const currentRun=m.liveRunIds.at(-1);if(currentRun){const runEvents=await this.store.events(currentRun);m.latestObservation=(runEvents.filter(e=>e.type==='observation'&&(e.data as any)?.screenshot).at(-1)?.data);}
    }
  }
  private async taskState(scope:any){
    const read=async(folder:string,key?:string)=>{
      if(!key)return undefined;
      try{return await this.store.get<any>(folder,key);}catch(error:any){if(error.code==='ENOENT')return undefined;throw error;}
    };
    const selected=async(folder:string,keys:string[])=>
      (await Promise.all([...new Set(keys)].map(key=>read(folder,key)))).filter(value=>value!==undefined);
    const [mission,analysis,project,suite,scenarios,runs,baselines]=await Promise.all([
      read('missions',scope.missionId),read('analyses',scope.analysisId),read('projects',scope.projectId),read('suites',scope.suiteId),
      selected('scenarios',scope.scenarioIds??[]),selected('runs',[...(scope.ownedRunIds??[]),...(scope.evidenceRunIds??[])]),this.store.list<any>('baselines'),
    ]);
    if(mission)await this.addMissionState(mission,mission.activeTaskId===scope.id?scope:await read('tasks',mission.activeTaskId));
    scenarios.sort((a,b)=>b.createdAt.localeCompare(a.createdAt));runs.sort((a,b)=>b.startedAt.localeCompare(a.startedAt));
    return{missions:mission?[mission]:[],analyses:analysis?[analysis]:[],baselines:baselines.filter(b=>b.taskId===scope.id).map(baselineSummary),
      projects:project?[{...project,hasCredential:this.credentials.has(project.id)||Boolean(process.env[project.model.apiKeyEnv])}]:[],
      suites:suite&&!suite.planningBatch?[suite]:[],scenarios,runs,tasks:[scope],network:null};
  }
  private assertQueueDevice(deviceId:string,queueJobId?:string){if(this.queue.isDeviceReserved(deviceId,queueJobId))throw new Error('所选设备已由另一个任务队列项预留');}
  private assertSelectionInput(input:any,selected:BuildSelection){
    if(input.buildId!==undefined&&input.buildId!==selected.buildId)throw Error('Owning selected App build cannot be overridden');
    if(input.buildBinding!==undefined)sameBuildSelection({buildId:input.buildId??selected.buildId,buildBinding:input.buildBinding},selected);
  }
  private async selectedBuild(project:Project,input:any,scope?:any,workId?:string):Promise<BuildSelection>{
    let selected:BuildSelection;
    if(scope){if(scope.projectId!==project.id)throw Error('Task App build project mismatch');selected=await taskBuildSelection(this.store,scope);}
    else if(workId){const work=await this.store.get<any>('test-works',workId);if(work.projectId!==project.id)throw Error('Work App build project mismatch');selected=await validateOwnerBuild(this.store,work);}
    else selected=await resolveBuildSelection(this.store,project,z.string().optional().parse(input.buildId),input.buildBinding);
    this.assertSelectionInput(input,selected);return selected;
  }
  async exportFilePull<T>(input:unknown,consume:import('./sessions.js').AppFilePullConsumer<T>,signal?:AbortSignal):Promise<T>{
    if(this.closed||this.stopping)throw Error('Service shutdown in progress');
    const v=z.object({runId:z.string(),transferId:AppFileTransferId,_taskId:z.string().optional(),_taskClaimToken:z.string().optional()}).strict().parse(input);
    const task=v._taskId?await authorizeTask(this.store,v._taskId,'session.files.pull.chunk',{...v,offset:'0',maxBytes:65536}):undefined;
    const operation=()=>this.sessions.exportFilePull(v.runId,v.transferId,consume,signal);
    return task?.executionMode==='external'?this.host.external.operation(task.id,v._taskClaimToken,operation):operation();
  }
  async call(method:string,input:any={}):Promise<any>{
    if(this.closed)throw Error('Service shutdown in progress');
    input={...input};
    if(method==='run.image'){
      if(!/^runs\/[a-zA-Z0-9_-]+\/[a-zA-Z0-9_.-]+\.png$/.test(input.path))throw Error('Invalid screenshot path');
      input.runId=input.path.split('/')[1];
    }
    if(this.stopping){
      if(!this.shutdownFailed||this.closing||!shutdownRecoveryMethods.has(method))throw Error('Service shutdown in progress');
      if(input._taskId||input._taskClaimToken)throw Error('Scoped task claims remain revoked during shutdown recovery');
      if(method.startsWith('session.')||method==='run.cancel')this.sessions.assertRetainedCleanup(z.string().parse(input.runId));
    }
    // Direct task-targeting calls must not bypass an external claim by omitting _taskId.
    if(!input._taskId&&input.taskId&&['host.complete','research.snapshot','research.search','research.read','research.save','baseline.from_flow','baseline.read'].includes(method)){
      const task=await this.store.get<any>('tasks',z.string().parse(input.taskId));if(task.executionMode==='external')input._taskId=task.id;
    }
    const scope=input._taskId?await authorizeTask(this.store,z.string().parse(input._taskId),method,input):undefined;
    const token=input._taskClaimToken;delete input._taskClaimToken;
    const operation=()=>this.dispatch(method,input,scope);
    if(scope?.executionMode==='external')return method==='host.complete'?this.host.external.complete(scope.id,token,operation):this.host.external.operation(scope.id,token,operation);
    return operation();
  }
  private async dispatch(method:string,input:any,scope?:any):Promise<any>{
    const workId=input[internalWork]??scope?.workId;
    if(input.device?.id&&this.works.reserved(input.device.id,workId)&&['mission.start','mission.resume','mission.replay','mission.plan.execute','replay.run','debug.start','session.start','session.case'].includes(method))throw Error('设备正在交接给另一项工作');
    if(method.startsWith('lab.'))return this.lab.handle(method,input);
    switch(method){
      case'proxy.status':return proxyRecoveryStatus(this.store,z.string().parse(input.deviceId));
      case'proxy.recover':{
        const device=DeviceSchema.parse(input.device);this.assertQueueDevice(device.id);
        if(this.works.reserved(device.id))throw Error('设备已被测试工作预留');
        return AndroidProxyLease.recover(this.store,device,z.string().parse(input.leaseId));
      }
      case'input.fields':return inspectAssignedInput(this.store,input);
      case'input.variants':return generateAssignedVariants(this.store,scope,input);
      case'workspace.state':{
        const [projects,works,missions]=await Promise.all([this.store.list<Project>('projects'),this.works.list(),this.store.list<Mission>('missions')]);
        return{product:{apiVersion:4,workbench:'autonomous'},projects,works,missions:missions.map(m=>({id:m.id,projectId:m.projectId,request:m.request,createdAt:m.createdAt,status:m.status,verdict:m.verdict,executionPackageId:m.executionPackageId,executionSuiteId:m.executionSuiteId,scenarioIds:m.scenarioIds})),scenarios:[],runs:[],suites:[]};
      }
      case'app.build.import':return importAppBuild(this.store,z.string().parse(input.projectId),z.string().parse(input.path));
      case'mission.wait':if(!workId)throw Error('仅内部任务衔接可等待');await this.missions.wait(z.string().parse(input.missionId));return{settled:true};
      case'work.repair':return this.repairs.handle(input.request);
      case'work.create':return this.works.create(input);
      case'work.regress':return this.works.regress(input);
      case'version.run.start':if(!workId||workId!==input.workId)throw Error('版本执行必须属于明确的测试工作');return this.versions.start({workId,executionMode:input.executionMode,referenceMissionId:input.referenceMissionId,devices:input.devices,candidateBuildId:input.candidateBuildId,allowAccountActions:input.allowAccountActions},input.reservedVersionRunId);
      case'version.run.cancel':return this.versions.cancel(z.string().parse(input.id));
      case'work.list':return this.works.list(input.projectId);
      case'work.open_capture':return this.works.openCapture(z.string().parse(input.runId));
      case'work.get':return this.works.get(z.string().parse(input.id));
      case'work.pause':return this.works.pause(z.string().parse(input.id));
      case'work.takeover':return this.works.takeover(z.string().parse(input.id));
      case'work.finish':return this.works.finish(z.string().parse(input.id));
      case'work.continue':return this.works.continue(z.string().parse(input.id),input);
      case'work.verify':return this.works.verify(z.string().parse(input.id),input);
      case'work.rerun':return this.works.rerun(z.string().parse(input.id),input);
      case'work.reprepare':return this.works.reprepare(z.string().parse(input.id));
      case'mission.reprepare':{
        const previous=await this.store.get<Mission>('missions',z.string().parse(input.missionId));if(!workId||previous.workId!==workId)throw Error('只能在原工作中重新准备');
        const selected=await validateOwnerBuild(this.store,previous);this.assertSelectionInput(input,selected);
        sameBuildSelection(selected,await this.selectedBuild(await this.store.get<Project>('projects',previous.projectId),{},undefined,workId));
        return this.missions.start({...selected,workId,executionMode:assertExecutionMode(input.executionMode,previous.executionMode),projectId:previous.projectId,sourceId:previous.sourceId,request:previous.request,device:input.device?DeviceSchema.parse(input.device):undefined,captureNetwork:input.captureNetwork===true,autoData:input.captureNetwork===true,allowAccountActions:input.allowAccountActions===true,analysisId:previous.analysisId,fullSourcePlan:previous.fullSourcePlan,planningBatchSize:24,autoExecute:true,maxCases:48,seedScenarioIds:previous.seedScenarioIds,sampleIds:previous.sampleIds,attachmentSourceIds:previous.attachmentSourceIds,parentMissionId:previous.id});
      }
      case'protocol.describe':return protocolQuery(this.store,await this.store.get<Project>('projects',scope?.projectId??z.string().parse(input.projectId)),input);
      case'doctor':return doctor();
      case'regression.get':return this.store.get('regression-reports',z.string().regex(/^[a-zA-Z0-9_-]+$/).parse(input.reportId));
      case'run.preview':{const run=await this.store.get<RunRecord>('runs',z.string().parse(input.runId));return devicePreview(run.device.id,run.id);}
      case'run.inspector':{const runId=z.string().regex(/^[a-zA-Z0-9_-]+$/).parse(input.runId);const contract=await this.store.get<any>(`runs/${runId}`,'contract');return{contract:{buildId:contract.buildId,buildBinding:contract.buildBinding,intendedAppIdentity:contract.intendedAppIdentity,appIdentity:contract.appIdentity,buildAdmission:contract.buildAdmission,case:contract.case,checks:contract.checks,scenario:contract.scenario,executionMode:contract.executionMode},metrics:timingReport(await this.store.events(runId))};}
      case'run.metrics':return timingReport(await this.store.events(z.string().regex(/^[a-zA-Z0-9_-]+$/).parse(input.runId)));
      case'service.info':return{product:{apiVersion:4,workbench:'intelligent'},pid:process.pid};
      case'mission.start':{
        if(input.authorizeTaskTools!==true)throw new Error('请授权本任务的测试工具');
        const project=await this.store.get<Project>('projects',z.string().parse(input.projectId));
        const buildSelection=await this.selectedBuild(project,input,scope,workId);
        const request=z.string().min(1).max(24000).parse(input.request);if(input.allowAccountActions===true&&!input.device)throw new Error('允许账号操作前需要明确选择测试设备');
        const selected=input.fullSourcePlan===true?undefined:input.device?DeviceSchema.parse(input.device):undefined;
        const captureNetwork=input.fullSourcePlan===true?false:input.captureNetwork!==false,autoData=input.fullSourcePlan===true?false:input.autoData===undefined?captureNetwork:input.autoData===true;
        if(project.platform!=='android'&&(captureNetwork||autoData||z.array(z.string()).parse(input.seedScenarioIds??[]).length||z.array(z.string()).parse(input.sampleIds??[]).length))throw new Error(`${project.platform} 当前仅支持界面验证；网络采集、Mock 与自动准备数据尚未接通`);
        if(selected){this.assertQueueDevice(selected.id);const ready=await this.call('app.preflight',{projectId:project.id,deviceId:selected.id});if(!ready.installed||ready.operable===false)throw new Error(ready.reason||'所选设备未准备好执行目标 App');}
        const attachments=await Promise.all(z.array(z.string()).max(12).parse(input.sourceIds??[]).map(async key=>({key,source:await this.store.get<any>('sources',key)})));
        const topics:any[]=[{id:'request',text:request,path:['测试目标']}];const images:Record<string,string>={};
        if(project.context)topics.push({id:'project-context',text:project.context,path:['项目约束']});
        for(const {key,source} of attachments){for(const t of source.topics)topics.push({...t,id:key+'/'+t.id,path:[source.name,...t.path],...(t.image?{image:key+'/'+t.image}:{})});for(const [name,value] of Object.entries(source.images))images[key+'/'+name]=String(value);}
        const source={name:request.slice(0,60),topics,images,hash:digest({topics,images})};const sourceId=id('source');await this.store.put('sources',sourceId,source,true);
        const seedScenarioIds=z.array(z.string()).max(30).parse(input.seedScenarioIds??[]);
        for(const key of seedScenarioIds){const scene=await this.store.get<Scenario>('scenarios',key);if(scene.projectId!==project.id)throw Error('数据场景不属于当前客户端环境');}
        return this.missions.start({...buildSelection,executionMode:executionMode(input.executionMode),projectId:project.id,sourceId,request,device:selected,seedScenarioIds,sampleIds:z.array(z.string()).max(500).parse(input.sampleIds??[]),planningBatchSize:workId?24:undefined,workId,initialEvidenceRunIds:input[internalWork]?z.array(z.string()).parse(input.evidenceRunIds??[]):undefined,autoExecute:input.completeSource===true,fullSourcePlan:input.fullSourcePlan===true||input.completeSource===true,autoData,captureNetwork,allowAccountActions:input.fullSourcePlan===true?false:input.allowAccountActions===true,maxCases:z.number().int().min(1).max(24).parse(input.maxCases??12),attachmentSourceIds:attachments.map(({key})=>key)});
      }
      case'mission.plan.execute':{
        if(input.authorizeTaskTools!==true)throw Error('请授权本任务的测试工具');
        const previous=await this.store.get<Mission>('missions',z.string().parse(input.missionId));
        if(previous.status!=='planned'||!previous.fullSourcePlan)throw Error('当前任务还没有完成全量设计');
        this.assertSelectionInput(input,await validateOwnerBuild(this.store,previous));
        const device=DeviceSchema.parse(input.device);this.assertQueueDevice(device.id);
        const project=await this.store.get<Project>('projects',previous.projectId);
        if(device.platform!==project.platform)throw Error('设备平台与原计划不一致');
        const ready=await this.call('app.preflight',{projectId:previous.projectId,deviceId:device.id});
        if(!ready.installed||ready.operable===false)throw Error(ready.reason||'目标 App 尚未就绪');
        return this.missions.executePlan(previous.id,device,{executionMode:assertExecutionMode(input.executionMode,previous.executionMode),captureNetwork:input.captureNetwork===true,autoData:input.autoData===true,allowAccountActions:input.allowAccountActions===true});
      }
      case'mission.plan.resume':{const previous=await this.store.get<Mission>('missions',z.string().parse(input.missionId));this.assertSelectionInput(input,await validateOwnerBuild(this.store,previous));assertExecutionMode(input.executionMode,previous.executionMode);return this.missions.resumePlanning(previous.id);}
      case'mission.get':return this.store.get('missions',z.string().parse(input.missionId));
      case'mission.review':return missionReview(this.store,z.string().parse(input.missionId));
      case'mission.replay':{
        if(input.authorizeTaskTools!==true)throw new Error('请授权本任务的测试工具');
        const previous=await this.store.get<Mission>('missions',z.string().parse(input.missionId));
        this.assertSelectionInput(input,await validateOwnerBuild(this.store,previous));
        const selected=DeviceSchema.parse(input.device);
        if(previous.device?.platform!==selected.platform)throw new Error('复测设备平台不一致');
        const ready=await this.call('app.preflight',{projectId:previous.projectId,deviceId:selected.id});
        if(!ready.installed||ready.operable===false)throw new Error(ready.reason||'所选设备未准备好执行目标 App');
        return this.missions.replay(previous.id,selected,{executionMode:executionMode(input.executionMode,previous.executionMode),caseIds:input.caseIds===undefined?undefined:z.array(z.string()).min(1).parse(input.caseIds),workId,allowAccountActions:input.allowAccountActions===true});
      }
      case'mission.cancel':return this.missions.cancel(z.string().parse(input.missionId));
      case'mission.resume':{
        const mission=await this.store.get<Mission>('missions',z.string().parse(input.missionId));this.assertSelectionInput(input,await validateOwnerBuild(this.store,mission));assertExecutionMode(input.executionMode,mission.executionMode);const selected=DeviceSchema.parse(input.device);
        const ready=await this.call('app.preflight',{projectId:mission.projectId,deviceId:selected.id});
        if(!ready.installed||ready.operable===false)throw new Error(ready.reason||'所选设备未准备好执行目标 App');
        return this.missions.resume(mission.id,selected);
      }
      case'campaign.start':{
        if(input.authorizeTaskTools!==true)throw new Error('请授权本次并发测试工具');
        const lanes=z.array(z.object({captureNetwork:z.boolean().optional(),kind:z.enum(['android_regression','ios_regression','harmony_regression','daily_mock']),projectId:z.string(),sourceId:z.string(),request:z.string().min(1),device:DeviceSchema.optional(),devices:z.array(DeviceSchema).optional(),suiteIds:z.array(z.string()).optional(),expectedCaseIds:z.array(z.string()).optional(),rules:z.array(RuleSchema).optional(),scenarioId:z.string().optional(),scenarioIds:z.array(z.string()).optional()})).min(1).max(4).parse(input.lanes);
        return this.campaigns.start(lanes);
      }
      case'campaign.get':return this.store.get('campaigns',z.string().parse(input.campaignId));
      case'campaign.cancel':return this.campaigns.cancel(z.string().parse(input.campaignId));
      case'queue.list':return{jobs:await this.queue.list(),attempts:await this.queue.attempts()};
      case'queue.cancel':return this.queue.cancelJob(z.string().parse(input.jobId));
      case'queue.continue':return this.queue.continue(z.string().parse(input.jobId),{...(input.device?{device:DeviceSchema.parse(input.device)}:{}),...(input.action?{action:z.enum(['retry','skip']).parse(input.action)}:{}),confirmedNoUnknownEffect:input.confirmedNoUnknownEffect===true});
      case'campaign.sources':return Promise.all((await this.store.keys('sources')).map(async sourceId=>{const source=await this.store.get<{hash:string;name:string;topics:{id:string}[]}>('sources',sourceId);return{sourceId,name:source.name,hash:source.hash,topics:source.topics.length,topicIds:source.topics.map(topic=>topic.id)};}));
      case'research.snapshot':return this.research.snapshot(scope??await this.store.get('tasks',z.string().parse(input.taskId)));
      case'research.search':{const task=scope??await this.store.get<any>('tasks',z.string().parse(input.taskId));return this.research.query(task,z.string().min(1).parse(input.query),z.string().optional().parse(input.directory),[]);}
      case'research.read':{const task=scope??await this.store.get<any>('tasks',z.string().parse(input.taskId));return this.research.read(task,z.string().parse(input.file),z.number().int().min(1).parse(input.startLine??1),z.number().int().min(1).max(200).parse(input.count??100));}
      case'research.save':{const task=scope??await this.store.get<any>('tasks',z.string().parse(input.taskId));return this.research.save(task,input.analysis);}
      case'baseline.from_flow':return baselineFromFlow(this.store,scope??await this.store.get('tasks',z.string().parse(input.taskId)),z.string().parse(input.runId),z.string().parse(input.flowId));
      case'baseline.read':return readBaseline(this.store,scope??await this.store.get('tasks',z.string().parse(input.taskId)),z.string().parse(input.baselineId),z.string().parse(input.field??''));
      case'fixture.list':return listAdFixtures(await this.store.get<Project>('projects',scope?.projectId??z.string().parse(input.projectId)));
      case'fixture.read':return readAdFixture(await this.store.get<Project>('projects',scope?.projectId??z.string().parse(input.projectId)),z.string().parse(input.fixtureId),z.enum(['view_under_player','tianma_feed','story_feed','pause_ad','end_page','comment','dynamic','search','popular','personal_space','pgc_page','story_selection','story_subcard','splash','topview','video_dm','live_tab']).parse(input.kind),z.number().int().min(0).parse(input.index));
      case'helper.info':return helperArtifact();
      case'helper.status':return helperStatus(DeviceSchema.parse(input.device));
      case'helper.install':{if(input.allowInstall!==true)throw new Error('请确认在所选手机安装 Vela 助手');const device=DeviceSchema.parse(input.device);this.assertQueueDevice(device.id);if((await this.store.list<RunRecord>('runs')).some(r=>r.device?.id===device.id&&r.status==='running'))throw new Error('请先结束该手机的测试再安装助手');if(!(await devices()).some(d=>d.id===device.id&&d.platform===device.platform&&d.status==='device'))throw new Error('所选设备未连接');return installHelper(device,this.store);}
      case'mock.parse':return parseMockJson(z.string().parse(input.text));
      case'workflow.start':{
        if(input.authorizeTaskTools!==true)throw new Error('需要授权本任务的自动测试工具');
        const project=await this.store.get<Project>('projects',z.string().parse(input.projectId));
        const sourceId=z.string().parse(input.sourceId);const source=await this.store.get<any>('sources',sourceId);
        if(input.suiteId){const suite=await this.store.get<Suite>('suites',z.string().parse(input.suiteId));if(suite.projectId!==project.id||suite.sourceHash!==source.hash)throw new Error('保存的用例与项目或来源不匹配');}
        const selected=DeviceSchema.parse(input.device);this.assertQueueDevice(selected.id);const connected=(await devices()).find(d=>d.id===selected.id&&d.platform===selected.platform&&d.status==='device');if(!connected)throw new Error('所选设备已离线或未授权，请刷新设备列表后再开始');
        return this.workflows.start({project,sourceId,suiteId:input.suiteId,scenarioIds:z.array(z.string()).parse(input.scenarioIds??[]),executionPackageId:input.executionPackageId,request:z.string().parse(input.request??''),device:connected,rules:z.array(RuleSchema).parse(input.rules??[]),generateVariants:input.generateVariants===true,captureNetwork:input.captureNetwork===true,coldStart:input.coldStart===true});
      }
      case'workflow.cancel':return this.workflows.cancel(z.string().parse(input.workflowId));
      case'workflow.get':return this.store.get('workflows',z.string().parse(input.workflowId));
      case'contracts':{
        const sections=ContractSectionsSchema.parse(input.sections);
        const catalog={placementRecipes,splashRecipeContract,planningBatch:z.toJSONSchema(PlanningBatchSchema),suite:z.toJSONSchema(SuiteSchema),scenario:z.toJSONSchema(ScenarioSchema),action:z.toJSONSchema(ActionSchema),analysis:z.toJSONSchema(AnalysisSchema),placements:placements.map(p=>({id:p.id,name:p.name,kind:p.kind,platforms:p.platforms,data:p.data,dataPlatforms:p.dataPlatforms,dataScope:p.dataScope})),capabilities:{planningWithoutDevice:true,codeAccess:'task-bound readonly repository',automaticBaseline:'complete HTTP GET JSON or enumerated placement unary gRPC with a pinned descriptor and observed request selectors',automaticGrpcBaseline:true,viewAdExposure:'sourceContentItem View-to-wise exact positive event counts with runtime ad identity; cmUnderPlayer is separate',adFixtures:'Read placementRecipes and splashRecipeContract for Android-only guarded data scopes; data construction is not device/business acceptance',visual:'single current screenshot against an explicit requirement; no timing, audio, or unseen history proof',matching:'host/path/method and typed unary gRPC request identity',unsupportedChecks:'continuous duration, audio, pixel parity without reference, encrypted adExtra contents without a company decoder'}};
        return sections?Object.fromEntries(sections.map(section=>[section,catalog[section]])):catalog;
      }
      case'state':{
        if(scope?.kind==='run'){
          if(!scope.suiteId)throw new Error('执行任务没有固定用例集');
          const scenarioIds=[...new Set<string>(scope.scenarioIds??[])],runIds=[...new Set<string>([...(scope.ownedRunIds??[]),...(scope.evidenceRunIds??[])])];
          const [project,suite,scenarios,runs]=await Promise.all([
            this.store.get<Project>('projects',scope.projectId),this.store.get<Suite>('suites',scope.suiteId),
            Promise.all(scenarioIds.map(key=>this.store.get<Scenario>('scenarios',key))),
            Promise.all(runIds.map(key=>this.store.get<RunRecord>('runs',key))),
          ]);
          if(suite.projectId!==project.id||scenarios.some(scene=>scene.projectId!==project.id))throw new Error('任务用例或场景与项目不一致');
          return{
            missions:[],analyses:[],baselines:[],
            projects:[{id:project.id,name:project.name,appId:project.appId,platform:project.platform,allowedAppIds:project.allowedAppIds}],
            suites:[suite],
            scenarios:scenarios.map(scene=>({id:scene.id,projectId:scene.projectId,name:scene.name,hash:scene.hash,caseIds:scene.caseIds,ruleCount:scene.rules.length})),
            runs:runs.map(run=>({id:run.id,projectId:run.projectId,suiteId:run.suiteId,caseId:run.caseId,status:run.status,verdict:run.verdict,error:run.error})),
            tasks:[{id:scope.id,kind:scope.kind,status:scope.status,projectId:scope.projectId,suiteId:scope.suiteId,scenarioIds,ownedRunIds:scope.ownedRunIds??[],device:scope.device,captureNetwork:scope.captureNetwork,allowAccountActions:scope.allowAccountActions,analysisId:scope.analysisId,sourceId:scope.sourceId}],
            network:null,
          };
        }
        return scope?this.taskState(scope):this.state(input.compact===true);
      }
      case'replay.list':return (await this.store.list<any>('verified-replays')).filter(r=>r.projectId===input.projectId);
      case'replay.record':return recordReplay(this.store,z.string().parse(input.runId));
      case'replay.run':{
        const device=DeviceSchema.parse(input.device);this.assertQueueDevice(device.id);if(input.authorizeTaskTools!==true)throw Error('请明确启动本次回放');
        const key=z.string().parse(input.id),replay=await this.store.get<any>('verified-replays',key),project=await this.store.get<Project>('projects',replay.projectId);
        const candidateSelection=scope||workId||input.buildId!==undefined||input.buildBinding!==undefined?await this.selectedBuild(project,input,scope,workId):undefined;
        const onStart=scope?async(run:RunRecord)=>{await this.retainFailedSession({runId:run.id},scope.id);const task=await this.store.get<any>('tasks',scope.id);if(task.status!=='running')throw Error('执行者已结束');}:undefined;
        try{return await runReplay(this.store,this.sessions,key,device,input.allowAccountActions===true,onStart,{executionMode:input.executionMode===undefined?undefined:executionMode(input.executionMode),candidateSelection});}catch(error){await this.retainFailedSession(error,scope?.id);throw error;}
      }
      case'reference.list':return {references:await this.store.list('references'),approvals:await this.store.list('reference-approvals'),comparisons:await this.store.list('comparisons'),reviews:await this.store.list('comparison-reviews')};
      case'reference.propose':return proposeReference(this.store,input);
      case'reference.approve':return approveReference(this.store,z.string().parse(input.id));
      case'reference.review':return reviewComparisonFrame(this.store,z.string().parse(input.comparisonId),z.string().parse(input.caseId));
      case'reference.compare':return compareVersion(this.store,input);
      case'draft.read':return readDraft(this.store,z.string().parse(input.projectId),z.enum(['goal','mock']).parse(input.kind),z.string().optional().parse(input.ownerId),z.string().optional().parse(input.documentId));
      case'draft.save':return saveDraft(this.store,input);
      case'bilibili.workspace':return ensureBilibiliWorkspace(this.store);
      case'bilibili.configure':return configureBilibili(this.store,input);
      case'scenario.read':{const scene=await this.store.get<Scenario>('scenarios',z.string().parse(input.id));validateScenario(scene);if(scene.projectId!==input.projectId)throw Error('场景不属于当前工作');return{id:scene.id,name:scene.name,hash:scene.hash};}
      case'sample.import':return importSample(this.store,input);
      case'sample.prepare_feed':return prepareFeedSample(this.store,input);
      case'sample.list':return listSamples(this.store,z.string().parse(input.projectId));
      case'sample.read':{const sample=await this.store.get<any>('samples',z.string().parse(input.id));return scope?sampleExcerpt(sample,z.string().parse(input.field??''),z.number().int().min(0).parse(input.offset??0),z.number().int().min(1).max(50).parse(input.limit??10)):sample;}
      case'seed.read':{
        const scene=await this.store.get<Scenario>('scenarios',z.string().parse(input.id));validateScenario(scene);
        if(!input.ruleId)return{id:scene.id,name:scene.name,rules:scene.rules.map(r=>({id:r.id,endpoint:r.host+r.path,protocol:r.protocol,mode:r.mode,bodyKeys:r.body&&typeof r.body==='object'?Object.keys(r.body):[]}))};
        const rule=scene.rules.find(r=>r.id===input.ruleId);if(!rule)throw Error('输入规则不存在');return sampleExcerpt({id:scene.id,hash:scene.hash,body:rule.body},z.string().parse(input.field??''),z.number().int().min(0).parse(input.offset??0),z.number().int().min(1).max(50).parse(input.limit??10));
      }
      case'scenario.seed':{
        const v=z.object({projectId:z.string(),seedScenarioIds:z.array(z.string()).min(1).max(30),name:z.string().min(1),changes:z.array(z.object({ruleId:z.string(),patches:z.array(PatchSchema)})).default([]),caseIds:z.array(z.string()).min(1)}).parse(input);
        const seeds=await Promise.all(v.seedScenarioIds.map(k=>this.store.get<Scenario>('scenarios',k)));for(const s of seeds){validateScenario(s);if(s.projectId!==v.projectId)throw Error('输入场景不属于当前环境');}
        const scene=createScenario(v.projectId,v.name,seeds.flatMap(s=>s.rules),v.changes,v.caseIds);scene.notes=JSON.stringify({source:'supplied-scenes',seedIds:v.seedScenarioIds,seedHashes:seeds.map(s=>s.hash)});await this.store.put('scenarios',scene.id,scene,true);
        if(scope){const task=await this.store.get<any>('tasks',scope.id);task.ownedScenarioIds=[...(task.ownedScenarioIds??[]),scene.id];await this.store.put('tasks',task.id,task);}return scene;
      }
      case'scenario.sample':{
        const v=z.object({projectId:z.string(),sampleId:z.string(),sampleField:z.string().default(''),runId:z.string(),flowId:z.string(),name:z.string().min(1),fieldBasis:z.string().min(1),caseIds:z.array(z.string()).min(1),queryKeys:z.array(z.string()),requestFields:z.record(z.string(),z.unknown()).default({}),patches:z.array(PatchSchema).default([])}).parse(input);
        const project=await this.store.get<Project>('projects',v.projectId),sample=await this.store.get<any>('samples',v.sampleId),run=await this.store.get<RunRecord>('runs',v.runId);
        if(sample.projectId!==project.id||run.projectId!==project.id)throw Error('数据与接口不属于当前工作');
        const flow=(await readTraffic(this.store,v.runId)).find(f=>f.id===v.flowId);if(!flow)throw Error('对应请求不存在');
        const selected=getField(sample.body,v.sampleField);if(!selected.exists)throw Error('样本没有指定的数据字段');
        const body=patchValue(selected.value,v.patches),edited=capturedMock(project.id,run.id,flow,v.name,stringifyExactJSON(body),v.queryKeys,{schemaHash:project.schemaSnapshot?.hash??(project.schemaPath?bytesHash(await readFile(project.schemaPath)):undefined),requestFields:v.requestFields});
        const scene=createScenario(project.id,v.name,edited.rules,[],v.caseIds);scene.notes=JSON.stringify({...JSON.parse(edited.notes),sampleId:sample.id,sampleHash:sample.hash,sampleField:v.sampleField,fieldBasis:v.fieldBasis});
        await this.store.put('scenarios',scene.id,scene,true);if(scope){const task=await this.store.get<any>('tasks',scope.id);task.ownedScenarioIds=[...(task.ownedScenarioIds??[]),scene.id];await this.store.put('tasks',task.id,task);}return scene;
      }
      case'library.list':return (await this.store.list<any>('scene-assets')).filter(a=>!input.projectId||a.projectId===input.projectId).sort((a,b)=>b.createdAt.localeCompare(a.createdAt));
      case'library.save':return saveSceneAsset(this.store,input);
      case'library.read':return sceneAsset(this.store,z.string().parse(input.id));
      case'library.export':return libraryBundle(this.store,z.array(z.string()).min(1).parse(input.ids));
      case'library.import':return importLibraryBundle(this.store,z.string().parse(input.projectId),input.bundle);
      case'library.from_mission':{
        const m=await this.store.get<Mission>('missions',z.string().parse(input.missionId));
        if(!m.executionSuiteId||!m.scenarioIds.length||['running','waiting_device'].includes(m.status))throw Error('任务尚无完整的可保存数据与用例');
        return saveSceneAsset(this.store,{projectId:m.projectId,name:z.string().min(1).parse(input.name),description:m.request,scenarioIds:m.scenarioIds,suiteId:m.executionSuiteId,sourceId:m.sourceId,source:{kind:'generated',reference:m.id}});
      }
      case'library.execute':{
        const asset=await sceneAsset(this.store,z.string().parse(input.id));if(!asset.suiteId||!asset.sourceId)throw Error('场景还没有固定用例，请先完成场景验收设计');
        const project=await this.store.get<Project>('projects',asset.projectId);
        if(input.devices){const suite=await this.store.get<Suite>('suites',asset.suiteId);return this.campaigns.start([{kind:project.platform==='android'?'android_regression':project.platform==='ios'?'ios_regression':'harmony_regression',projectId:project.id,sourceId:asset.sourceId,request:asset.description||asset.name,suiteIds:[asset.suiteId],scenarioIds:asset.scenarioIds,expectedCaseIds:suite.cases.map(c=>c.id),devices:z.array(DeviceSchema).min(1).parse(input.devices),captureNetwork:true}]);}
        return this.call('workflow.start',{projectId:project.id,sourceId:asset.sourceId,suiteId:asset.suiteId,scenarioIds:asset.scenarioIds,captureNetwork:true,device:input.device,request:input.request??asset.description,authorizeTaskTools:input.authorizeTaskTools});
      }
      case'devices':{const found=await devices();return scope?found.filter(d=>d.id===scope.device?.id&&d.platform===scope.device?.platform):found;}
      case'app.preflight':{
        const project=await this.store.get<Project>('projects',z.string().parse(input.projectId));
        const deviceId=z.string().parse(input.deviceId);
        const selected=(await devices()).find(d=>d.id===deviceId&&d.platform===project.platform&&d.status==='device');
        if(!selected)return{connected:false,installed:false,reason:'设备已离线或平台与 App 不一致'};
        if(selected.platform==='ios'&&selected.kind==='simulator'){
          const installed=await iosSimulatorAppInstalled(selected.id,project.appId);
          return{connected:true,installed,reason:installed?'':'目标 iOS App 尚未安装在所选模拟器'};
        }
        if(selected.platform==='harmony'){
          const driver=driverFor(selected);
          try{
            const identity=await driver.appIdentity?.(project.appId);
            if(!identity)return{connected:true,installed:false,reason:'鸿蒙驱动无法核对目标应用身份'};
            await driver.runtimeContext?.(project.appId);
            return{connected:true,installed:true,operable:true,identity};
          }catch(error){return{connected:true,installed:false,operable:false,reason:error instanceof Error?error.message:String(error)};}
          finally{await driver.close?.();}
        }
        if(selected.platform!=='android')return{connected:true,installed:false,reason:'当前无法核对 iOS 真机 App 安装状态'};
        if(!/^[a-zA-Z0-9_.]+$/.test(project.appId))throw new Error('Android 包名无效');
        const adb=await adbPath();
        const user=(await runCommand(adb,['-s',selected.id,'shell','am','get-current-user'])).toString().trim();
        if(!/^\d+$/.test(user))throw new Error('无法确认 Android 当前用户');
        const packages=(await runCommand(adb,['-s',selected.id,'shell','cmd','package','list','packages','--user',user,project.appId])).toString().trim();
        const installed=packages.split('\n').some(line=>line.trim()===`package:${project.appId}`);
        try{const screen=androidScreenState((await runCommand(adb,['-s',selected.id,'shell','dumpsys','window','policy'],5000)).toString());return{connected:true,installed,operable:installed&&!screen.locked,reason:screen.locked?'手机已锁屏，请先解锁':installed?'':'目标 App 尚未安装在所选设备'};}catch(error){return{connected:true,installed,operable:false,reason:error instanceof Error?error.message:String(error)};}
      }
      case'host.prepare':{
        const p=await this.store.get<Project>('projects',z.string().parse(input.projectId));
        const kind=z.enum(['analyze','discover','plan','run','variants']).parse(input.kind);
        const mode=executionMode(input.executionMode);
        let selected:BuildSelection;
        if(input.missionId){
          const mission=await this.store.get<Mission>('missions',z.string().parse(input.missionId));
          if(mission.projectId!==p.id||workId&&mission.workId!==workId)throw Error('Task App build mission/project/work mismatch');
          selected=await validateOwnerBuild(this.store,mission);this.assertSelectionInput(input,selected);
        }else selected=await this.selectedBuild(p,input,scope,workId);
        const task={...selected,id:id('task'),executionMode:mode,...(mode==='external'?{externalOwnerId:this.host.external.ownerId}:{}),ownerPid:process.pid,projectId:p.id,target:{appId:p.appId,platform:p.platform},kind,workId,sampleIds:z.array(z.string()).parse(input.sampleIds??[]),seedScenarioIds:z.array(z.string()).parse(input.seedScenarioIds??[]),repositoryPath:p.repositoryPath,businessProfile:p.businessProfile,missionId:input.missionId,queueJobId:input[internalQueueJob]===true?input.queueJobId:undefined,analysisId:input.analysisId,analysis:input.analysisId?await this.store.get('analyses',z.string().parse(input.analysisId)):undefined,evidenceRunIds:z.array(z.string()).parse(input.evidenceRunIds??[]),maxCases:input.maxCases,planningSourceIds:input[internalPlanningScope]===true&&kind==='plan'?input.planningSourceIds:undefined,planningContext:input[internalPlanningScope]===true&&kind==='plan'?input.planningContext:undefined,allowAccountActions:input.allowAccountActions===true,createdAt:new Date().toISOString(),status:'pending',captureNetwork:input.captureNetwork===true,configureDeviceProxy:input.configureDeviceProxy===true,sourceId:input.sourceId??null,suiteId:input.suiteId??null,request:String(input.request??''),scenarioIds:z.array(z.string()).parse(input.scenarioIds??[]),coldStart:input.coldStart===true,startupPolicy:input.startupPolicy==='case'?'case':undefined,rules:input.rules?z.array(RuleSchema).parse(input.rules):[],device:input.device?DeviceSchema.parse(input.device):null};
        if(p.platform!=='android'&&(task.captureNetwork||task.configureDeviceProxy||task.scenarioIds.length))throw new Error(`${p.platform} 当前仅支持无网络采集的界面任务`);
        for(const sceneId of task.scenarioIds){const scene=await this.store.get<Scenario>('scenarios',sceneId);if(scene.projectId!==p.id)throw new Error('场景不属于当前项目');if(!task.captureNetwork||!task.configureDeviceProxy)throw new Error('Mock 任务需要开启抓包与临时代理');}
        if(task.sourceId)await this.store.get('sources',task.sourceId);
        for(const sampleId of task.sampleIds)if((await this.store.get<any>('samples',sampleId)).projectId!==p.id)throw Error('样本不属于当前项目');
        if(task.analysisId&&(task.analysis as any).projectId!==p.id)throw new Error('分析不属于当前项目');
        for(const runId of task.evidenceRunIds){const run=await this.store.get<RunRecord>('runs',runId);if(run.projectId!==p.id||run.status==='running')throw new Error('探索证据尚未结束或不属于当前项目');}
        if(task.suiteId){const suite=await this.store.get<Suite>('suites',task.suiteId);if(suite.projectId!==p.id)throw new Error('用例不属于当前项目');if(kind==='run'&&!task.captureNetwork&&suiteNeedsNetworkEvidence(suite))throw new Error('用例需要网络证据，当前任务没有抓包；不能以空流量判定通过');for(const sceneId of task.scenarioIds){const scene=await this.store.get<Scenario>('scenarios',sceneId);if(!scene.caseIds.length||scene.caseIds.some(id=>!suite.cases.some(c=>c.id===id)))throw new Error('场景缺少当前计划的有效用例绑定');}}
        let executionPackageId:string|undefined;
        if(kind==='run'&&task.suiteId&&task.sourceId){
          const suite=await this.store.get<Suite>('suites',task.suiteId),scenes=await Promise.all(task.scenarioIds.map(k=>this.store.get<Scenario>('scenarios',k)));
          const pkg=input.executionPackageId?await verifyExecution(this.store,z.string().parse(input.executionPackageId),p):await freezeExecution(this.store,p,task.sourceId,suite,scenes,task.captureNetwork,task.allowAccountActions);
          if(pkg.suite.id!==task.suiteId||pkg.sourceId!==task.sourceId||digest(pkg.scenarios.map(s=>s.id).sort())!==digest([...task.scenarioIds].sort())||pkg.captureNetwork!==task.captureNetwork||pkg.allowAccountActions!==task.allowAccountActions)throw Error('执行任务与冻结包不一致');
          executionPackageId=pkg.id;
        }
        const seeds=await Promise.all(task.seedScenarioIds.map(k=>this.store.get<Scenario>('scenarios',k)));for(const scene of seeds){validateScenario(scene);if(scene.projectId!==p.id)throw Error('输入场景不属于当前项目');}
        const frozenTask={...task,seedInputs:seeds.map(s=>({id:s.id,name:s.name,hash:s.hash,rules:s.rules.map(r=>({id:r.id,endpoint:r.host+r.path,protocol:r.protocol,mode:r.mode}))})),...(executionPackageId?{executionPackageId}:{})};
        await freezeBuildSelection(this.store,task.id,selected);
        await this.store.put('tasks',task.id,frozenTask,true);
        if(mode==='external')try{this.host.external.register(task.id);}catch(error){await this.store.put('tasks',task.id,{...frozenTask,status:'blocked',summary:'External execution stopped before registration',endedAt:new Date().toISOString()});throw error;}
        return{...frozenTask,prompt:`请使用 Vela 执行任务 ${task.id}（项目：${p.name}）。先读取任务与原始来源，保留固定预期，按设备证据验收。`};
      }
      case'host.start':{
        if(input.authorizeTaskTools!==true)throw new Error('启动前需要同意本任务范围内的 Vela 工具调用');
        const taskId=z.string().parse(input.taskId),task=await this.store.get<any>('tasks',taskId);
        await taskBuildSelection(this.store,task);
        if(task.executionMode==='external'&&(task.status!=='pending'||task.externalClaim))throw Error('Cannot start a claimed or terminal external task');
        if(task.executionPackageId){const project=await this.store.get<Project>('projects',z.string().parse(task.projectId));await verifyTaskExecution(this.store,task,project);}
        if(task.executionMode==='external')return this.host.external.authorize(taskId);
        task.toolsAuthorizedAt=new Date().toISOString();await this.store.put('tasks',taskId,task);return this.host.start(taskId);
      }
      case'host.claim':return this.host.external.claim(z.string().parse(input.taskId),input.executor);
      case'host.cancel':await this.host.cancel(z.string().parse(input.taskId));return{cancelRequested:true};
      case'host.complete':{
        const task=await this.store.get<any>('tasks',z.string().parse(input.taskId));
        if(!['running','pending'].includes(task.status))throw new Error('任务已经结束');
        const selected=await taskBuildSelection(this.store,task);
        if(input.outcome==='blocked'){task.status='blocked';task.summary=z.string().min(1).parse(input.summary);task.endedAt=new Date().toISOString();if(task.executionMode!=='external')await this.store.put('tasks',task.id,task);return task;}
        const suiteIds=z.array(z.string()).parse(input.suiteIds??[]),scenarioIds=z.array(z.string()).parse(input.scenarioIds??[]),runIds=z.array(z.string()).parse(input.runIds??[]);
        const suites=await Promise.all(suiteIds.map(id=>this.store.get<Suite>('suites',id)));
        if(task.planningSourceIds&&suiteIds.some(key=>!task.ownedSuiteIds?.includes(key)))throw Error('全量规划只能提交本批次保存的计划');
        const scenarios=await Promise.all(scenarioIds.map(id=>this.store.get<Scenario>('scenarios',id)));
        const runs=await Promise.all(runIds.map(id=>this.store.get<RunRecord>('runs',id)));
        if([...suites,...scenarios,...runs].some(v=>v.projectId!==task.projectId))throw new Error('结果引用了其他项目');
        if(task.kind==='analyze'){const analysis=await this.store.get<any>('analyses',z.string().parse(input.analysisId));if(analysis.taskId!==task.id||analysis.sourceId!==task.sourceId)throw new Error('分析不属于本任务');task.analysisId=analysis.id;}
        if(task.kind==='discover'){
          if(!runIds.length||(task.ownedRunIds??[]).some((key:string)=>!runIds.includes(key))||runs.some(r=>!(task.ownedRunIds??[]).includes(r.id)||r.status==='running'))throw new Error('探索会话尚未全部结束');
          for(const run of runs){let contract:any;try{contract=await this.store.get(`runs/${run.id}`,'contract');}catch(error:any){if(error.code!=='ENOENT'||selected.buildBinding||run.results.length)throw error;}await assertRunBuild(this.store,selected,run,contract??{},!run.results.length);}
        }
        if(task.kind==='plan'){
          const source=await this.store.get<any>('sources',task.sourceId);
          if(!suites.length||suites.some(s=>s.sourceHash!==source.hash))throw new Error('缺少与原始要求绑定的用例');
        }
        if(task.kind==='variants'&&(!scenarios.length||scenarioIds.some(key=>!(task.ownedScenarioIds??[]).includes(key))))throw new Error('没有保存属于本任务的独立 Mock 场景');
        let verifiedVerdict=runs.length?aggregate(runs):'inconclusive' as const;
        if(task.kind==='run'){
          if((task.ownedRunIds??[]).some((key:string)=>!runIds.includes(key)))throw new Error('不得遗漏本任务已有运行结果，包括失败或重试记录');
          const suite=await this.store.get<Suite>('suites',task.suiteId);
          if(!runs.length||runs.some(r=>r.suiteId!==suite.id||r.device.id!==task.device.id||r.status==='running'))throw new Error('运行没有完成或设备/用例不匹配');
          for(const sceneId of task.scenarioIds??[]){const scene=await this.store.get<Scenario>('scenarios',sceneId);if(!scene.caseIds.length||scene.caseIds.some(id=>!suite.cases.some(c=>c.id===id)))throw new Error('场景缺少有效用例绑定');for(const caseId of scene.caseIds)if(!runs.some(r=>r.results.some(result=>result.caseId===caseId&&result.scenarioId===sceneId)))throw new Error('仍有 Mock 场景未执行');}
          if(suite.cases.some(c=>!runs.some(r=>r.results.some(result=>result.caseId===c.id))))throw new Error('仍有用例没有执行结果');
          const project=await this.store.get<Project>('projects',task.projectId);
          const pkg=task.executionPackageId?await verifyTaskExecution(this.store,task,project):undefined;
          const scenes=pkg?.scenarios??await Promise.all((task.scenarioIds??[]).map((key:string)=>this.store.get<Scenario>('scenarios',key)));
          if(scenarioIds.length&&digest([...scenarioIds].sort())!==digest(scenes.map(scene=>scene.id).sort()))throw Error('完成结果不能更改冻结 Mock 场景');
          verifiedVerdict=await completedTaskVerdict(this.store,task,pkg?.suite??suite,scenes,runs);
        }
        task.status='completed';task.endedAt=new Date().toISOString();task.suiteIds=suiteIds;if(task.kind!=='run')task.scenarioIds=scenarioIds;task.runIds=runIds;task.summary=z.string().parse(input.summary);
        task.verdict=verifiedVerdict;if(task.executionMode!=='external')await this.store.put('tasks',task.id,task);return task;
      }
      case'run.image':return{data:(await readFile(this.store.file(input.path))).toString('base64')};
      case'source.image':{const source=await this.store.get<{images:Record<string,string>}>('sources',z.string().parse(input.sourceId));const data=source.images[z.string().parse(input.image)];if(!data)throw Error('Unknown source image');return{data};}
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
        if(input.ids){const ids=z.array(z.string()).min(1).max(120).parse(input.ids);if(ids.some(id=>!source.topics.some((t:any)=>t.id===id)))throw Error('所选来源条目不存在');return{name:source.name,hash:source.hash,total:source.topics.length,topics:source.topics.filter((t:any)=>ids.includes(t.id)),images:Object.keys(source.images),selected:true,nextOffset:null};}
        return{name:source.name,hash:source.hash,total:source.topics.length,topics:source.topics.slice(offset,offset+limit),images:Object.keys(source.images),nextOffset:offset+limit<source.topics.length?offset+limit:null};
      }
      case'suite.plan':{
        const p=await this.store.get<Project>('projects',z.string().parse(input.projectId));const source=await this.store.get<any>('sources',z.string().parse(input.sourceId));
        const suite=await this.model.plan(p,source);await this.store.put('suites',suite.id,suite,true);return suite;
      }
      case'suite.import':{
        if(scope?.workId&&scope.kind==='plan'&&Array.isArray(input.suite?.cases)){const project=await this.store.get<Project>('projects',scope.projectId);if(input.suite.cases.some((c:any)=>c.platform!==project.platform))throw Error('每个新用例必须声明当前目标平台：'+project.platform+'；其他平台独有要求在覆盖表说明不适用');}
        if(scope?.kind==='plan'&&scope.startupPolicy==='case'&&Array.isArray(input.suite?.cases)&&input.suite.cases.some((c:any)=>!c.execution))throw Error('新计划需要为每条用例声明启动策略与来源依据');
        const source=await this.store.get<any>('sources',z.string().parse(input.sourceId));
        if(scope?.planningSourceIds){
          const batch=validatePlanningBatch(source,scope.planningSourceIds,input.suite,scope.projectId);
          if(scope.analysisId)validateRequirementCoverage(batch,await this.store.get<any>('analyses',scope.analysisId),scope.planningSourceIds);
          if(batch.cases.length>(scope.maxCases??24))throw Error('规划批次超出用例预算，请明确保留未决来源');
          await this.store.put('suites',batch.id,batch,true);
          const task=await this.store.get<any>('tasks',scope.id);task.ownedSuiteIds=[...(task.ownedSuiteIds??[]),batch.id];await this.store.put('tasks',task.id,task);return batch;
        }
        const suite=SuiteSchema.parse(input.suite);if(scope?.missionId&&suite.coverage.some(c=>!c.disposition||(c.disposition==='covered'&&!c.caseIds.length)))throw new Error('来源覆盖需明确区分已覆盖、不适用和本轮未覆盖');if(scope?.missionId&&suite.cases.some(c=>!c.design||c.checks.some(ch=>!ch.sourceIds.length)))throw new Error('智能测试用例需要测试设计和逐项验收来源');if(scope?.missionId&&suite.cases.length>(scope.maxCases??12))throw new Error('测试设计超出本任务的用例预算');await this.store.get('projects',suite.projectId);
        if(scope?.kind==='plan'&&scope.analysisId)validateRequirementCoverage(suite,await this.store.get<any>('analyses',scope.analysisId));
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
      case'scenario.splash':{
        const project=await this.store.get<Project>('projects',z.string().parse(input.projectId)),placementId=z.enum(['splash','topview']).parse(input.placementId);
        const list=await this.store.get<any>('baselines',z.string().parse(input.listBaselineId)),show=await this.store.get<any>('baselines',z.string().parse(input.showBaselineId));
        const listQuery=z.record(z.string(),z.string()).parse(input.listQuery),showQuery=z.record(z.string(),z.string()).parse(input.showQuery);
        if(list.runId!==show.runId)throw Error('开屏双接口基准必须来自同一探索运行');
        for(const [baseline,selectors] of [[list,listQuery],[show,showQuery]] as const){
          if(baseline.projectId!==project.id||scope&&baseline.taskId!==scope.id)throw Error('开屏基准不属于本任务和项目');
          const flow=await verifyBaselineEvidence(this.store,baseline);
          const query=new URL(flow.url).searchParams;if(Object.entries(selectors).some(([key,value])=>query.getAll(key).length!==1||query.get(key)!==value))throw Error('开屏筛选条件不是实测请求值');
        }
        if(Boolean(input.fixtureId)===Boolean(input.fixtureItem))throw Error('请选择一份素材或一份有依据的新数据');
        const catalog=input.fixtureId?await readAdFixture(project,z.string().parse(input.fixtureId),placementId,z.number().int().min(0).parse(input.fixtureIndex)):null;
        const scene=createSplashScenario({projectId:project.id,platform:project.platform,placementId,name:z.string().min(1).parse(input.name),listBaseline:list.rule,showBaseline:show.rule,listQuery,showQuery,fixtureItem:catalog?.item??input.fixtureItem,fixtureSource:catalog?`${catalog.source}#sha256=${catalog.sha256}`:z.string().min(1).parse(input.fixtureSource),fieldBasis:z.string().min(1).parse(input.fieldBasis),caseIds:z.array(z.string()).min(1).parse(input.caseIds),testOrderId:z.string().parse(input.testOrderId),window:z.object({start:z.number().int(),end:z.number().int()}).parse(input.window),variantPatches:z.array(PatchSchema).parse(input.variantPatches??[])});
        if(scope?.suiteId){const suite=await this.store.get<Suite>('suites',scope.suiteId);if(scene.caseIds.some(key=>!suite.cases.some(c=>c.id===key&&c.placementId===placementId)))throw Error('开屏数据必须绑定同一广告位用例');}
        await this.store.put('scenarios',scene.id,scene,true);if(scope){const task=await this.store.get<any>('tasks',scope.id);task.ownedScenarioIds=[...(task.ownedScenarioIds??[]),scene.id];await this.store.put('tasks',task.id,task);}return scene;
      }
      case'scenario.placement':{
        const project=await this.store.get<Project>('projects',z.string().parse(input.projectId));
        const baseline=await this.store.get<any>('baselines',z.string().parse(input.baselineId));
        if(baseline.projectId!==project.id||scope&&baseline.taskId!==scope.id)throw Error('广告位基准不属于本任务和项目');
        const placementId=z.enum(Object.keys(placementRecipes) as [RecipePlacement,...RecipePlacement[]]).parse(input.placementId);
        const flow=await verifyBaselineEvidence(this.store,baseline);
        const queryFields=z.record(z.string(),z.string()).parse(input.queryFields??{}),query=new URL(flow.url).searchParams;
        if(Object.entries(queryFields).some(([key,value])=>query.getAll(key).length!==1||query.get(key)!==value))throw Error('场景筛选条件不是实测请求的值');
        if(Boolean(input.fixtureId)===Boolean(input.fixtureItem))throw Error('请选择一份目录素材或一份有源码依据的新数据');
        const catalog=input.fixtureId?await readAdFixture(project,z.string().parse(input.fixtureId),placementId,z.number().int().min(0).parse(input.fixtureIndex)):null;
        const scenario=createPlacementScenario({placementId,platform:project.platform,projectId:project.id,name:z.string().min(1).parse(input.name),baseline:baseline.rule,fixtureItem:catalog?.item??input.fixtureItem,fixtureSource:catalog?`${catalog.source}#sha256=${catalog.sha256}`:z.string().min(1).parse(input.fixtureSource),fieldBasis:z.string().min(1).parse(input.fieldBasis),caseIds:z.array(z.string()).min(1).parse(input.caseIds),slotIndex:input.slotIndex,moduleIndex:input.moduleIndex,queryFields,variantPatches:z.array(PatchSchema).parse(input.variantPatches??[]),jsonPatches:z.array(PatchSchema).parse(input.jsonPatches??[])});
        if(scope?.suiteId){const suite=await this.store.get<Suite>('suites',scope.suiteId);if(scenario.caseIds.some(key=>!suite.cases.some(c=>c.id===key&&c.placementId===placementId)))throw Error('场景必须绑定同一广告位的计划用例');}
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
          const changes=variant.changes.map(c=>({ruleId:c.ruleId,patches:c.patches.map(p=>({...p,...(p.op==='remove'?{}:{value:parseExactJSON(p.valueJson,false)})}))}));
          const scene=createScenario(p.id,variant.name,rules,changes);
          scene.notes=JSON.stringify({reason:variant.reason,expectedBehavior:variant.expectedBehavior,unresolved:variant.unresolved,status:'requires-case-binding'});
          await this.store.put('scenarios',scene.id,scene,true);scenes.push(scene);
        }
        return scenes;
      }
      case'run.start':{
        const project=await this.store.get<Project>('projects',z.string().parse(input.projectId));
        const suite=await this.store.get<Suite>('suites',z.string().parse(input.suiteId));
        const device=DeviceSchema.parse(input.device);this.assertQueueDevice(device.id,scope?.queueJobId);
        const scenarios=await Promise.all(z.array(z.string()).parse(input.scenarioIds??[]).map(key=>this.store.get<Scenario>('scenarios',key)));
        return this.engine.start(project,suite,device,scenarios,{configureDeviceProxy:input.configureDeviceProxy===true,captureNetwork:input.captureNetwork===true});
      }
      case'run.cancel':{
        const runId=z.string().parse(input.runId);
        return this.sessions.has(runId)?this.sessions.cancel(runId):this.engine.cancel(runId);
      }
      case'run.summary':return compactReport(this.store,z.string().parse(input.runId));
      case'run.traffic.page':return trafficPage(this.store,z.string().parse(input.runId),z.number().int().min(0).parse(input.offset??0),z.number().int().min(1).max(50).parse(input.limit??25));
      case'run.ad-exposure':return adExposurePage(this.store,z.string().parse(input.runId),z.number().int().min(0).parse(input.offset??0),z.number().int().min(1).max(50).parse(input.limit??25));
      case'run.feed-ad-exposure':return feedAdExposurePage(this.store,z.string().parse(input.runId),z.number().int().min(0).parse(input.offset??0),z.number().int().min(1).max(50).parse(input.limit??25));
      case'run.get':return{run:await this.store.get('runs',z.string().parse(input.runId)),events:await this.store.events(input.runId)};
      case'debug.library':{
        const projectId=z.string().parse(input.projectId);
        return{scenarios:(await this.store.list<Scenario>('scenarios')).filter(s=>s.projectId===projectId).map(s=>({id:s.id,name:s.name,hash:s.hash,createdAt:s.createdAt})).sort((a,b)=>b.createdAt.localeCompare(a.createdAt)),runs:(await this.store.list<RunRecord>('runs')).filter(r=>r.projectId===projectId&&r.suiteId==='debug-session').sort((a,b)=>b.startedAt.localeCompare(a.startedAt))};
      }
      case'debug.state':return this.sessions.debugSessions(z.string().parse(input.projectId));
      case'debug.start':{
        const project=await this.store.get<Project>('projects',z.string().parse(input.projectId)),device=DeviceSchema.parse(input.device);
        if(device.platform!=='android'||input.configureDeviceProxy!==true)throw Error('实时抓包需要 Android 设备和本次代理配置授权');
        const selected=await this.selectedBuild(project,input,scope,workId);
        const ready=await this.call('app.preflight',{projectId:project.id,deviceId:device.id});if(!ready.installed||ready.operable===false)throw Error(ready.reason||'设备尚未就绪');
        this.assertQueueDevice(device.id);
        let result;try{result=await this.sessions.create(project,device,[],undefined,{configureDeviceProxy:true},false,true,{...selected,executionMode:executionMode(input.executionMode)});}catch(error){await this.retainFailedSession(error,scope?.id);throw error;}
        if(scope){await this.retainFailedSession({runId:result.run.id},scope.id);const task=await this.store.get<any>('tasks',scope.id);if(task.status!=='running')await this.sessions.cancel(result.run.id,'执行者已结束');}return result;
      }
      case'debug.traffic':{
        const runId=z.string().parse(input.runId),contract=await this.store.get<any>(`runs/${runId}`,'contract');if(!contract.debug)throw Error('不是实时调试会话');
        const flows=await readTraffic(this.store,runId),run=await this.store.get<RunRecord>('runs',runId);
        const active=this.sessions.debugSessions(run.projectId).find(s=>s.run.id===runId);
        const query=z.string().max(500).parse(input.query??'').toLowerCase(),limit=z.number().int().min(1).max(10000).parse(input.limit??150);const matching=flows.filter(f=>(f.method+' '+f.url).toLowerCase().includes(query));
        return{run,total:flows.length,matched:matching.length,interceptionFailures:await readInterceptionFailures(this.store,runId),scenario:active?.scenario,hits:flows.filter(f=>f.scenarioId===active?.scenario?.id&&f.ruleId&&f.complete&&!f.error).length,requests:matching.slice(-limit).reverse().map(f=>({id:f.id,url:f.url,protocol:f.protocol,streamState:f.streamState,method:f.method,status:f.status,scenarioId:f.scenarioId,ruleId:f.ruleId,complete:f.complete,error:f.error,decodeError:f.decodeError,startedAt:f.startedAt}))};
      }
      case'debug.scenario':{
        const runId=z.string().parse(input.runId),run=await this.store.get<RunRecord>('runs',runId);
        const contract=await this.store.get<any>(`runs/${runId}`,'contract');if(contract.debug!==true)throw Error('请选择实时调试流量');
        const flow=(await readTraffic(this.store,runId)).find(f=>f.id===input.flowId);if(!flow)throw Error('请求不存在');
        const project=await this.store.get<Project>('projects',run.projectId);
        const scene=capturedMock(run.projectId,runId,flow,z.string().trim().min(1).parse(input.name),z.string().parse(input.text),z.array(z.string()).parse(input.queryKeys),{schemaHash:project.schemaSnapshot?.hash??(project.schemaPath?bytesHash(await readFile(project.schemaPath)):undefined),requestFields:z.record(z.string(),z.unknown()).parse(input.requestFields??{})});
        if(input.sampleId){const sample=await this.store.get<any>('samples',z.string().parse(input.sampleId));if(sample.projectId!==run.projectId)throw Error('样本不属于当前工作环境');scene.notes=JSON.stringify({...JSON.parse(scene.notes),sampleId:sample.id,sampleHash:sample.hash});}
        await this.store.put('scenarios',scene.id,scene,true);return scene;
      }
      case'debug.apply':{
        const runId=z.string().parse(input.runId),scene=await this.store.get<Scenario>('scenarios',z.string().parse(input.scenarioId));
        if(!input.append)return this.sessions.applyDebug(runId,scene);
        const current=this.sessions.debugSessions(scene.projectId).find(s=>s.run.id===runId);if(!current)throw Error('调试会话不存在');
        const combined=createScenario(scene.projectId,(current.scenario?.name??'')+' + '+scene.name,[...(current.scenario?.rules??[]),...scene.rules]);await this.store.put('scenarios',combined.id,combined,true);return this.sessions.applyDebug(runId,combined);
      }
      case'debug.clear':{
        const runId=z.string().parse(input.runId),run=await this.store.get<RunRecord>('runs',runId);
        const scene=createScenario(run.projectId,'仅抓包 · 不修改响应',[]);return this.sessions.applyDebug(runId,scene);
      }
      case'session.start':{
        const project=await this.store.get<Project>('projects',z.string().parse(input.projectId));if(scope?.kind==='discover')project.maxActions=Math.min(20,project.maxActions);this.assertQueueDevice(DeviceSchema.parse(input.device).id,scope?.queueJobId);
        const selected=await this.selectedBuild(project,input,scope,workId);
        const network=input.captureNetwork||input.scenarioId?{scenario:input.scenarioId?await this.store.get<Scenario>('scenarios',z.string().parse(input.scenarioId)):undefined,configureDeviceProxy:input.configureDeviceProxy===true}:undefined;
        let result;try{result=await this.sessions.create(project,DeviceSchema.parse(input.device),z.array(CheckSchema).parse(input.checks??[]),undefined,network,false,false,{...selected,executionMode:executionMode(input.executionMode)});}catch(error){await this.retainFailedSession(error,scope?.id);throw error;}
        if(scope){const task=await this.store.get<any>('tasks',scope.id);task.ownedRunIds=[...(task.ownedRunIds??[]),result.run.id];await this.store.put('tasks',task.id,task);if(task.status!=='running')await this.sessions.cancel(result.run.id,'执行者已结束');}return result;
      }
      case'session.case':{
        const suite=await this.store.get<Suite>('suites',z.string().parse(input.suiteId));
        const project=await this.store.get<Project>('projects',suite.projectId);
        if(scope?.executionPackageId)await verifyTaskExecution(this.store,scope,project);
        const selected=await this.selectedBuild(project,input,scope,workId);
        const c=suite.cases.find(c=>c.id===input.caseId);if(!c)throw new Error('用例不存在');this.assertQueueDevice(DeviceSchema.parse(input.device).id,scope?.queueJobId);
        const network=input.captureNetwork||input.scenarioId?{scenario:input.scenarioId?await this.store.get<Scenario>('scenarios',z.string().parse(input.scenarioId)):undefined,configureDeviceProxy:input.configureDeviceProxy===true}:undefined;
        if(network?.scenario&&!network.scenario.caseIds.includes(c.id))throw new Error('场景未绑定到该用例，请先固化场景与预期的对应关系');
        let result;try{result=await this.sessions.create(project,DeviceSchema.parse(input.device),c.checks,{suiteId:suite.id,testCase:c},network,coldStartForCase(c,{requested:input.coldStart===true,scoped:Boolean(scope),legacyColdStart:scope?.startupPolicy==='case'?true:input.coldStart===true}),false,{...selected,executionMode:executionMode(input.executionMode)});}catch(error){await this.retainFailedSession(error,scope?.id);throw error;}
        if(input._taskId){const task=await this.store.get<any>('tasks',input._taskId);task.ownedRunIds=[...(task.ownedRunIds??[]),result.run.id];await this.store.put('tasks',task.id,task);if(task.status!=='running')await this.sessions.cancel(result.run.id,'执行者已结束');}
        return result;
      }
      case'session.recover':return this.sessions.recover(z.string().parse(input.runId));
      case'session.logs.cancel':return this.sessions.cancelLogs(z.string().parse(input.runId),z.string().parse(input.captureId));
      case'session.logs':return this.sessions.logs(z.string().parse(input.runId),input.options??{});
      case'session.files':return this.sessions.files(z.string().parse(input.runId),input.request);
      case'session.files.mutate':{const {_taskId,...payload}=input;const v=z.object({runId:z.string(),request:AppFileMutationRequest}).strict().parse(payload);return this.sessions.mutateFiles(v.runId,v.request);}
      case'session.files.pending':{const {_taskId,...payload}=input;const v=z.object({runId:z.string()}).strict().parse(payload);return this.sessions.pendingFileMutations(v.runId);}
      case'session.files.outcome':{const {_taskId,...payload}=input;const v=z.object({runId:z.string(),mutationId:AppFileMutationId}).strict().parse(payload);return this.sessions.fileMutationOutcome(v.runId,v.mutationId);}
      case'session.files.ack':{const {_taskId,...payload}=input;const v=z.object({runId:z.string(),mutationId:AppFileMutationId,acceptUnknown:z.literal(true)}).strict().parse(payload);return this.sessions.acknowledgeFileMutation(v.runId,v.mutationId,v.acceptUnknown);}
      case'session.files.source.begin':{const {_taskId,...payload}=input;const v=AppFileSourceSpec.extend({runId:z.string()}).strict().parse(payload);const {runId,...request}=v;return this.sessions.fileSource(runId,'begin',request);}
      case'session.files.source.write':{const {_taskId,...payload}=input;const v=AppFileSourceChunk.extend({runId:z.string()}).strict().parse(payload);const {runId,...request}=v;return this.sessions.fileSource(runId,'write',request);}
      case'session.files.source.seal':case'session.files.source.status':case'session.files.source.remove':{const {_taskId,...payload}=input;const v=z.object({runId:z.string(),sourceId:AppFileSourceId}).strict().parse(payload);return this.sessions.fileSource(v.runId,method==='session.files.source.seal'?'seal':method==='session.files.source.status'?'status':'remove',{sourceId:v.sourceId});}
      case'session.files.push':{const {_taskId,...payload}=input;const v=z.object({runId:z.string(),request:AppFilePushRequest}).strict().parse(payload);return this.sessions.pushFile(v.runId,v.request);}
      case'session.files.push.cancel':{const {_taskId,...payload}=input;const v=z.object({runId:z.string(),transferId:AppFileTransferId}).strict().parse(payload);return this.sessions.cancelFilePush(v.runId,v.transferId);}
      case'session.files.push.pending':{const {_taskId,...payload}=input;const v=z.object({runId:z.string()}).strict().parse(payload);return this.sessions.pendingFilePushes(v.runId);}
      case'session.files.push.outcome':{const {_taskId,...payload}=input;const v=z.object({runId:z.string(),transferId:AppFileTransferId}).strict().parse(payload);return this.sessions.filePushOutcome(v.runId,v.transferId);}
      case'session.files.push.ack':{const {_taskId,...payload}=input;const v=z.object({runId:z.string(),transferId:AppFileTransferId,acceptUnknown:z.literal(true)}).strict().parse(payload);return this.sessions.acknowledgeFilePush(v.runId,v.transferId,v.acceptUnknown);}
      case'session.files.push.cleanup':{const {_taskId,...payload}=input;const v=z.object({runId:z.string(),transferId:AppFileTransferId}).strict().parse(payload);return this.sessions.cleanupFilePush(v.runId,v.transferId);}
      case'session.files.pull':{const {_taskId,...payload}=input;const v=z.object({runId:z.string(),request:AppFilePullRequest}).strict().parse(payload);return this.sessions.pullFile(v.runId,v.request);}
      case'session.files.pull.cancel':{const {_taskId,...payload}=input;const v=z.object({runId:z.string(),transferId:AppFileTransferId}).strict().parse(payload);return this.sessions.cancelFilePull(v.runId,v.transferId);}
      case'session.files.pull.pending':{const {_taskId,...payload}=input;const v=z.object({runId:z.string()}).strict().parse(payload);return this.sessions.pendingFilePulls(v.runId);}
      case'session.files.pull.outcome':{const {_taskId,...payload}=input;const v=z.object({runId:z.string(),transferId:AppFileTransferId}).strict().parse(payload);return this.sessions.filePullOutcome(v.runId,v.transferId);}
      case'session.files.pull.ack':{const {_taskId,...payload}=input;const v=z.object({runId:z.string(),transferId:AppFileTransferId,acceptUnknown:z.literal(true)}).strict().parse(payload);return this.sessions.acknowledgeFilePull(v.runId,v.transferId,v.acceptUnknown);}
      case'session.files.pull.chunk':{const {_taskId,...payload}=input;const v=AppFilePullChunkRequest.extend({runId:z.string()}).strict().parse(payload);const {runId,...request}=v;return this.sessions.readFilePullChunk(runId,request);}
      case'session.files.pull.remove':{const {_taskId,...payload}=input;const v=z.object({runId:z.string(),transferId:AppFileTransferId}).strict().parse(payload);return this.sessions.removeFilePullArtifact(v.runId,v.transferId);}
      case'session.files.prepare':return this.sessions.prepareFiles(z.string().parse(input.runId),input.options??{});
      case'session.files.release':return this.sessions.releaseFiles(z.string().parse(input.runId));
      case'session.webview':return this.sessions.webview(z.string().parse(input.runId),input.action);
      case'session.visual_anchor':return this.sessions.rememberVisualTarget(z.string().parse(input.runId),input.target);
      case'session.batch':case'session.observe':case'session.act':{
        const runId=z.string().parse(input.runId),output=ObservationOutputOptions.parse({detail:input.detail,baseObservationId:input.baseObservationId});
        const session=output.detail==='changes'?this.sessions.get(runId):undefined,previous=session?.observation;
        let cycle:ReturnType<typeof blueLinkCycle>|undefined;
        if(method==='session.batch'&&input.blueLinkCycle!==undefined){
          if(input.steps!==undefined||input.visualTargets!==undefined)throw Error('蓝链固定流程不能同时传入自由步骤或视觉目标');
          const owner=session??this.sessions.get(runId);
          if(owner.project.businessProfile!=='bilibili'||owner.driver.device.platform!=='android')throw Error('蓝链固定流程需要 Android Bilibili 运行');
          cycle=blueLinkCycle(input.blueLinkCycle);
        }
        const result=method==='session.batch'?await this.sessions.batch(runId,cycle?.steps??input.steps,input.finish===true,{continueOnVisualReview:z.boolean().default(false).parse(input.continueOnVisualReview),visualTargets:cycle?.visualTargets??input.visualTargets}):method==='session.observe'?await this.sessions.observe(runId,input.screenshot!==false,undefined,z.boolean().default(true).parse(input.tree)):await this.sessions.act(runId,ActionSchema.parse(input.action));
        if(cycle){const batch=result as Awaited<ReturnType<HostSessions['batch']>>;await this.store.event(runId,'blue_link_cycle_result',{...cycle.recipe,status:batch.status,completedSteps:batch.completedSteps,pendingReviewCheckIds:batch.pendingReviewCheckIds});}
        const receipt=cycle?{...result,recipe:cycle.recipe}:result;
        return output.detail==='changes'?observationToolChanges(method,receipt,previous?this.sessions.publicObservation(previous,runId):undefined,output.baseObservationId,Boolean(previous?.tree&&session?.observation?.tree)):receipt;
      }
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
      case'network.stop':await this.network.stop();return{stopped:true};
      default:throw new Error('Unknown operation '+method);
    }
  }
  private async cleanupHostTask(taskId:string){
    const task=await this.store.get<any>('tasks',taskId),errors:unknown[]=[];
    for(const runId of task.ownedRunIds??[])try{
      if(this.sessions.has(runId))await this.sessions.cancel(runId,'执行者已退出');
      const run=await this.store.get<RunRecord>('runs',runId);
      if(run.status==='running'||run.cleanup?.status==='failed')throw Error(`运行 ${runId} 清理未完成：${run.cleanup?.reason??run.error??'仍在运行'}`);
    }catch(error){errors.push(error);}
    if(errors.length)throw new AggregateError(errors,`执行任务清理失败：${errors.map(String).join('; ')}`);
  }
  private async retainFailedSession(error:unknown,taskId?:string){
    const runId=(error as any)?.runId??/\[runId: (session_[a-f0-9]+)\]/.exec(String(error))?.[1];
    if(!runId||!taskId)return;
    try{const task=await this.store.get<any>('tasks',taskId);task.ownedRunIds=[...new Set([...(task.ownedRunIds??[]),runId])];await this.store.put('tasks',task.id,task);}
    catch(storageError){throw new AggregateError([error,storageError],`Could not persist failed session ownership ${runId}: ${String(storageError)}`);}
  }
  close():Promise<void>{
    if(this.closed)return Promise.resolve();if(this.closing)return this.closing;
    this.stopping=true;this.shutdownFailed=false;this.host.stopAdmission();this.repairs.stopAdmission();
    const closing=(async()=>{
      this.works.stopFollowing();const errors:unknown[]=[];
      const attempts:[string,()=>unknown][]=[
        ['repairs',()=>this.repairs.close()],['versions',()=>this.versions.close()],['campaigns',()=>this.campaigns.close()],['missions',()=>this.missions.close()],
        ['workflows',()=>this.workflows.close()],['host',()=>this.host.close()],['engine',()=>this.engine.close()],
        ['sessions',()=>this.sessions.close()],['network worker',()=>this.network.stop()],['lab',()=>this.lab.close()],
      ];
      for(const [name,close] of attempts)try{await close();}catch(error){errors.push(new Error(`${name}: ${String(error)}`,{cause:error}));}
      if(errors.length)throw new AggregateError(errors,`Service shutdown incomplete: ${errors.map(error=>String(error)).join('; ')}`);
    })();
    this.closing=closing;
    void closing.then(()=>{this.closed=true;if(this.closing===closing)this.closing=undefined;},()=>{this.shutdownFailed=true;if(this.closing===closing)this.closing=undefined;});
    return closing;
  }
}
