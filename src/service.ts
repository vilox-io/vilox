import {RunInputSchema} from './run-input.js';
import {exportReport} from './report-export.js';
import {reportTrace} from './report-trace.js';
import {DeviceOperationSchema,deviceOperation,describeSystemOperations} from '@vela/device/integration';
import {UnknownActionOutcomeError,ActionSchema, ExplorationCoordinator, ExplorationInputSchema, ExplorationTraceSchema, FreezeExplorationInputSchema, InspectorCommandSchema, ProjectSchema, RunSpecSchema, ScenarioSchema, TestRequestInputSchema, TestRequestSchema, compileInspectorCommand, freezeExploration, inspectObservation, renderInspectorTest, type ExplorationTrace, type Observation, type Project, type Scenario, type SourceDocument, type TestPlan, type TestReport} from '@vela/wright';
import {collectFromConfig,executeSuite,RunSelectionSchema,modelObservation,type CodeExecutor,RunCoordinator, TestPlanner, type DeviceAllocator, type TestProfile, type WrightModel} from '@vela/wright';
import {runtimeIdentity} from './runtime-identity.js';
import {recoverDevice,recoveryStatus} from './recovery.js';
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
import {NetworkWorker} from './network.js';
import {protocolQuery} from './protocol-query.js';
import {parseExactJSON} from '@vela/wright';
import {z} from 'zod';
import path from 'node:path';
import {readFile} from 'node:fs/promises';
import {createReadStream} from 'node:fs';
import {createHash} from 'node:crypto';
import {DevicePool,AndroidDriver,type DeviceReservation,deviceCapabilities,describeActions,describeApplicationOperations,diffObservation,ActionRejectedError,LocalDeviceAllocator,ObservationUnavailableError,DeviceSession, type Driver} from '@vela/device/integration';
import type {Device} from '@vela/device/protocol';
import {ProfileRegistry,loadInstalledProfilePlugins,type ProductProfilePlugin} from './profiles.js';
import {GoTrafficProvider,networkCapabilities} from './traffic-provider.js';

const ProjectInputSchema = ProjectSchema.omit({updatedAt: true});
const PlanCreateSchema = z.object({project: ProjectInputSchema.optional(), request: TestRequestInputSchema}).strict();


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
}

export class Service {
  private static runtimeBuild?:Promise<string>;
  private buildId?:string;
  private readonly deviceAllocator: DeviceAllocator;
  private readonly devicePool:DevicePool;
  private readonly modelFactory: (project: Project, profile: TestProfile) => WrightModel | undefined;
  private readonly profiles=new ProfileRegistry();
  private readonly configuredPlugins:ProductProfilePlugin[]|undefined;
  private readonly debugSessions = new Map<string, DebugSession>();
  private closing?: Promise<void>;
  private closed = false;
  private readonly cleanupSessions=new Map<string,DeviceSession>();
  private readonly activeOperations=new Map<string,{kind:'run'|'suite'|'exploration'|'device';controller:AbortController}>();
  private readonly pending=new Set<Promise<unknown>>();

  constructor(readonly store: Store, options: {deviceAllocator?: DeviceAllocator; modelFactory?: (project: Project, profile: TestProfile) => WrightModel | undefined;profilePlugins?:ProductProfilePlugin[]} = {}) {
    this.devicePool=new DevicePool(options.deviceAllocator??new LocalDeviceAllocator());
    this.deviceAllocator=this.devicePool.asAllocator();
    this.modelFactory = options.modelFactory ?? modelProvider;
    this.configuredPlugins=options.profilePlugins;
  }

  async init() { await this.store.init();this.buildId=await (Service.runtimeBuild??=runtimeIdentity());for(const plugin of this.configuredPlugins??await loadInstalledProfilePlugins(this.store))this.profiles.register(plugin); }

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
    const project = value.project ? await this.saveProject(value.project) : await this.project(value.request.projectId);
    if (value.request.projectId !== project.id) throw new Error('Plan request and project identities differ');
    const request = TestRequestSchema.parse({...value.request, id: id('request'), createdAt: new Date().toISOString()});
    const sources: SourceDocument[] = [];
    for (const sourceId of request.sourceIds) sources.push(await this.store.get<SourceDocument>('sources', sourceId));
    const profile = this.profiles.profileFor(project.profileId);
    const plan = await new TestPlanner(profile, this.modelFactory(project, profile)).plan(project, request, sources);
    await this.store.put('test-requests', request.id, request, true);
    await this.store.put('test-plans', plan.id, plan, true);
    return plan;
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

  private async executeRun(input: unknown, requireBaseline = false,executeCode?:CodeExecutor,parentSignal?:AbortSignal,reservation?:DeviceReservation) {
    this.assertOpen();
    await this.assertCurrentRuntime();
    const value = RunInputSchema.parse(input);
    if (requireBaseline && !value.baselineReportId) throw new Error('Regression execution requires baselineReportId');
    const plan = await this.store.get<TestPlan>('test-plans', value.planId);
    const project = await this.project(plan.projectId);
    const scenario = value.scenarioId ? ScenarioSchema.parse(await this.store.get<Scenario>('scenarios', value.scenarioId)) : undefined;
    const baseline = value.baselineReportId ? await this.store.get<TestReport>('test-reports', value.baselineReportId) : undefined;
    if (baseline && (baseline.projectId !== project.id || baseline.planId !== plan.id)) throw new Error('Baseline report belongs to another project or plan');
    const spec = RunSpecSchema.parse({
      id: id('run'),
      projectId: project.id,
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
    const controller=new AbortController();this.activeOperations.set(spec.id,{kind:'run',controller});
    try{return await new RunCoordinator(this.store, profile, {
      signal:parentSignal?AbortSignal.any([parentSignal,controller.signal]):controller.signal,
      deviceAllocator:this.deviceAllocator,
      executeCode,reservation,environmentSignature:this.buildId,
      onCleanupFailure:(id,session)=>this.cleanupSessions.set(id,session),
      trafficFactory: (...args) => args[2].platform==='android'||args[4].networkRoute?new GoTrafficProvider(...args):undefined,
      secretResolver: (name, selectedProject) => selectedProject.secretEnv[name] ? process.env[selectedProject.secretEnv[name]!] : undefined,
      model: this.modelFactory(project, profile),
    }).run(spec, project, plan, scenario, baseline);
    }finally{this.activeOperations.delete(spec.id);}
  }

  private async explore(input: unknown) {
    await this.assertCurrentRuntime();
    const operationId=id('exploration'),controller=new AbortController();
    this.activeOperations.set(operationId,{kind:'exploration',controller});
    try{
      const value = ExplorationInputSchema.parse(input), project = await this.project(value.projectId), profile = this.profiles.profileFor(project.profileId);
      controller.signal.throwIfAborted();
      const model = this.modelFactory(project, profile);
      if (!model) throw new Error('Intelligent exploration requires an explicitly configured project model');
      return await new ExplorationCoordinator(this.store, profile, model, {signal:controller.signal,traceId:operationId,deviceAllocator:this.deviceAllocator,onCleanupFailure:(id,session)=>this.cleanupSessions.set(id,session)}).explore(value, project);
    }finally{this.activeOperations.delete(operationId);}
  }

  private async freeze(input: unknown) {
    const value = FreezeExplorationInputSchema.parse(input);
    for (const sourceId of value.sourceIds) await this.store.get<SourceDocument>('sources', sourceId);
    const trace = ExplorationTraceSchema.parse(await this.store.get<ExplorationTrace>('explorations', value.explorationId));
    const project = await this.project(trace.projectId), profile = this.profiles.profileFor(project.profileId);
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
    const {paths}=z.object({paths:z.array(z.string().regex(/^artifacts\/[A-Za-z0-9_.-]+\/(?:[A-Za-z0-9_.-]+\/)*[A-Za-z0-9_.-]+$/)).max(500)}).strict().parse(input);
    return Promise.all(paths.map(async relative=>{const owned=await this.store.ownedArtifact(relative),hash=createHash('sha256');await new Promise<void>((resolve,reject)=>{const stream=createReadStream(owned.path);stream.on('data',chunk=>hash.update(chunk));stream.once('error',reject);stream.once('end',resolve);});return{path:relative,size:owned.size,sha256:hash.digest('hex')};}));
  }

  private async deviceOperation(input:unknown){
    await this.assertCurrentRuntime();
    const request=DeviceOperationSchema.parse(input),device=(await this.deviceAllocator.list()).find(d=>d.id===request.deviceId);
    if(!device||!['device','driver_unavailable'].includes(device.status))throw new ActionRejectedError('Selected device is not online or authorized');
    const capability=[...describeApplicationOperations(device),...describeSystemOperations(device)].find(c=>c.operation===request.operation)!;
    if(capability.availability!=='available')throw Object.assign(new Error('Device operation requires platform setup'),{code:'UNSUPPORTED_CAPABILITY'});
    const operationId=id('device_operation'),controller=new AbortController();this.activeOperations.set(operationId,{kind:'device',controller});
    let owner:DeviceSession|undefined;
    try{
      owner=await DeviceSession.acquire(this.deviceAllocator,this.store,device,{signal:controller.signal});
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
    const operationId=id('helper_operation'),controller=new AbortController();this.activeOperations.set(operationId,{kind:'device',controller});
    let owner:DeviceSession|undefined,failure:unknown;
    try{
      owner=await DeviceSession.acquire(this.deviceAllocator,this.store,device,{signal:controller.signal});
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

  private async readDebugObservation(driver:Driver,options:{screenshot?:boolean;tree?:boolean;completeTree?:boolean},eventOwner?:string){
    const deadline=Date.now()+15000;
    for(;;){
      try{return await driver.observe(options);}
      catch(error){
        if(!(error instanceof ObservationUnavailableError)||Date.now()>=deadline)throw error;
        if(eventOwner)await this.store.event(eventOwner,'debug_observation_unavailable',{code:error.code,message:error.message});
        await new Promise(resolve=>setTimeout(resolve,Math.min(100,Math.max(1,deadline-Date.now()))));
      }
    }
  }

  private async debugStart(input: unknown) {
    await this.assertCurrentRuntime();
    const value = z.object({deviceId: z.string().min(1), appId: z.string().regex(/^[A-Za-z0-9_.-]+$/), restartApp: z.boolean().default(false)}).strict().parse(input);
    const device = (await this.deviceAllocator.list()).find(candidate => candidate.id === value.deviceId);
    if (!device || device.status !== 'device') throw new Error('Selected device is not ready');
    const owner=await DeviceSession.acquire(this.deviceAllocator,this.store,device);
    const driver=owner.driver;
    try {
      const launch = await driver.launch(value.appId, value.restartApp);
      const observation = await this.readDebugObservation(driver,{screenshot:true,tree:true},owner.id);
      if (observation.appId !== value.appId) throw new Error(`Foreground App is ${observation.appId || '(unknown)'}`);
      const session: DebugSession = {id: id('debug'), device, appId: value.appId, driver, owner, observation, startedAt: new Date().toISOString(),needsObservation:false,outcomeUnknown:false};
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

  private async debugObserve(input: unknown) {
    const value = z.object({sessionId: z.string().min(1), sinceObservationId:z.string().optional(), screenshot: z.boolean().default(true), tree: z.boolean().default(true),completeTree:z.boolean().default(false)}).strict().parse(input);
    const session = this.debugSession(value.sessionId);
    const previous=session.observation;
    const observation = await this.readDebugObservation(session.driver,{screenshot:value.screenshot,tree:value.tree,completeTree:value.completeTree},session.id);
    if(observation.appId!==session.appId)throw new ActionRejectedError(`Foreground App is ${observation.appId||'(unknown)'}, expected ${session.appId}`);
    session.observation = observation;session.needsObservation=false;
    await this.store.event(session.id, 'debug_observation', {id: observation.id, appId: observation.appId, at: observation.at});
    if(value.sinceObservationId===undefined)return{sessionId:session.id,observation:this.publicObservation(observation)};
    const completeProjection=(frame:Observation)=>{const view=modelObservation(frame,false);return!view.omittedElements&&!view.truncatedFields;};
    const delta=diffObservation(value.sinceObservationId===previous.id&&completeProjection(previous)&&completeProjection(observation)?previous:undefined,observation);
    return{sessionId:session.id,delta};
  }

  private async debugAct(input: unknown) {
    const value = z.object({sessionId: z.string().min(1), action: ActionSchema}).strict().parse(input);
    const session = this.debugSession(value.sessionId);
    if(value.action.type==='fill'&&value.action.sensitive)throw new ActionRejectedError('Sensitive input requires a Wright fillSecret context');
    if(session.outcomeUnknown)throw new ActionRejectedError('Previous action outcome is unknown; close this session before continuing');
    if(session.needsObservation)throw new ActionRejectedError('A fresh observation is required before the next action');
    if('observationId' in value.action&&value.action.observationId!==session.observation.id)throw new ActionRejectedError('Observation was replaced; observe before acting');
    const recordedAction=value.action.type==='fill'&&value.action.sensitive?{...value.action,text:'[REDACTED]'}:value.action;
    await this.store.event(session.id, 'debug_action_intent', {action: recordedAction});
    try {
      await session.driver.act(value.action, session.observation);
    } catch (error) {
      session.needsObservation=true;
      if(!(error instanceof ActionRejectedError))session.outcomeUnknown=true;
      await this.store.event(session.id, 'debug_action_failed', {type: value.action.type,dispatched:error instanceof ActionRejectedError?false:'unknown', outcome: 'not_replayed', error: error instanceof Error ? error.message : String(error)});
      throw error instanceof ActionRejectedError?error:new UnknownActionOutcomeError(error instanceof Error?error.message:String(error),{cause:error});
    }
    if(value.action.type==='switch_context')session.appId=value.action.appId;
    session.needsObservation=true;await this.store.event(session.id,'debug_action_completed',{type:value.action.type});
    try{const observation=await session.driver.observe({screenshot:true,tree:true});if(observation.appId!==session.appId)throw new ActionRejectedError(`Foreground App is ${observation.appId||'(unknown)'}, expected ${session.appId}`);session.observation=observation;session.needsObservation=false;await this.store.event(session.id,'debug_post_action_observation',{id:observation.id,appId:observation.appId,at:observation.at});return{sessionId:session.id,observation:this.publicObservation(observation),requiresObservation:false};}
    catch(error){await this.store.event(session.id,'debug_post_action_observation_failed',{type:value.action.type,error:error instanceof Error?error.message:String(error)});return{sessionId:session.id,observation:this.publicObservation(session.observation),requiresObservation:true,observationError:error instanceof Error?error.message:String(error)};}
  }

  private inspectorState(session:DebugSession){
    if(!session.inspector)throw new Error('Session is not an Inspector session');
    return{
      sessionId:session.id,device:session.device,appId:session.appId,startedAt:session.startedAt,
      observation:this.publicObservation(session.observation),candidates:inspectObservation(session.observation),
      generatedCode:renderInspectorTest(session.inspector.title,session.inspector.lines),
      recordedSteps:session.inspector.lines.length,requiresObservation:session.needsObservation,
    };
  }

  private async inspectorStart(input:unknown){
    const value=z.object({deviceId:z.string().min(1),appId:z.string().regex(/^[A-Za-z0-9_.-]+$/),restartApp:z.boolean().default(false),title:z.string().trim().min(1).max(200).default('Recorded mobile flow')}).strict().parse(input);
    const started=await this.debugStart({deviceId:value.deviceId,appId:value.appId,restartApp:value.restartApp});
    const session=this.debugSession((started as {sessionId:string}).sessionId);
    session.inspector={title:value.title,lines:[]};
    await this.store.event(session.id,'inspector_started',{title:value.title});
    return this.inspectorState(session);
  }

  private async inspectorObserve(input:unknown){
    const value=z.object({sessionId:z.string().min(1),screenshot:z.boolean().default(true),tree:z.boolean().default(true)}).strict().parse(input);
    await this.debugObserve(value);
    return this.inspectorState(this.debugSession(value.sessionId));
  }

  private async inspectorAct(input:unknown){
    const value=z.object({sessionId:z.string().min(1),command:InspectorCommandSchema}).strict().parse(input);
    const session=this.debugSession(value.sessionId);
    if(!session.inspector)throw new Error('Session is not an Inspector session');
    if(session.needsObservation&&value.command.type!=='observe')throw new ActionRejectedError('A fresh observation is required before recording the next step');
    const compiled=compileInspectorCommand(value.command,session.observation);
    if(compiled.kind==='action')await this.debugAct({sessionId:session.id,action:compiled.action});
    else if(compiled.kind==='observe')await this.debugObserve({sessionId:session.id,screenshot:true,tree:true});
    session.inspector.lines.push(compiled.code);
    await this.store.event(session.id,'inspector_step_recorded',{kind:compiled.kind,code:compiled.code,observationId:session.observation.id});
    return this.inspectorState(session);
  }

  private async inspectorClose(input:unknown){
    const value=z.object({sessionId:z.string().min(1)}).strict().parse(input),session=this.debugSession(value.sessionId);
    await this.closeDebug(session.id);
    return{...this.inspectorState(session),closed:true};
  }

  private async closeDebug(sessionId: string) {
    const session = this.debugSession(sessionId);
    await session.owner.close();
    this.debugSessions.delete(sessionId);
    await this.store.event(session.id,'debug_closed',{});
    return {sessionId, closed: true};
  }

  async state() {
    const [projects, requests, plans, scenarios, explorations, attempts, reports] = await Promise.all([
      this.store.list<Project>('projects'),
      this.store.list('test-requests'),
      this.store.list<TestPlan>('test-plans'),
      this.store.list<Scenario>('scenarios'),
      this.store.list<ExplorationTrace>('explorations'),
      this.store.list('run-attempts'),
      this.store.list<TestReport>('test-reports'),
    ]);
    return {
      product: {name: 'Vela', apiVersion: 1, profiles: this.profiles.list()},
      projects,
      requests,
      plans,
      scenarios: scenarios.map(scenario => ({id: scenario.id, name: scenario.name, projectId: scenario.projectId, caseIds: scenario.caseIds, ruleCount: scenario.rules.length, createdAt: scenario.createdAt})),
      explorations,
      attempts,
      reports,
      deviceReservations:this.devicePool.inventory,
      activeOperations:[...this.activeOperations].map(([id,{kind}])=>({id,kind})),
      pendingRecovery:await recoveryStatus(this.store),
      pendingCleanup:[...this.cleanupSessions].map(([id,session])=>({id,deviceId:session.driver.device.id})),
      debugSessions: [...this.debugSessions.values()].map(session => ({id: session.id, device: session.device, appId: session.appId, startedAt: session.startedAt, observationId: session.observation.id,mode:session.inspector?'inspector':'debug'})),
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
        const session=this.cleanupSessions.get(id);if(!session)return recoverDevice(this.store,this.deviceAllocator,id);
        await session.close();this.cleanupSessions.delete(id);await this.store.event(id,'cleanup_recovered',{});
        return{id,released:true};
      }
      case 'operation.cancel': {
        const {id}=z.object({id:z.string().min(1)}).strict().parse(input);
        const operation=this.activeOperations.get(id);if(!operation)throw new Error('Operation is not active');
        operation.controller.abort(new Error('Operation cancelled'));return{id,cancellationRequested:true};
      }
      case 'suite.execute': {
        await this.assertCurrentRuntime();
        const value=z.object({config:z.string().min(1),selection:RunSelectionSchema.default({})}).strict().parse(input);
        const operationId=id('suite'),controller=new AbortController();this.activeOperations.set(operationId,{kind:'suite',controller});
        try{return await executeSuite({allocate:(criteria,signal,timeoutMs)=>this.devicePool.reserve(this.store,criteria,{signal,timeoutMs}),call:<T>(method:string,input?:unknown)=>this.dispatch(method,input) as Promise<T>,executeCode:(input,execute,signal,reservation)=>this.executeRun(input,false,execute,AbortSignal.any([controller.signal,signal]),reservation)},value.config,value.selection,controller.signal);}
        finally{this.activeOperations.delete(operationId);}
      }
      case 'suite.collect': {
        await this.assertCurrentRuntime();
        const value=z.object({config:z.string().min(1),selection:RunSelectionSchema.default({})}).strict().parse(input);
        const collected=await collectFromConfig(path.resolve(value.config),value.selection);
        return collected.definitions.map(({testCase,selection})=>({selection,id:testCase.id,title:testCase.title,tags:testCase.tags,platform:testCase.platform,dependsOn:testCase.dependsOn,source:testCase.source,sourceHash:testCase.codeHash}));
      }
      case 'device.operations': {const value=z.object({deviceId:z.string().optional()}).strict().parse(input);const devices=await this.deviceAllocator.list();return devices.filter(device=>!value.deviceId||device.id===value.deviceId).map(device=>({device,capabilities:{...deviceCapabilities(device),network:networkCapabilities(device)},operations:[...describeApplicationOperations(device),...describeSystemOperations(device)],actions:describeActions(device)}));}
      case 'device.execute': return this.deviceOperation(input);
      case 'service.info': return {product: {name: 'Vela', apiVersion: 1, profiles: this.profiles.list()}};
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
        const attempt = await this.store.get<{projectId: string}>('run-attempts', attemptId);
        const project = await this.project(attempt.projectId);
        return trafficReport(this.store, attemptId, this.profiles.profileFor(project.profileId));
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
        const worker = new NetworkWorker(this.store);
        try { return await prepareCertificate(this.store, worker, device); }
        finally { await worker.stop(); }
      }
      case 'protocol.describe': {
        const value = z.object({projectId: z.string(), symbol: z.string().optional(), query: z.string().optional(), offset: z.number().optional(), limit: z.number().optional()}).strict().parse(input);
        return protocolQuery(this.store, await this.project(value.projectId), value);
      }
      case 'debug.start': return this.debugStart(input);
      case 'debug.observe': return this.queuedSession(input,()=>this.debugObserve(input));
      case 'debug.act': return this.queuedSession(input,()=>this.debugAct(input));
      case 'debug.close': return this.closeDebug(z.object({sessionId: z.string()}).parse(input).sessionId);
      case 'inspector.start': return this.inspectorStart(input);
      case 'inspector.observe': return this.queuedSession(input,()=>this.inspectorObserve(input));
      case 'inspector.act': return this.queuedSession(input,()=>this.inspectorAct(input));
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
      await Promise.allSettled([...this.pending]);
      const errors: unknown[] = [];
      for (const sessionId of [...this.debugSessions.keys()]) try { await this.closeDebug(sessionId); } catch (error) { errors.push(error); }
      for(const [id,session] of this.cleanupSessions)try{await session.close();this.cleanupSessions.delete(id);}catch(error){errors.push(error);}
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
