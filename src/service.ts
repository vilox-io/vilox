import {productVersion} from './version.js';
import {RunInputSchema} from './run-input.js';
import {exportReport} from './report-export.js';
import {reportTrace} from './report-trace.js';
import {ArtifactPathSchema} from './artifact-path.js';
import {DeviceOperationSchema,deviceOperation,describeSystemOperations} from '@vela/device/integration';
import {UnknownActionOutcomeError,ActionSchema, ExplorationCoordinator, ExplorationInputSchema, ExplorationTraceSchema, FreezeExplorationInputSchema, InspectorCommandSchema, InspectorProgramStepSchema,locateObservation, ProjectSchema, ProjectInputSchema, toProjectInput, freezeRunProject, RunSpecSchema, ScenarioSchema, TestRequestInputSchema, TestRequestSchema, compileInspectorCommand, freezeExploration, inspectObservation, renderInspectorTest, type InspectorCommand, type LocatorExpression, type ExplorationTrace, type Observation, type Project, type Scenario, type SourceDocument, type TestPlan, type RunAttempt, type TestReport} from '@vela/wright';
import {collectFromConfig,executeSuite,RunSelectionSchema,modelObservation,type CodeExecutor,RunCoordinator, TestPlanner, type DeviceAllocator, type TestProfile, type WrightModel} from '@vela/wright';
import {runtimeIdentity} from './runtime-identity.js';
import {recoverDevice,recoverNetwork,recoveryStatus} from './recovery.js';
import {modelProvider} from './model.js';
import {doctor} from './diagnostics.js';
import {readSource} from './intake.js';
import {bytesHash, id, Store} from './store.js';
import {validateScenario} from '@vela/wright';
import {createScenario} from '@vela/wright';
import {parseMockJson} from './mock-intake.js';
import {trafficReport} from './traffic.js';
import {helperStatus, installHelper} from './helper-install.js';
import {prepareCertificate} from './certificates.js';
import {NetworkWorker,type NetworkWorkerOptions} from './network.js';
import {NetworkRuntimePool} from './network-runtime-pool.js';
import {freezeNetworkSchema} from './network-schema.js';
import {protocolQuery} from './protocol-query.js';
import {parseExactJSON} from '@vela/wright';
import {z} from 'zod';
import path from 'node:path';
import {hostname} from 'node:os';
import {readFile,writeFile,realpath} from 'node:fs/promises';
import {createReadStream} from 'node:fs';
import {createHash} from 'node:crypto';
import {DevicePool,processExited,AndroidDriver,type DeviceReservation,deviceCapabilities,describeActions,describeApplicationOperations,diffObservation,ActionRejectedError,LocalDeviceAllocator,ObservationUnavailableError,DeviceSession,targetRect, type Driver,type DeviceFrameSource,type DeviceFrame} from '@vela/device/integration';
import type {Device} from '@vela/device/protocol';
import {ProfileRegistry,loadInstalledProfilePlugins,type ProductProfilePlugin} from './profiles.js';
import {GoTrafficProvider,networkCapabilities} from './traffic-provider.js';

const PlanCreateSchema = z.object({project: ProjectInputSchema.optional(), request: TestRequestInputSchema}).strict();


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
  driver: Driver;
  observation: Observation;
  startedAt: string;
  needsObservation:boolean;
  outcomeUnknown:boolean;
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
  assertBudget():void;
  stage(stage:NonNullable<InspectorBatchProgress['inFlight']>['stage']):void;
  dispatched():void;
  settled():void;
  failed(dispatched:false|'unknown'):void;
}

function inspectorRejected(reason:string,message:string){return Object.assign(new ActionRejectedError(message),{code:reason});}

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
  private static runtimeBuild?:Promise<string>;
  private buildId?:string;
  private readonly serviceId=id('service');
  private readonly serviceStartedAt=new Date().toISOString();
  private workspacePath?:string;
  private readonly deviceAllocator: DeviceAllocator;
  private readonly devicePool:DevicePool;
  private readonly modelFactory: (project: Project, profile: TestProfile) => WrightModel | undefined;
  private readonly profiles=new ProfileRegistry();
  private readonly configuredPlugins:ProductProfilePlugin[]|undefined;
  private readonly debugSessions = new Map<string, DebugSession>();
  private closing?: Promise<void>;
  private closed = false;
  private readonly cleanupSessions=new Map<string,DeviceSession>();
  private readonly pendingNetworkCleanup=new Map<string,NetworkWorker>();
  private readonly networkRuntimePool:NetworkRuntimePool;
  private readonly pendingAcquisitions=new Map<string,{deviceId:string;completion:Promise<void>}>();
  private readonly activeOperations=new Map<string,{kind:'run'|'suite'|'exploration'|'device'|'planning';controller:AbortController;startedAt:string;label:string}>();
  private readonly pending=new Set<Promise<unknown>>();

  constructor(readonly store: Store, options: {deviceAllocator?: DeviceAllocator; modelFactory?: (project: Project, profile: TestProfile) => WrightModel | undefined;profilePlugins?:ProductProfilePlugin[]} = {}) {
    this.devicePool=new DevicePool(options.deviceAllocator??new LocalDeviceAllocator());
    this.deviceAllocator=this.devicePool.asAllocator();
    this.modelFactory = options.modelFactory ?? modelProvider;
    this.configuredPlugins=options.profilePlugins;
    this.networkRuntimePool=new NetworkRuntimePool(this.store,(runId,workerOptions)=>this.createNetworkWorker(runId,workerOptions));
  }

  async init() {
    await this.store.init();this.workspacePath=await realpath(this.store.root);this.buildId=await (Service.runtimeBuild??=runtimeIdentity());
    for(const plugin of this.configuredPlugins??await loadInstalledProfilePlugins(this.store,()=>this.createNetworkWorker()))this.profiles.register(plugin);
    for(const result of await this.suiteResults())if(result.ownership==='owner_exited'){
      const {ownership:_ownership,...saved}=result;
      await this.store.put('suite-results',result.id,{...saved,status:'interrupted',interruptedAt:new Date().toISOString(),interruption:{reason:'The owning Vela process exited before completing the suite',proof:'owner_process_exited',observedAt:new Date().toISOString()}});
    }
  }

  private operationOwner(){return SuiteOwnerSchema.parse({serviceId:this.serviceId,pid:process.pid,host:hostname(),workspace:this.workspacePath,startedAt:this.serviceStartedAt,runtime:this.buildId});}
  private suiteOwnership(record:SuiteResultRecord){
    if(this.activeOperations.has(record.id))return 'active';
    if(record.status!=='running')return record.status==='interrupted'?'interrupted':'finished';
    const parsed=SuiteOwnerSchema.safeParse(record.owner);if(!parsed.success)return 'unverified';
    const owner=parsed.data;if(owner.host!==hostname()||owner.workspace!==this.workspacePath)return 'other_host';
    return processExited(owner.pid)?'owner_exited':'live_or_unconfirmed';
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


  private async assertCurrentRuntime(){if(this.buildId!==await runtimeIdentity())throw Object.assign(new Error('Vela runtime files changed; close the owning Service and reconnect before execution'),{code:'RUNTIME_CHANGED'});}

  private assertOpen() {
    if (this.closed || this.closing) throw new Error('Vela service is shutting down');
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

  private async createPlan(input: unknown) {
    const value = PlanCreateSchema.parse(input);
    if(value.project&&value.request.projectId!==value.project.id)throw new Error('Plan request and project identities differ');
    const selectedProject = value.project ? await this.saveProject(value.project) : await this.project(value.request.projectId);
    if (value.request.projectId !== selectedProject.id) throw new Error('Plan request and project identities differ');
    const request = TestRequestSchema.parse({...value.request, id: id('request'), createdAt: new Date().toISOString()});
    const sources: SourceDocument[] = [];
    for (const sourceId of request.sourceIds) sources.push(await this.store.get<SourceDocument>('sources', sourceId));
    const profile = this.profiles.profileFor(selectedProject.profileId),controller=new AbortController();
    this.activeOperations.set(request.id,{kind:'planning',controller,startedAt:request.createdAt,label:request.title});
    try {
      const project=freezeRunProject(await freezeNetworkSchema(this.store,selectedProject,(runId,options)=>this.createNetworkWorker(runId,options),controller.signal));
      const plan = await new TestPlanner(profile, this.modelFactory(project, profile)).plan(project, request, sources,controller.signal);
      controller.signal.throwIfAborted();
      await this.store.put('test-requests', request.id, request, true);
      await this.store.put('test-plans', plan.id, plan, true);
      return plan;
    }finally{this.activeOperations.delete(request.id);}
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

  private async executeRun(input: unknown, requireBaseline = false,executeCode?:CodeExecutor,parentSignal?:AbortSignal,reservation?:DeviceReservation,suiteId?:string) {
    this.assertOpen();
    await this.assertCurrentRuntime();
    const value = RunInputSchema.parse(input);
    if (requireBaseline && !value.baselineReportId) throw new Error('Regression execution requires baselineReportId');
    const plan = await this.store.get<TestPlan>('test-plans', value.planId);
    if(!plan.projectSnapshot)throw new Error('Plan has no frozen project configuration; create a new plan before execution');
    const project = freezeRunProject(ProjectSchema.parse({...plan.projectSnapshot,updatedAt:plan.createdAt}));
    const scenario = value.scenarioId ? ScenarioSchema.parse(await this.store.get<Scenario>('scenarios', value.scenarioId)) : undefined;
    const baseline = value.baselineReportId ? await this.store.get<TestReport>('test-reports', value.baselineReportId) : undefined;
    if (baseline && (baseline.projectId !== project.id || baseline.planId !== plan.id)) throw new Error('Baseline report belongs to another project or plan');
    const spec = RunSpecSchema.parse({
      id: id('run'),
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
    const controller=new AbortController();this.activeOperations.set(spec.id,{kind:'run',controller,startedAt:spec.createdAt,label:plan.title});
    try{return await new RunCoordinator(this.store, profile, {
      signal:parentSignal?AbortSignal.any([parentSignal,controller.signal]):controller.signal,
      deviceAllocator:this.deviceAllocator,
      executeCode,reservation,environmentSignature:this.buildId,
      onCleanupFailure:(id,session)=>this.cleanupSessions.set(id,session),
      onCleanupPending:(id,device,completion)=>this.trackCleanup(id,device.id,completion),
      trafficFactory: (...args) => args[2].platform==='android'||args[4].networkRoute?new GoTrafficProvider(...args,this.networkRuntimePool):undefined,
      secretResolver: (name, selectedProject) => selectedProject.secretEnv[name] ? process.env[selectedProject.secretEnv[name]!] : undefined,
      model: this.modelFactory(project, profile),
    }).run(spec, project, plan, scenario, baseline);
    }finally{this.activeOperations.delete(spec.id);}
  }

  private async executeSuite(input:unknown) {
    await this.assertCurrentRuntime();
    const value=z.object({config:z.string().min(1),selection:RunSelectionSchema.default({})}).strict().parse(input);
    const operationId=id('suite'),controller=new AbortController(),startedAt=new Date().toISOString(),owner=this.operationOwner();
    this.activeOperations.set(operationId,{kind:'suite',controller,startedAt,label:path.basename(value.config)});
    try {
      await this.store.put('suite-results',operationId,{id:operationId,config:value.config,startedAt,owner,status:'running'});
      const output=await executeSuite({allocate:(criteria,signal,timeoutMs)=>this.devicePool.reserve(this.store,criteria,{signal,timeoutMs}),call:<T>(method:string,input?:unknown)=>this.dispatch(method,input) as Promise<T>,executeCode:(input,execute,signal,reservation)=>this.executeRun(input,false,execute,AbortSignal.any([controller.signal,signal]),reservation,operationId)},value.config,value.selection,controller.signal);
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
      return await new ExplorationCoordinator(this.store, profile, model, {signal:controller.signal,traceId:operationId,deviceAllocator:this.deviceAllocator,onCleanupFailure:(id,session)=>this.cleanupSessions.set(id,session),onCleanupPending:(id,device,completion)=>this.trackCleanup(id,device.id,completion)}).explore(value, project);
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
    let owner:DeviceSession|undefined;
    try{
      owner=await DeviceSession.acquire(this.deviceAllocator,this.store,device,{signal:controller.signal,onCleanupFailure:session=>{this.cleanupSessions.set(operationId,session);}});
      controller.signal.throwIfAborted();
      await this.store.event(operationId,'device_operation_started',{request:request.operation==='clipboard.write'?{...request,text:'[WITHHELD]'}:request,device});
      const result=await owner.run(()=>deviceOperation(device,owner!.driver,request,controller.signal,owner!.ownership));
      await this.store.event(operationId,'device_operation_completed',{result:request.operation==='clipboard.read'?{text:'[WITHHELD]'}:result});
      return{operationId,deviceId:device.id,operation:request.operation,result,cancellationRequested:controller.signal.aborted};
    }catch(error){await this.store.event(operationId,'device_operation_failed',{message:error instanceof Error?error.message:String(error)});throw error;}
    finally{
      try{if(owner)await owner.close();}catch(error){this.cleanupSessions.set(operationId,owner!);throw error;}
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

  private async readDebugObservation(driver:Driver,options:{screenshot?:boolean;tree?:boolean;completeTree?:boolean},eventOwner?:string,execution?:InspectorExecution){
    const deadline=Date.now()+15000;
    for(;;){
      execution?.assertBudget();
      try{return await driver.observe(options);}
      catch(error){
        if(!(error instanceof ObservationUnavailableError)||Date.now()>=deadline)throw error;
        if(eventOwner)await this.store.event(eventOwner,'debug_observation_unavailable',{code:error.code,message:error.message});
        execution?.assertBudget();
        await new Promise(resolve=>setTimeout(resolve,Math.min(100,Math.max(1,deadline-Date.now()))));
      }
    }
  }

  private async debugStart(input: unknown) {
    await this.assertCurrentRuntime();
    const value = z.object({deviceId: z.string().min(1), appId: z.string().regex(/^[A-Za-z0-9_.-]+$/), restartApp: z.boolean().default(false),screenshot:z.boolean().default(true),tree:z.boolean().default(true)}).strict().parse(input);
    const device = (await this.deviceAllocator.list()).find(candidate => candidate.id === value.deviceId);
    if (!device || device.status !== 'device') throw new Error('Selected device is not ready');
    const sessionId=id('debug');
    const owner=await DeviceSession.acquire(this.deviceAllocator,this.store,device,{onCleanupFailure:session=>{this.cleanupSessions.set(sessionId,session);}});
    const driver=owner.driver;
    try {
      const launch = await driver.launch(value.appId, value.restartApp);
      const observation = await this.readDebugObservation(driver,{screenshot:value.screenshot,tree:value.tree},owner.id);
      if (observation.appId !== value.appId) throw new Error(`Foreground App is ${observation.appId || '(unknown)'}`);
      const session: DebugSession = {id: sessionId, device, appId: value.appId, driver, owner, observation, startedAt: new Date().toISOString(),needsObservation:false,outcomeUnknown:false};
      await this.store.event(session.id, 'debug_started', {device, appId: value.appId, launch});
      this.debugSessions.set(session.id, session);
      return {sessionId: session.id, device, appId: value.appId, observation: this.publicObservation(observation)};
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
    const value = z.object({sessionId: z.string().min(1), sinceObservationId:z.string().optional(), screenshot: z.boolean().default(true), tree: z.boolean().default(true),completeTree:z.boolean().default(false)}).strict().parse(input);
    const session = this.debugSession(value.sessionId);
    const previous=session.observation;
    execution?.stage('observation');
    const observation = await this.readDebugObservation(session.driver,{screenshot:value.screenshot,tree:value.tree,completeTree:value.completeTree},session.id,execution);
    if(observation.appId!==session.appId)throw new ActionRejectedError(`Foreground App is ${observation.appId||'(unknown)'}, expected ${session.appId}`);
    session.observation = observation;session.needsObservation=false;
    await this.store.event(session.id, 'debug_observation', {id: observation.id, appId: observation.appId, at: observation.at});
    if(value.sinceObservationId===undefined)return{sessionId:session.id,observation:this.publicObservation(observation)};
    const completeProjection=(frame:Observation)=>{const view=modelObservation(frame,false);return!view.omittedElements&&!view.truncatedFields;};
    const delta=diffObservation(value.sinceObservationId===previous.id&&completeProjection(previous)&&completeProjection(observation)?previous:undefined,observation);
    return{sessionId:session.id,delta};
  }

  private debugScreenState(session:DebugSession,screen:DebugScreen,lastEventId=0){
    return{sessionId:session.id,deviceId:session.device.id,platform:session.device.platform,appId:session.appId,streamId:screen.streamId,paused:screen.paused,stopped:screen.stopped,source:screen.source?.source,mode:screen.source?.mode,droppedFrames:screen.source?.droppedFrames?.()??0,events:screen.events.filter(event=>event.id>lastEventId)};
  }

  private async screenOperation<T>(screen:DebugScreen,operation:()=>Promise<T>):Promise<T>{
    const pending=screen.tail.then(operation,operation);screen.tail=pending.then(()=>undefined,()=>undefined);return pending;
  }

  private debugScreen(session:DebugSession){
    return session.screen??={streamId:id('screen'),paused:false,stopped:false,registered:false,tail:Promise.resolve(),events:[],eventSequence:0};
  }

  private armScreenLease(session:DebugSession,screen:DebugScreen){
    clearTimeout(screen.leaseTimer);screen.leaseTimer=setTimeout(()=>{void this.screenOperation(screen,async()=>{const source=screen.source;if(!source)return;await source.close();if(screen.source===source){screen.source=undefined;screen.streamId=id('screen');}await this.store.event(session.id,'debug_screen_lease_expired',{});}).catch(()=>{});},5000);screen.leaseTimer.unref();
  }

  private async openDebugScreen(session:DebugSession,screen:DebugScreen){
    if(screen.paused||screen.stopped)return;
    if(!session.driver.openFrameSource)throw new ActionRejectedError('Selected device has no live screen source');
    if(!screen.registered){
      await session.owner.addCleanup('live-screen:'+session.id,async()=>{clearTimeout(screen.leaseTimer);const source=screen.source;await source?.close();if(screen.source===source)screen.source=undefined;},session.id);
      screen.registered=true;
    }
    if(!screen.source){screen.source=await session.owner.run(()=>session.driver.openFrameSource!());screen.streamId=id('screen');await this.store.event(session.id,'debug_screen_started',{streamId:screen.streamId,source:screen.source.source,mode:screen.source.mode});}
  }

  private async debugScreenOperation(input:unknown){
    const value=z.object({sessionId:z.string().min(1),action:z.enum(['start','frame','pause','resume','stop']),streamId:z.string().min(1).optional(),afterSequence:z.number().int().nonnegative().optional(),lastEventId:z.number().int().nonnegative().default(0),timeoutMs:z.number().int().min(100).max(10000).default(2500)}).strict().parse(input),session=this.debugSession(value.sessionId),screen=this.debugScreen(session);
    return this.screenOperation(screen,async()=>{
      if(value.action==='pause'||value.action==='stop'){
        clearTimeout(screen.leaseTimer);screen.paused=value.action==='pause';screen.stopped=value.action==='stop';const source=screen.source;await source?.close();if(screen.source===source)screen.source=undefined;screen.streamId=id('screen');screen.events=[];
        await this.store.event(session.id,value.action==='pause'?'debug_screen_paused':'debug_screen_stopped',{});return this.debugScreenState(session,screen,value.lastEventId);
      }
      if(value.action==='resume'){screen.paused=false;screen.stopped=false;await this.openDebugScreen(session,screen);this.armScreenLease(session,screen);await this.store.event(session.id,'debug_screen_resumed',{streamId:screen.streamId});return this.debugScreenState(session,screen,value.lastEventId);}
      if(value.action==='start'){screen.paused=false;screen.stopped=false;await this.openDebugScreen(session,screen);this.armScreenLease(session,screen);return this.debugScreenState(session,screen,value.lastEventId);}
      if(screen.paused||screen.stopped)return this.debugScreenState(session,screen,value.lastEventId);
      await this.openDebugScreen(session,screen);const source=screen.source!;
      // Sequence numbers belong to one frame source, including after lease expiry.
      const request={afterSequence:value.streamId===screen.streamId?value.afterSequence:undefined,timeoutMs:value.timeoutMs};
      let frame:DeviceFrame,dimensions:{width:number;height:number};try{frame=source.mode==='snapshot'?await session.owner.run(()=>source.next(request)):await source.next(request);dimensions=frameDimensions(frame);}catch(error){try{await source.close();if(screen.source===source){screen.source=undefined;screen.streamId=id('screen');}}catch(cleanup){throw new AggregateError([error,cleanup],'Live screen failed and cleanup remains pending');}throw error;}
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
    const value = z.object({sessionId: z.string().min(1), action: ActionSchema,screenshot:z.boolean().default(true),tree:z.boolean().default(true)}).strict().parse(input);
    const session = this.debugSession(value.sessionId);
    if(value.action.type==='fill'&&value.action.sensitive)throw new ActionRejectedError('Sensitive input requires a Wright fillSecret context');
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
      await session.driver.act(value.action, session.observation);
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
    try{const observation=await session.driver.observe({screenshot:value.screenshot,tree:value.tree});if(observation.appId!==session.appId)throw new ActionRejectedError(`Foreground App is ${observation.appId||'(unknown)'}, expected ${session.appId}`);session.observation=observation;session.needsObservation=false;await this.store.event(session.id,'debug_post_action_observation',{id:observation.id,appId:observation.appId,at:observation.at});return{sessionId:session.id,observation:this.publicObservation(observation),requiresObservation:false};}
    catch(error){await this.store.event(session.id,'debug_post_action_observation_failed',{type:value.action.type,error:error instanceof Error?error.message:String(error)});return{sessionId:session.id,observation:this.publicObservation(session.observation),requiresObservation:true,observationError:error instanceof Error?error.message:String(error)};}
  }

  private inspectorState(session:DebugSession){
    if(!session.inspector)throw new Error('Session is not an Inspector session');
    return{
      sessionId:session.id,device:session.device,appId:session.appId,startedAt:session.startedAt,
      observation:this.publicObservation(session.observation),candidates:inspectObservation(session.observation),
      recordingId:session.id,title:session.inspector.title,generatedCode:renderInspectorTest(session.inspector.title,session.inspector.lines),
      recordedSteps:session.inspector.lines.length,requiresObservation:session.needsObservation,
      outcomeUnknown:session.outcomeUnknown,pendingBatch:session.inspectorBatch?.inFlight?this.inspectorBatchState(session.inspectorBatch):undefined,
    };
  }

  private async inspectorStart(input:unknown){
    const value=z.object({deviceId:z.string().min(1),appId:z.string().regex(/^[A-Za-z0-9_.-]+$/),restartApp:z.boolean().default(false),title:z.string().trim().min(1).max(200).default('Recorded mobile flow')}).strict().parse(input);
    const started=await this.debugStart({deviceId:value.deviceId,appId:value.appId,restartApp:value.restartApp});
    const session=this.debugSession((started as {sessionId:string}).sessionId);
    session.inspector={title:value.title,lines:[]};
    await this.persistRecording(session);
    await this.store.event(session.id,'inspector_started',{title:value.title});
    return this.inspectorState(session);
  }

  private async inspectorObserve(input:unknown){
    const value=z.object({sessionId:z.string().min(1),screenshot:z.boolean().default(true),tree:z.boolean().default(true)}).strict().parse(input);
    await this.debugObserve(value);
    const session=this.debugSession(value.sessionId);await this.persistRecording(session);
    return this.inspectorState(session);
  }

  private async inspectorAct(input:unknown,selectorIntent?:LocatorExpression,execution?:InspectorExecution){
    const value=z.object({sessionId:z.string().min(1),command:InspectorCommandSchema}).strict().parse(input);
    const session=this.debugSession(value.sessionId);
    if(!session.inspector)throw new Error('Session is not an Inspector session');
    const command=value.command,expectation=command.type.startsWith('expect_');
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
    const source=recording.generatedCode.replace("'@vela/wright'",JSON.stringify(import.meta.resolve('@vela/wright')));
    await this.store.blob(owner,'recording.vela.ts',source);
    const config=await this.store.blob(owner,'vela.config.mjs',`export default ${JSON.stringify({testDir:'.',testMatch:['recording.vela.ts'],reporters:[],targets:[{name:'recording',device:{id:value.deviceId},project:value.project}]})};\n`);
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
    const session = this.debugSession(sessionId);
    try {
      await session.owner.close();
      if(session.inspector)await this.persistRecording(session,true);
      await this.store.event(session.id,'debug_closed',{});
    }catch(error){this.cleanupSessions.set(sessionId,session.owner);throw error;}
    this.cleanupSessions.delete(sessionId);
    this.debugSessions.delete(sessionId);
    return {sessionId, closed: true};
  }

  async state() {
    const [projects, requests, plans, scenarios, explorations, attempts, reports, recordings, suites] = await Promise.all([
      this.store.list<Project>('projects'),
      this.store.list('test-requests'),
      this.store.list<TestPlan>('test-plans'),
      this.store.list<Scenario>('scenarios'),
      this.store.list<ExplorationTrace>('explorations'),
      this.store.list('run-attempts'),
      this.store.list<TestReport>('test-reports'),
      this.store.list<Recording>('inspector-recordings'),
      this.suiteResults(),
    ]);
    return {
      product: {name: 'Vela', version:productVersion,apiVersion: 1, profiles: this.profiles.list()},
      projects,
      requests,
      plans,
      scenarios: scenarios.map(scenario => ({id: scenario.id, name: scenario.name, projectId: scenario.projectId, caseIds: scenario.caseIds, ruleCount: scenario.rules.length, createdAt: scenario.createdAt})),
      explorations,
      attempts,
      reports,recordings,suites,
      deviceReservations:this.devicePool.inventory,
      activeOperations:[...this.activeOperations].map(([id,{kind,startedAt,label,controller}])=>({id,kind,startedAt,label,cancellationRequested:controller.signal.aborted})),
      pendingRecovery:await recoveryStatus(this.store),
      pendingCleanup:[...this.devicePool.inventory.filter(reservation=>reservation.cleanupPending).map(reservation=>({id:reservation.sessionId,deviceId:reservation.deviceId,canRetry:true,phase:'pool_cleanup'})),...[...this.pendingNetworkCleanup].map(([id])=>({id,deviceId:undefined,canRetry:true,phase:'network_cleanup'})),...[...this.cleanupSessions].map(([id,session])=>({id,deviceId:session.device.id,canRetry:true,phase:'needs_cleanup'})),...[...this.pendingAcquisitions].filter(([id])=>!this.cleanupSessions.has(id)).map(([id,value])=>({id,deviceId:value.deviceId,canRetry:false,phase:'waiting_for_acquisition'}))],
      debugSessions: [...this.debugSessions.values()].map(session => ({id: session.id, device: session.device, appId: session.appId, startedAt: session.startedAt, observationId: session.observation.id,mode:session.inspector?'inspector':'debug',outcomeUnknown:session.outcomeUnknown,pendingBatch:session.inspectorBatch?this.inspectorBatchState(session.inspectorBatch):undefined})),
    };
  }

  call<T=unknown>(method:string,input:unknown={}):Promise<T>{
    this.assertOpen();
    const task=this.dispatch(method,input);this.pending.add(task);
    void task.then(()=>this.pending.delete(task),()=>this.pending.delete(task));return task as Promise<T>;
  }

  private async dispatch(method:string,input:unknown={}):Promise<unknown> {
    switch (method) {
      case 'cleanup.retry': {
        const {id}=z.object({id:z.string().min(1)}).strict().parse(input);
        if(this.devicePool.inventory.some(reservation=>reservation.sessionId===id&&reservation.cleanupPending)){await this.devicePool.retryCleanup(id);return{id,released:true};}
        if(await this.networkRuntimePool.retryCleanup(id)){this.pendingNetworkCleanup.delete(id);return{id,released:true};}
        const network=this.pendingNetworkCleanup.get(id);if(network){await network.stop();this.pendingNetworkCleanup.delete(id);return{id,released:true};}
        const session=this.cleanupSessions.get(id);if(!session)return id.startsWith('network_')?recoverNetwork(this.store,id):recoverDevice(this.store,this.deviceAllocator,id);
        await session.close();this.cleanupSessions.delete(id);
        const debug=this.debugSessions.get(id);if(debug){if(debug.inspector)await this.persistRecording(debug,true);this.debugSessions.delete(id);}
        await this.store.event(id,'cleanup_recovered',{});
        return{id,released:true};
      }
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
      case 'service.info': return {product: {name: 'Vela', version:productVersion,apiVersion: 1, profiles: this.profiles.list()}};
      case 'workspace.state': return this.state();
      case 'project.save': return this.saveProject(input);
      case 'project.get': return this.project((input as {id?: unknown})?.id);
      case 'project.list': return this.store.list<Project>('projects');
      case 'source.import': {
        const value = z.object({path: z.string().min(1)}).strict().parse(input);
        return this.importSource(value.path);
      }
      case 'source.list': return (await this.store.keys('sources')).map(sourceId => ({sourceId}));
      case 'plan.create': return this.createPlan(input);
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
      case 'report.export': {const value=z.object({id:z.string(),directory:z.string().min(1)}).strict().parse(input);return exportReport(this.store,value.id,value.directory);}
      case 'report.trace': return reportTrace(this.store,z.object({id:z.string()}).strict().parse(input).id);
      case 'report.get': return this.store.get('test-reports', z.object({id: z.string()}).parse(input).id);
      case 'report.list': return this.store.list<TestReport>('test-reports');
      case 'evidence.get': return this.store.get('evidence-bundles', z.object({id: z.string()}).parse(input).id);
      case 'artifact.describe': return this.describeArtifacts(input);
      case 'devices': return this.deviceAllocator.list();
      case 'doctor': return doctor();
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
      case 'protocol.describe': {
        const value = z.object({projectId: z.string(), symbol: z.string().optional(), query: z.string().optional(), offset: z.number().optional(), limit: z.number().optional()}).strict().parse(input);
        return protocolQuery(this.store, await this.project(value.projectId), value);
      }
      case 'debug.start': return this.debugStart(input);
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
