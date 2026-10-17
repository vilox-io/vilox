import {ObservationRequestSchema,type ObservationOptions,type ScreenTextProvider,type ScreenTextConfig} from '@vilox/device/integration';
import {RuntimeBindingInputSchema,RuntimeBindingSchema,verifyRuntimeBinding,verifyTestDefinition,digest,type RuntimeBinding} from '@vilox/wright';
import {productVersion} from './version.js';
import {RunInputSchema,RunBatchInputSchema,PlanBatchInputSchema} from './run-input.js';
import {DebugScreenTextInputSchema,DebugSnapshotInputSchema} from './screen-text-input.js';
import {LocalScreenTextProvider} from '@vilox/device/integration';
import {screenTextCapture,validateScreenTextResult,readScreenTextConditions,observeSession,observationSessionSummary,type ScreenTextProviderFactory} from '@vilox/wright';
import {exportReport} from './report-export.js';
import {reportTrace} from './report-trace.js';
import {ArtifactPathSchema} from './artifact-path.js';
import {DeviceOperationSchema,deviceOperation,describeSystemOperations,UnsupportedDeviceOperation} from '@vilox/device/integration';
import {UnknownActionOutcomeError,ActionSchema, ExplorationCoordinator, ExplorationInputSchema, ExplorationTraceSchema, FreezeExplorationInputSchema, InspectorCommandSchema, InspectorProgramStepSchema,locateObservation, ProjectSchema, ProjectInputSchema, toProjectInput, freezeRunProject, RunSpecSchema, ScenarioSchema, TestRequestInputSchema, TestRequestSchema, compileInspectorCommand, freezeExploration, explorationReport, inspectObservation, renderInspectorTest, type InspectorCommand, type LocatorExpression, type ExplorationTrace, type Observation, type Project, type Scenario, type SourceDocument, type TestPlan, type RunAttempt, type TestReport} from '@vilox/wright';
import {collectFromConfig,executeSuite,RunSelectionSchema,modelObservation,assessObservationHealth,FixtureCompiler,aggregate,ExecutionBudget,type CodeExecutor,RunCoordinator,BatchEnvironmentScope,BatchPreparationScope, TestPlanner, replayProfileFromTrace,AgentTraceSchema,type DeviceAllocator, type TestProfile, type WrightModel} from '@vilox/wright';
import {runtimeIdentity,RuntimeInstallGuard} from './runtime-identity.js';
import {recoverDevice,recoverNativeWda,recoverIosByReboot,recoverIosAfterManualReboot,recoverNetwork,recoveryStatus} from './recovery.js';
import {recoverHarmonyHelper,reconcileHarmonyHelperRemoval} from './harmony-recovery.js';
import {HarmonyHelperRecoveryInputSchema} from '@vilox/device/integration';
import {modelProvider} from './model.js';
import {doctor,DoctorInputSchema} from './diagnostics.js';
import {readSource} from './intake.js';
import {bytesHash, id, Store} from './store.js';
import {validateScenario} from '@vilox/wright';
import {createScenario} from '@vilox/wright';
import {parseMockJson} from './mock-intake.js';
import {trafficReport,readTraffic,trafficFlowDetail,draftRuleFromFlow,dryRunTrafficDraft,TrafficDraftSchema,importHassanDrafts} from './traffic.js';
import {helperStatus, installHelper} from './helper-install.js';
import {prepareCertificate} from './certificates.js';
import {NetworkWorker,type NetworkWorkerOptions} from './network.js';
import {localProxyAddresses,ProxyAddressInputSchema} from './network-address.js';
import {NetworkRuntimePool} from './network-runtime-pool.js';
import {BatchNetworkRuntime} from './batch-network.js';
import {workspaceSummary,WorkspaceRecordInputSchema,workspaceRecordKind} from './workspace-summary.js';
import {freezeNetworkSchema,verifyFrozenNetworkSchema} from './network-schema.js';
import {protocolQuery} from './protocol-query.js';
import {parseExactJSON} from '@vilox/wright';
import {z} from 'zod';
import path from 'node:path';
import {hostname} from 'node:os';
import {readFile,writeFile,realpath} from 'node:fs/promises';
import {createReadStream} from 'node:fs';
import {createHash} from 'node:crypto';
import {OwnedDeviceAcquisition,DevicePool,processExited,AndroidDriver,type DeviceReservation,deviceCapabilities,describeActions,describeApplicationOperations,diffObservation,ActionRejectedError,FrameWaitTimeoutError,LocalDeviceAllocator,ObservationUnavailableError,DeviceSession,targetRect, type Driver,type DeviceFrameSource,type DeviceFrame} from '@vilox/device/integration';
import type {Device} from '@vilox/device/protocol';
import {ProfileRegistry,loadInstalledProfilePlugins,type ProductProfilePlugin} from './profiles.js';
import {GoTrafficProvider,networkCapabilities} from './traffic-provider.js';
import {MockAdmissionInputSchema,MockAdmissionResultSchema,verifyMockAdmission,MockAdmissionExecutionError,type MockAdmissionResult} from '@vilox/wright';
import {admitNativeMock,admissionBinarySha256,type MockAdmissionOptions} from './network-admission.js';
import {ConnectionStateInputSchema,ConnectionReconcileInputSchema} from './connection-input.js';
import {LocalDriverRecord,AndroidChannelReceiptSchema} from '@vilox/device/integration';
import {platformConnectionOperation,PlatformConnectionInputSchema,adbPath,DeviceLock,persistDeviceLeaseIntent} from '@vilox/device/integration';
import {proxyStatus,proxyStart,proxyStop,proxySelect,proxyEvidence,proxyConfigure,proxySetup,proxyChooseScene,ProxyConfigurationSchema} from './proxy-daemon.js';
import {buildAcceptanceCapsule} from './acceptance-capsule.js';
import {buildCaptureWorkspace} from './capture-workspace.js';

const PlanCreateSchema = z.object({project: ProjectInputSchema.optional(), request: TestRequestInputSchema}).strict();

interface PreparedRun {binding:RuntimeBinding;value:z.output<typeof RunInputSchema>;plan:TestPlan;project:Project;scenario?:Scenario;baseline?:TestReport;admission?:MockAdmissionResult}
interface BatchReport {index:number;deviceId:string;planId:string;scenarioId?:string;reportId:string;attemptId:string;verdict:TestReport['verdict'];durationMs:number}
interface BatchResult {
  id:string;owner:unknown;startedAt:string;finishedAt?:string;status:string;verdict:TestReport['verdict'];
  phase?:'preparing'|'running'|'cleanup'|'finished';
  timings?:{preparationMs:number;executionMs:number;finalizationMs:number;totalMs:number};
  reports:BatchReport[];unexecuted:{index:number;deviceId:string;reason:string}[];
  cleanup:{status:'pending'|'complete'|'failed';errors:string[]};error?:string;
}
function waitForBatchWork<T>(task:Promise<T>,signal:AbortSignal):Promise<T>{
  return new Promise((resolve,reject)=>{
    const abort=()=>reject(signal.reason??new Error('Batch cancelled'));
    signal.addEventListener('abort',abort,{once:true});
    task.then(value=>{signal.removeEventListener('abort',abort);resolve(value);},error=>{signal.removeEventListener('abort',abort);reject(error);});
    if(signal.aborted)abort();
  });
}


const RecordingSchema=z.object({
  id:z.string().min(1),title:z.string().min(1),appId:z.string().min(1),platform:z.enum(['android','ios','harmony']),
  lines:z.array(z.string()),generatedCode:z.string(),recordedSteps:z.number().int().nonnegative(),
  createdAt:z.string(),updatedAt:z.string(),closed:z.boolean(),
}).strict();
type Recording=z.infer<typeof RecordingSchema>;


const SuiteOwnerSchema=z.object({serviceId:z.string().min(1),pid:z.number().int().positive(),host:z.string().min(1),workspace:z.string().min(1),startedAt:z.string().datetime(),runtime:z.string().regex(/^[a-f0-9]{64}$/)}).strict();
interface SuiteResultRecord {id:string;config:string;startedAt:string;status:string;owner?:unknown;[key:string]:unknown}
interface SuiteRunLink {suiteId:string;specId:string;planId:string;deviceId:string;sessionId?:string;startedAt:string}


interface DebugSession {
  id: string;
  device: Device;
  appId: string;
  connection:'launch'|'attach';
  driver: Driver;
  observation: Observation;
  startedAt: string;
  needsObservation:boolean;
  observationError?:string;
  outcomeUnknown:boolean;
  screenTextCleanupPending?:boolean;
  owner:DeviceSession;
  inspector?:{title:string;lines:string[]};
  inspectorBatch?:InspectorBatchProgress;
  screen?:DebugScreen;
}

interface InspectorBatchProgress {
  id:string;
  deadline:number;
  dispatched:number[];
  rejected:number[];
  unknown:number[];
  settled:number[];
  results:{step:number;observationId:string;recordedSteps:number}[];
  inFlight?:{step:number;stage:'queued'|'observation'|'action'|'post_action_observation'|'recording'};
  complete:boolean;
  stopReason?:string;
  stoppedAt?:number;
  error?:string;
}
interface InspectorExecution {
  readonly nativeDeadline:number;
  assertBudget():void;
  stage(stage:NonNullable<InspectorBatchProgress['inFlight']>['stage']):void;
  dispatched():void;
  settled():void;
  failed(dispatched:false|'unknown'):void;
}

function inspectorRejected(reason:string,message:string){return Object.assign(new ActionRejectedError(message),{code:reason});}

function debugObservationError(observation:Observation){
  const coverage=observation.coverage;
  if(!coverage||coverage.satisfied)return;
  const reasons:string[]=[];
  if(coverage.tree.state==='unavailable'||coverage.tree.state==='partial')reasons.push(coverage.tree.reason??(coverage.tree.state==='partial'?'Requested native tree scope is incomplete':'Requested native tree is unavailable'));
  if(coverage.image.state==='unavailable')reasons.push(coverage.image.reason??'Requested image is unavailable');
  return reasons.join('; ')||'Requested observation evidence is unsatisfied';
}

interface DebugScreen {
  source?:DeviceFrameSource;
  streamId:string;
  paused:boolean;
  stopped:boolean;
  registered:boolean;
  tail:Promise<void>;
  events:{id:number;kind:'tap'|'drag';at:string;point?:{x:number;y:number};from?:{x:number;y:number};to?:{x:number;y:number}}[];
  eventSequence:number;
  leaseTimer?:ReturnType<typeof setTimeout>;
  cleanupPending?:boolean;
}

function frameDimensions(frame:DeviceFrame){
  const bytes=frame.bytes;
  if(frame.mimeType==='image/png'&&bytes.length>=24&&bytes.toString('hex',0,8)==='89504e470d0a1a0a')return{width:bytes.readUInt32BE(16),height:bytes.readUInt32BE(20)};
  if(frame.mimeType==='image/jpeg'&&bytes.length>=4&&bytes[0]===0xff&&bytes[1]===0xd8){
    let offset=2;
    while(offset+4<=bytes.length){while(offset<bytes.length&&bytes[offset]!==0xff)offset++;while(offset<bytes.length&&bytes[offset]===0xff)offset++;if(offset>=bytes.length)break;const marker=bytes[offset++]!;if(marker===0xd8||marker===0xd9||marker===0x01)continue;if(offset+2>bytes.length)break;const length=bytes.readUInt16BE(offset);if(length<2||offset+length>bytes.length)break;if([0xc0,0xc1,0xc2,0xc3,0xc5,0xc6,0xc7,0xc9,0xca,0xcb,0xcd,0xce,0xcf].includes(marker)&&length>=7)return{height:bytes.readUInt16BE(offset+3),width:bytes.readUInt16BE(offset+5)};offset+=length;
    }
  }
  throw new Error('Live screen frame has invalid image dimensions');
}

export class Service {
  private static runtimeInstallation?:Promise<{guard:RuntimeInstallGuard;identity:string}>;
  private runtimeGuard?:RuntimeInstallGuard;
  private buildId?:string;
  private installedRuntimeId?:string;
  private readonly serviceId=id('service');
  private readonly serviceStartedAt=new Date().toISOString();
  private workspacePath?:string;
  private readonly deviceAllocator: DeviceAllocator;
  private readonly devicePool:DevicePool;
  private readonly modelFactory: (project: Project, profile: TestProfile) => WrightModel | undefined;
  private readonly screenTextProviderFactory:ScreenTextProviderFactory;
  private readonly profiles=new ProfileRegistry();
  private readonly configuredPlugins:ProductProfilePlugin[]|undefined;
  private readonly debugSessions = new Map<string, DebugSession>();
  private readonly debugClosings=new Map<string,Promise<unknown>>();
  private closing?: Promise<void>;
  private closed = false;
  private readonly cleanupSessions=new Map<string,DeviceSession>();
  private readonly pendingNetworkCleanup=new Map<string,NetworkWorker>();
  private readonly admissionCleanup=new Map<string,()=>Promise<void>>();
  private readonly admissionOptions:Omit<MockAdmissionOptions,'retain'|'release'>;
  private readonly networkRuntimePool:NetworkRuntimePool;
  private readonly pendingAcquisitions=new Map<string,{deviceId:string;completion:Promise<void>}>();
  private readonly activeOperations=new Map<string,{kind:'run'|'batch'|'suite'|'exploration'|'device'|'planning'|'admission';controller:AbortController;startedAt:string;label:string}>();
  private readonly pending=new Set<Promise<unknown>>();

  constructor(readonly store: Store, options: {deviceAllocator?: DeviceAllocator; modelFactory?: (project: Project, profile: TestProfile) => WrightModel | undefined;profilePlugins?:ProductProfilePlugin[];admission?:Omit<MockAdmissionOptions,'retain'|'release'>;screenTextProviderFactory?:ScreenTextProviderFactory} = {}) {
    this.devicePool=new DevicePool(options.deviceAllocator??new LocalDeviceAllocator());
    this.deviceAllocator=this.devicePool.asAllocator();
    this.modelFactory = options.modelFactory ?? modelProvider;
    this.screenTextProviderFactory=options.screenTextProviderFactory??(ownership=>{
      if(typeof ownership.retainProcess!=='function')throw new ActionRejectedError('Screen text requires the current session process retention');
      return new LocalScreenTextProvider({ownership:{...ownership,retainProcess:ownership.retainProcess}});
    });
    this.configuredPlugins=options.profilePlugins;
    this.admissionOptions=options.admission??{};
    this.networkRuntimePool=new NetworkRuntimePool(this.store,(runId,workerOptions)=>this.createNetworkWorker(runId,workerOptions));
  }

  async init() {
    await this.store.init();this.workspacePath=await realpath(this.store.root);const installation=await(Service.runtimeInstallation??=RuntimeInstallGuard.capture());this.runtimeGuard=installation.guard;this.buildId=installation.identity;this.installedRuntimeId=installation.identity;
    for(const plugin of this.configuredPlugins??await loadInstalledProfilePlugins(this.store,()=>this.createNetworkWorker()))this.profiles.register(plugin);
    for(const result of await this.suiteResults())if(result.ownership==='owner_exited'){
      const {ownership:_ownership,...saved}=result;
      await this.store.put('suite-results',result.id,{...saved,status:'interrupted',interruptedAt:new Date().toISOString(),interruption:{reason:'The owning Vilox process exited before completing the suite',proof:'owner_process_exited',observedAt:new Date().toISOString()}});
    }
    for(const result of await this.batchResults())if(result.ownership==='owner_exited'){
      const {ownership:_ownership,...saved}=result;await this.store.put('batch-results',result.id,{...saved,status:'interrupted',finishedAt:new Date().toISOString(),error:'The owning Vilox process exited before completing the batch'});
    }
  }

  private operationOwner(){return SuiteOwnerSchema.parse({serviceId:this.serviceId,pid:process.pid,host:hostname(),workspace:this.workspacePath,startedAt:this.serviceStartedAt,runtime:this.buildId});}
  get ownerIdentity(){return this.operationOwner();}
  get info(){return{product:{name:'Vilox',version:productVersion,apiVersion:1,profiles:this.profiles.list()}};}
  async overview(input:unknown){return{...this.info,...await workspaceSummary(this.store,input),...await this.resourceState()};}
  private async replayProfiles(){
    const indexes=await this.store.list<any>('agent-trace-indexes'),profiles=[];
    for(const index of indexes){
      try{
        const trace=AgentTraceSchema.parse(await this.store.get('action-traces',index.traceId));
        const plan=(await this.store.list<TestPlan>('test-plans')).find(candidate=>candidate.projectId===trace.projectId&&candidate.cases.some(testCase=>testCase.id===trace.caseId));
        profiles.push(replayProfileFromTrace(trace,plan?{projectId:plan.projectId,project:plan.project}:undefined));
      }catch{ /* invalid historical traces remain visible only in raw evidence */ }
    }
    return profiles;
  }
  private async replayProfile(input:unknown){
    const value=z.object({id:z.string().min(1)}).strict().parse(input);
    const trace=AgentTraceSchema.parse(await this.store.get('action-traces',value.id));
    const plan=(await this.store.list<TestPlan>('test-plans')).find(candidate=>candidate.projectId===trace.projectId&&candidate.cases.some(testCase=>testCase.id===trace.caseId));
    if(!plan)throw new Error('No frozen plan owns this replay trace');
    return replayProfileFromTrace(trace,{projectId:plan.projectId,project:plan.project});
  }
  private suiteOwnership(record:{id:string;status:string;owner?:unknown}){
    if(this.activeOperations.has(record.id))return 'active';
    if(record.status!=='running')return record.status==='interrupted'?'interrupted':'finished';
    const parsed=SuiteOwnerSchema.safeParse(record.owner);if(!parsed.success)return 'unverified';
    const owner=parsed.data;if(owner.host!==hostname()||owner.workspace!==this.workspacePath)return 'other_host';
    return processExited(owner.pid)?'owner_exited':'live_or_unconfirmed';
  }

  private async batchResults(recordId?:string){
    const records=recordId?[await this.store.get<BatchResult>('batch-results',recordId)]:await this.store.list<BatchResult>('batch-results');
    return records.map(record=>({...record,ownership:this.suiteOwnership(record)}));
  }

  private async suiteResults(recordId?:string){
    const [records,links,attempts,reports,traffic,recovery]=await Promise.all([
      recordId?this.store.get<SuiteResultRecord>('suite-results',recordId).then(value=>[value]):this.store.list<SuiteResultRecord>('suite-results'),
      this.store.list<SuiteRunLink>('suite-runs'),this.store.list<RunAttempt>('run-attempts'),this.store.list<TestReport>('test-reports'),
      this.store.list<{id:string;workerId?:string}>('traffic-cleanup'),recoveryStatus(this.store),
    ]);
    return records.map(record=>{
      const runs=links.filter(link=>link.suiteId===record.id),specIds=new Set(runs.map(run=>run.specId)),sessions=new Set(runs.map(run=>run.sessionId).filter(Boolean));
      const ownedAttempts=attempts.filter(attempt=>specIds.has(attempt.specId)),attemptIds=new Set(ownedAttempts.map(attempt=>attempt.id));
      const workers=new Set(traffic.filter(item=>attemptIds.has(item.id)).map(item=>item.workerId).filter(Boolean));
      return{...record,ownership:this.suiteOwnership(record),related:{runs,attempts:ownedAttempts.map(attempt=>({id:attempt.id,status:attempt.status,verdict:attempt.verdict,cleanup:attempt.cleanup})),reports:reports.filter(report=>attemptIds.has(report.attemptId)).map(report=>({id:report.id,attemptId:report.attemptId,verdict:report.verdict})),pendingRecoveryIds:[...recovery.devices.filter(item=>item.sessionId&&sessions.has(item.sessionId)).map(item=>item.id),...recovery.networks.filter(item=>workers.has(item.id)).map(item=>item.id)]}};
    });
  }


  private async assertCurrentRuntime(){if(!this.runtimeGuard)throw new Error('Runtime installation was not verified');if(this.buildId!==this.installedRuntimeId)throw Object.assign(new Error('Loaded runtime identity changed; reconnect the owning Service'),{code:'RUNTIME_CHANGED'});await this.runtimeGuard.assert();}

  private assertOpen() {
    if (this.closed || this.closing) throw new Error('Vilox service is shutting down');
  }

  private async project(idValue: unknown) {
    return ProjectSchema.parse(await this.store.get<Project>('projects', z.string().min(1).parse(idValue)));
  }

  private async saveProject(input: unknown) {
    const value = ProjectSchema.parse({...ProjectInputSchema.parse(input), updatedAt: new Date().toISOString()});
    this.profiles.profileFor(value.profileId).validateProject(value);
    await this.store.put('projects', value.id, value);
    return value;
  }

  private async createPlan(input: unknown,preparedProject?:Project,parentSignal?:AbortSignal) {
    const value = PlanCreateSchema.parse(input);
    if(value.project&&value.request.projectId!==value.project.id)throw new Error('Plan request and project identities differ');
    const selectedProject = preparedProject??(value.project ? await this.saveProject(value.project) : await this.project(value.request.projectId));
    if (value.request.projectId !== selectedProject.id) throw new Error('Plan request and project identities differ');
    const request = TestRequestSchema.parse({...value.request, id: id('request'), createdAt: new Date().toISOString()});
    const sources: SourceDocument[] = [];
    for (const sourceId of request.sourceIds) sources.push(await this.store.get<SourceDocument>('sources', sourceId));
    const profile = this.profiles.profileFor(selectedProject.profileId),controller=new AbortController();
    const signal=parentSignal?AbortSignal.any([parentSignal,controller.signal]):controller.signal;
    this.activeOperations.set(request.id,{kind:'planning',controller,startedAt:request.createdAt,label:request.title});
    try {
      const project=freezeRunProject(preparedProject??await freezeNetworkSchema(this.store,selectedProject,(runId,options)=>this.createNetworkWorker(runId,options),signal));
      const plan = await new TestPlanner(profile, this.modelFactory(project, profile)).plan(project, request, sources,signal);
      signal.throwIfAborted();
      await this.store.put('test-requests', request.id, request, true);
      await this.store.put('test-plans', plan.id, plan, true);
      return plan;
    }finally{this.activeOperations.delete(request.id);}
  }

  private async createPlanBatch(input:unknown){
    await this.assertCurrentRuntime();
    const value=PlanBatchInputSchema.parse(input),projectId=value.requests[0]!.projectId;
    if(value.requests.some(request=>request.projectId!==projectId)||value.project&&value.project.id!==projectId)throw new Error('Plan batch requests must belong to one project');
    const operationId=id('preparation'),controller=new AbortController();
    this.activeOperations.set(operationId,{kind:'planning',controller,startedAt:new Date().toISOString(),label:'Prepare plan batch'});
    try{
      const selected=value.project?await this.saveProject(value.project):await this.project(projectId);
      const project=freezeRunProject(await freezeNetworkSchema(this.store,selected,(runId,options)=>this.createNetworkWorker(runId,options),controller.signal)),plans:TestPlan[]=[];
      for(const request of value.requests){controller.signal.throwIfAborted();plans.push(await this.createPlan({request},project,controller.signal));}
      return{plans};
    }finally{this.activeOperations.delete(operationId);}
  }

  private async importSource(filePath: string) {
    const source = await readSource(path.resolve(filePath));
    const sourceId = id('source');
    const images: Record<string, string> = {}, published = new Map<string, string>();
    for (const [name, encoded] of Object.entries(source.images)) {
      const bytes = Buffer.from(encoded, 'base64'), extension = path.extname(name).toLowerCase();
      if (!['.png', '.jpg', '.jpeg', '.webp'].includes(extension)) throw new Error(`Unsupported source image: ${name}`);
      const key = `${bytesHash(bytes)}${extension}`;
      let artifact = published.get(key);
      if (!artifact) { artifact = await this.store.blob(sourceId, `image-${key}`, bytes); published.set(key, artifact); }
      images[name] = artifact;
    }
    await this.store.put('sources', sourceId, {...source, images}, true);
    return {sourceId, name: source.name, hash: source.hash, topicCount: source.topics.length, imageCount: Object.keys(source.images).length};
  }

  private async admitScenario(input:unknown,parentSignal?:AbortSignal){
    await this.assertCurrentRuntime();const value=MockAdmissionInputSchema.parse(input);
    const plan=await this.store.get<TestPlan>('test-plans',value.planId);verifyTestDefinition(plan);
    if(!plan.projectSnapshot)throw new Error('Admission requires a frozen TestDefinition');
    const project=freezeRunProject(ProjectSchema.parse({...plan.projectSnapshot,updatedAt:plan.createdAt}));
    const scenario=ScenarioSchema.parse(await this.store.get<Scenario>('scenarios',value.scenarioId));
    const caseIds=value.caseIds??plan.cases.map(testCase=>testCase.id);
    new FixtureCompiler(this.profiles.profileFor(project.profileId)).compile(project,plan,caseIds,scenario);
    const operationId=id('admission'),controller=new AbortController(),signal=parentSignal?AbortSignal.any([parentSignal,controller.signal]):controller.signal;
    this.activeOperations.set(operationId,{kind:'admission',controller,startedAt:new Date().toISOString(),label:'Offline Mock admission'});
    try{return await admitNativeMock(this.store,{plan,scenario,caseIds,runtimeId:this.buildId!,timeoutMs:value.timeoutMs,operationId},{...this.admissionOptions,retain:(id,cleanup)=>this.admissionCleanup.set(id,cleanup),release:id=>this.admissionCleanup.delete(id)},signal);}
    finally{this.activeOperations.delete(operationId);}
  }

  private async admitPreparedRun(item:PreparedRun,signal?:AbortSignal){
    signal?.throwIfAborted();
    const {value,plan,project,scenario}=item,caseIds=value.caseIds??plan.cases.map(testCase=>testCase.id);
    new FixtureCompiler(this.profiles.profileFor(project.profileId)).compile(project,plan,caseIds,scenario);
    if(!scenario){if(value.mockAdmissionId||item.admission)throw new MockAdmissionExecutionError('unexpected_admission');return;}
    if(value.captureNetwork===false)throw new Error('Fixture scenarios require network capture');
    const result=item.admission??(value.mockAdmissionId?MockAdmissionResultSchema.parse(await this.store.get('mock-admissions',value.mockAdmissionId)):await this.admitScenario({planId:plan.id,scenarioId:scenario.id,caseIds},signal));
    const verified=verifyMockAdmission(result,{plan,project,scenario,caseIds,runtimeId:this.buildId!});
    // A saved receipt cannot authorize another installed binary or a changed graph.
    await this.assertCurrentRuntime();
    if(verified.nativeBinarySha256!==await admissionBinarySha256(this.admissionOptions.binary))throw new MockAdmissionExecutionError('binary_binding_mismatch',{id:verified.id,hash:verified.hash},verified.status);
    if(project.schemaPath)await verifyFrozenNetworkSchema(this.store,project.schemaPath,project.schemaSnapshot!.hash);
    signal?.throwIfAborted();item.admission=verified;return verified;
  }

  private createNetworkWorker(runId?:string,options:NetworkWorkerOptions={}) {
    return new NetworkWorker(this.store,runId,{
      ...options,
      onCleanupFailure:worker=>{this.pendingNetworkCleanup.set(worker.id,worker);},
      onClosed:worker=>{this.pendingNetworkCleanup.delete(worker.id);},
    });
  }

  private trackCleanup(id:string,deviceId:string,completion:Promise<void>) {
    this.pendingAcquisitions.set(id,{deviceId,completion});this.pending.add(completion);
    const settled=()=>{this.pending.delete(completion);if(this.pendingAcquisitions.get(id)?.completion===completion)this.pendingAcquisitions.delete(id);};
    void completion.then(settled,settled);
  }

  private async bindRuntime(input:unknown){
    await this.assertCurrentRuntime();const value=RuntimeBindingInputSchema.parse(input),plan=await this.store.get<TestPlan>('test-plans',value.planId);
    if(!plan.projectSnapshot)throw new Error('A RuntimeBinding requires a frozen TestDefinition');
    const project=freezeRunProject(ProjectSchema.parse({...plan.projectSnapshot,...(value.networkRoute===undefined?{}:{networkRoute:value.networkRoute??undefined}),deviceId:value.deviceId,updatedAt:new Date().toISOString()}));
    this.profiles.profileFor(project.profileId).validateProject(project);
    if(project.schemaPath)await verifyFrozenNetworkSchema(this.store,project.schemaPath,project.schemaSnapshot!.hash);
    const content={id:id('binding'),planId:plan.id,definitionHash:verifyTestDefinition(plan),runtimeId:this.buildId,deviceId:value.deviceId,projectSnapshot:toProjectInput(project),...(value.environment?{environment:value.environment}:{}),createdAt:new Date().toISOString()};
    const binding=RuntimeBindingSchema.parse({...content,hash:digest(content)});await this.store.put('runtime-bindings',binding.id,binding,true);return binding;
  }

  private async prepareRun(input:unknown,requireBaseline=false):Promise<PreparedRun>{
    const value = RunInputSchema.parse(input);
    if (requireBaseline && !value.baselineReportId) throw new Error('Regression execution requires baselineReportId');
    const plan = await this.store.get<TestPlan>('test-plans', value.planId);
    if(!plan.projectSnapshot)throw new Error('Plan has no frozen project configuration; create a new plan before execution');
    const binding=value.runtimeBindingId?verifyRuntimeBinding(await this.store.get<RuntimeBinding>('runtime-bindings',value.runtimeBindingId),plan,this.buildId!):await this.bindRuntime({planId:plan.id,deviceId:value.deviceId,environment:value.environment});
    if(binding.deviceId!==value.deviceId||value.environment&&digest(value.environment)!==digest(binding.environment))throw new Error('Run input differs from its immutable RuntimeBinding');
    value.environment=binding.environment;
    const project = freezeRunProject(ProjectSchema.parse({...binding.projectSnapshot,updatedAt:binding.createdAt}));
    const scenario = value.scenarioId ? ScenarioSchema.parse(await this.store.get<Scenario>('scenarios', value.scenarioId)) : undefined;
    const baseline = value.baselineReportId ? await this.store.get<TestReport>('test-reports', value.baselineReportId) : undefined;
    if (baseline && (baseline.projectId !== project.id || baseline.planId !== plan.id)) throw new Error('Baseline report belongs to another project or plan');
    return{value,plan,project,scenario,baseline,binding};
  }

  private async executeRun(input: unknown, requireBaseline = false,executeCode?:CodeExecutor,parentSignal?:AbortSignal,reservation?:DeviceReservation,suiteId?:string,batch?:{prepared:PreparedRun;session:DeviceSession;network:BatchNetworkRuntime;id:string;environment?:BatchEnvironmentScope;preparation:BatchPreparationScope}) {
    this.assertOpen();
    await this.assertCurrentRuntime();
    const prepared=batch?.prepared??await this.prepareRun(input,requireBaseline);
    const {value,plan,project,scenario,baseline,binding}=prepared;
    let spec = RunSpecSchema.parse({
      id: id('run'),
      runtimeBindingId:binding.id,runtimeBindingHash:binding.hash,definitionHash:binding.definitionHash,
      projectId: project.id,
      projectSnapshot:toProjectInput(project),
      planId: plan.id,
      caseIds: value.caseIds ?? plan.cases.map(testCase => testCase.id),
      deviceId: value.deviceId,
      appId: project.appId,
      platform: project.platform,
      scenarioId: scenario?.id,
      captureNetwork: value.captureNetwork ?? Boolean(scenario),
      captureVideo: value.captureVideo,
      restartApp: value.restartApp,
      environment:value.environment,diagnostics:value.diagnostics,
      suiteTimeoutMs: value.suiteTimeoutMs,
      allocationTimeoutMs:value.allocationTimeoutMs,setupTimeoutMs:value.setupTimeoutMs,cleanupTimeoutMs:value.cleanupTimeoutMs,
      caseTimeoutMs:value.caseTimeoutMs??project.caseTimeoutMs,
      agentCache:value.agentCache,
      caseMaxActions:value.caseMaxActions??project.caseMaxActions,
      createdAt: new Date().toISOString(),
    });
    const profile = this.profiles.profileFor(project.profileId);
    this.assertOpen();parentSignal?.throwIfAborted();
    if(suiteId)await this.store.put('suite-runs',spec.id,{suiteId,specId:spec.id,planId:plan.id,deviceId:value.deviceId,sessionId:reservation?.sessionId,startedAt:spec.createdAt},true);
    const controller=new AbortController(),budget=new ExecutionBudget('suite',value.suiteTimeoutMs,parentSignal?AbortSignal.any([parentSignal,controller.signal]):controller.signal);
    this.activeOperations.set(spec.id,{kind:'run',controller,startedAt:spec.createdAt,label:plan.title});
    let coordinated=false;
    try{
      budget.check();const admission=await this.admitPreparedRun(prepared,budget.signal);budget.check();
      if(admission)spec=RunSpecSchema.parse({...spec,mockAdmission:{id:admission.id,hash:admission.hash}});
      coordinated=true;
      return await new RunCoordinator(this.store, profile, {
      signal:budget.signal,
      mockAdmission:admission,
      screenTextProviderFactory:this.screenTextProviderFactory,
      deviceAllocator:this.deviceAllocator,
      executeCode,reservation,session:batch?.session,batchId:batch?.id,batchEnvironment:batch?.environment,batchPreparation:batch?.preparation,environmentSignature:this.buildId,
      onCleanupFailure:(id,session)=>this.cleanupSessions.set(id,session),
      onCleanupPending:(id,device,completion)=>this.trackCleanup(id,device.id,completion),
      trafficFactory: (...args) => args[2].platform==='android'||args[4].networkRoute?new GoTrafficProvider(...args,this.networkRuntimePool,batch?{runtime:batch.network,session:batch.session}:undefined):undefined,
      secretResolver: (name, selectedProject) => selectedProject.secretEnv[name] ? process.env[selectedProject.secretEnv[name]!] : undefined,
      model: this.modelFactory(project, profile),
    }).run(spec, project, plan, scenario, baseline);
    }catch(error){
      if(!coordinated){
        await this.store.put('run-specs',spec.id,spec,true);
        await this.store.event(spec.id,'mock_admission_rejected',{mockAdmission:error instanceof MockAdmissionExecutionError?error.reference:undefined,code:error instanceof MockAdmissionExecutionError?error.code:budget.signal.aborted?'cancelled':'preparation_failed',admissionStatus:error instanceof MockAdmissionExecutionError?error.admissionStatus:undefined});
      }
      throw error;
    }finally{budget.close();this.activeOperations.delete(spec.id);}
  }

  private async executeBatch(input:unknown){
    await this.assertCurrentRuntime();
    const value=RunBatchInputSchema.parse(input),operationId=id('batch'),controller=new AbortController();
    const began=performance.now();let executionBegan:number|undefined;
    const result:BatchResult={id:operationId,owner:this.operationOwner(),startedAt:new Date().toISOString(),status:'running',phase:'preparing',timings:{preparationMs:0,executionMs:0,finalizationMs:0,totalMs:0},verdict:'inconclusive',reports:[],unexecuted:[],cleanup:{status:'pending',errors:[]}};
    const network=new BatchNetworkRuntime(this.store,operationId,(runId,options)=>this.createNetworkWorker(runId,options));
    let persistence:Promise<void>=Promise.resolve(),stopReason:string|undefined;
    const save=()=>{const snapshot=structuredClone(result),pending=persistence.then(()=>this.store.put('batch-results',operationId,snapshot));persistence=pending.catch(()=>{});return pending;};
    const stop=(reason:string)=>{if(controller.signal.aborted)return;stopReason=reason;controller.abort(new Error(reason));};
    const timer=setTimeout(()=>stop('Batch timeout reached'),value.timeoutMs);
    this.activeOperations.set(operationId,{kind:'batch',controller,startedAt:result.startedAt,label:`Run ${value.runs.length} prepared inputs`});
    try{
      await save();await this.store.event(operationId,'batch_started',{runs:value.runs.length,timeoutMs:value.timeoutMs});
      const prepared:PreparedRun[]=[],verifiedGraphs=new Set<string>();
      for(const run of value.runs){controller.signal.throwIfAborted();const item=await this.prepareRun(run);item.value.cleanupTimeoutMs??=value.cleanupTimeoutMs;
        const cases=new FixtureCompiler(this.profiles.profileFor(item.project.profileId)).compile(item.project,item.plan,item.value.caseIds??item.plan.cases.map(c=>c.id),item.scenario);
        if(cases.some(c=>c.mode==='code'))throw new Error('Code tests require their source configuration; use vilox test');
        if(item.scenario&&item.value.captureNetwork===false)throw new Error('Fixture scenarios require network capture');
        await this.admitPreparedRun(item,controller.signal);
        if(item.value.captureNetwork??Boolean(item.scenario)){
          network.validate(item.project,item.value.deviceId,item.scenario);
          if(item.project.schemaPath){const key=item.project.schemaPath+'\0'+item.project.schemaSnapshot!.hash;if(!verifiedGraphs.has(key)){await verifyFrozenNetworkSchema(this.store,item.project.schemaPath,item.project.schemaSnapshot!.hash);verifiedGraphs.add(key);}}
        }
        prepared.push(item);
      }
      const groups=new Map<string,{index:number;prepared:PreparedRun}[]>();
      prepared.forEach((item,index)=>{const group=groups.get(item.value.deviceId)??[];if(group.length&&group[0]!.prepared.project.platform!==item.project.platform)throw new Error('Batch device platform changed');group.push({index,prepared:item});groups.set(item.value.deviceId,group);});
      const listed=await waitForBatchWork(this.deviceAllocator.list(),controller.signal);
      for(const [deviceId,group] of groups){const device=listed.find(d=>d.id===deviceId);if(!device||device.status!=='device'||device.platform!==group[0]!.prepared.project.platform)throw new Error('Batch selected device is unavailable or has a different platform');}
      const preparationBegan=performance.now();await waitForBatchWork(network.prepare(controller.signal),controller.signal);
      await this.store.event(operationId,'batch_network_prepared',{durationMs:performance.now()-preparationBegan});
      executionBegan=performance.now();result.timings!.preparationMs=executionBegan-began;result.phase='running';await save();
      const outcomes=await Promise.allSettled([...groups].map(async([deviceId,runs])=>{
        const device=listed.find(d=>d.id===deviceId)!,allocationSignal=AbortSignal.any([controller.signal,AbortSignal.timeout(runs[0]!.prepared.value.allocationTimeoutMs??30000)]);
        let acquisition:OwnedDeviceAcquisition|undefined,session:DeviceSession|undefined;
        try{
          controller.signal.throwIfAborted();acquisition=new OwnedDeviceAcquisition(this.deviceAllocator,this.store,device,{signal:allocationSignal});
          session=await waitForBatchWork(acquisition.result,allocationSignal);
          const environment=value.environmentScope==='batch'?new BatchEnvironmentScope(this.store,operationId,session):undefined,preparation=new BatchPreparationScope(operationId,session);
          await this.store.event(operationId,'batch_device_acquired',{deviceId,sessionId:session.id});
          for(const item of runs){
            if(controller.signal.aborted)break;
            const began=performance.now();await this.store.event(operationId,'batch_run_started',{index:item.index,deviceId,planId:item.prepared.plan.id,scenarioId:item.prepared.scenario?.id});
            const report=await this.executeRun(item.prepared.value,false,undefined,controller.signal,undefined,undefined,{prepared:item.prepared,session,network,id:operationId,environment,preparation});
            const completedReport:BatchReport={index:item.index,deviceId,planId:report.planId,scenarioId:item.prepared.scenario?.id,reportId:report.id,attemptId:report.attemptId,verdict:report.verdict,durationMs:performance.now()-began};
            result.reports.push(completedReport);
            if(preparation.failed||environment?.failed||network.failed||session.pendingWork||report.caseResults.some(c=>c.outcome==='action_unknown'||c.codeCleanup&&c.codeCleanup!=='complete'))stop('Native work, environment, Mock activation, action outcome or cleanup remains unsettled; no later batch input was dispatched');
            if(value.stopOnFailure&&report.verdict!=='passed')stop('A batch input did not pass');
            const attempt=await this.store.get<RunAttempt>('run-attempts',report.attemptId);
            if(attempt.cleanup?.status!=='complete')stop('Native work, Mock activation, action outcome or cleanup remains unsettled; no later batch input was dispatched');
            await this.store.event(operationId,'batch_run_completed',completedReport);await save();
            if(controller.signal.aborted)break;
          }
        }catch(error){stop(error instanceof Error?error.message:String(error));throw error;}
        finally{
          if(acquisition)try{
            const pending=!acquisition.settled,closing=acquisition.close({timeoutMs:value.cleanupTimeoutMs,onCleanupFailure:async(owner,error)=>{this.cleanupSessions.set(operationId+'_'+deviceId,owner);await this.store.event(operationId,'batch_cleanup_failed',{deviceId,sessionId:owner.id,error:String(error)});}});
            if(pending)this.trackCleanup(operationId+'_'+deviceId,deviceId,acquisition.cleanupCompletion!);
            await closing;
          }catch(error){if(session)this.cleanupSessions.set(operationId+'_'+deviceId,session);result.cleanup.errors.push(String(error));}
        }
      }));
      const errors=outcomes.filter((o):o is PromiseRejectedResult=>o.status==='rejected').map(o=>String(o.reason));
      if(errors.length)result.error=errors.join('; ');
      result.status=controller.signal.aborted?'stopped':'completed';
    }catch(error){result.status='failed';result.error=error instanceof Error?error.message:String(error);}
    finally{
      clearTimeout(timer);
      const finalizationBegan=performance.now();
      if(executionBegan===undefined)result.timings!.preparationMs=finalizationBegan-began;
      else result.timings!.executionMs=finalizationBegan-executionBegan;
      result.phase='cleanup';try{await save();}catch(error){result.status='failed';result.error='Batch progress persistence failed: '+String(error);}
      try{await network.close();}catch(error){result.cleanup.errors.push(String(error));}
      if(controller.signal.aborted&&!stopReason){stopReason='Batch cancelled';result.status='cancelled';}
      const completed=new Set(result.reports.map(r=>r.index));result.reports.sort((a,b)=>a.index-b.index);
      result.unexecuted=value.runs.flatMap((run,index)=>completed.has(index)?[]:[{index,deviceId:run.deviceId,reason:stopReason??result.error??'Batch did not dispatch this input'}]);
      result.cleanup.status=result.cleanup.errors.length?'failed':'complete';result.finishedAt=new Date().toISOString();
      if(result.cleanup.status==='failed'&&result.status==='completed')result.status='failed';
      result.verdict=aggregate([...result.reports,...(result.status!=='completed'||result.error||result.unexecuted.length||result.cleanup.errors.length?[{verdict:'inconclusive' as const}]:[])]);
      result.phase='finished';result.timings!.finalizationMs=performance.now()-finalizationBegan;result.timings!.totalMs=performance.now()-began;
      try{await save();await this.store.event(operationId,'batch_finished',{status:result.status,verdict:result.verdict,cleanup:result.cleanup,timings:result.timings});}finally{this.activeOperations.delete(operationId);}
    }
    return result;
  }

  private async executeSuite(input:unknown) {
    await this.assertCurrentRuntime();
    const value=z.object({config:z.string().min(1),selection:RunSelectionSchema.default({})}).strict().parse(input);
    const operationId=id('suite'),controller=new AbortController(),startedAt=new Date().toISOString(),owner=this.operationOwner();
    this.activeOperations.set(operationId,{kind:'suite',controller,startedAt,label:path.basename(value.config)});
    try {
      await this.store.put('suite-results',operationId,{id:operationId,config:value.config,startedAt,owner,status:'running'});
      const output=await executeSuite({admitMock:(input,signal)=>this.admitScenario(input,signal?AbortSignal.any([controller.signal,signal]):controller.signal),allocate:(criteria,signal,timeoutMs)=>this.devicePool.reserve(this.store,criteria,{signal,timeoutMs}),call:<T>(method:string,input?:unknown)=>this.dispatch(method,input) as Promise<T>,executeCode:(input,execute,signal,reservation)=>this.executeRun(input,false,execute,AbortSignal.any([controller.signal,signal]),reservation,operationId)},value.config,value.selection,controller.signal);
      await this.store.put('suite-results',operationId,{id:operationId,config:value.config,startedAt,owner,finishedAt:new Date().toISOString(),status:output.report.status,...output});
      return{...output,id:operationId};
    } catch(error) {
      await this.store.put('suite-results',operationId,{id:operationId,config:value.config,startedAt,owner,finishedAt:new Date().toISOString(),status:controller.signal.aborted?'cancelled':'failed',error:error instanceof Error?error.message:String(error)});
      throw error;
    } finally { this.activeOperations.delete(operationId); }
  }

  private async explore(input: unknown) {
    await this.assertCurrentRuntime();
    const operationId=id('exploration'),controller=new AbortController();
    this.activeOperations.set(operationId,{kind:'exploration',controller,startedAt:new Date().toISOString(),label:'智能探索'});
    try{
      const value = ExplorationInputSchema.parse(input), project = freezeRunProject(await freezeNetworkSchema(this.store,await this.project(value.projectId),(runId,options)=>this.createNetworkWorker(runId,options),controller.signal)), profile = this.profiles.profileFor(project.profileId);
      controller.signal.throwIfAborted();
      const model = this.modelFactory(project, profile);
      if (!model) throw new Error('Intelligent exploration requires an explicitly configured project model');
      return await new ExplorationCoordinator(this.store, profile, model, {signal:controller.signal,traceId:operationId,deviceAllocator:this.deviceAllocator,screenTextProviderFactory:this.screenTextProviderFactory,onCleanupFailure:(id,session)=>this.cleanupSessions.set(id,session),onCleanupPending:(id,device,completion)=>this.trackCleanup(id,device.id,completion)}).explore(value, project);
    }finally{this.activeOperations.delete(operationId);}
  }

  private async freeze(input: unknown) {
    const value = FreezeExplorationInputSchema.parse(input);
    for (const sourceId of value.sourceIds) await this.store.get<SourceDocument>('sources', sourceId);
    const trace = ExplorationTraceSchema.parse(await this.store.get<ExplorationTrace>('explorations', value.explorationId));
    const project = ProjectSchema.parse({...trace.projectSnapshot,updatedAt:trace.startedAt}), profile = this.profiles.profileFor(project.profileId);
    const {request, plan} = freezeExploration(value, trace, project, profile);
    await this.store.put('test-requests', request.id, request, true);
    await this.store.put('test-plans', plan.id, plan, true);
    return plan;
  }

  private async validateOwnedScenario(scenario: Scenario) {
    validateScenario(scenario);
    const project = await this.project(scenario.projectId);
    this.profiles.profileFor(project.profileId).validateScenario(scenario);
    return scenario;
  }

  private publicObservation(observation: Observation) {
    return {
      ...observation,
      screenshot: observation.screenshot,
      tree: observation.tree,
      elementCount: observation.elements.length,
      health: assessObservationHealth(observation),
    };
  }

  private async describeArtifacts(input:unknown){
    const {paths}=z.object({paths:z.array(ArtifactPathSchema).max(500)}).strict().parse(input);
    return Promise.all(paths.map(async relative=>{const owned=await this.store.ownedArtifact(relative),hash=createHash('sha256');await new Promise<void>((resolve,reject)=>{const stream=createReadStream(owned.path);stream.on('data',chunk=>hash.update(chunk));stream.once('error',reject);stream.once('end',resolve);});return{path:relative,size:owned.size,sha256:hash.digest('hex')};}));
  }

  private async deviceOperation(input:unknown){
    await this.assertCurrentRuntime();
    const request=DeviceOperationSchema.parse(input),device=(await this.deviceAllocator.list()).find(d=>d.id===request.deviceId);
    if(!device||!['device','driver_unavailable'].includes(device.status))throw new ActionRejectedError('Selected device is not online or authorized');
    const capability=[...describeApplicationOperations(device),...describeSystemOperations(device)].find(c=>c.operation===request.operation)!;
    if(capability.availability!=='available')throw Object.assign(new Error('Device operation requires platform setup'),{code:'UNSUPPORTED_CAPABILITY'});
    const operationId=id('device_operation'),controller=new AbortController();this.activeOperations.set(operationId,{kind:'device',controller,startedAt:new Date().toISOString(),label:'设备操作'});
    let owner:DeviceSession|undefined,failure:unknown;
    try{
      owner=await DeviceSession.acquire(this.deviceAllocator,this.store,device,{signal:controller.signal,onCleanupFailure:session=>{this.cleanupSessions.set(operationId,session);}});
      controller.signal.throwIfAborted();
      await this.store.event(operationId,'device_operation_started',{request:request.operation==='clipboard.write'?{...request,text:'[WITHHELD]'}:request,device});
      const result=await owner.run(()=>deviceOperation(device,owner!.driver,request,controller.signal,owner!.ownership));
      await this.store.event(operationId,'device_operation_completed',{result:request.operation==='clipboard.read'?{text:'[WITHHELD]'}:result});
      return{operationId,deviceId:device.id,operation:request.operation,result,cancellationRequested:controller.signal.aborted};
    }catch(error){failure=error;await this.store.event(operationId,'device_operation_failed',{message:error instanceof Error?error.message:String(error)});throw error;}
    finally{
      try{if(owner)await owner.close();}catch(error){this.cleanupSessions.set(operationId,owner!);if(failure)throw new AggregateError([failure,error],(failure instanceof Error?failure.message:String(failure))+'; device cleanup remains pending',{cause:failure});throw error;}
      finally{this.activeOperations.delete(operationId);}
    }
  }

  private async helperOperation(input:unknown,install:boolean){
    await this.assertCurrentRuntime();
    const {deviceId}=z.object({deviceId:z.string()}).strict().parse(input),device=(await this.deviceAllocator.list()).find(candidate=>candidate.id===deviceId);
    if(!device||device.platform!=='android'||device.status!=='device')throw new ActionRejectedError('Helper operation requires an online Android device');
    const operationId=id('helper_operation'),controller=new AbortController();this.activeOperations.set(operationId,{kind:'device',controller,startedAt:new Date().toISOString(),label:'设备操作'});
    let owner:DeviceSession|undefined,failure:unknown;
    try{
      owner=await DeviceSession.acquire(this.deviceAllocator,this.store,device,{signal:controller.signal,onCleanupFailure:session=>{this.cleanupSessions.set(operationId,session);}});
      if(!(owner.driver instanceof AndroidDriver))throw new ActionRejectedError('Helper operation requires the local Android driver');
      const driver=owner.driver;controller.signal.throwIfAborted();
      await this.store.event(operationId,'helper_operation_started',{deviceId,operation:install?'install':'status'});
      const result=await owner.run(()=>install?installHelper(device,driver):helperStatus(device,driver));
      controller.signal.throwIfAborted();await this.store.event(operationId,'helper_operation_completed',{ready:result.ready});
      return result;
    }catch(error){failure=error;await this.store.event(operationId,'helper_operation_failed',{message:error instanceof Error?error.message:String(error)});throw error;}
    finally{
      try{if(owner)await owner.close();}
      catch(cleanup){
        this.cleanupSessions.set(operationId,owner!);
        await this.store.event(operationId,'helper_cleanup_failed',{deviceId,sessionId:owner!.id});
        throw Object.assign(new AggregateError(failure?[failure,cleanup]:[cleanup],`Helper cleanup incomplete; retry ${operationId}`),{code:'RECOVERY_REQUIRED',diagnostic:{operationId,deviceId}});
      }
      finally{this.activeOperations.delete(operationId);}
    }
  }

  private async readDebugObservation(driver:Driver,options:ObservationOptions,eventOwner?:string,execution?:InspectorExecution,retryTransitions=true){
    const deadline=Date.now()+15000;
    for(;;){
      execution?.assertBudget();
      try{return await driver.observe(options);}
      catch(error){
        if(!retryTransitions||!(error instanceof ObservationUnavailableError)||Date.now()>=deadline)throw error;
        if(eventOwner)await this.store.event(eventOwner,'debug_observation_unavailable',{code:error.code,message:error.message});
        execution?.assertBudget();
        await new Promise(resolve=>setTimeout(resolve,Math.min(100,Math.max(1,deadline-Date.now()))));
      }
    }
  }

  private async openDebug(input: unknown,connection:'launch'|'attach') {
    await this.assertCurrentRuntime();
    const value = z.object({deviceId: z.string().min(1), appId: z.string().regex(/^[A-Za-z0-9_.-]+$/), restartApp: z.boolean().optional(),screenshot:z.boolean().default(true),tree:z.boolean().default(true),request:ObservationRequestSchema.optional()}).strict().parse(input);
    if(connection==='attach'&&value.restartApp!==undefined)throw new ActionRejectedError('Attaching a current window does not accept restartApp');
    const device = (await this.deviceAllocator.list()).find(candidate => candidate.id === value.deviceId);
    if (!device || device.status !== 'device') throw new Error('Selected device is not ready');
    const sessionId=id('debug');
    const owner=await DeviceSession.acquire(this.deviceAllocator,this.store,device,{onCleanupFailure:session=>{this.cleanupSessions.set(sessionId,session);}});
    const driver=owner.driver;
    try {
      if(driver.runTask)await driver.runTask({id:sessionId,title:connection==='attach'?'连接当前窗口':'交互调试',appId:value.appId,phase:'connected'});
      let launch:Awaited<ReturnType<Driver['launch']>>=undefined,attached:Observation|void=undefined;
      if(connection==='attach'){
        if(!driver.attach)throw new UnsupportedDeviceOperation('Current-window attachment is unavailable for this driver');
        attached=await driver.attach(value.appId,{screenshot:value.screenshot,tree:value.tree,request:value.request});
      }else launch=await driver.launch(value.appId,value.restartApp??false);
      const observation = attached??await this.readDebugObservation(driver,{screenshot:value.screenshot,tree:value.tree,request:value.request},owner.id);
      if (observation.appId !== value.appId) throw new ActionRejectedError(`Foreground App is ${observation.appId || '(unknown)'}, expected ${value.appId}`);
      const observationError=debugObservationError(observation);
      const session: DebugSession = {id: sessionId, device, appId: value.appId, connection, driver, owner, observation, startedAt: new Date().toISOString(),needsObservation:Boolean(observationError),observationError,outcomeUnknown:false};
      await this.store.event(session.id, 'debug_started', {nativeSessionId:owner.id,serviceOwner:this.operationOwner(),device, appId: value.appId, connection, launch});
      this.debugSessions.set(session.id, session);
      driver.controlSignal?.addEventListener('abort',()=>{session.needsObservation=true;session.observationError='Phone stopped the task or its control lease expired';void this.closeDebug(session.id).catch(async error=>{await this.store.event(session.id,'run_local_stop_cleanup_pending',{error:String(error)});});},{once:true});
      return {sessionId: session.id,nativeSessionId:owner.id,serviceOwner:this.operationOwner(), device, appId: value.appId, connection, observation: this.publicObservation(observation),...(observationError?{requiresObservation:true,observationError}:{})};
    } catch (error) {
      try{await owner.close();}catch(cleanup){const key=id('cleanup');this.cleanupSessions.set(key,owner);throw new AggregateError([error,cleanup],`Device startup failed; cleanup retained as ${key}`);}
      throw error;
    }
  }

  private debugSession(input: unknown) {
    const sessionId = z.string().min(1).parse(input);
    const session = this.debugSessions.get(sessionId);
    if (!session) throw new Error('Unknown debug session');
    return session;
  }

  private queuedSession<T>(input:unknown, operation:()=>Promise<T>) {
    const {sessionId}=z.object({sessionId:z.string().min(1)}).parse(input);
    return this.debugSession(sessionId).owner.run(operation);
  }

  private async debugObserve(input: unknown,execution?:InspectorExecution) {
    const value = z.object({sessionId: z.string().min(1), sinceObservationId:z.string().optional(), screenshot: z.boolean().default(true), tree: z.boolean().default(true),completeTree:z.boolean().default(false),request:ObservationRequestSchema.optional()}).strict().parse(input);
    const session = this.debugSession(value.sessionId);
    const previous=session.observation;
    execution?.stage('observation');
    session.needsObservation=true;
    let observation:Observation;
    try{
      observation=await this.readDebugObservation(session.driver,{screenshot:value.screenshot,tree:value.tree,completeTree:value.completeTree,request:value.request},session.id,execution);
      if(observation.appId!==session.appId)throw new ActionRejectedError(`Foreground App is ${observation.appId||'(unknown)'}, expected ${session.appId}`);
    }catch(error){session.observationError=error instanceof Error?error.message:String(error);throw error;}
    const observationError=debugObservationError(observation);
    session.observation = observation;session.observationError=observationError;
    try{await this.store.event(session.id, 'debug_observation', {id: observation.id, appId: observation.appId, at: observation.at, health: assessObservationHealth(observation)});}
    catch(error){session.observationError=error instanceof Error?error.message:String(error);throw error;}
    session.needsObservation=Boolean(observationError);
    const satisfaction=observationError?{requiresObservation:true,observationError}:{};
    if(value.sinceObservationId===undefined)return{sessionId:session.id,observation:this.publicObservation(observation),...satisfaction};
    const completeProjection=(frame:Observation)=>{const view=modelObservation(frame,false);return!view.omittedElements&&!view.truncatedFields;};
    const delta=diffObservation(value.sinceObservationId===previous.id&&completeProjection(previous)&&completeProjection(observation)?previous:undefined,observation);
    // A delta is still a public observation result. Keep the health projection
    // beside it so clients never have to infer whether the current frame is
    // complete, ambiguous or usable from element changes alone.
    return{sessionId:session.id,delta,health:assessObservationHealth(observation),...satisfaction};
  }

  private assertDebugObservationAllowed(session:DebugSession){
    if(session.screen?.paused)throw new ActionRejectedError('Screen text is paused with the private device preview');
    if(session.inspectorBatch&&!session.inspectorBatch.complete)throw new ActionRejectedError('Inspector batch is still in flight');
    if(session.screenTextCleanupPending)throw new ActionRejectedError('Host OCR cleanup is unconfirmed; close this session before recognition or input');
  }

  private async readDebugText(session:DebugSession,config:ScreenTextConfig,provider:ScreenTextProvider,operationId:string,execution:InspectorExecution,budget:ExecutionBudget,providerDeadline:()=>number,source?:Observation,savedImage?:string){
    this.assertDebugObservationAllowed(session);budget.check();
    const captureBegan=performance.now(),observation=source??await this.readDebugObservation(session.driver,{request:{image:'screen'}},session.id,execution),captureMs=source?0:performance.now()-captureBegan;
    budget.check();if(observation.appId!==session.appId||observation.deviceId!==session.device.id)throw new ActionRejectedError('Screen text device or foreground differs from the owned App');
    const capture=screenTextCapture(observation,session.device.platform);
    let raw:Awaited<ReturnType<typeof provider.recognize>>;
    try{raw=await provider.recognize({png:Buffer.from(observation.screenshot!,'base64'),capture,config,deadline:providerDeadline(),signal:budget.signal});}
    catch(error){session.screenTextCleanupPending=true;throw new ActionRejectedError('Host OCR did not provide a typed terminal receipt; close this session before input',{cause:error});}
    if(raw.issue?.stage==='cleanup')session.screenTextCleanupPending=true;
    budget.check();const persistenceBegan=performance.now(),result=validateScreenTextResult(raw,observation,config,session.device.platform);
    const imageArtifact=savedImage??await this.store.blob(session.id,observation.id+'.png',Buffer.from(observation.screenshot!,'base64'));
    const textArtifact=await this.store.blob(session.id,result.resultId+'.json',JSON.stringify(result));
    budget.check();const event=await this.store.event(session.id,'debug_screen_text',{operationId,observationId:observation.id,resultId:result.resultId,status:result.status,imageArtifact,textArtifact,imageHash:result.imageHash,configHash:result.configHash,nativeSessionId:session.owner.id,readonly:true});
    budget.check();return{observation,result,imageArtifact,textArtifact,evidenceId:event.id,timings:{captureMs,recognitionMs:result.timings.recognitionMs,cleanupMs:result.timings.cleanupMs,persistenceMs:performance.now()-persistenceBegan}};
  }

  private async debugSnapshot(input:unknown){
    await this.assertCurrentRuntime();const value=DebugSnapshotInputSchema.parse(input),session=this.debugSession(value.sessionId);
    this.assertDebugObservationAllowed(session);
    const operationId=id('snapshot'),controller=new AbortController(),budget=new ExecutionBudget('Observation session',value.timeoutMs,controller.signal),began=performance.now();
    const end=()=>Math.min(budget.deadline,Date.now()+Math.max(0,value.timeoutMs-(performance.now()-began)));
    this.activeOperations.set(operationId,{kind:'device',controller,startedAt:new Date().toISOString(),label:'Read one observation session'});
    try{return await session.owner.run(async()=>{
      this.assertDebugObservationAllowed(session);budget.check();
      const execution:InspectorExecution={nativeDeadline:end(),assertBudget:()=>budget.check(),stage:()=>{},dispatched:()=>{},settled:()=>{},failed:()=>{}};
      let provider:ScreenTextProvider|undefined,imageArtifact:string|undefined;
      const result=await observeSession(value.observation,{device:session.device,appId:session.appId,deadline:execution.nativeDeadline,signal:budget.signal,
        observe:request=>this.readDebugObservation(session.driver,{request},session.id,execution,false),
        recognize:async(observation,config,deadline)=>{const read=await this.readDebugText(session,config,provider??=this.screenTextProviderFactory(session.owner.ownership),operationId,execution,budget,()=>Math.min(deadline,end()),observation,imageArtifact);imageArtifact=read.imageArtifact;return{result:read.result,evidenceId:read.evidenceId};},
      });budget.check();
      const artifact=await this.store.blob(session.id,result.id+'.json',JSON.stringify(result));budget.check();
      await this.store.event(session.id,'observation_session',{session:observationSessionSummary(result),observationId:result.observationId,operationId,nativeSessionId:session.owner.id,path:artifact,readonly:true});budget.check();
      return{sessionId:session.id,nativeSessionId:session.owner.id,operationId,snapshot:result,artifact,readonly:true,requiresObservation:session.needsObservation,outcomeUnknown:session.outcomeUnknown};
    });}catch(error){await this.store.event(session.id,'observation_session_failed',{operationId,readonly:true,error:String(error)});throw error;}
    finally{budget.close();this.activeOperations.delete(operationId);}
  }

  private async debugScreenText(input:unknown){
    await this.assertCurrentRuntime();const value=DebugScreenTextInputSchema.parse(input),session=this.debugSession(value.sessionId);
    const allowed=()=>this.assertDebugObservationAllowed(session);
    allowed();const operationId=id('screen_text'),controller=new AbortController(),budget=new ExecutionBudget('screen text',value.timeoutMs,controller.signal),began=performance.now();
    this.activeOperations.set(operationId,{kind:'device',controller,startedAt:new Date().toISOString(),label:'Read current screen text'});
    try{return await session.owner.run(async()=>{
      allowed();budget.check();
      const execution:InspectorExecution={nativeDeadline:Date.now()+Math.max(0,value.timeoutMs-(performance.now()-began)),assertBudget:()=>budget.check(),stage:()=>{},dispatched:()=>{},settled:()=>{},failed:()=>{}};
      const provider=this.screenTextProviderFactory(session.owner.ownership);
      let last: {observation:Observation;result:Awaited<ReturnType<typeof provider.recognize>>;imageArtifact:string;textArtifact:string}|undefined;
      const read=async(end:number)=>{
        allowed();budget.check();const sampleExecution={...execution,nativeDeadline:Math.min(execution.nativeDeadline,end)};
        const result=await this.readDebugText(session,value.config,provider,operationId,sampleExecution,budget,()=>Math.min(end,Date.now()+Math.max(0,value.timeoutMs-(performance.now()-began))));
        last=result;return result;
      };
      const conditions=value.queries?await readScreenTextConditions({config:value.config,queries:value.queries,...(value.pollIntervalMs===undefined?{}:{wait:{timeoutMs:value.timeoutMs,pollIntervalMs:value.pollIntervalMs}})},{deadline:execution.nativeDeadline,signal:budget.signal,read}):undefined;
      if(!value.queries)await read(execution.nativeDeadline);
      budget.check();
      if(!last)throw new ActionRejectedError('No screen text capture was obtained within the original budget');
      if(conditions)await this.store.event(session.id,'debug_screen_text_conditions',{operationId,nativeSessionId:session.owner.id,readonly:true,...conditions,result:conditions.result?{resultId:conditions.result.resultId,capture:conditions.result.capture,imageHash:conditions.result.imageHash}:undefined});
      budget.check();
      // Text conditions do not replace native coverage or reconcile unknown input.
      return{sessionId:session.id,nativeSessionId:session.owner.id,operationId,observation:this.publicObservation(last.observation),result:last.result,imageArtifact:last.imageArtifact,textArtifact:last.textArtifact,conditions,readonly:true,requiresObservation:session.needsObservation,outcomeUnknown:session.outcomeUnknown};
    });}catch(error){await this.store.event(session.id,'debug_screen_text_failed',{operationId,code:budget.signal.aborted?'SCREEN_TEXT_CANCELLED':'SCREEN_TEXT_REJECTED',readonly:true});throw error;}
    finally{budget.close();this.activeOperations.delete(operationId);}
  }

  private debugScreenState(session:DebugSession,screen:DebugScreen,lastEventId=0){
    return{sessionId:session.id,deviceId:session.device.id,platform:session.device.platform,appId:session.appId,streamId:screen.streamId,paused:screen.paused,stopped:screen.stopped,source:screen.source?.source,mode:screen.source?.mode,droppedFrames:screen.source?.droppedFrames?.(),quality:screen.source?.quality?.(),activity:{pendingWork:session.owner.pendingWork,requiresObservation:session.needsObservation,outcomeUnknown:session.outcomeUnknown,cleanupPending:Boolean(screen.cleanupPending),batch:session.inspectorBatch?this.inspectorBatchState(session.inspectorBatch):undefined,semanticObservationAt:session.observation.at},events:screen.events.filter(event=>event.id>lastEventId)};
  }

  private async screenOperation<T>(screen:DebugScreen,operation:()=>Promise<T>):Promise<T>{
    const pending=screen.tail.then(operation,operation);screen.tail=pending.then(()=>undefined,()=>undefined);return pending;
  }

  private debugScreen(session:DebugSession){
    return session.screen??={streamId:id('screen'),paused:false,stopped:false,registered:false,tail:Promise.resolve(),events:[],eventSequence:0};
  }

  private clearScreenLease(screen:DebugScreen){clearTimeout(screen.leaseTimer);screen.leaseTimer=undefined;}

  private armScreenLease(session:DebugSession,screen:DebugScreen){
    this.clearScreenLease(screen);
    const timer=setTimeout(()=>{void this.screenOperation(screen,async()=>{
      // An expiry already queued behind a renewed request cannot close its source.
      if(screen.leaseTimer!==timer)return;
      this.clearScreenLease(screen);const source=screen.source;if(!source)return;
      try{await source.close();}catch(error){screen.cleanupPending=true;throw error;}
      if(screen.source===source){screen.source=undefined;screen.streamId=id('screen');screen.cleanupPending=false;}
      await this.store.event(session.id,'debug_screen_lease_expired',{});
    }).catch(()=>{});},5000);screen.leaseTimer=timer;timer.unref();
  }

  private screenFailure(error:unknown,screen:DebugScreen,source?:DeviceFrameSource,cleanup?:unknown){
    const diagnostic={source:source?.source,streamId:screen.streamId,cleanupConfirmed:!screen.cleanupPending,nextAction:screen.cleanupPending?'close_session':'resume_preview'};
    return Object.assign(cleanup?new AggregateError([error,cleanup],'Live screen cleanup remains unconfirmed; close the session before resuming'):new Error(screen.cleanupPending?'Live screen cleanup remains unconfirmed; close the session before resuming':`Live screen source failed: ${error instanceof Error?error.message:String(error)}; resolve the cause before explicitly resuming`,{cause:error}),{code:screen.cleanupPending?'RECOVERY_REQUIRED':'FRAME_SOURCE_FAILED',diagnostic:{...diagnostic,cause:error instanceof Error?error.message:String(error)}});
  }

  private async openDebugScreen(session:DebugSession,screen:DebugScreen){
    if(screen.cleanupPending)throw this.screenFailure(new Error('Source cleanup is pending'),screen,screen.source);
    if(screen.paused||screen.stopped)return;
    if(!session.driver.openFrameSource)throw new ActionRejectedError('Selected device has no live screen source');
    if(!screen.registered){
      await session.owner.addCleanup('live-screen:'+session.id,async()=>{this.clearScreenLease(screen);const source=screen.source;try{await source?.close();}catch(error){screen.cleanupPending=true;throw error;}if(screen.source===source){screen.source=undefined;screen.cleanupPending=false;}},session.id);
      screen.registered=true;
    }
    if(!screen.source){screen.source=await session.owner.run(()=>session.driver.openFrameSource!());screen.streamId=id('screen');await this.store.event(session.id,'debug_screen_started',{streamId:screen.streamId,source:screen.source.source,mode:screen.source.mode});}
  }

  private async debugScreenOperation(input:unknown){
    const value=z.object({sessionId:z.string().min(1),action:z.enum(['start','frame','pause','resume','stop']),streamId:z.string().min(1).optional(),afterSequence:z.number().int().nonnegative().optional(),lastEventId:z.number().int().nonnegative().default(0),timeoutMs:z.number().int().min(100).max(10000).default(2500)}).strict().parse(input),session=this.debugSession(value.sessionId),screen=this.debugScreen(session);
    return this.screenOperation(screen,async()=>{
      if(value.action==='pause'||value.action==='stop'){
        this.clearScreenLease(screen);screen.paused=value.action==='pause';screen.stopped=value.action==='stop';const source=screen.source;try{await source?.close();}catch(error){screen.cleanupPending=true;throw this.screenFailure(error,screen,source);}if(screen.source===source){screen.source=undefined;screen.cleanupPending=false;}screen.streamId=id('screen');screen.events=[];
        await this.store.event(session.id,value.action==='pause'?'debug_screen_paused':'debug_screen_stopped',{});return this.debugScreenState(session,screen,value.lastEventId);
      }
      if(screen.cleanupPending)throw this.screenFailure(new Error('Source cleanup is pending'),screen,screen.source);
      if(value.action==='resume'){screen.paused=false;screen.stopped=false;await this.openDebugScreen(session,screen);this.armScreenLease(session,screen);await this.store.event(session.id,'debug_screen_resumed',{streamId:screen.streamId});return this.debugScreenState(session,screen,value.lastEventId);}
      if(value.action==='start'){screen.paused=false;screen.stopped=false;await this.openDebugScreen(session,screen);this.armScreenLease(session,screen);return this.debugScreenState(session,screen,value.lastEventId);}
      if(screen.paused||screen.stopped)return this.debugScreenState(session,screen,value.lastEventId);
      this.clearScreenLease(screen);await this.openDebugScreen(session,screen);const source=screen.source!;
      // Sequence numbers belong to one frame source, including after lease expiry.
      const request={afterSequence:value.streamId===screen.streamId?value.afterSequence:undefined,timeoutMs:value.timeoutMs};
      let frame:DeviceFrame,dimensions:{width:number;height:number};
      try{frame=source.mode==='snapshot'?await session.owner.run(()=>source.next(request)):await source.next(request);dimensions=frameDimensions(frame);}
      catch(error){
        if(source.mode==='continuous'&&error instanceof FrameWaitTimeoutError&&error.diagnostic.deviceId===session.device.id&&error.diagnostic.source===source.source){
          this.armScreenLease(session,screen);
          return{...this.debugScreenState(session,screen,value.lastEventId),waiting:{code:error.code,afterSequence:error.diagnostic.afterSequence,timeoutMs:error.diagnostic.timeoutMs}};
        }
        try{await source.close();if(screen.source===source){screen.source=undefined;screen.cleanupPending=false;screen.streamId=id('screen');}}
        catch(cleanup){screen.cleanupPending=true;throw this.screenFailure(error,screen,source,cleanup);}
        throw this.screenFailure(error,screen,source);
      }
      this.armScreenLease(session,screen);
      return{...this.debugScreenState(session,screen,value.lastEventId),frame:{id:`${screen.streamId}_${frame.sequence}`,deviceId:session.device.id,sequence:frame.sequence,receivedAt:frame.receivedAt,mimeType:frame.mimeType,width:dimensions.width,height:dimensions.height,viewport:{width:session.observation.width,height:session.observation.height},pixelToPoint:[session.observation.width/dimensions.width,session.observation.height/dimensions.height],screenshot:frame.bytes.toString('base64')}};
    });
  }

  private noteScreenAction(session:DebugSession,action:z.infer<typeof ActionSchema>,observation:Observation){
    const screen=session.screen;if(!screen||screen.paused||screen.stopped)return;
    let event:DebugScreen['events'][number]|undefined,at=new Date().toISOString();
    if('elementId'in action&&['tap','double_tap','long_press'].includes(action.type)){const element=observation.elements.find(item=>item.id===action.elementId);if(element)event={id:++screen.eventSequence,kind:'tap',at,point:{x:(element.bounds[0]+element.bounds[2])/2,y:(element.bounds[1]+element.bounds[3])/2}};}
    else if(action.type==='tap_point')event={id:++screen.eventSequence,kind:'tap',at,point:{x:action.x*observation.width,y:action.y*observation.height}};
    else if(action.type==='swipe')event={id:++screen.eventSequence,kind:'drag',at,from:{x:action.fromX*observation.width,y:action.fromY*observation.height},to:{x:action.toX*observation.width,y:action.toY*observation.height}};
    if(event)screen.events.push(event);if(screen.events.length>32)screen.events.splice(0,screen.events.length-32);
  }

  private async debugAct(input: unknown,execution?:InspectorExecution) {
    const value = z.object({sessionId: z.string().min(1), action: ActionSchema,screenshot:z.boolean().default(true),tree:z.boolean().default(true),request:ObservationRequestSchema.optional()}).strict().parse(input);
    const session = this.debugSession(value.sessionId);
    if(value.action.type==='fill'&&value.action.sensitive)throw new ActionRejectedError('Sensitive input requires a Wright fillSecret context');
    if(session.screenTextCleanupPending)throw new ActionRejectedError('Host OCR cleanup is unconfirmed; close this session before input');
    if(session.outcomeUnknown)throw new ActionRejectedError('Previous action outcome is unknown; close this session before continuing');
    if(session.needsObservation)throw new ActionRejectedError('A fresh observation is required before the next action');
    if('observationId' in value.action&&value.action.observationId!==session.observation.id)throw new ActionRejectedError('Observation was replaced; observe before acting');
    const recordedAction=value.action.type==='fill'&&value.action.sensitive?{...value.action,text:'[REDACTED]'}:value.action;
    await this.store.event(session.id, 'debug_action_intent', {action: recordedAction});
    const before=session.observation;
    execution?.assertBudget();
    execution?.stage('action');
    execution?.dispatched();
    try {
      await session.driver.act(value.action, session.observation,execution?{deadline:execution.nativeDeadline}:undefined);
    } catch (error) {
      execution?.failed(error instanceof ActionRejectedError?false:'unknown');
      session.needsObservation=true;
      if(!(error instanceof ActionRejectedError))session.outcomeUnknown=true;
      await this.store.event(session.id, 'debug_action_failed', {type: value.action.type,dispatched:error instanceof ActionRejectedError?false:'unknown', outcome: 'not_replayed', error: error instanceof Error ? error.message : String(error)});
      throw error instanceof ActionRejectedError?error:new UnknownActionOutcomeError(error instanceof Error?error.message:String(error),{cause:error});
    }
    execution?.settled();
    this.noteScreenAction(session,value.action,before);
    if(value.action.type==='switch_context')session.appId=value.action.appId;
    session.needsObservation=true;await this.store.event(session.id,'debug_action_completed',{type:value.action.type});
    execution?.stage('post_action_observation');
    try{
      const observation=await session.driver.observe({screenshot:value.screenshot,tree:value.tree,request:value.request});
      if(observation.appId!==session.appId)throw new ActionRejectedError(`Foreground App is ${observation.appId||'(unknown)'}, expected ${session.appId}`);
      const observationError=debugObservationError(observation);
      session.observation=observation;session.needsObservation=Boolean(observationError);session.observationError=observationError;
      if(observationError){
        await this.store.event(session.id,'debug_post_action_observation_failed',{type:value.action.type,id:observation.id,error:observationError,coverage:observation.coverage});
        return{sessionId:session.id,observation:this.publicObservation(observation),requiresObservation:true,observationError};
      }
      await this.store.event(session.id,'debug_post_action_observation',{id:observation.id,appId:observation.appId,at:observation.at});
      return{sessionId:session.id,observation:this.publicObservation(observation),requiresObservation:false};
    }
    catch(error){session.needsObservation=true;session.observationError=error instanceof Error?error.message:String(error);await this.store.event(session.id,'debug_post_action_observation_failed',{type:value.action.type,error:session.observationError});return{sessionId:session.id,observation:this.publicObservation(session.observation),requiresObservation:true,observationError:session.observationError};}
  }

  private inspectorState(session:DebugSession){
    if(!session.inspector)throw new Error('Session is not an Inspector session');
    return{
      sessionId:session.id,device:session.device,appId:session.appId,startedAt:session.startedAt,
      observation:this.publicObservation(session.observation),candidates:inspectObservation(session.observation),
      recordingId:session.id,title:session.inspector.title,generatedCode:renderInspectorTest(session.inspector.title,session.inspector.lines),
      recordedSteps:session.inspector.lines.length,requiresObservation:session.needsObservation,observationError:session.observationError,
      outcomeUnknown:session.outcomeUnknown,pendingBatch:session.inspectorBatch?.inFlight?this.inspectorBatchState(session.inspectorBatch):undefined,
    };
  }

  private async inspectorStart(input:unknown){
    const value=z.object({deviceId:z.string().min(1),appId:z.string().regex(/^[A-Za-z0-9_.-]+$/),restartApp:z.boolean().default(false),title:z.string().trim().min(1).max(200).default('Recorded mobile flow')}).strict().parse(input);
    const started=await this.openDebug({deviceId:value.deviceId,appId:value.appId,restartApp:value.restartApp},'launch');
    const session=this.debugSession((started as {sessionId:string}).sessionId);
    session.inspector={title:value.title,lines:[]};
    await this.persistRecording(session);
    await this.store.event(session.id,'inspector_started',{title:value.title});
    return this.inspectorState(session);
  }

  private async inspectorObserve(input:unknown){
    const value=z.object({sessionId:z.string().min(1),screenshot:z.boolean().default(true),tree:z.boolean().default(true),request:ObservationRequestSchema.optional()}).strict().parse(input);
    await this.debugObserve(value);
    const session=this.debugSession(value.sessionId);await this.persistRecording(session);
    return this.inspectorState(session);
  }

  private async inspectorAct(input:unknown,selectorIntent?:LocatorExpression,execution?:InspectorExecution){
    const value=z.object({sessionId:z.string().min(1),command:InspectorCommandSchema}).strict().parse(input);
    const session=this.debugSession(value.sessionId);
    if(!session.inspector)throw new Error('Session is not an Inspector session');
    const command=value.command,expectation=command.type.startsWith('expect_');
    if(session.screenTextCleanupPending&&!expectation&&command.type!=='observe')throw inspectorRejected('host_cleanup_pending','Host OCR cleanup is unconfirmed; close this session before input');
    if(session.outcomeUnknown&&!expectation&&command.type!=='observe')throw inspectorRejected('action_unknown','Previous action outcome is unknown; close this session before continuing');
    // An element ref identifies the user's chosen semantic intent, not a reusable
    // snapshot. Keep that intent while refreshing and resolving the native tree.
    const selector=selectorIntent??('elementId'in command?inspectObservation(session.observation).find(candidate=>candidate.elementId===command.elementId)?.locator:undefined);
    if('elementId'in command&&!selector)throw inspectorRejected('target_missing','Selected element has no stable semantic locator in the Inspector observation');
    execution?.assertBudget();
    await this.debugObserve({sessionId:session.id,screenshot:true,tree:true,completeTree:true},execution);
    execution?.assertBudget();
    let freshCommand=command,element:Observation['elements'][number]|undefined;
    if(selector){
      if(session.observation.treeError||session.observation.treeErrorCode)throw inspectorRejected('tree_unavailable','UI tree is unavailable; the Inspector cannot prove target state');
      const matches=locateObservation(session.observation,selector);
      if(matches.length>1)throw inspectorRejected('ambiguous_target','Inspector target is ambiguous in the fresh observation');
      element=matches[0];
      if(!element&&session.observation.treeComplete!==true)throw inspectorRejected('incomplete_tree','Incomplete UI tree cannot prove target absence');
      if(!element&&!(command.type==='expect_visible'&&!command.visible))throw inspectorRejected('target_missing','Inspector target is missing from the fresh observation');
      if(element&&'elementId'in command)freshCommand={...command,elementId:element.id};
    }
    const compiled=compileInspectorCommand(freshCommand,session.observation,{selector});
    if(expectation){
      const actual=command.type==='expect_visible'?element?(element.visible===undefined?undefined:Boolean(targetRect({...element,enabled:true},session.observation))):false:command.type==='expect_enabled'?element?.enabled:command.type==='expect_checked'?element?.checked:command.type==='expect_text'?element?.textAvailable===false?undefined:element?.text:undefined;
      const expected=command.type==='expect_visible'?command.visible:command.type==='expect_enabled'?command.enabled:command.type==='expect_checked'?command.checked:command.type==='expect_text'?command.text:undefined;
      if(actual===undefined)throw inspectorRejected('unknown_state','Native observation does not expose the requested target state');
      const passed=command.type==='expect_text'&&command.negated?actual!==expected:actual===expected;
      if(!passed)throw inspectorRejected('expectation_failed',`Inspector expectation does not match the fresh observation (expected ${JSON.stringify(expected)}, actual ${JSON.stringify(actual)})`);
      execution?.settled();
    }else{
      if(compiled.kind==='action')await this.debugAct({sessionId:session.id,action:compiled.action},execution);
      else execution?.settled();
    }
    execution?.stage('recording');
    session.inspector.lines.push(compiled.code);
    try{await this.persistRecording(session);}catch(error){session.needsObservation=true;throw error;}
    await this.store.event(session.id,'inspector_step_recorded',{kind:compiled.kind,code:compiled.code,observationId:session.observation.id});
    return this.inspectorState(session);
  }

  private inspectorBatchState(progress:InspectorBatchProgress){
    return{id:progress.id,complete:progress.complete,completedSteps:progress.results.length,dispatchedSteps:progress.dispatched.length,dispatchedStepIndices:[...progress.dispatched],rejectedStepIndices:[...progress.rejected],unknownStepIndices:[...progress.unknown],settledSteps:progress.settled.length,settledStepIndices:[...progress.settled],recordedSteps:progress.results.length,stoppedAt:progress.stoppedAt,stopReason:progress.stopReason,error:progress.error,inFlight:progress.inFlight?{...progress.inFlight}:undefined,results:progress.results.map(result=>({...result}))};
  }

  private async inspectorBatch(input:unknown){
    const value=z.object({sessionId:z.string().min(1),steps:z.array(InspectorProgramStepSchema).min(1).max(20),timeoutMs:z.number().int().min(1000).max(120000).default(90000)}).strict().parse(input),session=this.debugSession(value.sessionId);
    if(!session.inspector)throw new Error('Session is not an Inspector session');
    if(session.inspectorBatch)throw inspectorRejected('batch_in_flight','An Inspector batch is still settling; inspect its completed prefix before issuing more commands');
    const progress:InspectorBatchProgress={id:id('batch'),deadline:performance.now()+value.timeoutMs,dispatched:[],rejected:[],unknown:[],settled:[],results:[],inFlight:{step:0,stage:'queued'},complete:false};session.inspectorBatch=progress;
    const snapshot=()=>({...this.inspectorState(session),batch:this.inspectorBatchState(progress)});
    const execution:InspectorExecution={
      nativeDeadline:Date.now()+Math.max(0,progress.deadline-performance.now()),
      assertBudget:()=>{if(performance.now()>=progress.deadline)throw inspectorRejected('time_budget','Inspector batch exceeded its whole-operation time budget');},
      stage:stage=>{if(progress.inFlight)progress.inFlight.stage=stage;},
      dispatched:()=>{progress.dispatched.push(progress.inFlight!.step);},
      settled:()=>{progress.settled.push(progress.inFlight!.step);},
      failed:dispatched=>{const step=progress.inFlight!.step;if(dispatched===false){progress.dispatched=progress.dispatched.filter(index=>index!==step);progress.rejected.push(step);}else progress.unknown.push(step);},
    };
    const operation=session.owner.run(async()=>{
      try{
        for(const [index,step] of value.steps.entries()){
          progress.inFlight={step:index,stage:'observation'};execution.assertBudget();
          // Resolution happens inside inspectorAct after its fresh observation.
          // The placeholder ref is never sent to a driver or written to code.
          const command:InspectorCommand='selector'in step?(()=>{const {selector:_,...rest}=step;return{...rest,elementId:'inspector_selector'} as InspectorCommand;})():step as InspectorCommand;
          const state=await this.inspectorAct({sessionId:session.id,command},'selector'in step?step.selector:undefined,execution);
          progress.results.push({step:index,observationId:state.observation.id,recordedSteps:state.recordedSteps});
          if(state.requiresObservation)throw inspectorRejected('observation_unavailable',state.observationError??'Post-action observation is unavailable; completed input must not be replayed');
          execution.assertBudget();
        }
        progress.complete=true;
      }catch(error){progress.stopReason=(error as {code?:string}).code??(session.outcomeUnknown?'action_unknown':'step_failed');progress.stoppedAt=progress.inFlight?.step;progress.error=error instanceof Error?error.message:String(error);}
      finally{progress.inFlight=undefined;await this.store.event(session.id,'inspector_batch_settled',this.inspectorBatchState(progress));}
      return snapshot();
    });
    // A deadline ends the request's wait, not ownership of dispatched native
    // work. Retain the entire operation for shutdown and reject action replay.
    this.pending.add(operation);
    const settled=()=>{this.pending.delete(operation);if(session.inspectorBatch===progress)session.inspectorBatch=undefined;};void operation.then(settled,settled);
    let timer:ReturnType<typeof setTimeout>|undefined;
    try{return await Promise.race([operation,new Promise<ReturnType<typeof snapshot>>(resolve=>{
      const expire=()=>{const remaining=progress.deadline-performance.now();if(remaining>0){timer=setTimeout(expire,Math.ceil(remaining));return;}progress.complete=false;progress.stopReason='time_budget';progress.stoppedAt=progress.inFlight?.step;resolve(snapshot());};
      timer=setTimeout(expire,Math.ceil(Math.max(0,progress.deadline-performance.now())));
    })]);}
    finally{clearTimeout(timer);}
  }

  private async persistRecording(session:DebugSession,closed=false) {
    if(!session.inspector)throw new Error('Session is not an Inspector session');
    const recording=RecordingSchema.parse({id:session.id,title:session.inspector.title,appId:session.appId,platform:session.device.platform,lines:session.inspector.lines,generatedCode:renderInspectorTest(session.inspector.title,session.inspector.lines),recordedSteps:session.inspector.lines.length,createdAt:session.startedAt,updatedAt:new Date().toISOString(),closed});
    await this.store.put('inspector-recordings',recording.id,recording);
    return recording;
  }

  private async runRecording(input:unknown) {
    const value=z.object({id:z.string().min(1),deviceId:z.string().min(1),project:ProjectInputSchema}).strict().parse(input);
    const recording=RecordingSchema.parse(await this.store.get('inspector-recordings',value.id));
    if(this.debugSessions.has(recording.id))throw new Error('Close the recording session before running its test');
    if(recording.appId!==value.project.appId||recording.platform!==value.project.platform)throw new Error('Recording and selected project App or platform differ');
    if(!recording.lines.some(line=>line.startsWith('await expect(')))throw new Error('Recording requires an explicit expectation before regression execution');
    const owner=id('recording_run');
    // Retain portable source as the artifact. This execution copy resolves the
    // installed SDK explicitly because a workspace need not contain node_modules.
    const source=recording.generatedCode.replace("'@vilox/wright'",JSON.stringify(import.meta.resolve('@vilox/wright')));
    await this.store.blob(owner,'recording.vilox.ts',source);
    const config=await this.store.blob(owner,'vilox.config.mjs',`export default ${JSON.stringify({testDir:'.',testMatch:['recording.vilox.ts'],reporters:[],targets:[{name:'recording',device:{id:value.deviceId},project:value.project}]})};\n`);
    const result=await this.executeSuite({config:this.store.file(config)});
    await this.store.event(recording.id,'recording_run',{suiteId:result.id});
    return result;
  }

  private async inspectorClose(input:unknown){
    const value=z.object({sessionId:z.string().min(1)}).strict().parse(input),session=this.debugSession(value.sessionId);
    // Persist the user artifact independently of the device session. A failed
    // close retains both the recording and the retryable live owner.
    await this.persistRecording(session);
    await this.closeDebug(session.id);
    const recording=RecordingSchema.parse(await this.store.get('inspector-recordings',session.id));
    return{...this.inspectorState(session),recording,closed:true};
  }

  private async closeDebug(sessionId: string) {
    const pending=this.debugClosings.get(sessionId);if(pending)return pending;
    if(!this.debugSessions.has(sessionId)){try{return await this.store.get('debug-closures',sessionId);}catch(error:any){if(error.code!=='ENOENT')throw error;throw new Error('Unknown debug session');}}
    const task=this.finishDebug(sessionId);this.debugClosings.set(sessionId,task);try{return await task;}finally{this.debugClosings.delete(sessionId);}
  }
  private async finishDebug(sessionId:string){
    const session = this.debugSession(sessionId);
    try {
      await session.owner.close();
      if(session.inspector)await this.persistRecording(session,true);
      await this.store.event(session.id,'debug_closed',{nativeSessionId:session.owner.id,serviceOwner:this.operationOwner(),cleanup:{status:'clean',proof:'device_session_close_completed'}});
    }catch(error){this.cleanupSessions.set(sessionId,session.owner);throw error;}
    this.cleanupSessions.delete(sessionId);
    this.debugSessions.delete(sessionId);
    const receipt={sessionId,nativeSessionId:session.owner.id,closed:true,cleanup:{status:'clean',proof:'device_session_close_completed'}};await this.store.put('debug-closures',sessionId,receipt,true);return receipt;
  }

  private connectionOwner(id:string){
    const debug=[...this.debugSessions.values()].find(session=>session.id===id||session.owner.id===id);
    const owner=debug?.owner??this.cleanupSessions.get(id)??[...this.cleanupSessions.values()].find(session=>session.id===id);
    return{debug,owner};
  }
  private async connectionState(input:unknown){
    const {id}=ConnectionStateInputSchema.parse(input),{debug,owner}=this.connectionOwner(id);
    if(owner){
      let record:z.infer<typeof LocalDriverRecord>|undefined;
      if(owner.device.platform==='android')try{record=LocalDriverRecord.parse(await this.store.get('native-drivers',owner.id));}catch(error:any){if(error.code!=='ENOENT')throw error;}
      return{id,nativeSessionId:owner.id,deviceId:owner.device.id,liveOwner:true,persistence:record?'native-driver-journal':'memory_only',driverState:record?.state,uncertain:record?.uncertain,channel:owner.driver.connectionState?.(),outcomeUnknown:debug?.outcomeUnknown,requiresObservation:debug?.needsObservation};
    }
    const record=LocalDriverRecord.parse(await this.store.get('native-drivers',id));
    return{id,nativeSessionId:record.sessionId,deviceId:record.deviceId,liveOwner:false,channel:record.androidChannel,driverState:record.state,uncertain:record.uncertain,note:'Durable history only. An exited owner or missing port is not native closure proof; this endpoint does not acquire a device.'};
  }
  private async reconcileConnection(input:unknown){
    const {id,wirelessAddress,...request}=ConnectionReconcileInputSchema.parse(input),{debug,owner}=this.connectionOwner(id);
    if(!owner||owner.device.platform!=='android'||!owner.driver.reconcileConnection)throw Object.assign(new ActionRejectedError('Android reconciliation requires the original live owner; inspect connection.state and retained recovery records'),{code:'RECOVERY_REQUIRED'});
    await this.assertCurrentRuntime();
    await this.store.event(id,'android_channel_reconciliation_requested',{nativeSessionId:owner.id,deviceId:owner.device.id,serviceOwner:this.operationOwner(),...request});
    // A new channel makes all old targets stale. Even a failed attempt must not
    // clear the original unknown input or reopen a failed cleanup queue.
    if(debug)debug.needsObservation=true;
    try{
      const receipt=AndroidChannelReceiptSchema.parse(await owner.reconcileConnection(request,wirelessAddress));
      if(receipt.status!=='proved'||!receipt.healthRequestId||!receipt.nativeQuiescent||!receipt.retiredPrevious||receipt.candidateCleanupPending||receipt.requestId!==request.requestId||receipt.expectedGeneration!==request.expectedGeneration||receipt.expectedHelperInstance!==request.expectedHelperInstance||receipt.generation!==request.expectedGeneration+1)throw new Error('Android channel recovery receipt does not prove the requested binding');
      await this.store.event(id,'android_channel_reconciled',{nativeSessionId:owner.id,receipt});
      return{id,nativeSessionId:owner.id,deviceId:owner.device.id,receipt,released:false,requiresObservation:true,outcomeUnknown:debug?.outcomeUnknown,businessOutcome:'unchanged'};
    }catch(error){await this.store.event(id,'android_channel_reconciliation_failed',{nativeSessionId:owner.id,requestId:request.requestId,channel:owner.driver.connectionState?.()});throw error;}
  }

  private async resourceState() {
    return {
      deviceReservations:this.devicePool.inventory,
      activeOperations:[...this.activeOperations].map(([id,{kind,startedAt,label,controller}])=>({id,kind,startedAt,label,cancellationRequested:controller.signal.aborted})),
      pendingRecovery:await recoveryStatus(this.store),
      pendingCleanup:[...[...this.admissionCleanup.keys()].filter(id=>!this.activeOperations.has(id)).map(id=>({id,deviceId:undefined,canRetry:true,phase:'admission_cleanup'})),...this.devicePool.inventory.filter(reservation=>reservation.cleanupPending).map(reservation=>({id:reservation.sessionId,deviceId:reservation.deviceId,canRetry:true,phase:'pool_cleanup'})),...[...this.pendingNetworkCleanup].map(([id])=>({id,deviceId:undefined,canRetry:true,phase:'network_cleanup'})),...[...this.cleanupSessions].map(([id,session])=>({id,deviceId:session.device.id,canRetry:true,phase:'needs_cleanup'})),...[...this.pendingAcquisitions].filter(([id])=>!this.cleanupSessions.has(id)).map(([id,value])=>({id,deviceId:value.deviceId,canRetry:false,phase:'waiting_for_acquisition'}))],
      debugSessions: [...this.debugSessions.values()].map(session => ({id: session.id, device: session.device, appId: session.appId, connection:session.connection, startedAt: session.startedAt, observationId: session.observation.id,run:session.driver.runStatus?.(),mode:session.inspector?'inspector':'debug',outcomeUnknown:session.outcomeUnknown,pendingBatch:session.inspectorBatch?this.inspectorBatchState(session.inspectorBatch):undefined})),
    };
  }

  async state() {
    const [projects, requests, plans, scenarios, explorations, attempts, reports, recordings, suites, batches] = await Promise.all([
      this.store.list<Project>('projects'),
      this.store.list('test-requests'),
      this.store.list<TestPlan>('test-plans'),
      this.store.list<Scenario>('scenarios'),
      this.store.list<ExplorationTrace>('explorations'),
      this.store.list('run-attempts'),
      this.store.list<TestReport>('test-reports'),
      this.store.list<Recording>('inspector-recordings'),
      this.suiteResults(),
      this.batchResults(),
    ]);
    return {
      product: {name: 'Vilox', version:productVersion,apiVersion: 1, profiles: this.profiles.list()},
      projects,
      requests,
      plans,
      scenarios: scenarios.map(scenario => ({id: scenario.id, name: scenario.name, projectId: scenario.projectId, caseIds: scenario.caseIds, ruleCount: scenario.rules.length, createdAt: scenario.createdAt})),
      explorations,
      attempts,
      reports,recordings,suites,batches,
      ...await this.resourceState(),
    };
  }

  call<T=unknown>(method:string,input:unknown={}):Promise<T>{
    this.assertOpen();
    const task=this.dispatch(method,input);this.pending.add(task);
    void task.then(()=>this.pending.delete(task),()=>this.pending.delete(task));return task as Promise<T>;
  }

  private async dispatch(method:string,input:unknown={}):Promise<unknown> {
    switch (method) {
      case 'connection.state':return this.connectionState(input);
      case 'connection.reconcile':return this.reconcileConnection(input);
      case 'cleanup.retry': {
        const {id}=z.object({id:z.string().min(1)}).strict().parse(input);
        const admission=this.admissionCleanup.get(id);if(admission){await admission();this.admissionCleanup.delete(id);return{id,released:true};}
        if(this.devicePool.inventory.some(reservation=>reservation.sessionId===id&&reservation.cleanupPending)){await this.devicePool.retryCleanup(id);return{id,released:true};}
        if(await this.networkRuntimePool.retryCleanup(id)){this.pendingNetworkCleanup.delete(id);return{id,released:true};}
        const network=this.pendingNetworkCleanup.get(id);if(network){await network.stop();this.pendingNetworkCleanup.delete(id);return{id,released:true};}
        const session=this.cleanupSessions.get(id);if(!session)return id.startsWith('network_')?recoverNetwork(this.store,id):id.startsWith('session_')?recoverNativeWda(this.store,this.deviceAllocator,id):recoverDevice(this.store,this.deviceAllocator,id);
        await session.close();this.cleanupSessions.delete(id);
        const debug=this.debugSessions.get(id);if(debug){if(debug.inspector)await this.persistRecording(debug,true);this.debugSessions.delete(id);}
        await this.store.event(id,'cleanup_recovered',{});
        return{id,released:true};
      }
      case 'cleanup.ios.reboot': return recoverIosByReboot(this.store,this.deviceAllocator,input);
      case 'cleanup.ios.manual-reboot': return recoverIosAfterManualReboot(this.store,this.deviceAllocator,input);
      case 'cleanup.harmony.helper': {await this.assertCurrentRuntime();const request=HarmonyHelperRecoveryInputSchema.parse(input),operationId=id('device_operation'),controller=new AbortController();this.activeOperations.set(operationId,{kind:'device',controller,startedAt:new Date().toISOString(),label:'Explicit Harmony helper removal recovery'});try{return{operationId,...await recoverHarmonyHelper(this.store,this.deviceAllocator,request,controller.signal)};}finally{this.activeOperations.delete(operationId);}}
      case 'cleanup.harmony.helper.reconcile': {await this.assertCurrentRuntime();return reconcileHarmonyHelperRemoval(this.store,this.deviceAllocator,input);}
      case 'operation.cancel': {
        const {id}=z.object({id:z.string().min(1)}).strict().parse(input);
        const operation=this.activeOperations.get(id);if(!operation)throw new Error('Operation is not active');
        operation.controller.abort(new Error('Operation cancelled'));return{id,cancellationRequested:true};
      }
      case 'suite.execute': return this.executeSuite(input);
      case 'suite.list': return this.suiteResults();
      case 'suite.get': return (await this.suiteResults(z.object({id:z.string().min(1)}).strict().parse(input).id))[0];
      case 'suite.collect': {
        await this.assertCurrentRuntime();
        const value=z.object({config:z.string().min(1),selection:RunSelectionSchema.default({})}).strict().parse(input);
        const collected=await collectFromConfig(path.resolve(value.config),value.selection);
        return collected.definitions.map(({testCase,selection})=>({selection,id:testCase.id,title:testCase.title,tags:testCase.tags,platform:testCase.platform,dependsOn:testCase.dependsOn,source:testCase.source,sourceHash:testCase.codeHash}));
      }
      case 'device.operations': {const value=z.object({deviceId:z.string().optional()}).strict().parse(input);const devices=await this.deviceAllocator.list();return devices.filter(device=>!value.deviceId||device.id===value.deviceId).map(device=>({device,capabilities:{...deviceCapabilities(device),network:networkCapabilities(device)},operations:[...describeApplicationOperations(device),...describeSystemOperations(device)],actions:describeActions(device)}));}
      case 'device.execute': return this.deviceOperation(input);
      case 'service.info': return this.info;
      case 'workspace.state': return this.state();
      case 'workspace.overview': return this.overview(input);
      case 'workspace.record': {
        const value=WorkspaceRecordInputSchema.parse(input);
        if(value.collection==='suites')return(await this.suiteResults(value.id))[0];
        if(value.collection==='batches')return(await this.batchResults(value.id))[0];
        return this.store.get(workspaceRecordKind(value.collection),value.id);
      }
      case 'project.save': return this.saveProject(input);
      case 'project.get': return this.project((input as {id?: unknown})?.id);
      case 'project.list': return this.store.list<Project>('projects');
      case 'source.import': {
        const value = z.object({path: z.string().min(1)}).strict().parse(input);
        return this.importSource(value.path);
      }
      case 'source.list': return (await this.store.keys('sources')).map(sourceId => ({sourceId}));
      case 'runtime.bind': return this.bindRuntime(input);
      case 'runtime.receipt': return this.store.get('execution-receipts',z.object({id:z.string()}).strict().parse(input).id);
      case 'runtime.binding': return this.store.get('runtime-bindings',z.object({id:z.string()}).strict().parse(input).id);
      case 'replay.profile.list': return this.replayProfiles();
      case 'replay.profile.get': return this.replayProfile(input);
      case 'replay.profile.run': {
        const value=z.object({traceId:z.string().min(1),planId:z.string().min(1),deviceId:z.string().min(1),caseIds:z.array(z.string().min(1)).optional(),captureNetwork:z.boolean().optional(),captureVideo:z.boolean().optional(),restartApp:z.boolean().default(false)}).strict().parse(input);
        const trace=AgentTraceSchema.parse(await this.store.get('action-traces',value.traceId));
        if(!value.caseIds?.length||!value.caseIds.includes(trace.caseId))throw new Error('Replay execution must include the trace caseId');
        return this.executeRun({planId:value.planId,deviceId:value.deviceId,caseIds:value.caseIds,agentCache:'strict',captureNetwork:value.captureNetwork,captureVideo:value.captureVideo,restartApp:value.restartApp},false);
      }
      case 'plan.create': return this.createPlan(input);
      case 'plan.batch': return this.createPlanBatch(input);
      case 'plan.file': {
        const value = z.object({path: z.string().min(1)}).strict().parse(input);
        const document = z.object({project: ProjectInputSchema.optional(), request: TestRequestInputSchema, sourcePaths: z.array(z.string()).max(20).default([])}).strict().parse(parseExactJSON(await readFile(path.resolve(value.path), 'utf8')));
        const sourceIds = [...document.request.sourceIds];
        for (const sourcePath of document.sourcePaths) sourceIds.push((await this.importSource(sourcePath)).sourceId);
        return this.createPlan({project: document.project, request: {...document.request, sourceIds}});
      }
      case 'plan.get': return this.store.get('test-plans', z.object({id: z.string()}).parse(input).id);
      case 'plan.list': return this.store.list<TestPlan>('test-plans');
      case 'exploration.execute': return this.explore(input);
      case 'exploration.freeze': return this.freeze(input);
      case 'exploration.report': {const value=z.object({id:z.string().min(1)}).strict().parse(input);const trace=ExplorationTraceSchema.parse(await this.store.get<ExplorationTrace>('explorations',value.id));return explorationReport(trace);}
      case 'exploration.get': return this.store.get('explorations', z.object({id: z.string()}).parse(input).id);
      case 'exploration.list': return this.store.list<ExplorationTrace>('explorations');
      case 'profile.list': return this.profiles.list();
      case 'scenario.save': {
        const scenario = ScenarioSchema.parse(input);
        await this.validateOwnedScenario(scenario);
        await this.store.put('scenarios', scenario.id, scenario, true);
        return scenario;
      }
      case 'scenario.get': return this.store.get('scenarios', z.object({id: z.string()}).parse(input).id);
      case 'scenario.admit': return this.admitScenario(input);
      case 'scenario.admission': return this.store.get('mock-admissions',z.object({id:z.string().min(1)}).strict().parse(input).id);
      case 'scenario.list': return this.store.list<Scenario>('scenarios');
      case 'scenario.import': {
        const value = z.object({projectId: z.string(), name: z.string().min(1), text: z.string(), caseIds: z.array(z.string()).min(1)}).strict().parse(input);
        const project = await this.project(value.projectId);
        const parsed = parseMockJson(value.text);
        if (parsed.kind !== 'rules') throw new Error('Scenario import requires explicit host/path rules, not an unbound response body');
        const scenario = createScenario(value.projectId, value.name, parsed.rules, [], value.caseIds);
        this.profiles.profileFor(project.profileId).validateScenario(scenario);
        await this.store.put('scenarios', scenario.id, scenario, true);
        return scenario;
      }
      case 'run.execute': return this.executeRun(input, false);
      case 'run.batch': return this.executeBatch(input);
      case 'batch.list': return this.batchResults();
      case 'batch.get': return (await this.batchResults(z.object({id:z.string().min(1)}).strict().parse(input).id))[0];
      case 'regress.execute': return this.executeRun(input, true);
      case 'run.get': return this.store.get('run-attempts', z.object({id: z.string()}).parse(input).id);
      case 'run.list': return this.store.list('run-attempts');
      case 'run.events': return this.store.events(z.object({id: z.string()}).parse(input).id);
      case 'run.traffic': {
        const attemptId = z.object({id: z.string()}).parse(input).id;
        const attempt = await this.store.get<{specId:string}>('run-attempts', attemptId);
        const spec=RunSpecSchema.parse(await this.store.get('run-specs',attempt.specId));
        const plan=await this.store.get<TestPlan>('test-plans',spec.planId);
        if(plan.projectId!==spec.projectId)throw new Error('Traffic run and plan project identities differ');
        return trafficReport(this.store, attemptId, this.profiles.profileFor(plan.project.profileId));
      }
      case 'traffic.page': {
        const value=z.object({runId:z.string().min(1),offset:z.number().int().nonnegative().default(0),limit:z.number().int().min(1).max(200).default(50),host:z.string().optional(),method:z.string().optional(),ruleId:z.string().optional()}).strict().parse(input);
        const flows=await readTraffic(this.store,value.runId),filtered=flows.filter(flow=>{let host='';try{host=new URL(flow.url).host;}catch{}return(!value.host||host===value.host)&&(!value.method||flow.method===value.method)&&(!value.ruleId||flow.ruleId===value.ruleId);});
        return{runId:value.runId,offset:value.offset,limit:value.limit,total:filtered.length,flows:filtered.slice(value.offset,value.offset+value.limit),hasMore:value.offset+value.limit<filtered.length};
      }
      case 'traffic.flow': {const value=z.object({runId:z.string().min(1),flowId:z.string().min(1)}).strict().parse(input);return trafficFlowDetail(await readTraffic(this.store,value.runId),value.flowId);}
      case 'traffic.draft': {const value=z.object({runId:z.string().min(1),flowId:z.string().min(1),projectId:z.string().min(1),name:z.string().optional()}).strict().parse(input),draft=draftRuleFromFlow(trafficFlowDetail(await readTraffic(this.store,value.runId),value.flowId),value.projectId,value.runId,value.name);await this.store.put('traffic-drafts',draft.id,draft,true);return draft;}
      case 'traffic.draft.get': return TrafficDraftSchema.parse(await this.store.get('traffic-drafts',z.object({id:z.string().min(1)}).strict().parse(input).id));
      case 'traffic.draft.update': {const value=z.object({id:z.string().min(1),rule:z.unknown()}).strict().parse(input),draft=TrafficDraftSchema.parse(await this.store.get('traffic-drafts',value.id)),updated=TrafficDraftSchema.parse({...draft,rule:value.rule,schemaStatus:'unverified',updatedAt:new Date().toISOString()});await this.store.put('traffic-drafts',draft.id,updated,true);return updated;}
      case 'traffic.dry-run': {const value=z.object({id:z.string().min(1)}).strict().parse(input),draft=TrafficDraftSchema.parse(await this.store.get('traffic-drafts',value.id));return dryRunTrafficDraft(draft);}
      case 'traffic.activate': {const value=z.object({id:z.string().min(1),name:z.string().min(1).max(200),caseIds:z.array(z.string().min(1)).default([]),strictHosts:z.array(z.string()).default([])}).strict().parse(input),draft=TrafficDraftSchema.parse(await this.store.get('traffic-drafts',value.id)),dry=dryRunTrafficDraft(draft);if(dry.status!=='passed')throw new Error('Draft rule must pass schema dry-run before activation');const scenario=createScenario(draft.projectId,value.name,[draft.rule],[],value.caseIds,value.strictHosts);await this.store.put('scenarios',scenario.id,scenario,true);const activation={id:id('traffic_activation'),draftId:draft.id,scenarioId:scenario.id,sourceRunId:draft.sourceRunId,sourceFlowId:draft.sourceFlowId,ruleId:draft.rule.id,status:'activated',scope:'explicit-scenario',createdAt:new Date().toISOString()};await this.store.put('traffic-activations',activation.id,activation,true);await this.store.put('traffic-drafts',draft.id,{...draft,status:'activated',activationId:activation.id,updatedAt:activation.createdAt},true);return{scenario,activation};}
      case 'traffic.import': {const value=z.object({projectId:z.string().min(1),items:z.array(z.unknown()).min(1).max(500)}).strict().parse(input);return{projectId:value.projectId,items:importHassanDrafts(value.items,value.projectId),activated:false};}
      case 'report.export': {const value=z.object({id:z.string(),directory:z.string().min(1)}).strict().parse(input);return exportReport(this.store,value.id,value.directory);}
      case 'report.trace': return reportTrace(this.store,z.object({id:z.string()}).strict().parse(input).id);
      case 'acceptance.capsule': {const value=z.object({reportId:z.string().min(1)}).strict().parse(input),trace=await reportTrace(this.store,value.reportId);return trace.acceptanceCapsule??buildAcceptanceCapsule(trace);}
      case 'report.get': return this.store.get('test-reports', z.object({id: z.string()}).parse(input).id);
      case 'report.list': return this.store.list<TestReport>('test-reports');
      case 'evidence.get': return this.store.get('evidence-bundles', z.object({id: z.string()}).parse(input).id);
      case 'artifact.describe': return this.describeArtifacts(input);
      case 'devices': return this.deviceAllocator.list();
      case 'doctor': return doctor(DoctorInputSchema.parse(input??{}));
      case 'proxy.status':return proxyStatus(this.store.root);
      case 'proxy.workspace':return buildCaptureWorkspace(await proxyStatus(this.store.root));
      case 'proxy.install':await this.assertCurrentRuntime();return(await import('./proxy-install.js')).installProxyRuntime(this.store.root);
      case 'proxy.setup':return proxySetup(this.store.root,input);
      case 'proxy.start':await this.assertCurrentRuntime();return proxyStart(this.store.root);
      case 'proxy.stop':return proxyStop(this.store.root);
      case 'proxy.configure':return proxyConfigure(this.store.root,ProxyConfigurationSchema.parse(input));
      case 'proxy.select':return proxySelect(this.store.root,input);
      case 'proxy.scene':{const {scenarioId}=z.object({scenarioId:z.string()}).strict().parse(input),scenario=ScenarioSchema.parse(await this.store.get('scenarios',scenarioId)),project=await freezeNetworkSchema(this.store,await this.project(scenario.projectId),(runId,options)=>this.createNetworkWorker(runId,options));if(project.schemaPath)await verifyFrozenNetworkSchema(this.store,project.schemaPath,project.schemaSnapshot!.hash);return proxyChooseScene(this.store.root,scenario,project.profileId??'core',project.schemaPath);}
      case 'proxy.evidence':return proxyEvidence(this.store.root,input);
      case 'device.wireless':
      case 'device.connection':{const value=PlatformConnectionInputSchema.parse(input),ports=value.platform==='android'?{adb:await adbPath()}:{};if(value.operation!=='discover')await this.assertCurrentRuntime();if(value.operation==='discover'||!value.deviceId&&value.platform==='android'&&value.operation==='pair')return platformConnectionOperation(value,ports);if(!value.deviceId)throw Error('Exact stable device identity required');const device:Device={id:value.deviceId,name:value.deviceId,platform:value.platform,kind:'physical',status:'device'},sessionId=id('session'),lock=new DeviceLock();await persistDeviceLeaseIntent(this.store,device,sessionId);await lock.acquire(this.store,value.deviceId,sessionId);try{return await platformConnectionOperation(value,ports);}finally{await lock.release();}}
      case 'run.history':{const session=this.debugSession(z.object({id:z.string()}).strict().parse(input).id);if(!session.driver.runHistory)throw new UnsupportedDeviceOperation('This platform has no Run diagnostics');return session.driver.runHistory();}
      case 'run.status':return this.store.list('run-status');
      case 'helper.status': return this.helperOperation(input,false);
      case 'helper.install': return this.helperOperation(input,true);
      case 'network.certificate': {
        const value = z.object({deviceId: z.string().optional()}).strict().parse(input);
        const device = value.deviceId ? (await this.deviceAllocator.list()).find(candidate => candidate.id === value.deviceId) : undefined;
        if (value.deviceId && !device) throw new Error('Unknown device');
        const worker = this.createNetworkWorker();
        try { return await prepareCertificate(this.store, worker, device); }
        finally { await worker.stop(); }
      }
      case 'network.addresses': return localProxyAddresses(ProxyAddressInputSchema.parse(input));
      case 'protocol.describe': {
        const value = z.object({projectId: z.string(), symbol: z.string().optional(), query: z.string().optional(), offset: z.number().optional(), limit: z.number().optional()}).strict().parse(input);
        return protocolQuery(this.store, await this.project(value.projectId), value);
      }
      case 'debug.start': return this.openDebug(input,'launch');
      case 'debug.screen-text': return this.debugScreenText(input);
      case 'debug.snapshot': return this.debugSnapshot(input);
      case 'debug.attach': return this.openDebug(input,'attach');
      case 'debug.observe': return this.queuedSession(input,()=>this.debugObserve(input));
      case 'debug.act': {const session=this.debugSession(z.object({sessionId:z.string()}).parse(input).sessionId);if(session.inspectorBatch)throw inspectorRejected('batch_in_flight','Inspector batch is still settling; additional actions cannot be replayed');return this.queuedSession(input,()=>this.debugAct(input));}
      case 'debug.screen': return this.debugScreenOperation(input);
      case 'debug.close': return this.closeDebug(z.object({sessionId: z.string()}).parse(input).sessionId);
      case 'recording.list': return this.store.list('inspector-recordings');
      case 'recording.get': return this.store.get('inspector-recordings',z.object({id:z.string().min(1)}).strict().parse(input).id);
      case 'recording.run': return this.runRecording(input);
      case 'recording.export': {const value=z.object({id:z.string().min(1),file:z.string().min(1)}).strict().parse(input),recording=RecordingSchema.parse(await this.store.get('inspector-recordings',value.id));await writeFile(path.resolve(value.file),recording.generatedCode,{flag:'wx',mode:0o600});return{file:path.resolve(value.file),recordingId:recording.id};}
      case 'inspector.start': return this.inspectorStart(input);
      case 'inspector.observe': return this.queuedSession(input,()=>this.inspectorObserve(input));
      case 'inspector.act': {const session=this.debugSession(z.object({sessionId:z.string()}).parse(input).sessionId);if(session.inspectorBatch)throw inspectorRejected('batch_in_flight','Inspector batch is still settling; additional commands cannot be replayed');return this.queuedSession(input,()=>this.inspectorAct(input));}
      case 'inspector.batch': return this.inspectorBatch(input);
      case 'inspector.close': return this.inspectorClose(input);
      default: {const operation=this.profiles.operation(method);if(operation)return operation(input);throw new Error(`Unknown operation ${method}`);}
    }
  }

  close(): Promise<void> {
    if (this.closed) return Promise.resolve();
    if (this.closing) return this.closing;
    const closing = (async () => {
      this.devicePool.close();
      for(const {controller} of this.activeOperations.values())controller.abort(new Error('Service is shutting down'));
      while(this.pending.size)await Promise.allSettled([...this.pending]);
      const errors: unknown[] = [];
      for (const sessionId of [...this.debugSessions.keys()]) try { await this.closeDebug(sessionId); } catch (error) { errors.push(error); }
      for(const [id,session] of this.cleanupSessions)try{await session.close();this.cleanupSessions.delete(id);}catch(error){errors.push(error);}
      try{await this.networkRuntimePool.close();}catch(error){errors.push(error);}
      for(const [id,worker] of this.pendingNetworkCleanup)try{await worker.stop();this.pendingNetworkCleanup.delete(id);}catch(error){errors.push(error);}
      for(const [id,cleanup] of this.admissionCleanup)try{await cleanup();this.admissionCleanup.delete(id);}catch(error){errors.push(error);}
      try{await this.devicePool.closeReservations();}catch(error){errors.push(error);}
      if (errors.length) throw new AggregateError(errors, 'Service cleanup failed');
      // The caller created the Store and closes it after its own final metadata
      // and ownership teardown. Service closes only the resources it acquired.
      this.closed = true;
    })();
    this.closing = closing;
    void closing.then(() => { if (this.closing === closing) this.closing = undefined; }, () => { if (this.closing === closing) this.closing = undefined; });
    return closing;
  }
}
