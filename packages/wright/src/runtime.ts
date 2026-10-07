import {setTimeout as pause} from 'node:timers/promises';
import {z} from 'zod';
import {ExecutionBudget,BudgetExceededError} from './budget.js';
import {UnknownActionOutcomeError} from '@vela/device/integration';
import {
  diagnosticOperation,EnvironmentTransaction,WebViewTargets,parseWebViewResult,
  ActionRejectedError,
  TargetChangedError,
  DeviceOperationSchema,deviceOperation,isReadOnlyDeviceOperation,
  sameTargetRegion,sameImageRegion,findTargetRegion,
  resolveFresh,
  verifiedAppContent,
  LocalDeviceAllocator,
  DeviceSession,
  ObservationUnavailableError,
  type DeviceAllocator,
  type DeviceReservation,
  type DeviceOwnership,
  type Driver,
} from '@vela/device/integration';
import type {Action, Device, Element, Observation} from '@vela/device/protocol';
import {AsyncLocalStorage} from 'node:async_hooks';
import {
  JsonValue,PlannedWebViewAction,
  CaseSchema,
  CheckSchema,
  ExplorationDecisionSchema,
  EvidenceBundleSchema,
  RunAttemptSchema,
  RunSpecSchema,
  TestStepSchema,
  TestPlanSchema,
  TestReportSchema,
  aggregate,
  type CaseResult,
  type Check,
  type CheckResult,
  type EvidenceBundle,
  type NetworkObservation,
  type Project,
  type RunAttempt,
  type RunEvent,
  type RunSpec,
  type Scenario,
  type SourceDocument,
  type TestCase,
  type TestPlan,
  type TestReport,
  type TestRequest,
  type TestStep,
  type StepAction,
} from './contracts.js';
import {validateScenario} from './scenarios.js';
import {bytesHash,digest, id} from './identity.js';
import {evaluate,checkNeedsCompleteTree} from './verdict.js';
import type {ExplorationModel,PlanningModel,ModelTimelineFrame} from './model.js';
import type {TestProfile} from './profile.js';
import {locateObservation,locatorNeedsCompleteTree,waitForLocators,waitForLocatorState,reusableLocatorObservation,LocatorScopeMissingError,type LocatorExpression} from './locator.js';
import {ScreenshotAssertionSchema,compareScreenshots} from './screenshot.js';
import {GroundingRequestSchema,GroundingDecisionSchema,GroundingSearchDecisionSchema,GroundedTargetSchema} from './grounding.js';
import {actionScroll,scrollAdjustment,scrollContainer,scrollTargetVisible} from './scroll.js';
import {SecretLedger} from './secrecy.js';
import {focusedModelObservation,modelObservation,resolveFocusedVisualAction,type ModelObservation} from './observation.js';
import {GoalPlanSchema,type GoalPlan,ObservationReviewSchema,type GroundingModel,type ObservationQuerier,type ObservationReviewer,type TimelineQuerier} from './model.js';
import {AgentToolDescriptorsSchema,CodeExecutionError,RegisteredActionEventSchema,AuthoredAssertionSchema,TimelineQueryRequestSchema,withAbort,type CodeExecutor,type TestRuntime,type RuntimeAgentTools} from './execution.js';
import {AgentProgressGuard,AgentTraceIndexSchema,AgentTraceSchema,agentTraceFamilyId,agentTraceId,observationFingerprint,traceAction,type AgentTrace} from './agent.js';
import {captureTimeline,type CapturedTimeline} from './timeline.js';

export interface ArtifactStore {
  file(...parts: string[]): string;
  put(kind: string, key: string, value: unknown, immutable?: boolean): Promise<void>;
  get<T>(kind: string, key: string): Promise<T>;
  event(ownerId: string, type: string, data: unknown): Promise<RunEvent>;
  events(ownerId: string): Promise<RunEvent[]>;
  blob(ownerId: string, name: string, data: string | Uint8Array): Promise<string>;
  readArtifact?(relative:string):Promise<Uint8Array>;
}

export interface TrafficProvider {
  start(): Promise<void>;
  beginCase?():Promise<void>;
  snapshot(): Promise<NetworkObservation>;
  close(): Promise<void>;
}
type OwnedAgentTools=Pick<RuntimeAgentTools,'definitions'>&{invoke(name:string,input:unknown):Promise<unknown>};

/** Network assertions see only evidence first observed during the current case. */
export class CaseTrafficScope implements TrafficProvider {
  private flows=new Set<string>();
  private failures=new Map<string,number>();
  private droppedFlows=0;
  private droppedFailures=0;
  constructor(private readonly source:TrafficProvider){}
  start(){return this.source.start();}
  close(){return this.source.close();}
  async beginCase(){
    const value=await this.source.snapshot();this.flows=new Set(value.flows.map(flow=>flow.id));
    this.failures=new Map((value.interceptionFailures??[]).map(failure=>[failure.id,failure.count]));
    this.droppedFlows=value.droppedFlows;this.droppedFailures=value.droppedInterceptionFailures??0;
  }
  async snapshot():Promise<NetworkObservation>{
    const value=await this.source.snapshot();
    const interceptionFailures=value.interceptionFailures?.flatMap(failure=>{const count=failure.count-(this.failures.get(failure.id)??0);return count>0?[{...failure,count}]:[];});
    return{...value,flows:value.flows.filter(flow=>!this.flows.has(flow.id)),droppedFlows:Math.max(0,value.droppedFlows-this.droppedFlows),...(interceptionFailures?{interceptionFailures}:{}),droppedInterceptionFailures:Math.max(0,(value.droppedInterceptionFailures??0)-this.droppedFailures)};
  }
}

/** Serial groups are atomic scheduling units; their frozen declaration order is authoritative. */
export function orderTestCases(selected:readonly TestCase[],complete:readonly TestCase[]=selected){
 const selectedIds=new Set(selected.map(c=>c.id)),units=new Map<string,TestCase[]>(),completed=new Set<string>(),ordered:TestCase[]=[];
 for(const c of selected){for(const dep of c.dependsOn){if(dep===c.id)throw new Error(`Case ${c.id} cannot depend on itself`);if(!selectedIds.has(dep))throw new Error(`Case ${c.id} requires selected dependency ${dep}`);}const key=c.execution?.serialGroup?'serial:'+c.execution.serialGroup:'case:'+c.id;const members=units.get(key)??[];members.push(c);units.set(key,members);}
 for(const [key,members] of units)if(key.startsWith('serial:')){
  const declaration=complete.filter(c=>c.execution?.serialGroup===members[0]!.execution!.serialGroup);if(declaration.length!==members.length)throw new Error('A serial group must be selected as a complete unit');
  const positions=new Map(declaration.map((c,i)=>[c.id,i]));members.sort((a,b)=>positions.get(a.id)!-positions.get(b.id)!);
  for(const [index,c] of members.entries())for(const dep of c.dependsOn)if(positions.has(dep)&&positions.get(dep)!>=index)throw new Error('Serial dependencies must follow frozen declaration order');
 }
 const pending=new Map([...units].map(([key,members])=>{const ids=new Set(members.map(c=>c.id));return[key,{members,dependencies:members.flatMap(c=>c.dependsOn).filter(dep=>!ids.has(dep))}] as const;}));
 while(pending.size){const ready=[...pending].filter(([,unit])=>unit.dependencies.every(dep=>completed.has(dep)));if(!ready.length)throw new Error('Selected case dependencies cannot be scheduled as atomic units');for(const [key,unit] of ready){ordered.push(...unit.members);for(const c of unit.members)completed.add(c.id);pending.delete(key);}}
 return ordered;
}

export class FixtureCompiler {
  constructor(private readonly profile: TestProfile) {}
  compile(project: Project, plan: TestPlan, caseIds: string[], scenario?: Scenario) {
    this.profile.validateProject(project);
    const selected = caseIds.map(caseId => {
      const testCase = plan.cases.find(candidate => candidate.id === caseId);
      if (!testCase) throw new Error(`Plan does not contain case ${caseId}`);
      this.profile.validateCase(testCase);
      return testCase;
    });
    if (new Set(caseIds).size !== caseIds.length) throw new Error('RunSpec contains duplicate case IDs');
    const ordered=orderTestCases(selected,plan.cases);
    if (!scenario) {
      if (selected.some(testCase => testCase.checks.some(check => check.requiresMock || check.ruleRef === 'scenario'))) throw new Error('Selected cases require a frozen fixture scenario');
      return ordered.map(testCase => CaseSchema.parse({...testCase, checks: this.profile.bindChecks(testCase.checks, undefined)}));
    }
    validateScenario(scenario);
    this.profile.validateScenario(scenario);
    if (scenario.projectId !== project.id) throw new Error('Scenario belongs to another project');
    if (!scenario.caseIds.length) throw new Error('Scenario must explicitly bind its test cases');
    for (const testCase of ordered) if (!scenario.caseIds.includes(testCase.id)) throw new Error(`Scenario is not bound to case ${testCase.id}`);
    return ordered.map(testCase => CaseSchema.parse({...testCase, checks: this.profile.bindChecks(testCase.checks, scenario)}));
  }
}

export class TestPlanner {
  constructor(private readonly profile: TestProfile, private readonly provider?: PlanningModel) {}

  async plan(project: Project, request: TestRequest, sources: SourceDocument[] = [], signal?: AbortSignal): Promise<TestPlan> {
    if (request.projectId !== project.id) throw new Error('Request belongs to another project');
    this.profile.validateProject(project);
    const cases = request.cases?.map(testCase => CaseSchema.parse(testCase))
      ?? await this.provider?.plan(project, request, sources, signal)
      ?? (() => { throw new Error('A prose request needs an explicitly configured ModelProvider'); })();
    if (!cases.length) throw new Error('Test plan contains no cases');
    const allowedSources = new Set(request.sourceIds);
    for (const testCase of cases) {
      this.profile.validateCase(testCase);
      if (testCase.platform && testCase.platform !== project.platform) throw new Error(`Case ${testCase.id} targets ${testCase.platform}, not project platform ${project.platform}`);
      if (testCase.sourceIds.some(sourceId => !allowedSources.has(sourceId)) || testCase.checks.some(check => check.sourceIds.some(sourceId => !allowedSources.has(sourceId)))) throw new Error(`Case ${testCase.id} references a source outside this request`);
      if (testCase.preconditions.length || testCase.unresolved.length) {
        // The plan remains useful and reviewable, but RunCoordinator will not
        // silently execute a case with unresolved prerequisites.
      }
    }
    return TestPlanSchema.parse({
      id: id('plan'),
      requestId: request.id,
      projectId: project.id,
      project: {appId: project.appId, platform: project.platform, profileId: project.profileId},
      title: request.title,
      cases,
      sourceHash: digest({title: request.title, goal: request.goal, constraints: request.constraints, sources: sources.map(source => ({name: source.name, hash: source.hash})), cases}),
      createdAt: new Date().toISOString(),
    });
  }
}

export class EvidenceCollector {
  readonly observationIds: string[] = [];
  readonly screenshots:Record<string,{path:string;sha256:string}>={};
  readonly actionEventIds: string[] = [];
  readonly artifacts: string[] = [];
  readonly warnings: string[] = [];
  private screenshotCount = 0;
  readonly secrets=new SecretLedger();

  constructor(private readonly store: ArtifactStore, readonly attemptId: string) {}

  async readImage(reference:string){if(!this.store.readArtifact)throw new ActionRejectedError('This artifact store cannot read image anchors');return Buffer.from(await this.store.readArtifact(reference));}
  async imageArtifact(name:string,bytes:Buffer){
    if(!this.secrets.pixelsAllowed)throw new ActionRejectedError('Image evidence is unavailable after secret input');
    const file=await this.store.blob(this.attemptId,id(name)+'.png',bytes);this.artifacts.push(file);return file;
  }

  async attachment(caseId:string,name:string,input:{contentType:string;body:string|Uint8Array}){
    if(!name||name.length>200||!input.contentType||input.contentType.length>100)throw new Error('Attachment metadata is invalid');
    const text=input.contentType.startsWith('text/')||['application/json','application/xml'].includes(input.contentType);
    if(!text&&!this.secrets.pixelsAllowed)throw new ActionRejectedError('Binary attachments are unavailable after secret input');
    const bytes=Buffer.from(input.body);if(bytes.length>16*1024*1024)throw new Error('Attachment exceeds 16 MiB');
    const body=text?Buffer.from(this.secrets.text(bytes.toString('utf8'))):bytes;
    const extension=input.contentType==='image/png'?'.png':input.contentType==='application/json'?'.json':text?'.txt':'.bin';
    const file=await this.store.blob(this.attemptId,id('attachment')+extension,body);this.artifacts.push(file);
    await this.action('test_attachment',{caseId,name,contentType:input.contentType,path:file,bytes:body.length});
  }

  async visualFocus(observationId:string,frame:ModelObservation){
    if(!frame.screenshot||!frame.imageHash||!frame.visualFrame)throw new ActionRejectedError('Focused visual evidence is incomplete');
    const file=await this.store.blob(this.attemptId,`${id('visual_focus')}.png`,Buffer.from(frame.screenshot,'base64'));this.artifacts.push(file);
    await this.action('visual_focus',{observationId,imageHash:frame.imageHash,sourceImageHash:frame.visualFrame.sourceImageHash,rect:frame.visualFrame.rect,depth:frame.visualFrame.depth,path:file});
  }

  async timeline(caseId:string,capture:CapturedTimeline):Promise<ModelTimelineFrame[]>{
    if(!this.secrets.pixelsAllowed)throw new ActionRejectedError('Temporal pixel evidence is unavailable after secret input');
    const paths=new Map<string,string>(),frames:ModelTimelineFrame[]=[],evidence:Record<string,unknown>[]=[];
    for(const frame of capture.frames){
      const imageHash=bytesHash(frame.bytes),extension=frame.mimeType==='image/jpeg'?'.jpg':'.png';let path=paths.get(imageHash);
      if(!path){path=await this.store.blob(this.attemptId,`${id('timeline_frame')}${extension}`,frame.bytes);paths.set(imageHash,path);this.artifacts.push(path);this.screenshotCount++;}
      frames.push({sequence:frame.sequence,receivedAt:frame.receivedAt,mimeType:frame.mimeType,imageHash,screenshot:frame.bytes.toString('base64')});
      evidence.push({sequence:frame.sequence,receivedAt:frame.receivedAt,mimeType:frame.mimeType,imageHash,path});
    }
    await this.action('temporal_observation',{caseId,source:capture.source,mode:capture.mode,startedAt:capture.startedAt,endedAt:capture.endedAt,frameCount:frames.length,uniqueImages:paths.size,frames:evidence});
    return frames;
  }

  async observation(observation: Observation) {
    const artifactRefs: Record<string, string> = {};
    if (observation.screenshot && this.secrets.pixelsAllowed) {
      const path = await this.store.blob(this.attemptId, `${observation.id}.png`, Buffer.from(observation.screenshot, 'base64'));
      this.artifacts.push(path);
      artifactRefs.screenshot = path;this.screenshots[observation.id]={path,sha256:bytesHash(Buffer.from(observation.screenshot,'base64'))};
      this.screenshotCount++;
    }
    if (observation.tree) {
      const extension = observation.treeFormat === 'json' ? 'json' : 'xml';
      const path = await this.store.blob(this.attemptId, `${observation.id}.${extension}`, this.secrets.text(observation.tree));
      this.artifacts.push(path);
      artifactRefs.tree = path;
    }
    const event = await this.store.event(this.attemptId, 'observation', this.secrets.eventData({
      id: observation.id,
      at: observation.at,
      appId: observation.appId,
      width: observation.width,
      height: observation.height,
      treeComplete: observation.treeComplete,
      treeSource: observation.treeSource,
      treeError: observation.treeError,
      timings: observation.timings,
      warnings: observation.warnings,
      artifacts: artifactRefs,
    }));
    this.observationIds.push(observation.id);
    for (const warning of observation.warnings ?? []) this.warnings.push(this.secrets.text(warning));
    return observation;
  }

  async action(type: string, data: unknown) {
    const event = await this.store.event(this.attemptId, type, this.secrets.eventData(data));
    this.actionEventIds.push(event.id);
    return event;
  }

  addArtifacts(paths: string[]) { this.artifacts.push(...paths); }
  warn(message: string) { this.warnings.push(this.secrets.text(message)); }
  async record<T>(kind:string,key:string):Promise<T|undefined>{try{return await this.store.get<T>(kind,key);}catch(error:any){if(error?.code==='ENOENT')return undefined;throw error;}}
  putRecord(kind:string,key:string,value:unknown){return this.store.put(kind,key,this.secrets.redact(value));}

  bundle(network: NetworkObservation | undefined, video: EvidenceBundle['completeness']['video'], networkRequested = false, networkSupported = true): EvidenceBundle {
    const networkStatus: EvidenceBundle['completeness']['network'] = networkRequested && !networkSupported ? 'unsupported' : !network ? (networkRequested ? 'partial' : 'not_requested')
      : network.archiveError || network.droppedFlows || network.inflight || network.observedRequestsComplete === false ? 'partial' : 'complete';
    return EvidenceBundleSchema.parse({
      id: id('evidence'),
      attemptId: this.attemptId,
      observationIds: [...new Set(this.observationIds)],
      actionEventIds: [...new Set(this.actionEventIds)],
      networkFlowIds: network?.flows.map(flow => flow.id) ?? [],
      artifacts: [...new Set(this.artifacts)],
      completeness: {device: this.observationIds.length > 0, screenshots: this.screenshotCount > 0, network: networkStatus, video},
      warnings: [...new Set(this.warnings)],
      createdAt: new Date().toISOString(),
    });
  }
}

export class VerdictEngine {
  constructor(private readonly profile: TestProfile) {}
  needsNetwork(check: Check) { return this.profile.needsNetwork(check); }
  evaluate(check: Check, observation: Observation | undefined, network: NetworkObservation | undefined): CheckResult {
    return this.profile.evaluate(check, observation, network) ?? evaluate(check, observation, network);
  }
}

export {UnknownActionOutcomeError} from '@vela/device/integration';

class AssertionFailure extends Error {
  constructor(readonly result:CheckResult){super(result.reason);}
}
export class CaseExecutor {
  private actions = 0;
  private nativeCompleted = 0;
  private caseId = '';
  private actionUnknown=false;
  private caseBudget?:ExecutionBudget;
  private get signal(){return this.caseBudget?.signal??this.runSignal;}
  constructor(
    private readonly driver: Driver,
    private readonly collector: EvidenceCollector,
    private readonly verdicts: VerdictEngine,
    private readonly spec: RunSpec,
    private readonly traffic?: TrafficProvider,
    private readonly secretResolver: (name:string)=>string|undefined = () => undefined,
    private readonly project?:Project,
    private readonly profile?:TestProfile,
    private readonly agentModel?:ExplorationModel & Partial<ObservationReviewer&ObservationQuerier&TimelineQuerier&GroundingModel>,
    private readonly executeCode?:CodeExecutor,
    private readonly runSignal:AbortSignal=new AbortController().signal,
    private environmentHash?:string,
    private readonly workerOwnership?:DeviceOwnership,
  ) {}

  private assertBudget(deadline: number) {
    if(this.signal.aborted)throw new ActionRejectedError('Run cancelled; no further actions dispatched');
    if (Date.now() >= deadline) throw new ActionRejectedError('Run timeout reached before the next action');
    if(this.actions>=this.spec.caseMaxActions)throw new ActionRejectedError('Test action budget exhausted');
  }

  private async observe(options: {screenshot?: boolean; tree?: boolean;completeTree?:boolean} = {},deadline=this.caseBudget?.deadline??Infinity) {
    const end=Math.min(deadline,this.caseBudget?.deadline??Infinity,Date.now()+15000);
    for(;;){
      if(this.signal.aborted)throw new ActionRejectedError('Run cancelled');
      try{
        const observation=await withAbort(this.driver.observe(this.collector.secrets.pixelsAllowed?options:{...options,screenshot:false}),this.signal);
        this.signal.throwIfAborted();return this.collector.observation(observation);
      }catch(error){
        // Only completed reads explicitly identified as a UI transition may
        // wait for a later observation. Mutations and failed transports are never retried.
        if(!(error instanceof ObservationUnavailableError)||Date.now()>=end)throw error;
        await this.collector.action('observation_unavailable',{caseId:this.caseId,code:error.code,message:error.message});
        await pause(Math.min(100,Math.max(1,end-Date.now())),undefined,{signal:this.signal});
      }
    }
  }

  private async observeAfterLaunch(deadline: number) {
    const launchDeadline = Math.min(deadline, Date.now() + 15_000);
    while (true) {
      try { return await this.observe({screenshot: true, tree: true}); }
      catch (error) {
        if (!(error instanceof ObservationUnavailableError) || Date.now() >= launchDeadline) throw error;
        await pause(100,undefined,{signal:this.signal});
      }
    }
  }

  get actionCount() { return this.actions; }
  private get remainingActions(){return this.spec.caseMaxActions-this.actions;}

  async start(deadline: number, restartApp = this.spec.restartApp, caseId?: string) {
    if(this.actionUnknown)throw new UnknownActionOutcomeError('Previous action outcome is unknown; no App relaunch dispatched');
    this.assertBudget(deadline);
    let launched:Awaited<ReturnType<Driver['launch']>>;
    try{launched=await withAbort(this.driver.launch(this.spec.appId,restartApp),this.signal);}catch(error){if(error instanceof ActionRejectedError)throw error;this.actionUnknown=true;throw new UnknownActionOutcomeError('App launch outcome is unknown: '+String(error),{cause:error});}
    await this.collector.action('app_launched', {...(caseId ? {caseId} : {}), appId: this.spec.appId, result: launched ?? null});
    const observation = await this.observeAfterLaunch(deadline);
    if (observation.appId !== this.spec.appId) throw new ActionRejectedError(`Foreground App is ${observation.appId || '(unknown)'}, expected ${this.spec.appId}`);
    return observation;
  }

  async performAction(id: string, title: string, action: StepAction, current: Observation | undefined, deadline: number) {
    return this.perform(TestStepSchema.parse({id, title, action}), current, deadline);
  }

  private async performAgent(step:TestStep&{action:Extract<StepAction,{type:'agent'}>},current:Observation|undefined,deadline:number,tools?:OwnedAgentTools){
    if(!this.project||!this.profile)throw new ActionRejectedError('Agent step requires a project and policy');
    if(!current||this.collector.secrets.pixelsAllowed&&!current.screenshot)current=await this.observe({screenshot:true,tree:true});const action={...step.action,cache:this.spec.agentCache??step.action.cache},startFingerprint=observationFingerprint(current),traceId=agentTraceId(this.project,this.caseId,step.id,action.goal,action.constraints,startFingerprint,this.environmentHash??'uncacheable'),traceFamilyId=agentTraceFamilyId(this.project,this.caseId,step.id,action.goal,action.constraints),history:{action:unknown;outcome:'completed'|'rejected';error?:string;result?:unknown}[]=[],recorded:AgentTrace['actions']=[],checkpoints:AgentTrace['checkpoints']=[];let modelCalls=0;
    const toolDefinitions=tools?AgentToolDescriptorsSchema.parse(tools.definitions):undefined;
    if(tools&&action.cache!=='off')throw new ActionRejectedError('Agent tools require explicit cache: off');
    let previousToolMutation:{signature:string;fingerprint:string}|undefined;
    const claimModelCall=()=>{if(++modelCalls>action.maxModelCalls)throw new ActionRejectedError('Agent model-call budget exhausted');};
    const checkpoint=async(goalId:string,expectation:string)=>{claimModelCall();current=await this.observe({screenshot:true,tree:true});const check=CheckSchema.parse({id:`agent_check_${checkpoints.length+1}`,kind:'visual',description:expectation,expected:expectation});const result=await this.reviewObservation(check,current,deadline);await this.collector.action('agent_checkpoint',{caseId:this.caseId,stepId:step.id,goalId,result});if(result.verdict!=='passed')throw new ActionRejectedError('Agent checkpoint is not established: '+result.reason);checkpoints.push({afterAction:recorded.length,goalId,expectation});};
    let cached:ReturnType<typeof AgentTraceSchema.safeParse>|undefined,replayMiss:string|undefined;
    if(action.cache!=='off'){
      if(!this.environmentHash)replayMiss='environment_identity_unavailable';
      else{
        const raw=await this.collector.record('action-traces',traceId);cached=AgentTraceSchema.safeParse(raw);
        if(!(cached.success&&cached.data.complete&&cached.data.startFingerprint===startFingerprint)){
          const index=AgentTraceIndexSchema.safeParse(await this.collector.record('agent-trace-indexes',traceFamilyId));
          replayMiss=!index.success?(raw===undefined?'no_record':'trace_record_invalid'):index.data.environmentHash!==this.environmentHash?'environment_changed':index.data.startFingerprint!==startFingerprint?'start_observation_changed':index.data.traceId!==traceId?'trace_identity_changed':raw===undefined?'trace_record_missing':'trace_record_invalid';
        }
      }
      if(replayMiss)await this.collector.action('agent_replay_miss',{caseId:this.caseId,stepId:step.id,traceFamilyId,traceId,reason:replayMiss,startFingerprint,environmentHash:this.environmentHash});
      if(action.cache==='strict'&&replayMiss)throw new ActionRejectedError('Strict agent replay is unavailable: '+replayMiss);
    }
    if(cached?.success&&cached.data.complete&&cached.data.startFingerprint===startFingerprint){
      await this.collector.action('agent_replay_started',{caseId:this.caseId,stepId:step.id,traceId,actions:cached.data.actions.length});let stale=false;
      for(const check of cached.data.checkpoints.filter(c=>c.afterAction===0))await checkpoint(check.goalId,check.expectation);
      for(const [index,item] of cached.data.actions.entries()){
        current=await this.observe({screenshot:false,tree:true});
        if(observationFingerprint(current)!==item.beforeFingerprint){stale=true;await this.collector.action('agent_replay_stale',{traceId,index,reason:'pre-action observation changed'});break;}
        const before=current;
        try{current=await this.perform(TestStepSchema.parse({id:`${step.id}_replay_${index+1}`,title:`Replay: ${item.rationale}`,action:item.action}),current,deadline);}
        catch(error){if(!(error instanceof ActionRejectedError))throw error;current=await this.observe({screenshot:true,tree:true});stale=true;await this.collector.action('agent_replay_stale',{traceId,index,error:error instanceof Error?error.message:String(error)});break;}
        history.push({action:item.action,outcome:'completed'});recorded.push(traceAction(item.action,item.rationale,before,current,this.collector.screenshots[before.id]));
        for(const check of cached.data.checkpoints.filter(c=>c.afterAction===index+1))await checkpoint(check.goalId,check.expectation);
        if(observationFingerprint(current)!==item.afterFingerprint){stale=true;await this.collector.action('agent_replay_stale',{traceId,index,reason:'post-action observation changed'});break;}
      }
      if(!stale&&recorded.length===cached.data.actions.length){await this.collector.action('agent_replay_completed',{traceId,actions:recorded.length,modelCalls});return current;}
      if(action.cache==='strict')throw new ActionRejectedError('Strict agent replay is stale; re-record explicitly');
    }
    if(!this.agentModel)throw new ActionRejectedError('No valid replay is available and no Wright model is configured');
    let taskPlan:GoalPlan|undefined,subgoalIndex=0;
    if(action.strategy==='planned'){
      if(!this.agentModel.planTask||!this.agentModel.review)throw new ActionRejectedError('Planned tasks require a task planner and an independent observation reviewer');
      claimModelCall();const started=performance.now(),planSignal=AbortSignal.any([this.signal,AbortSignal.timeout(Math.max(1,deadline-Date.now()))]);
      await this.collector.action('model_call_started',{role:'planner',caseId:this.caseId,stepId:step.id,identity:this.agentModel.identities?.planner??this.agentModel.identity});
      try{taskPlan=GoalPlanSchema.parse(await withAbort(this.agentModel.planTask(this.collector.secrets.modelInput({project:this.project,goal:action.goal,history,constraints:action.constraints,observation:modelObservation(current,this.collector.secrets.pixelsAllowed),profileInstructions:this.profile.planningInstructions(this.project)}),planSignal),planSignal));await this.collector.action('model_call_completed',{role:'planner',caseId:this.caseId,stepId:step.id,durationMs:performance.now()-started,...this.agentModel.telemetry?.()});}
      catch(error){await this.collector.action('model_call_failed',{role:'planner',caseId:this.caseId,stepId:step.id,durationMs:performance.now()-started,error:error instanceof Error?error.message:String(error)});throw error;}
      if(taskPlan.unresolved.length)throw new ActionRejectedError('Task plan has unresolved prerequisites: '+taskPlan.unresolved.join('; '));
      await this.collector.action('agent_plan',{caseId:this.caseId,stepId:step.id,plan:taskPlan,source:'model-proposal'});
    }
    let rejected=0,presented:ModelObservation|undefined;const progress=new AgentProgressGuard(action.allowUnchangedRepeat);
    for(let decisionIndex=0;decisionIndex<action.maxDecisions;decisionIndex++){
      const remaining=deadline-Date.now();if(remaining<=0)throw new ActionRejectedError('Agent step deadline reached');
      if(!current.screenshot&&this.collector.secrets.pixelsAllowed){current=await this.observe({screenshot:true,tree:true});presented=undefined;}
      const modelFrame=presented??modelObservation(current,this.collector.secrets.pixelsAllowed);
      claimModelCall();const started=performance.now();await this.collector.action('model_call_started',{caseId:this.caseId,stepId:step.id,index:decisionIndex,identity:this.agentModel.identity});
      let decision:Awaited<ReturnType<ExplorationModel['decide']>>;
      const modelSignal=AbortSignal.any([this.signal,AbortSignal.timeout(Math.max(1,remaining))]);
      try{decision=await withAbort(this.agentModel.decide(this.collector.secrets.modelInput({project:this.project,goal:taskPlan?.subgoals[subgoalIndex]?.goal??action.goal,overallGoal:action.goal,completedSubgoals:taskPlan?.subgoals.slice(0,subgoalIndex).map(goal=>goal.id),tools:toolDefinitions,constraints:action.constraints,observation:modelFrame,history,remainingDecisions:action.maxDecisions-decisionIndex,remainingActions:this.remainingActions,profileInstructions:this.profile.planningInstructions(this.project)}),modelSignal),modelSignal);this.signal.throwIfAborted();}
      catch(error){await this.collector.action('model_call_failed',{caseId:this.caseId,stepId:step.id,index:decisionIndex,durationMs:performance.now()-started,...this.agentModel.identity,error:error instanceof Error?error.message:String(error)});throw error;}
      decision=ExplorationDecisionSchema.parse(decision);
      const usage=this.agentModel.telemetry?.()??{};await this.collector.action('model_call_completed',{caseId:this.caseId,stepId:step.id,index:decisionIndex,durationMs:performance.now()-started,status:decision.status,...this.agentModel.identity,...usage});
      if(decision.status==='focus'){presented=await focusedModelObservation(current,modelFrame,decision,this.collector.secrets.pixelsAllowed);await this.collector.visualFocus(current.id,presented);continue;}
      if(decision.status==='observe'){current=await this.observe({screenshot:decision.screenshot,tree:true});presented=undefined;continue;}
      if(decision.status==='done'){
        if(taskPlan){const goal=taskPlan.subgoals[subgoalIndex]!;await checkpoint(goal.id,goal.successCriteria);subgoalIndex++;presented=undefined;if(subgoalIndex<taskPlan.subgoals.length)continue;await checkpoint('final_goal',action.goal);}
        const now=new Date().toISOString(),trace=AgentTraceSchema.parse({id:traceId,projectId:this.project.id,caseId:this.caseId,stepId:step.id,goal:action.goal,constraints:action.constraints,environmentHash:this.environmentHash??'0'.repeat(64),startFingerprint,actions:recorded,checkpoints,complete:true,summary:decision.summary,model:this.agentModel.identity,createdAt:now,updatedAt:now});if(action.cache!=='off'&&this.environmentHash&&this.collector.secrets.canPersist(trace)){await this.collector.putRecord('action-traces',trace.id,trace);await this.collector.putRecord('agent-trace-indexes',traceFamilyId,AgentTraceIndexSchema.parse({id:traceFamilyId,traceId:trace.id,environmentHash:this.environmentHash,startFingerprint,updatedAt:now}));}await this.collector.action('agent_step_completed',{traceId,actions:recorded.length,summary:decision.summary});return current;
      }
      if(decision.status==='blocked')throw new ActionRejectedError(decision.reason);
      if(decision.status==='tool'){
        if(!tools||!toolDefinitions?.some(tool=>tool.name===decision.name))throw new ActionRejectedError('Agent requested an unregistered tool; no tool was invoked');
        const signature=digest({name:decision.name,input:decision.input}),fingerprint=observationFingerprint(current);
        if(!action.allowUnchangedRepeat&&previousToolMutation?.signature===signature&&previousToolMutation.fingerprint===fingerprint)throw new ActionRejectedError('Repeated tool mutation has no observed progress');
        if(JSON.stringify(decision.input).length>32768)throw new ActionRejectedError('Agent tool input exceeds 32 KiB');
        const nativeBefore=this.nativeCompleted,intent=await this.collector.action('agent_tool_started',{caseId:this.caseId,stepId:step.id,index:decisionIndex,name:decision.name,input:decision.input,rationale:decision.rationale});
        try{
          const result=JsonValue.parse(await withAbort(tools.invoke(decision.name,decision.input),modelSignal));
          if(this.actionUnknown)throw new UnknownActionOutcomeError('Agent tool native outcome is unknown');
          if(JSON.stringify(result).length>32768)throw new ActionRejectedError('Agent tool result exceeds 32 KiB');
          this.signal.throwIfAborted();if(Date.now()>=deadline)throw new ActionRejectedError('Agent tool deadline reached');
          await this.collector.action('agent_tool_completed',{intentId:intent.id,caseId:this.caseId,name:decision.name,result,nativeActions:this.nativeCompleted-nativeBefore});
          history.push({action:{type:'tool',name:decision.name,input:decision.input},outcome:'completed',result:this.collector.secrets.redact(result)});
          if(this.nativeCompleted>nativeBefore||toolDefinitions.find(tool=>tool.name===decision.name)?.effect==='external')previousToolMutation={signature,fingerprint};
          current=await this.observe({screenshot:true,tree:true});presented=undefined;continue;
        }catch(error){await this.collector.action('agent_tool_failed',{intentId:intent.id,caseId:this.caseId,name:decision.name,dispatch:this.actionUnknown?'unknown':this.nativeCompleted>nativeBefore?'completed':'not_dispatched',error:String(error)});throw error;}
      }
      const before=current,proposed=resolveFocusedVisualAction(decision.action,modelFrame);
      try{
        progress.check(proposed,current);
        current=await this.perform(TestStepSchema.parse({id:`${step.id}_agent_${decisionIndex+1}`,title:decision.rationale,action:proposed}),current,deadline);history.push({action:proposed,outcome:'completed'});recorded.push(traceAction(proposed,decision.rationale,before,current,this.collector.screenshots[before.id]));progress.record(proposed,before);presented=undefined;rejected=0;}
      catch(error){if(error instanceof UnknownActionOutcomeError)throw error;if(!(error instanceof ActionRejectedError))throw error;history.push({action:proposed,outcome:'rejected',error:error.message});await this.collector.action('agent_action_rejected',{caseId:this.caseId,stepId:step.id,index:decisionIndex,error:error.message});if(++rejected>=3)throw new ActionRejectedError('Agent produced three consecutive rejected actions');current=await this.observe({screenshot:true,tree:true});presented=undefined;}
    }
    throw new ActionRejectedError('Agent decision budget exhausted without completion');
  }

  private async dispatch(action: Action, observed: Observation, step: TestStep, deadline:number,recordedAction:unknown=action) {
    this.assertBudget(deadline);
    const intent = await this.collector.action('action_intent', {caseStepId: step.id, action:recordedAction});
    let dispatched=false;
    try {
      this.assertBudget(deadline);dispatched=true;
      await withAbort(this.driver.act(action, observed),this.signal);
      this.actions++;
      this.nativeCompleted++;
      await this.collector.action('action_completed', {intentId: intent.id, caseStepId: step.id, actionType: action.type});
    } catch (error) {
      const rejected = !dispatched||error instanceof ActionRejectedError;
      await this.collector.action('action_failed', {
        intentId: intent.id,
        caseStepId: step.id,
        actionType: action.type,
        dispatched: rejected ? false : 'unknown',
        error: error instanceof Error ? error.message : String(error),
      });
      if (rejected) throw error;
      this.actionUnknown=true;
      throw new UnknownActionOutcomeError(error instanceof Error ? error.message : String(error), {cause: error});
    }
  }

  private resolveActionTargets(selectors:LocatorExpression[],step:TestStep,deadline:number,initial?:Observation,reveal=true,interaction?:'touch'){
    let swipes=0;const selector=selectors[0]!,completeTree=selectors.some(locatorNeedsCompleteTree);
    return waitForLocators(async()=>{
      const observed=await this.observe({screenshot:false,tree:true,completeTree},deadline);
      if(reveal&&swipes<10&&!observed.treeError&&observed.appId===this.spec.appId){
        let matches:Element[];
        try{matches=locateObservation(observed,selector);}catch(error){if(error instanceof LocatorScopeMissingError)return observed;throw error;}
        const scroll=matches.length===1?actionScroll(observed,selector,matches[0]!):undefined;
        if(scroll){
          try{await this.dispatch(scroll,observed,step,deadline);swipes++;}
          catch(error){if(!(error instanceof TargetChangedError)||error.dispatched!==false)throw error;await this.collector.action('target_revalidation_rejected',{caseId:this.caseId,stepId:step.id,code:error.code,dispatched:false,diagnostic:error.diagnostic});}
          return this.observe({screenshot:false,tree:true,completeTree},deadline);
        }
      }
      return observed;
    },selectors,{timeoutMs:Math.max(0,deadline-Date.now()),actionable:true,interaction:interaction??(['tap','long_press','double_tap'].includes(step.action.type)?'touch':undefined),appId:this.spec.appId,initialObservation:initial,cancelled:()=>this.signal.aborted});
  }
  private async resolveActionTarget(selector:LocatorExpression,step:TestStep,deadline:number,initial?:Observation,reveal=true,interaction?:'touch'){
    const result=await this.resolveActionTargets([selector],step,deadline,initial,reveal,interaction);return{element:result.elements[0]!,observation:result.observation};
  }

  private async perform(step: TestStep, current: Observation | undefined, deadline: number,tools?:OwnedAgentTools): Promise<Observation> {
    if(this.signal.aborted)throw new ActionRejectedError('Run cancelled');
    if(this.actionUnknown)throw new UnknownActionOutcomeError('Previous action outcome is unknown; no further actions dispatched');
    if (Date.now() >= deadline) throw new ActionRejectedError('Run timeout reached before the next step');
    const action = step.action;
    if(action.type==='tap_visual'||action.type==='tap_image'){
      if(!this.collector.secrets.pixelsAllowed)throw new ActionRejectedError('Visual actions are unavailable after secret input');
      const observed=current?.screenshot?current:await this.observe({screenshot:true,tree:true});
      if(!observed.screenshot)throw new ActionRejectedError('Visual action requires a stable screenshot');
      let x=action.x,y=action.y;
      if(action.type==='tap_visual'){
        if(observed.id!==action.observationId||bytesHash(Buffer.from(observed.screenshot,'base64'))!==action.imageHash)throw new ActionRejectedError('Visual target belongs to a different observation');
      }else{
        const reference=await this.collector.readImage(action.reference),actual=Buffer.from(observed.screenshot,'base64');
        if(bytesHash(reference)!==action.imageHash)throw new ActionRejectedError('Image anchor content changed');
        if(action.region&&!sameImageRegion(reference,actual,action.region))throw new ActionRejectedError('Grounded image region changed; locate the target again');
        if(!sameTargetRegion(reference,actual,x,y)){
          const found=action.searchRadiusPx?findTargetRegion(reference,actual,x,y,action.searchRadiusPx):undefined;
          if(!found)throw new ActionRejectedError('Image anchor is changed, missing or ambiguous');x=found.x;y=found.y;
        }
      }
      await this.collector.action('visual_reference_matched',{caseId:this.caseId,stepId:step.id,observationId:observed.id,imageHash:action.imageHash,reference:action.type==='tap_image'?action.reference:undefined,x,y});
      await this.dispatch({type:'tap_point',observationId:observed.id,x,y,...(action.type==='tap_image'&&action.region?{region:action.region}:{})},observed,step,deadline);
      return this.observe({screenshot:true,tree:true},deadline);
    }
    if(action.type==='wait'){this.assertBudget(deadline);this.actions++;await this.collector.action('wait_started',{caseId:this.caseId,caseStepId:step.id,milliseconds:action.milliseconds});await pause(action.milliseconds,undefined,{signal:this.signal});return this.observe({screenshot:true,tree:true});}
    if (action.type === 'observe') return this.observe({screenshot: action.screenshot, tree: action.tree});
    if(action.type==='agent')return this.performAgent(step as TestStep&{action:Extract<StepAction,{type:'agent'}>},current,deadline,tools);

    if (action.type === 'webview') {await this.executeWebView(action.action,step.id,deadline);return action.action.type==='click'||action.action.type==='fill'||!current?this.observe({screenshot:true,tree:true}):current;}

    if(action.type==='scroll_to'){
      const end=Date.now()+Math.min(action.timeoutMs,Math.max(0,deadline-Date.now())),completeTree=locatorNeedsCompleteTree(action.selector)||Boolean(action.container&&locatorNeedsCompleteTree(action.container));let observation=reusableLocatorObservation(current,{appId:this.spec.appId,completeTree})?current:undefined;
      let swipes=0;
      for(;;){
        observation=observation??await this.observe({screenshot:false,tree:true,completeTree},end);
        if(Date.now()>=end)throw new ActionRejectedError('Scroll observation exceeded its timeout');
        if(observation.appId!==this.spec.appId)throw new ActionRejectedError('Foreground App changed before scrolling');
        const matches=locateObservation(observation,action.selector);
        if(matches.length>1)throw new ActionRejectedError('Scroll target is ambiguous; narrow its Locator before scrolling');
        const selected=action.container?scrollContainer(observation,action.selector,matches[0],action.container,action.direction):undefined;
        if(matches.length===1&&scrollTargetVisible(matches[0]!,observation))return observation;
        if(swipes===action.maxSwipes||Date.now()>=end)throw new ActionRejectedError('Target was not visible within the scroll budget');
        const container=selected??scrollContainer(observation,action.selector,matches[0],undefined,action.direction);
        const scroll:Action={type:'scroll',observationId:observation.id,elementId:container.id,...scrollAdjustment(container,matches[0],observation,action.direction),durationMs:350};
        try{await this.dispatch(scroll,observation,step,end);}
        catch(error){
          if(!(error instanceof TargetChangedError)||error.dispatched!==false||this.signal.aborted||Date.now()>=end)throw error;
          await this.collector.action('target_revalidation_rejected',{caseId:this.caseId,stepId:step.id,code:error.code,dispatched:false,diagnostic:error.diagnostic});
          observation=undefined;await pause(Math.min(100,Math.max(0,end-Date.now())),undefined,{signal:this.signal});continue;
        }
        swipes++;observation=await this.observe({screenshot:false,tree:true,completeTree},end);
      }
    }
    if(action.type==='set_checked'){
      const end=Math.min(deadline,Date.now()+action.timeoutMs);let target=await this.resolveActionTarget(action.selector,step,end);
      if((target.element.checkable!==true&&!['checkbox','switch','radio'].includes(target.element.role??''))||typeof target.element.checked!=='boolean')throw new ActionRejectedError('The native element does not expose checked state');
      if(target.element.checked===action.checked)return target.observation;
      target=await this.resolveActionTarget(action.selector,step,end,target.observation,true,'touch');
      if((target.element.checkable!==true&&!['checkbox','switch','radio'].includes(target.element.role??''))||typeof target.element.checked!=='boolean')throw new ActionRejectedError('The native element does not expose checked state');
      if(target.element.checked===action.checked)return target.observation;
      await this.dispatch({type:'tap',observationId:target.observation.id,elementId:target.element.id},target.observation,step,end);
      let observed:Observation|undefined,actual:unknown;
      while(Date.now()<end){
        observed=await this.observe({screenshot:false,tree:true,completeTree:locatorNeedsCompleteTree(action.selector)},end);const matches=observed.appId===this.spec.appId?locateObservation(observed,action.selector):[];actual=matches.length===1?matches[0]!.checked:undefined;
        if(Date.now()>=end){actual=undefined;break;}
        if(actual===action.checked)return observed;
        await new Promise(resolve=>setTimeout(resolve,Math.max(0,Math.min(100,end-Date.now()))));
      }
      throw new AssertionFailure({checkId:'action_'+step.id,description:'Checked state after one native action',expected:action.checked,actual,evidenceIds:observed?[observed.id]:[],verdict:typeof actual==='boolean'?'failed':'inconclusive',reason:typeof actual==='boolean'?'Native checked state did not reach the requested value; no second tap dispatched':'Checked state was not confirmed within the action budget; no second tap dispatched'});
    }
    if(action.type==='press'){
      const observed=await this.observe({screenshot:false,tree:true});if(observed.appId!==this.spec.appId)throw new ActionRejectedError('Keyboard input belongs to another foreground App');
      await this.dispatch({type:'press',observationId:observed.id,key:action.key},observed,step,deadline);return this.observe({screenshot:false,tree:true},deadline);
    }
    if(action.type==='pinch'||action.type==='drag'){
      const end=Math.min(deadline,Date.now()+action.timeoutMs);
      if(action.type==='pinch'){
        const from=await this.resolveActionTarget(action.selector,step,end,current);await this.dispatch({type:'pinch',observationId:from.observation.id,elementId:from.element.id,scale:action.scale,durationMs:action.durationMs},from.observation,step,end);
      }else{
        const targets=await this.resolveActionTargets([action.selector,action.target],step,end,current),[source,target]=targets.elements;
        if(source!.id===target!.id)throw new ActionRejectedError('Drag requires a distinct destination');
        await this.dispatch({type:'drag',observationId:targets.observation.id,elementId:source!.id,targetId:target!.id,durationMs:action.durationMs},targets.observation,step,end);
      }
      return this.observe({screenshot:false,tree:true},end);
    }
    if(action.type==='wait_for'){
      const end=Math.min(deadline,Date.now()+action.timeoutMs);
      return waitForLocatorState(()=>this.observe({screenshot:false,tree:true,completeTree:action.state==='hidden'||action.state==='detached'||locatorNeedsCompleteTree(action.selector)},end),action.selector,{state:action.state,timeoutMs:Math.max(0,end-Date.now()),appId:this.spec.appId,cancelled:()=>this.signal.aborted});
    }
    if (['tap', 'fill', 'fill_secret', 'long_press', 'double_tap'].includes(action.type)) {
      const targetAction = action as Extract<typeof action, {selector: unknown; timeoutMs: number}>;
      const end=Math.min(deadline,Date.now()+targetAction.timeoutMs);let initial=current;
      while(true){
        const target = await this.resolveActionTarget(targetAction.selector,step,end,initial,action.type!=='fill_secret');
        if(action.type==='fill_secret'&&target.element.password!==true)throw new ActionRejectedError('Secrets may only be filled into a platform-confirmed password field');
        if(action.type==='fill_secret'&&(this.spec.captureVideo||this.spec.captureNetwork))throw new ActionRejectedError('Secret input cannot run while video, log or network recording is enabled');
        const secret=action.type==='fill_secret'?this.secretResolver(action.secretName):undefined;
        if(action.type==='fill_secret'&&secret===undefined)throw new ActionRejectedError(`Missing secret ${action.secretName}`);
        if(action.type==='fill_secret'){this.collector.secrets.protect(secret!);this.collector.warn('Screenshots withheld after sensitive input');}
        const deviceAction: Action = action.type === 'tap'
          ? {type: 'tap', observationId: target.observation.id, elementId: target.element.id}
          : action.type === 'fill'||action.type==='fill_secret'
            ? {type: 'fill', observationId: target.observation.id, elementId: target.element.id, text: action.type==='fill'?action.text:secret!,...(action.type==='fill_secret'?{sensitive:true as const}:{})}
            : action.type === 'long_press'
              ? {type: 'long_press', observationId: target.observation.id, elementId: target.element.id, durationMs: action.durationMs}
              : {type: 'double_tap', observationId: target.observation.id, elementId: target.element.id};
        try{await this.dispatch(deviceAction,target.observation,step,end,action.type==='fill_secret'?{type:'fill_secret',secretName:action.secretName,elementId:target.element.id}:deviceAction);}
        catch(error){
          // Revalidation rejected before native input. Resolve the original Locator
          // again within its original budget; completed/unknown actions never retry.
          if(!(error instanceof TargetChangedError)||error.dispatched!==false||this.signal.aborted||Date.now()>=end)throw error;
          await this.collector.action('target_revalidation_rejected',{caseId:this.caseId,stepId:step.id,code:error.code,dispatched:false,diagnostic:error.diagnostic});
          initial=undefined;await pause(Math.min(100,Math.max(0,end-Date.now())),undefined,{signal:this.signal});continue;
        }
        if(action.type==='fill_secret')this.collector.warn('Secret fill was acknowledged by the platform without reading the secret value back');
        // Semantic input is confirmed from native state. Pixel evidence is acquired
        // separately by visual actions/checks, which keep their own strict budget.
        return this.observe({screenshot: false, tree: true},end);
      }
    }

    const observed = current ?? await this.observe({screenshot: true, tree: true});
    const deviceAction: Action = action.type === 'open_url'
      ? {type: 'open_url', observationId: observed.id, url: action.url}
      : action.type === 'swipe'
        ? {type: 'swipe', observationId: observed.id, fromX: action.fromX, fromY: action.fromY, toX: action.toX, toY: action.toY, durationMs: action.durationMs}
        : action.type === 'background'
            ? {type: 'background', observationId: observed.id, milliseconds: action.milliseconds}
            : {type: 'back', observationId: observed.id};
    await this.dispatch(deviceAction,observed,step,deadline);
    return this.observe({screenshot: true, tree: true});
  }

  private async reviewObservation(check:Check,observation:Observation|undefined,deadline:number):Promise<CheckResult>{
    const base={checkId:check.id,description:check.description,expected:check.expected,evidenceIds:observation?[observation.id]:[],observedAt:observation?.at};
    const unavailable=(reason:string):CheckResult=>({...base,verdict:'inconclusive',reason,reviewRequired:true});
    if(!this.agentModel?.review||!this.project)return unavailable('No observation reviewer is configured');
    if(!observation?.screenshot||!this.collector.secrets.pixelsAllowed)return unavailable('Visual evidence is missing or suppressed by the secret policy');
    if(observation.appId!==this.project.appId)return unavailable('Visual observation belongs to another foreground App');
    const remaining=deadline-Date.now();if(remaining<=0)return unavailable('Result review deadline reached');
    const started=performance.now();
    await this.collector.action('model_call_started',{role:'reviewer',caseId:this.caseId,checkId:check.id,identity:this.agentModel.identities?.reviewer??this.agentModel.identity});
    try{
      const reviewSignal=AbortSignal.any([this.signal,AbortSignal.timeout(Math.max(1,remaining))]);
      const result=ObservationReviewSchema.parse(await withAbort(this.agentModel.review(this.collector.secrets.modelInput({
        project:{appId:this.project.appId,platform:this.project.platform},expectation:String(check.expected),observation:modelObservation(observation),
      }),reviewSignal),reviewSignal));
      this.signal.throwIfAborted();
      if(result.observationId!==observation.id)throw new Error('Reviewer cited a different observation');
      await this.collector.action('model_call_completed',{role:'reviewer',caseId:this.caseId,checkId:check.id,durationMs:performance.now()-started,...(this.agentModel.identities?.reviewer??this.agentModel.identity),...this.agentModel.telemetry?.(),result});
      return{...base,verdict:result.verdict,reason:result.reason,actual:{method:'model_review',evidence:result.evidence,model:this.agentModel.identities?.reviewer??this.agentModel.identity},reviewRequired:result.verdict==='inconclusive'};
    }catch(error){
      const reason=error instanceof Error?error.message:String(error);
      await this.collector.action('model_call_failed',{role:'reviewer',caseId:this.caseId,checkId:check.id,durationMs:performance.now()-started,...(this.agentModel.identities?.reviewer??this.agentModel.identity),error:reason});
      return unavailable(reason);
    }
  }

  private async evaluateChecks(checks: Check[], observation: Observation | undefined, existing: Map<string, CheckResult>, deadline:number) {
    const delay = Math.max(0, ...checks.map(check => check.window?.minDurationMs ?? 0));
    if (delay) await pause(delay,undefined,{signal:this.signal});
    const needsNetwork = checks.some(check => this.verdicts.needsNetwork(check));
    const network = needsNetwork&&this.traffic ? await withAbort(this.traffic.snapshot(),this.signal) : undefined;
    let visualObservation = observation;
    const pixels=checks.some(check=>check.kind==='visual'&&check.timeoutMs===undefined),complete=checks.some(checkNeedsCompleteTree);
    if(pixels||complete&&visualObservation?.treeComplete!==true)visualObservation=await this.observe({screenshot:pixels,tree:true,completeTree:complete});
    const results: CheckResult[] = [];let current=visualObservation;
    for (const check of checks) {
      if (check.window?.afterCheckId && !existing.has(check.window.afterCheckId)) {
        results.push({checkId: check.id, verdict: 'blocked', description: check.description, expected: check.expected, evidenceIds: [], reason: `Missing anchor check ${check.window.afterCheckId}`});
      } else if(check.kind==='screenshot'){
        const base={checkId:check.id,description:check.description,expected:check.screenshot,actual:undefined as unknown,evidenceIds:current?[current.id]:[]};
        try{
          const reference=check.screenshot!,started=performance.now(),end=Math.min(deadline,Date.now()+reference.options.timeoutMs);
          if(!this.collector.secrets.pixelsAllowed)throw new ActionRejectedError('Screenshot comparison needs readable target-App pixels');
          const baseline=await this.collector.readImage(reference.reference);if(bytesHash(baseline)!==reference.sha256)throw new ActionRejectedError('Screenshot baseline content changed');
          const samples:Array<{observationId:string;changedPixels?:number;matched?:boolean;reason?:string;withinBudget:boolean;passed:boolean;elapsedMs:number}>=[];
          let comparison:ReturnType<typeof compareScreenshots>|undefined,comparedObservation:Observation|undefined,unavailable=0;
          while(true){
            if(Date.now()>=deadline)throw new ActionRejectedError('Screenshot case deadline reached');
            current=await this.observe({screenshot:true,tree:true},end);
            if(current.appId!==this.spec.appId)throw new ActionRejectedError('Screenshot comparison lost the foreground target App');
            if(!current.screenshot&&current.treeError)throw new ActionRejectedError('Screenshot observation failed: '+current.treeError);
            if(current.screenshot){comparison=compareScreenshots(baseline,Buffer.from(current.screenshot,'base64'),reference.options);comparedObservation=current;unavailable=0;}
            else unavailable++;
            // Zero requests one fresh capture without polling. Positive budgets include
            // acquisition and comparison; a slow native read cannot pass after expiry.
            const withinBudget=Date.now()<deadline&&(reference.options.timeoutMs===0||Date.now()<=end);
            samples.push({observationId:current.id,...(current.screenshot?{changedPixels:comparison!.changedPixels,matched:comparison!.passed}:{reason:'pixels_unavailable'}),withinBudget,passed:Boolean(current.screenshot&&comparison!.passed&&withinBudget),elapsedMs:performance.now()-started});
            if(current.screenshot&&comparison!.passed||reference.options.timeoutMs===0||Date.now()>=end)break;
            // A device that never yields pixels would otherwise be re-observed
            // every ~100 ms until the budget expires, emitting one identical
            // pixels_unavailable sample per iteration. Bound the dry streak so
            // the recorded sample count stays meaningful and the verdict below
            // can name pixel availability, not just budget exhaustion.
            if(unavailable>=8)break;
            await pause(Math.min(100,Math.max(0,end-Date.now())),undefined,{signal:this.signal});
            if(Date.now()>=end)break;
          }
          const passed=samples.some(sample=>sample.passed),verdict=passed?'passed':samples.some(sample=>sample.matched===false&&sample.withinBudget)?'failed':'inconclusive';
          const {diff,...stats}=comparison??{},diffPath=diff?await this.collector.imageArtifact('screenshot_diff',diff):undefined,actualImage=comparedObservation?this.collector.screenshots[comparedObservation.id]:undefined;
          const actual={method:'pixel_comparison',...stats,passed,timeoutMs:reference.options.timeoutMs,elapsedMs:performance.now()-started,samples,baseline:reference.reference,baselineHash:reference.sha256,actual:actualImage?.path,actualHash:actualImage?.sha256,diff:diffPath,diffHash:diff?bytesHash(diff):undefined},event=await this.collector.action('screenshot_comparison',{caseId:this.caseId,checkId:check.id,observationId:comparedObservation?.id??current.id,...actual});
          results.push({...base,actual,evidenceIds:[...samples.map(sample=>sample.observationId),event.id],verdict,reason:passed?'Screenshot pixels satisfy the frozen baseline and explicit tolerances':verdict==='inconclusive'?'No target-App screenshot was compared within the assertion budget':comparison?.passed?'Matching pixels arrived after the assertion budget':comparison?.dimensionsMatched?'Screenshot pixels differ beyond the allowed tolerances':'Screenshot dimensions differ from the baseline'});
        }catch(error){results.push({...base,verdict:'inconclusive',reason:error instanceof Error?error.message:String(error)});}
      } else if(check.kind==='visual'&&check.timeoutMs!==undefined){
        const end=Math.min(deadline,Date.now()+check.timeoutMs);let result:CheckResult;
        while(true){current=await this.observe({screenshot:true,tree:true},Math.min(deadline,end));result=await this.reviewObservation(check,current,Math.min(deadline,end));if(result.verdict==='passed'||Date.now()>=end)break;await pause(Math.min(check.pollIntervalMs??3000,Math.max(0,end-Date.now())),undefined,{signal:this.signal});}
        results.push(result);
      } else if(check.kind==='visual'){
        results.push(await this.reviewObservation(check,visualObservation,deadline));
      } else if(check.kind==='ui_locator'&&(check.timeoutMs??0)>0){
        const end=Math.min(deadline,Date.now()+check.timeoutMs!);let result:CheckResult;
        while(true){result=this.verdicts.evaluate(check,current,network);if(result.verdict==='passed'||Date.now()>=end)break;await pause(Math.min(100,Math.max(0,end-Date.now())),undefined,{signal:this.signal});if(Date.now()>=end)break;current=await this.observe({screenshot:false,tree:true,completeTree:checkNeedsCompleteTree(check)||result.verdict==='inconclusive'},Math.min(deadline,end));}
        results.push(result);
      } else results.push(this.verdicts.evaluate(check,current,network));
    }
    for (let i=0;i<results.length;i++)results[i]=this.collector.secrets.check(results[i]!);
    for (const result of results) existing.set(result.checkId, result);
    return{results,observation:current};
  }

  private async executeWebView(raw:unknown,stepId:string,deadline:number){
    const action=PlannedWebViewAction.parse(raw);
    if(!this.driver.webview)throw new ActionRejectedError('Selected platform does not expose a DOM backend');
    const mutating=action.type==='click'||action.type==='fill',end=Math.min(deadline,Date.now()+(action.type==='list'?0:action.timeoutMs??5000));
    if(mutating)this.assertBudget(deadline);
    const intent=await this.collector.action('webview_intent',{caseId:this.caseId,caseStepId:stepId,action});let mutationCall=false,mutationComplete=false;
    const budget=new ExecutionBudget('DOM operation',action.type==='list'||action.timeoutMs===0?undefined:Math.max(0,end-Date.now()),this.signal);
    try{
      for(;;){
        budget.check();if(Date.now()>=deadline)throw new ActionRejectedError('DOM operation deadline reached');
        let resolved:any=action;
        if(action.type!=='list'){
          const catalog=WebViewTargets.parse(await withAbort(this.driver.webview(this.spec.appId,{type:'list'}),budget.signal)),matches=catalog.targets.filter(target=>target.url===action.targetUrl);
          budget.check();
          if(!matches.length&&!action.expectedDocumentId&&Date.now()<end){await pause(Math.min(100,end-Date.now()),undefined,{signal:budget.signal});continue;}
          if(matches.length!==1)throw new ActionRejectedError('WebView target URL is missing or ambiguous; no mutation dispatched');
          const {targetUrl:_targetUrl,...planned}=action;delete (planned as any).timeoutMs;resolved={...planned,targetId:matches[0]!.id,...(action.timeoutMs!==0?{timeoutMs:Math.max(1,end-Date.now())}:{})};
        }
        try{
          mutationCall=mutating;
          // Stop new work on cancellation, but settle an admitted input before
          // classifying its outcome. A host timer is not a native rejection.
          const native=this.driver.webview(this.spec.appId,resolved);
          const result=parseWebViewResult(resolved,await(mutating?native:withAbort(native,budget.signal)));
          if(mutating){mutationComplete=true;this.actions++;this.nativeCompleted++;}
          await this.collector.action('webview_completed',{intentId:intent.id,caseId:this.caseId,caseStepId:stepId,actionType:action.type,result});budget.check();return result;
        }catch(error){
          if(error instanceof ActionRejectedError&&mutating&&Date.now()<end&&/Target (?:not actionable|covered|missing or ambiguous|changed)/.test(error.message)){mutationCall=false;await pause(Math.min(100,end-Date.now()),undefined,{signal:budget.signal});continue;}throw error;
        }
      }
    }catch(error){const rejected=error instanceof ActionRejectedError;await this.collector.action('webview_failed',{intentId:intent.id,caseId:this.caseId,caseStepId:stepId,actionType:action.type,dispatched:mutationComplete?true:rejected||!mutationCall?false:'unknown',error:String(error)});if(mutationCall&&!rejected&&!mutationComplete){this.actionUnknown=true;throw new UnknownActionOutcomeError(String(error),{cause:error});}throw error;}finally{budget.close();}
  }

  private readonly startedSerialGroups=new Set<string>();
  async execute(testCase: TestCase, scenario?: Scenario, deadline = Date.now() + this.spec.caseTimeoutMs): Promise<CaseResult> {
    if (testCase.preconditions.length || testCase.unresolved.length) return {
      caseId: testCase.id,
      scenarioId: scenario?.id ?? null,
      status: 'blocked',
      verdict: 'blocked',
      checks: [],
      error: [...testCase.preconditions, ...testCase.unresolved].join('; '),
    };
    this.caseId=testCase.id;this.actions=0;this.nativeCompleted=0;this.caseBudget=new ExecutionBudget('case '+testCase.id,Math.max(0,deadline-Date.now()),this.runSignal);const checkResults = new Map<string, CheckResult>();
    let current: Observation | undefined;let codeStarted=false,codeCompleted=false,registeredHang:string|undefined;
    try {
      if(this.traffic?.beginCase)await withAbort(this.traffic.beginCase(),this.signal);
      current = await this.start(deadline, this.spec.restartApp&&(!testCase.execution?.serialGroup||!this.startedSerialGroups.has(testCase.execution.serialGroup)), testCase.id);
      if(testCase.execution?.serialGroup)this.startedSerialGroups.add(testCase.execution.serialGroup);
      if(testCase.mode==='code'){
        if(!this.executeCode)throw new ActionRejectedError('Code tests must be run from their source through vela test');
        let sequence=0,active=true,tail=Promise.resolve();const registered=new Map<string,{nativeCompleted:number}>();const operationErrors:unknown[]=[];
        const toolContext=new AsyncLocalStorage<{active:boolean;tail:Promise<void>;effect:'read'|'device'|'external';entered:boolean}>();
        const queued=<T>(operation:()=>Promise<T>,audit=false):Promise<T>=>{
          const scope=toolContext.getStore();
          // `audit` only exempts a call from the revocation check below; it must
          // never chain onto a scope tail the owner has already stopped awaiting.
          // The Agent tool invoke finally sets scope.active=false then awaits
          // scope.tail to drain its own work; an audit event that arrives after
          // that point and still appends to scope.tail lands outside the await.
          // Fall back to the outer tail so `finally{active=false;await tail;}`
          // at the end of executeCode can actually observe it.
          const owner=scope&&scope.active?scope:undefined;
          if(scope&&!scope.active&&!audit)return Promise.reject(new ActionRejectedError('Agent tool invocation has ended'));
          if(!active)return Promise.reject(new ActionRejectedError('Test attempt has ended'));
          const result=(owner?.tail??tail).then(operation).catch(async error=>{
            if(error instanceof AssertionFailure&&!checkResults.has(error.result.checkId)){checkResults.set(error.result.checkId,error.result);await this.collector.action('check_completed',{caseId:testCase.id,result:error.result});}
            operationErrors.push(error);
            const detail=error as {code?:unknown;diagnostic?:{observationId?:string};dispatched?:unknown};
            await this.collector.action('test_operation_failed',{caseId:testCase.id,message:error instanceof Error?error.message:String(error),code:detail?.code,diagnostic:detail?.diagnostic,observationId:detail?.diagnostic?.observationId??current?.id,...(detail?.dispatched===false?{dispatched:false}:{})});
            throw error;
          });if(owner)owner.tail=result.then(()=>{},()=>{});else tail=result.then(()=>{},()=>{});return result;
        };
        try{
          codeStarted=true;
          const runtime:TestRuntime={
            signal:this.signal,deadline,workerOwnership:this.workerOwnership,
            attach:(name,attachment)=>queued(()=>this.collector.attachment(testCase.id,name,attachment),true),
            assertValue:input=>queued(async()=>{
              const value=AuthoredAssertionSchema.parse(input),result:CheckResult=this.collector.secrets.check({checkId:`check_${checkResults.size+1}`,verdict:value.verdict,description:value.description,expected:value.expected,actual:value.actual,evidenceIds:[],reason:value.reason,observedAt:new Date().toISOString()});
              const event=await this.collector.action('authored_assertion',{caseId:testCase.id,source:'test-code',result});result.evidenceIds=[event.id];checkResults.set(result.checkId,result);
              await this.collector.action('check_completed',{caseId:testCase.id,result});
              if(!value.soft&&result.verdict!=='passed')throw new AssertionFailure(result);
            }),
            event:event=>queued(async()=>{await this.collector.action('test_step',{caseId:testCase.id,...event});},true),
            action:(title,action,tools)=>queued(async()=>{
              if(toolContext.getStore()?.effect==='read'&&!['observe','wait'].includes(action.type))throw new ActionRejectedError('Read-only Agent tools cannot mutate the device');
              if(toolContext.getStore()&&action.type==='agent')throw new ActionRejectedError('Agent tools cannot start nested Agent tasks');
              if(tools&&action.type!=='agent')throw new ActionRejectedError('Tools belong only to an Agent task');
              const definitions=tools?AgentToolDescriptorsSchema.parse(tools.definitions):undefined;
              const ownedTools=tools?{definitions:definitions!,invoke:async(name:string,input:unknown)=>{
                const effect=definitions!.find(tool=>tool.name===name)?.effect;if(!effect)throw new ActionRejectedError('Unregistered agent tool');
                const scope={active:true,tail:Promise.resolve(),effect,entered:false};
                // Reverse worker calls receive these scoped ports, so they enter
                // a child queue while the owning Agent holds the outer queue.
                const ports=Object.fromEntries(Object.entries(runtime).map(([key,value])=>[key,typeof value==='function'?(...args:unknown[])=>toolContext.run(scope,()=>value(...args)):value])) as unknown as TestRuntime;
                try{return await toolContext.run(scope,()=>tools.invoke(name,input,ports));}
                catch(error){if(scope.effect==='external'&&scope.entered){this.actionUnknown=true;throw new UnknownActionOutcomeError('External agent tool did not confirm its outcome',{cause:error});}throw error;}
                finally{scope.active=false;await scope.tail;}
              }}:undefined;
              current=await this.perform(TestStepSchema.parse({id:`step_${++sequence}`,title,action}),current,deadline,ownedTools);
            }),
            observe:options=>queued(async()=>{if(Date.now()>=deadline)throw new ActionRejectedError('Test deadline reached');current=await this.observe({screenshot:options?.screenshot===true,tree:true,completeTree:options?.completeTree===true});if(options?.scope!=='device'&&current.appId!==this.spec.appId)throw new ActionRejectedError('Locator observation belongs to another foreground App');return current;}),
            query:request=>queued(async()=>{
              if(!this.agentModel?.query||!this.project)throw new ActionRejectedError('Observation query requires an explicitly configured insight model');
              current=await this.observe({screenshot:true,tree:true});if(current.appId!==this.project.appId)throw new ActionRejectedError('Observation query belongs to another foreground App');const started=performance.now(),identity=this.agentModel.identities?.insight??this.agentModel.identity;
              await this.collector.action('model_call_started',{role:'insight',caseId:testCase.id,identity,instruction:request.instruction});
              try{const result=await withAbort(this.agentModel.query(this.collector.secrets.modelInput({project:{appId:this.project.appId,platform:this.project.platform},instruction:request.instruction,schema:request.schema,observation:modelObservation(current,this.collector.secrets.pixelsAllowed)}),this.signal),this.signal);this.signal.throwIfAborted();
                const safe=this.collector.secrets.redact(result);await this.collector.action('model_call_completed',{role:'insight',caseId:testCase.id,durationMs:performance.now()-started,identity,...this.agentModel.telemetry?.(),result:safe});return safe;
              }catch(error){await this.collector.action('model_call_failed',{role:'insight',caseId:testCase.id,durationMs:performance.now()-started,identity,error:error instanceof Error?error.message:String(error)});throw error;}
            }),
            locate:input=>queued(async()=>{
              const request=GroundingRequestSchema.parse(input);
              if((!this.agentModel?.query&&!this.agentModel?.locate)||!this.project)throw new ActionRejectedError('Visual locating requires an explicitly configured insight model');
              if(!this.collector.secrets.pixelsAllowed)throw new ActionRejectedError('Visual locating is unavailable after secret input');
              current=await this.observe({screenshot:true,tree:true});
              if(current.appId!==this.project.appId||!current.screenshot)throw new ActionRejectedError('Visual locating requires current target-App pixels');
              let presented=modelObservation(current,true);const anchor=this.collector.screenshots[current.id];if(!anchor||!presented.imageHash)throw new ActionRejectedError('Visual locating screenshot evidence is missing');
              const stages:('search'|'precise')[]=request.deep?['search','precise']:['precise'];let result:z.infer<typeof GroundingDecisionSchema>|undefined,calls=0;
              for(const stage of stages){
                if(++calls>request.maxModelCalls)throw new ActionRejectedError('Grounding exhausted its model budget');
                const started=performance.now(),identity=this.agentModel.identities?.insight??this.agentModel.identity;
                await this.collector.action('model_call_started',{role:'insight',purpose:'locate',stage,caseId:testCase.id,identity,instruction:request.instruction,observationId:current.id,imageHash:presented.imageHash});
                let completed=false;
                try{
                  const schema=stage==='search'?GroundingSearchDecisionSchema:GroundingDecisionSchema;
                  const modelInput={project:{appId:this.project.appId,platform:this.project.platform},instruction:request.instruction,observation:presented};
                  const decision=schema.parse(this.collector.secrets.redact(await withAbort(this.agentModel.locate?this.agentModel.locate({...modelInput,stage},this.signal):this.agentModel.query!({...modelInput,instruction:stage==='search'?`Find a bounded search area for exactly one visible target: ${request.instruction}. Return search_area, not_found or ambiguous. The area must have both dimensions at least 5% and at most 64% image area. Do not return a final target.`:`Precisely locate exactly one visible target: ${request.instruction}. Return tight normalized bounds in this supplied image. Do not infer test success.`,schema:z.toJSONSchema(schema)},this.signal),this.signal)));this.signal.throwIfAborted();
                  await this.collector.action('model_call_completed',{role:'insight',purpose:'locate',stage,caseId:testCase.id,identity,durationMs:performance.now()-started,...this.agentModel.telemetry?.(),result:decision});completed=true;
                  if(decision.status==='not_found'||decision.status==='ambiguous')throw new ActionRejectedError(`Visual target ${decision.status}: ${decision.reason}`);
                  if(decision.status==='search_area'){presented=await focusedModelObservation(current,presented,{status:'focus',observationId:current.id,imageHash:presented.imageHash!,region:decision.bounds,reason:decision.reason},true);await this.collector.visualFocus(current.id,presented);}
                  else result=decision;
                }catch(error){if(!completed)await this.collector.action('model_call_failed',{role:'insight',purpose:'locate',stage,caseId:testCase.id,identity,durationMs:performance.now()-started,error:String(error)});throw error;}
              }
              if(!result||result.status!=='found')throw new ActionRejectedError('Grounding did not produce a precise target');
              const rect=presented.visualFrame?.rect??{x:0,y:0,width:1,height:1},bounds={x:rect.x+result.bounds.x*rect.width,y:rect.y+result.bounds.y*rect.height,width:result.bounds.width*rect.width,height:result.bounds.height*rect.height};
              if(bounds.width*current.width<1-1e-6||bounds.height*current.height<1-1e-6)throw new ActionRejectedError('Visual target region is smaller than one native coordinate unit');
              return GroundedTargetSchema.parse({observationId:current.id,appId:current.appId,imageHash:anchor.sha256,reference:anchor.path,bounds,reason:result.reason});
            }),
            watch:input=>queued(async()=>{
              const request=TimelineQueryRequestSchema.parse(input);if(JSON.stringify(request.schema).length>32768)throw new ActionRejectedError('Temporal observation schema exceeds 32 KiB');
              if(!this.agentModel?.queryTimeline||!this.project)throw new ActionRejectedError('Temporal observation requires an explicitly configured insight model');
              if(!this.collector.secrets.pixelsAllowed)throw new ActionRejectedError('Temporal observation is unavailable after secret input');
              const start=await this.observe({screenshot:false,tree:true});if(start.appId!==this.project.appId)throw new ActionRejectedError('The target App is not foreground before temporal observation');
              const capture=await captureTimeline(this.driver,{durationMs:request.durationMs,intervalMs:request.intervalMs,maxFrames:request.maxFrames,deadline},this.signal),end=await this.observe({screenshot:false,tree:true});current=end;
              if(end.appId!==start.appId)throw new ActionRejectedError('Foreground App changed across the temporal observation window');
              const frames=await this.collector.timeline(testCase.id,capture),started=performance.now(),identity=this.agentModel.identities?.insight??this.agentModel.identity;
              await this.collector.action('model_call_started',{role:'insight',caseId:testCase.id,identity,instruction:request.instruction,temporal:true,frameCount:frames.length});
              try{const result=await withAbort(this.agentModel.queryTimeline(this.collector.secrets.modelInput({project:{appId:this.project.appId,platform:this.project.platform},instruction:request.instruction,schema:request.schema,observation:modelObservation(end,false),timeline:{source:capture.source,mode:capture.mode,startedAt:capture.startedAt,endedAt:capture.endedAt,startObservationId:start.id,endObservationId:end.id,frames}}),this.signal),this.signal);this.signal.throwIfAborted();
                const safe=this.collector.secrets.redact(result);await this.collector.action('model_call_completed',{role:'insight',caseId:testCase.id,durationMs:performance.now()-started,identity,temporal:true,frameCount:frames.length,...this.agentModel.telemetry?.(),result:safe});return safe;
              }catch(error){await this.collector.action('model_call_failed',{role:'insight',caseId:testCase.id,durationMs:performance.now()-started,identity,temporal:true,error:error instanceof Error?error.message:String(error)});throw error;}
            }),
            screenshot:input=>queued(async()=>{
              const request=ScreenshotAssertionSchema.parse(input),bytes=Buffer.from(request.baseline,'base64');
              if(bytes.length>8*1024*1024||bytes.toString('base64')!==request.baseline||bytesHash(bytes)!==request.sha256)throw new ActionRejectedError('Screenshot baseline bytes differ from their frozen identity');
              const reference=await this.collector.imageArtifact('screenshot_baseline',bytes),check=CheckSchema.parse({id:`check_${checkResults.size+1}`,kind:'screenshot',description:`Screenshot: ${request.name}`,screenshot:{reference,sha256:request.sha256,options:request.options},phase:'final',sourceIds:[]});
              const evaluated=await this.evaluateChecks([check],current,checkResults,deadline);current=evaluated.observation;const result=evaluated.results[0]!;
              await this.collector.action('check_completed',{caseId:testCase.id,result});
              if(!request.soft&&result.verdict!=='passed')throw new AssertionFailure(result);
            }),
            registeredActionEvent:raw=>queued(async()=>{
              const event=RegisteredActionEventSchema.parse(raw);if(JSON.stringify(event).length>65536)throw new ActionRejectedError('Registered action evidence exceeds 64 KiB');if(event.phase==='started'){const scope=toolContext.getStore();if(scope)scope.entered=true;if(registered.size)throw new ActionRejectedError('Registered actions cannot overlap; await each invocation');registered.set(event.id,{nativeCompleted:this.nativeCompleted});}
              else if(!registered.has(event.id))throw new ActionRejectedError('Registered action has no owned invocation');
              const dispatch=event.phase==='started'?'not_dispatched':this.actionUnknown?'unknown':this.nativeCompleted>registered.get(event.id)!.nativeCompleted?'completed':'not_dispatched';
              await this.collector.action('registered_action_'+event.phase,{caseId:testCase.id,...event,dispatch});if(event.phase!=='started')registered.delete(event.id);
            },raw.phase!=='started'),
            webview:input=>queued(()=>{if(toolContext.getStore()?.effect==='read'&&['click','fill'].includes(input.type))throw new ActionRejectedError('Read-only Agent tools cannot mutate DOM');return this.executeWebView(input,`step_${++sequence}`,deadline);}),
            deviceOperation:input=>queued(async()=>{
              const request=DeviceOperationSchema.parse({...input,deviceId:this.driver.device.id});if(request.operation==='appData.reset'&&request.appId!==this.spec.appId)throw new ActionRejectedError('Data reset is restricted to the selected test App');const readOnly=isReadOnlyDeviceOperation(request);
              if(toolContext.getStore()?.effect==='read'&&!readOnly)throw new ActionRejectedError('Read-only Agent tools cannot mutate the device');
              if(this.signal.aborted||Date.now()>=deadline)throw new ActionRejectedError('Native operation deadline reached or cancelled');
              if(!readOnly)this.assertBudget(deadline);
              const safe=request.operation==='clipboard.write'?{...request,text:'[WITHHELD]'}:request;
              await this.collector.action('device_operation_intent',{caseId:testCase.id,request:safe});
              try{const result=await withAbort(deviceOperation(this.driver.device,this.driver,request,this.signal,this.workerOwnership),this.signal);
                if(!readOnly){this.actions++;if((result as {changed?:boolean}|undefined)?.changed!==false)this.nativeCompleted++;current=undefined;this.environmentHash=undefined;}
                await this.collector.action('device_operation_completed',{caseId:testCase.id,operation:request.operation,result:request.operation==='clipboard.read'?{text:'[WITHHELD]'}:result});return result;
              }catch(error){if(error instanceof UnknownActionOutcomeError||!readOnly&&this.signal.aborted)this.actionUnknown=true;await this.collector.action('device_operation_failed',{caseId:testCase.id,operation:request.operation,error:error instanceof Error?error.message:String(error)});throw error;}
            }),
            check:(input,options)=>queued(async()=>{
              const check=CheckSchema.parse({...input,id:`check_${checkResults.size+1}`,phase:'final',sourceIds:[]});
              current=await this.observe({screenshot:false,tree:true});
              const evaluated=await this.evaluateChecks([check],current,checkResults,deadline);current=evaluated.observation;
              const result=evaluated.results[0]!;
              await this.collector.action('check_completed',{caseId:testCase.id,result});
              if(options?.soft!==true&&result.verdict!=='passed')throw new AssertionFailure(result);
            }),
          };
          await this.executeCode(testCase,runtime);
          // A registered action that started and never reported a terminal phase
          // is an unknown native outcome regardless of what the test body did
          // with the rejection. Record the identity here rather than throwing:
          // executeCode's own failure would abort this line entirely, and
          // `operationErrors[0]` below may be an unrelated earlier device
          // failure that would otherwise mask which action hung.
          if(registered.size){registeredHang=[...registered.keys()].join(', ');throw new CodeExecutionError('A registered action did not finish: '+registeredHang,'unknown');}
          codeCompleted=true;
        }finally{active=false;await tail;}
        if(this.actionUnknown)throw new UnknownActionOutcomeError('An action in this attempt has an unknown outcome');
        if(operationErrors.length)throw operationErrors[0];
        if(!checkResults.size)throw new ActionRejectedError('Code test completed without an explicit assertion');
      }else{
        for (const step of testCase.steps) {
          current = await this.perform(step, current, deadline);
          const checkpoints = testCase.checks.filter(check => check.phase === 'after_step' && check.afterStepId === step.id);
          if (checkpoints.length) current=(await this.evaluateChecks(checkpoints,current,checkResults,deadline)).observation;
        }
        current = await this.observe({screenshot: false, tree: true});
        current=(await this.evaluateChecks(testCase.checks.filter(check => check.phase === 'final'),current,checkResults,deadline)).observation;
      }
      this.caseBudget.check();
      const ordered = testCase.mode==='code'?[...checkResults.values()]:testCase.checks.map(check => checkResults.get(check.id) ?? ({
        checkId: check.id, verdict: 'blocked' as const, description: check.description,
        expected: check.expected, evidenceIds: [], reason: 'Check was not reached',
      }));
      return {caseId: testCase.id, scenarioId: scenario?.id ?? null, status: 'completed', verdict: aggregate(ordered), checks: ordered,...(testCase.mode==='code'?{codeCleanup:'complete' as const}:{})};
    } catch (error) {
      if(error instanceof AssertionFailure&&!checkResults.has(error.result.checkId)){checkResults.set(error.result.checkId,error.result);await this.collector.action('check_completed',{caseId:testCase.id,result:error.result});}
      const rejected = error instanceof ActionRejectedError;
      const unknown = this.actionUnknown||error instanceof UnknownActionOutcomeError;
      const asserted=[...checkResults.values()].some(check=>check.verdict==='failed');
      const timedOut=this.caseBudget.signal.reason instanceof BudgetExceededError&&this.caseBudget.signal.reason.phase===this.caseBudget.phase;
      const codeCleanup=!codeStarted||codeCompleted?'complete' as const:error instanceof CodeExecutionError?error.cleanup:'unknown' as const;
      return {
        caseId: testCase.id,
        scenarioId: scenario?.id ?? null,
        status: 'blocked',
        verdict: unknown||(testCase.mode==='code'&&codeCleanup!=='complete')?'inconclusive':timedOut||asserted?'failed':rejected?'blocked':'inconclusive',
        checks: [...checkResults.values()],
        error: this.collector.secrets.text(error instanceof Error ? error.message : String(error)),
        ...(testCase.mode==='code'?{codeCleanup}:{}),
        ...(unknown ? {outcome: 'action_unknown' as const} : {}),
      };
    } finally {this.caseBudget.close();this.caseBudget=undefined;}
  }
}

export class ReportBuilder {
  build(attempt: RunAttempt, evidence: EvidenceBundle, baseline?: TestReport): TestReport {
    const counts = {total: attempt.results.length, passed: 0, failed: 0, blocked: 0, inconclusive: 0};
    for (const result of attempt.results) counts[result.verdict]++;
    const regressions = baseline ? attempt.results.flatMap(result => {
      const previous = baseline.caseResults.find(candidate => candidate.caseId === result.caseId);
      return previous && previous.verdict !== result.verdict ? [{caseId: result.caseId, previous: previous.verdict, current: result.verdict}] : [];
    }) : [];
    return TestReportSchema.parse({
      id: id('report'),
      attemptId: attempt.id,
      projectId: attempt.projectId,
      planId: attempt.planId,
      verdict: attempt.verdict,
      caseResults: attempt.results,
      evidenceBundleId: evidence.id,
      summary: counts,
      baselineReportId: baseline?.id,
      regressions,
      createdAt: new Date().toISOString(),
    });
  }
}

export interface RunCoordinatorOptions {
  reservation?:DeviceReservation;
  environmentSignature?:string;
  signal?:AbortSignal;
  executeCode?:CodeExecutor;
  onCleanupFailure?:(id:string,session:DeviceSession)=>void;
  deviceAllocator?: DeviceAllocator;
  fixtureCompiler?: FixtureCompiler;
  verdictEngine?: VerdictEngine;
  reportBuilder?: ReportBuilder;
  trafficFactory?: (store: ArtifactStore, attemptId: string, device: Device, driver: Driver, project: Project, scenario?: Scenario) => TrafficProvider|undefined;
  secretResolver?: (name:string,project:Project)=>string|undefined;
  model?: ExplorationModel & Partial<ObservationReviewer&ObservationQuerier&TimelineQuerier&GroundingModel>;
}

export class RunCoordinator {
  private readonly reservation?:DeviceReservation;
  private readonly environmentSignature?:string;
  private readonly deviceAllocator: DeviceAllocator;
  private readonly fixtureCompiler: FixtureCompiler;
  private readonly verdictEngine: VerdictEngine;
  private readonly reportBuilder: ReportBuilder;
  private readonly trafficFactory?: RunCoordinatorOptions['trafficFactory'];
  private readonly secretResolver: NonNullable<RunCoordinatorOptions['secretResolver']>;
  private readonly model?:ExplorationModel & Partial<ObservationReviewer&ObservationQuerier&TimelineQuerier&GroundingModel>;
  private readonly executeCode?:CodeExecutor;
  private readonly signal:AbortSignal;
  private readonly onCleanupFailure?:RunCoordinatorOptions['onCleanupFailure'];

  constructor(private readonly store: ArtifactStore, private readonly profile: TestProfile, options: RunCoordinatorOptions = {}) {
    this.deviceAllocator = options.deviceAllocator ?? new LocalDeviceAllocator();
    this.fixtureCompiler = options.fixtureCompiler ?? new FixtureCompiler(profile);
    this.verdictEngine = options.verdictEngine ?? new VerdictEngine(profile);
    this.reportBuilder = options.reportBuilder ?? new ReportBuilder();
    this.trafficFactory = options.trafficFactory;
    this.secretResolver=options.secretResolver??(()=>undefined);
    this.reservation=options.reservation;this.environmentSignature=options.environmentSignature;
    this.model=options.model;
    this.executeCode=options.executeCode;
    this.signal=options.signal??new AbortController().signal;
    this.onCleanupFailure=options.onCleanupFailure;
  }

  async run(input: RunSpec, project: Project, plan: TestPlan, scenario?: Scenario, baseline?: TestReport): Promise<TestReport> {
    const spec=RunSpecSchema.parse(input),budget=new ExecutionBudget('suite',spec.suiteTimeoutMs,this.signal);
    try{return await this.runWithinBudget(spec,project,plan,scenario,baseline,budget.signal);}finally{budget.close();}
  }

  private async runWithinBudget(spec:RunSpec,project:Project,plan:TestPlan,scenario:Scenario|undefined,baseline:TestReport|undefined,signal:AbortSignal):Promise<TestReport>{
    if (spec.projectId !== project.id || spec.planId !== plan.id || plan.projectId !== project.id) throw new Error('RunSpec project/plan identity mismatch');
    this.profile.validateProject(project);
    if (plan.project.appId !== project.appId || plan.project.platform !== project.platform || plan.project.profileId !== project.profileId) throw new Error('Project identity changed after the TestPlan was frozen');
    if (spec.appId !== project.appId || spec.platform !== project.platform) throw new Error('RunSpec App identity differs from the project');
    if (Boolean(spec.scenarioId) !== Boolean(scenario) || scenario && spec.scenarioId !== scenario.id) throw new Error('RunSpec scenario identity mismatch');
    if (scenario && !spec.captureNetwork) throw new Error('Fixture scenarios require explicit network capture');
    const cases = this.fixtureCompiler.compile(project, plan, spec.caseIds, scenario);
    if(cases.some(testCase=>testCase.mode==='code')&&!this.executeCode)throw new ActionRejectedError('Code tests require their source configuration; use vela test');
    const discovery=new ExecutionBudget('device discovery',spec.allocationTimeoutMs,signal);let listed:Device[];try{listed=await withAbort(this.deviceAllocator.list(),discovery.signal);}finally{discovery.close();}
    const selected = listed.find(device => device.id === spec.deviceId);
    if (!selected || selected.status !== 'device') throw new Error(`Selected device is not ready: ${spec.deviceId}`);
    if (selected.platform !== spec.platform) throw new Error('Selected device platform differs from RunSpec');

    const attempt = RunAttemptSchema.parse({
      id: id('attempt'),
      specId: spec.id,
      projectId: project.id,
      planId: plan.id,
      device: selected,
      status: 'running',
      verdict: 'inconclusive',
      results: [],
      startedAt: new Date().toISOString(),
    });
    await this.store.put('run-specs', spec.id, spec, true);
    await this.store.put('run-attempts', attempt.id, attempt);
    const collector = new EvidenceCollector(this.store, attempt.id);
    await this.store.event(attempt.id, 'attempt_started', {specId: spec.id, planId: plan.id, device: selected});

    let owner:DeviceSession|undefined;
    let driver: Driver | undefined;
    let appIdentity:Record<string,unknown>|undefined;
    let traffic: TrafficProvider | undefined;
    let recording: import('@vela/device/integration').Recording | undefined;
    let network: NetworkObservation | undefined;
    let networkSupported = Boolean(this.trafficFactory);
    const media:{video:EvidenceBundle['completeness']['video']}={video:spec.captureVideo?'partial':'not_requested'};
    const cleanupErrors: unknown[] = [];
    let acquiring:Promise<DeviceSession>|undefined,allocationSettled=false;
    const phase=async<T>(name:string,timeoutMs:number,work:(budget:ExecutionBudget)=>Promise<T>)=>{
      const budget=new ExecutionBudget(name,timeoutMs,signal),started=performance.now();
      await collector.action('phase_started',{phase:name,timeoutMs});
      try{const value=await withAbort(work(budget),budget.signal);budget.check();await collector.action('phase_completed',{phase:name,durationMs:performance.now()-started});return value;}
      catch(error){await collector.action('phase_failed',{phase:name,durationMs:performance.now()-started,error:String(error)});throw error;}
      finally{budget.close();}
    };
    try {
    for(const name of Object.keys(project.secretEnv)){const value=this.secretResolver(name,project);if(value)collector.secrets.register(value);}
      await phase('allocation',spec.allocationTimeoutMs,async budget=>{
        acquiring=DeviceSession.acquire(this.deviceAllocator,this.store,selected,{signal:budget.signal,reservation:this.reservation});
        try{owner=await acquiring;}finally{allocationSettled=true;}budget.check();
      });
      driver=owner!.trackedDriver;
      await phase('setup',spec.setupTimeoutMs,async budget=>{
      if(driver!.prepare)await budget.step(()=>driver!.prepare!());
      if(spec.environment){const environment=new EnvironmentTransaction(selected,owner!.driver);await owner!.addCleanup('environment',async()=>{try{const restored=await environment.close();await collector.action('environment_restored',restored);}catch(error){await collector.action('environment_restore_failed',{error:String(error)});throw error;}},attempt.id);const prepared=await budget.step(()=>owner!.run(()=>environment.apply(spec.environment!,budget.signal)));await collector.action('environment_prepared',prepared);}
      if (driver!.appIdentity) {
        const identity = await budget.step(()=>driver!.appIdentity!(spec.appId, {strong: true}));appIdentity=identity;
        await this.store.event(attempt.id, 'app_identity', identity);
      } else collector.warn('Platform driver does not expose installed build identity');
      if (spec.captureNetwork) {
        budget.check();traffic=this.trafficFactory?.(this.store,attempt.id,selected,owner!.driver,project,scenario);networkSupported=Boolean(traffic);
        if(!traffic)throw new ActionRejectedError('Requested network capture has no provider for this device');
        await budget.step(()=>owner!.addCleanup('network',()=>traffic!.close(),attempt.id));
        await budget.step(()=>owner!.run(()=>traffic!.start()));
      }
      if (spec.captureVideo) {
        if(driver!.recordingSupported===false){media.video='unsupported';throw new ActionRejectedError('Requested recording is unsupported by this native driver');}
        budget.check();recording=owner!.driver.createRecording(this.store,attempt.id);
        await budget.step(()=>owner!.addCleanup('recording',async()=>{
          const result=await recording!.stop();collector.addArtifacts(result.artifacts);media.video=result.completeness;
          if(result.completeness!=='complete'){collector.warn(result.reason??'Recording is incomplete');attempt.error=result.reason??'Requested recording is incomplete';}
        },attempt.id,()=>recording!.quiesce()));
        await budget.step(()=>owner!.run(()=>recording!.start()));
      }
      });
      const caseTraffic=traffic?new CaseTrafficScope({start:()=>traffic!.start(),snapshot:()=>owner!.run(()=>traffic!.snapshot()),close:()=>traffic!.close()}):undefined;
      const executor = new CaseExecutor(driver, collector, this.verdictEngine, spec, caseTraffic,name=>this.secretResolver(name,project),project,this.profile,this.model,this.executeCode,signal,this.environmentSignature&&appIdentity&&verifiedAppContent(appIdentity)?digest({host:this.environmentSignature,app:appIdentity,device:{platform:selected.platform,kind:selected.kind,os:selected.osVersion,model:selected.model},source:plan.sourceHash,networkRoute:project.networkRoute??null,scenario:scenario?digest(scenario):null,model:{default:project.model??null,roles:project.modelRoles??null},policy:this.profile.planningInstructions(project)}):undefined,owner!.ownership);
      const deadline = Infinity; // The outer signal owns the optional suite deadline, including setup.
      const serialFailures=new Set<string>();
      for (const [index, testCase] of cases.entries()) {
        if(testCase.execution?.serialGroup&&serialFailures.has(testCase.execution.serialGroup)){attempt.results.push({caseId:testCase.id,scenarioId:scenario?.id??null,status:'blocked',verdict:'blocked',checks:[],error:'An earlier test in this serial group did not pass'});continue;}
        if (signal.aborted||Date.now() >= deadline) {
          attempt.results.push({caseId: testCase.id, scenarioId: scenario?.id ?? null, status: 'blocked', verdict: 'blocked', checks: [], error: signal.aborted?'Run cancelled':'Run timeout reached'});
          continue;
        }
        const unmet=testCase.dependsOn.filter(dependency=>attempt.results.find(result=>result.caseId===dependency)?.verdict!=='passed');
        if(unmet.length){attempt.results.push({caseId:testCase.id,scenarioId:scenario?.id??null,status:'blocked',verdict:'blocked',checks:[],error:`Dependencies did not pass: ${unmet.join(', ')}`});continue;}
        const caseDeadline=Math.min(deadline,Date.now()+(testCase.execution?.timeoutMs??spec.caseTimeoutMs));
        await collector.action('case_started',{caseId:testCase.id,title:testCase.title});
        const result = await executor.execute(testCase, scenario, caseDeadline);
        await collector.action('case_completed',{caseId:testCase.id,verdict:result.verdict,codeCleanup:result.codeCleanup});
        attempt.results.push(result);
        if(spec.diagnostics){const diagnosticSignal=AbortSignal.any([signal,AbortSignal.timeout(15000)]),until=new Date().toISOString();
          for(const request of [...(spec.diagnostics.performance?[{operation:'perf.sample' as const,metric:'memory' as const}]:[]),...(spec.diagnostics.crashes&&result.verdict!=='passed'?[{operation:'crashes.list' as const,since:attempt.startedAt,until}]:[])])try{
            if(owner!.pendingWork>0||result.outcome==='action_unknown'||testCase.mode==='code'&&result.codeCleanup!=='complete')throw new ActionRejectedError('Native ownership is unsettled; no diagnostic dispatched');
            diagnosticSignal.throwIfAborted();
            const data=await withAbort(owner!.run(()=>diagnosticOperation(selected,owner!.driver,{...request,deviceId:selected.id,appId:spec.appId},diagnosticSignal,owner!.ownership)),diagnosticSignal);await collector.action('native_diagnostic',{caseId:testCase.id,...data});
          }catch(error){await collector.action('native_diagnostic_unavailable',{caseId:testCase.id,operation:request.operation,error:String(error)});}
        }
        if(testCase.execution?.serialGroup&&result.verdict!=='passed')serialFailures.add(testCase.execution.serialGroup);
        if (owner!.pendingWork>0||result.outcome === 'action_unknown'||testCase.mode==='code'&&result.codeCleanup!=='complete') {
          const reason=owner!.pendingWork>0?'Previous native work has not settled':result.outcome==='action_unknown'?'A previous device action has an unknown outcome':'Previous test code cleanup did not complete';
          for (const remaining of cases.slice(index + 1)) attempt.results.push({caseId: remaining.id, scenarioId: scenario?.id ?? null, status: 'blocked', verdict: 'blocked', checks: [], error: `${reason}; no further cases were dispatched`});
          break;
        }
      }
      attempt.verdict = aggregate(attempt.results);
      attempt.status = attempt.results.some(result => result.status === 'blocked') ? 'blocked' : 'completed';
    } catch (error) {
      attempt.status = 'blocked';
      attempt.verdict = 'inconclusive';
      attempt.error = collector.secrets.text(error instanceof Error ? error.message : String(error));
    } finally {
      const cleanup=new ExecutionBudget('cleanup',spec.cleanupTimeoutMs),started=performance.now();
      await collector.action('phase_started',{phase:'cleanup',timeoutMs:spec.cleanupTimeoutMs});
      if(acquiring&&!allocationSettled){
        cleanupErrors.push(new Error('Device allocation is still pending; release is unconfirmed'));
        void acquiring.then(late=>late.close({timeoutMs:spec.cleanupTimeoutMs}).catch(()=>this.onCleanupFailure?.(attempt.id,late)),()=>{});
      }
      if(traffic&&owner)try{network=await withAbort(owner.run(()=>traffic!.snapshot()),cleanup.signal);}catch(error){
        attempt.error=collector.secrets.text(`Final network evidence unavailable: ${String(error)}`);collector.warn(attempt.error);
        if(attempt.verdict==='passed')attempt.verdict='inconclusive';
      }
      if(owner)try{await owner.close({timeoutMs:Math.max(1,cleanup.deadline-Date.now())});}catch(error){
        cleanupErrors.push(error);this.onCleanupFailure?.(attempt.id,owner);
        if(spec.captureVideo)media.video='partial';
      }
      cleanup.close();await collector.action(cleanupErrors.length?'phase_failed':'phase_completed',{phase:'cleanup',durationMs:performance.now()-started,errors:cleanupErrors.map(String)});
    }

    for(const testCase of cases)if(!attempt.results.some(result=>result.caseId===testCase.id))attempt.results.push({caseId:testCase.id,scenarioId:scenario?.id??null,status:'blocked',verdict:'inconclusive',checks:[],error:attempt.error??'Test was not executed'});
    attempt.endedAt = new Date().toISOString();
    attempt.cleanup = cleanupErrors.length
      ? {status: 'failed', reason: collector.secrets.text(cleanupErrors.map(error => error instanceof Error ? error.message : String(error)).join('; ')), updatedAt: attempt.endedAt}
      : {status: 'complete', updatedAt: attempt.endedAt};
    if ((cleanupErrors.length||spec.captureVideo&&media.video!=='complete') && attempt.verdict === 'passed') attempt.verdict = 'inconclusive';
    if (cleanupErrors.length) attempt.status = 'blocked';
    const evidence = collector.bundle(network, media.video, spec.captureNetwork, networkSupported);
    attempt.evidenceBundleId = evidence.id;
    await this.store.put('evidence-bundles', evidence.id, evidence, true);
    await this.store.put('run-attempts', attempt.id, RunAttemptSchema.parse(attempt));
    await this.store.event(attempt.id, 'attempt_finished', {status: attempt.status, verdict: attempt.verdict, evidenceBundleId: evidence.id, cleanup: attempt.cleanup});
    const report = this.reportBuilder.build(attempt, evidence, baseline);
    await this.store.put('test-reports', report.id, report, true);
    return report;
  }
}
