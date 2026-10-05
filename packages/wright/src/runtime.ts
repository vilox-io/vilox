import {
  ActionRejectedError,
  LocalDeviceAllocator,
  DeviceSession,
  ObservationUnavailableError,
  type DeviceAllocator,
  type Driver,
} from '@vela/device/integration';
import type {Action, Device, Element, Observation} from '@vela/device/protocol';
import {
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
import {digest, id} from './identity.js';
import {evaluate} from './verdict.js';
import type {ExplorationModel,PlanningModel} from './model.js';
import type {TestProfile} from './profile.js';
import {locate,waitForLocator} from './locator.js';
import {SecretLedger} from './secrecy.js';
import {modelObservation} from './observation.js';
import {ObservationReviewSchema,type ObservationReviewer} from './model.js';
import {CodeExecutionError,withAbort,type CodeExecutor} from './execution.js';
import {AgentTraceSchema,agentTraceId,observationFingerprint,traceAction,type AgentTrace} from './agent.js';

export interface ArtifactStore {
  file(...parts: string[]): string;
  put(kind: string, key: string, value: unknown, immutable?: boolean): Promise<void>;
  get<T>(kind: string, key: string): Promise<T>;
  event(ownerId: string, type: string, data: unknown): Promise<RunEvent>;
  events(ownerId: string): Promise<RunEvent[]>;
  blob(ownerId: string, name: string, data: string | Uint8Array): Promise<string>;
}

export interface TrafficProvider {
  start(): Promise<void>;
  snapshot(): Promise<NetworkObservation>;
  close(): Promise<void>;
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
    const selectedIds=new Set(selected.map(testCase=>testCase.id));
    for(const testCase of selected)for(const dependency of testCase.dependsOn)if(!selectedIds.has(dependency))throw new Error(`Case ${testCase.id} requires selected dependency ${dependency}`);
    const ordered:TestCase[]=[],pending=new Map(selected.map(testCase=>[testCase.id,testCase]));
    while(pending.size){const ready=[...pending.values()].filter(testCase=>testCase.dependsOn.every(dependency=>ordered.some(item=>item.id===dependency)));if(!ready.length)throw new Error('Selected case dependencies cannot be scheduled');for(const testCase of ready){ordered.push(testCase);pending.delete(testCase.id);}}
    if (!scenario) {
      if (selected.some(testCase => testCase.checks.some(check => check.requiresMock || check.ruleRef === 'scenario'))) throw new Error('Selected cases require a frozen fixture scenario');
      return ordered.map(testCase => CaseSchema.parse({...testCase, checks: this.profile.bindChecks(testCase.checks, undefined)}));
    }
    if (project.platform !== 'android') throw new Error('Traffic fixtures are currently executable only on Android');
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
  readonly actionEventIds: string[] = [];
  readonly artifacts: string[] = [];
  readonly warnings: string[] = [];
  private screenshots = 0;
  readonly secrets=new SecretLedger();

  constructor(private readonly store: ArtifactStore, readonly attemptId: string) {}

  async observation(observation: Observation) {
    const artifactRefs: Record<string, string> = {};
    if (observation.screenshot && this.secrets.pixelsAllowed) {
      const path = await this.store.blob(this.attemptId, `${observation.id}.png`, Buffer.from(observation.screenshot, 'base64'));
      this.artifacts.push(path);
      artifactRefs.screenshot = path;
      this.screenshots++;
    }
    if (observation.tree) {
      const extension = observation.treeFormat === 'json' ? 'json' : 'xml';
      const path = await this.store.blob(this.attemptId, `${observation.id}.${extension}`, this.secrets.text(observation.tree));
      this.artifacts.push(path);
      artifactRefs.tree = path;
    }
    const event = await this.store.event(this.attemptId, 'observation', this.secrets.redact({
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
    const event = await this.store.event(this.attemptId, type, this.secrets.redact(data));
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
      completeness: {device: this.observationIds.length > 0, screenshots: this.screenshots > 0, network: networkStatus, video},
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

export class UnknownActionOutcomeError extends Error {
  constructor(message: string, options?: ErrorOptions) { super(message, options); this.name = 'UnknownActionOutcomeError'; }
}

class AssertionFailure extends Error {
  constructor(readonly result:CheckResult){super(result.reason);}
}
export class CaseExecutor {
  private actions = 0;
  private caseId = '';
  private actionUnknown=false;
  constructor(
    private readonly driver: Driver,
    private readonly collector: EvidenceCollector,
    private readonly verdicts: VerdictEngine,
    private readonly spec: RunSpec,
    private readonly traffic?: TrafficProvider,
    private readonly secretResolver: (name:string)=>string|undefined = () => undefined,
    private readonly project?:Project,
    private readonly profile?:TestProfile,
    private readonly agentModel?:ExplorationModel & Partial<ObservationReviewer>,
    private readonly executeCode?:CodeExecutor,
    private readonly signal:AbortSignal=new AbortController().signal,
  ) {}

  private assertBudget(deadline: number) {
    if(this.signal.aborted)throw new ActionRejectedError('Run cancelled; no further actions dispatched');
    if (Date.now() >= deadline) throw new ActionRejectedError('Run timeout reached before the next action');
    if (this.actions >= this.spec.maxActions) throw new ActionRejectedError('Run action budget exhausted');
  }

  private async observe(options: {screenshot?: boolean; tree?: boolean} = {}) {
    if(this.signal.aborted)throw new ActionRejectedError('Run cancelled');
    const observation = await this.driver.observe(this.collector.secrets.pixelsAllowed?options:{...options,screenshot:false});
    return this.collector.observation(observation);
  }

  private async observeAfterLaunch(deadline: number) {
    const launchDeadline = Math.min(deadline, Date.now() + 15_000);
    while (true) {
      try { return await this.observe({screenshot: true, tree: true}); }
      catch (error) {
        if (!(error instanceof ObservationUnavailableError) || Date.now() >= launchDeadline) throw error;
        await new Promise(resolve => setTimeout(resolve, 100));
      }
    }
  }

  get actionCount() { return this.actions; }

  async start(deadline: number, restartApp = this.spec.restartApp, caseId?: string) {
    this.assertBudget(deadline);
    const launched = await this.driver.launch(this.spec.appId, restartApp);
    await this.collector.action('app_launched', {...(caseId ? {caseId} : {}), appId: this.spec.appId, result: launched ?? null});
    const observation = await this.observeAfterLaunch(deadline);
    if (observation.appId !== this.spec.appId) throw new ActionRejectedError(`Foreground App is ${observation.appId || '(unknown)'}, expected ${this.spec.appId}`);
    return observation;
  }

  async performAction(id: string, title: string, action: StepAction, current: Observation | undefined, deadline: number) {
    return this.perform(TestStepSchema.parse({id, title, action}), current, deadline);
  }

  private async performAgent(step:TestStep&{action:Extract<StepAction,{type:'agent'}>},current:Observation|undefined,deadline:number){
    if(!this.project||!this.profile)throw new ActionRejectedError('Agent step requires a project and policy');
    current=current??await this.observe({screenshot:true,tree:true});const action=step.action,startFingerprint=observationFingerprint(current),traceId=agentTraceId(this.project,this.caseId,step.id,action.goal,action.constraints,startFingerprint),history:{action:unknown;outcome:'completed'|'rejected';error?:string}[]=[],recorded:AgentTrace['actions']=[];
    const cached=action.cache==='off'?undefined:AgentTraceSchema.safeParse(await this.collector.record('action-traces',traceId));
    if(cached?.success&&cached.data.complete&&cached.data.startFingerprint===startFingerprint){
      await this.collector.action('agent_replay_started',{caseId:this.caseId,stepId:step.id,traceId,actions:cached.data.actions.length});let stale=false;
      for(const [index,item] of cached.data.actions.entries()){
        current=await this.observe({screenshot:false,tree:true});
        if(observationFingerprint(current)!==item.beforeFingerprint){stale=true;await this.collector.action('agent_replay_stale',{traceId,index,reason:'pre-action observation changed'});break;}
        const before=current;
        try{current=await this.perform(TestStepSchema.parse({id:`${step.id}_replay_${index+1}`,title:`Replay: ${item.rationale}`,action:item.action}),current,deadline);}
        catch(error){if(!(error instanceof ActionRejectedError))throw error;current=await this.observe({screenshot:true,tree:true});stale=true;await this.collector.action('agent_replay_stale',{traceId,index,error:error instanceof Error?error.message:String(error)});break;}
        history.push({action:item.action,outcome:'completed'});recorded.push(traceAction(item.action,item.rationale,before,current));
        if(observationFingerprint(current)!==item.afterFingerprint){stale=true;await this.collector.action('agent_replay_stale',{traceId,index,reason:'post-action observation changed'});break;}
      }
      if(!stale&&recorded.length===cached.data.actions.length){await this.collector.action('agent_replay_completed',{traceId,actions:recorded.length,modelCalls:0});return current;}
      if(action.cache==='strict')throw new ActionRejectedError('Strict agent replay is stale; re-record explicitly');
    }else if(action.cache==='strict')throw new ActionRejectedError('Strict agent replay is unavailable');
    if(!this.agentModel)throw new ActionRejectedError('No valid replay is available and no Wright model is configured');
    let rejected=0;
    for(let decisionIndex=0;decisionIndex<action.maxDecisions;decisionIndex++){
      const remaining=deadline-Date.now();if(remaining<=0)throw new ActionRejectedError('Agent step deadline reached');
      const started=performance.now();await this.collector.action('model_call_started',{caseId:this.caseId,stepId:step.id,index:decisionIndex,identity:this.agentModel.identity});
      let decision:Awaited<ReturnType<ExplorationModel['decide']>>;
      const modelSignal=AbortSignal.any([this.signal,AbortSignal.timeout(Math.max(1,remaining))]);
      try{decision=await withAbort(this.agentModel.decide(this.collector.secrets.redact({project:this.project,goal:action.goal,constraints:action.constraints,observation:modelObservation(current,this.collector.secrets.pixelsAllowed),history,remainingDecisions:action.maxDecisions-decisionIndex,remainingActions:this.spec.maxActions-this.actions,profileInstructions:this.profile.planningInstructions(this.project)}),modelSignal),modelSignal);this.signal.throwIfAborted();}
      catch(error){await this.collector.action('model_call_failed',{caseId:this.caseId,stepId:step.id,index:decisionIndex,durationMs:performance.now()-started,...this.agentModel.identity,error:error instanceof Error?error.message:String(error)});throw error;}
      decision=ExplorationDecisionSchema.parse(decision);
      const usage=this.agentModel.telemetry?.()??{};await this.collector.action('model_call_completed',{caseId:this.caseId,stepId:step.id,index:decisionIndex,durationMs:performance.now()-started,status:decision.status,...this.agentModel.identity,...usage});
      if(decision.status==='done'){
        const now=new Date().toISOString(),trace=AgentTraceSchema.parse({id:traceId,projectId:this.project.id,caseId:this.caseId,stepId:step.id,goal:action.goal,constraints:action.constraints,startFingerprint,actions:recorded,complete:true,summary:decision.summary,model:this.agentModel.identity,createdAt:now,updatedAt:now});if(action.cache!=='off')await this.collector.putRecord('action-traces',trace.id,trace);await this.collector.action('agent_step_completed',{traceId,actions:recorded.length,summary:decision.summary});return current;
      }
      if(decision.status==='blocked')throw new ActionRejectedError(decision.reason);
      const before=current;
      try{current=await this.perform(TestStepSchema.parse({id:`${step.id}_agent_${decisionIndex+1}`,title:decision.rationale,action:decision.action}),current,deadline);history.push({action:decision.action,outcome:'completed'});recorded.push(traceAction(decision.action,decision.rationale,before,current));rejected=0;}
      catch(error){if(error instanceof UnknownActionOutcomeError)throw error;if(!(error instanceof ActionRejectedError))throw error;history.push({action:decision.action,outcome:'rejected',error:error.message});await this.collector.action('agent_action_rejected',{caseId:this.caseId,stepId:step.id,index:decisionIndex,error:error.message});if(++rejected>=3)throw new ActionRejectedError('Agent produced three consecutive rejected actions');current=await this.observe({screenshot:true,tree:true});}
    }
    throw new ActionRejectedError('Agent decision budget exhausted without completion');
  }

  private async dispatch(action: Action, observed: Observation, step: TestStep, deadline:number,recordedAction:unknown=action) {
    this.assertBudget(deadline);
    const intent = await this.collector.action('action_intent', {caseStepId: step.id, action:recordedAction});
    try {
      await this.driver.act(action, observed);
      this.actions++;
      await this.collector.action('action_completed', {intentId: intent.id, caseStepId: step.id, actionType: action.type});
    } catch (error) {
      const rejected = error instanceof ActionRejectedError;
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

  private async perform(step: TestStep, current: Observation | undefined, deadline: number): Promise<Observation> {
    if(this.signal.aborted)throw new ActionRejectedError('Run cancelled');
    if(this.actionUnknown)throw new UnknownActionOutcomeError('Previous action outcome is unknown; no further actions dispatched');
    if (Date.now() >= deadline) throw new ActionRejectedError('Run timeout reached before the next step');
    const action = step.action;
    if (action.type === 'observe') return this.observe({screenshot: action.screenshot, tree: action.tree});
    if(action.type==='agent')return this.performAgent(step as TestStep&{action:Extract<StepAction,{type:'agent'}>},current,deadline);

    if (action.type === 'webview') {
      if (!this.driver.webview) throw new ActionRejectedError('Selected platform does not expose a WebView channel');
      const mutating = action.action.type === 'click' || action.action.type === 'fill';
      if (mutating) this.assertBudget(deadline);
      const intent = await this.collector.action('webview_intent', {caseStepId: step.id, action: action.action});
      let mutationCall = false;
      try {
        const plannedAction = action.action;
        let resolved: any = plannedAction;
        if (plannedAction.type !== 'list') {
          const catalog: any = await this.driver.webview(this.spec.appId, {type: 'list'});
          const matches = Array.isArray(catalog?.targets) ? catalog.targets.filter((target: any) => target?.url === plannedAction.targetUrl) : [];
          if (matches.length !== 1 || typeof matches[0]?.id !== 'string') throw new ActionRejectedError('WebView target URL is missing or ambiguous; no mutation dispatched');
          const {targetUrl: _targetUrl, ...planned} = plannedAction;
          resolved = {...planned, targetId: matches[0].id};
          mutationCall = mutating;
        }
        const result = await this.driver.webview(this.spec.appId, resolved);
        if (mutating) this.actions++;
        await this.collector.action('webview_completed', {intentId: intent.id, caseStepId: step.id, actionType: action.action.type, result});
      } catch (error) {
        const rejected = error instanceof ActionRejectedError;
        await this.collector.action('webview_failed', {intentId: intent.id, caseStepId: step.id, actionType: action.action.type, dispatched: rejected || !mutationCall ? false : 'unknown', error: error instanceof Error ? error.message : String(error)});
        if (mutationCall && !rejected) {this.actionUnknown=true;throw new UnknownActionOutcomeError(error instanceof Error ? error.message : String(error), {cause: error});}
        throw error;
      }
      return mutating || !current ? this.observe({screenshot: true, tree: true}) : current;
    }

    if(action.type==='scroll_to'){
      const end=Date.now()+Math.min(action.timeoutMs,Math.max(0,deadline-Date.now()));let observation=current;
      for(let index=0;index<=action.maxSwipes;index++){
        observation=observation??await this.observe({screenshot:false,tree:true});
        let matches:Element[];try{matches=locate(observation.elements,action.selector);}catch{matches=[];}
        if(matches.length===1&&matches[0]!.visible!==false)return observation;
        if(index===action.maxSwipes||Date.now()>=end)throw new ActionRejectedError('Target was not visible within the scroll budget');
        const swipe:Action={type:'swipe',observationId:observation.id,fromX:0.5,fromY:action.direction==='up'?0.75:0.25,toX:0.5,toY:action.direction==='up'?0.25:0.75,durationMs:350};
        await this.dispatch(swipe,observation,step,deadline);observation=await this.observe({screenshot:false,tree:true});
      }
      throw new ActionRejectedError('Scroll target unavailable');
    }
    if (['tap', 'fill', 'fill_secret', 'long_press', 'double_tap', 'wait_for'].includes(action.type)) {
      const targetAction = action as Extract<typeof action, {selector: unknown; timeoutMs: number}>;
      const target = await waitForLocator(
        () => this.observe({screenshot: false, tree: true}),
        targetAction.selector,
        {timeoutMs: Math.min(targetAction.timeoutMs, Math.max(0, deadline - Date.now())), actionable: action.type !== 'wait_for', appId: this.spec.appId, initialObservation: current},
      );
      if (action.type === 'wait_for') return target.observation;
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
      await this.dispatch(deviceAction,target.observation,step,deadline,action.type==='fill_secret'?{type:'fill_secret',secretName:action.secretName,elementId:target.element.id}:deviceAction);
      if(action.type==='fill_secret')this.collector.warn('Secret fill was acknowledged by the platform without reading the secret value back');
      return this.observe({screenshot: true, tree: true});
    }

    const observed = current ?? await this.observe({screenshot: true, tree: true});
    const deviceAction: Action = action.type === 'open_url'
      ? {type: 'open_url', observationId: observed.id, url: action.url}
      : action.type === 'swipe'
        ? {type: 'swipe', observationId: observed.id, fromX: action.fromX, fromY: action.fromY, toX: action.toX, toY: action.toY, durationMs: action.durationMs}
        : action.type === 'wait'
          ? {type: 'wait', milliseconds: action.milliseconds}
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
    await this.collector.action('model_call_started',{role:'reviewer',caseId:this.caseId,checkId:check.id,identity:this.agentModel.identity});
    try{
      const reviewSignal=AbortSignal.any([this.signal,AbortSignal.timeout(Math.max(1,remaining))]);
      const result=ObservationReviewSchema.parse(await withAbort(this.agentModel.review(this.collector.secrets.redact({
        project:{appId:this.project.appId,platform:this.project.platform},expectation:String(check.expected),observation:modelObservation(observation),
      }),reviewSignal),reviewSignal));
      this.signal.throwIfAborted();
      if(result.observationId!==observation.id)throw new Error('Reviewer cited a different observation');
      await this.collector.action('model_call_completed',{role:'reviewer',caseId:this.caseId,checkId:check.id,durationMs:performance.now()-started,...this.agentModel.identity,...this.agentModel.telemetry?.(),result});
      return{...base,verdict:result.verdict,reason:result.reason,actual:{method:'model_review',evidence:result.evidence,model:this.agentModel.identity},reviewRequired:result.verdict==='inconclusive'};
    }catch(error){
      const reason=error instanceof Error?error.message:String(error);
      await this.collector.action('model_call_failed',{role:'reviewer',caseId:this.caseId,checkId:check.id,durationMs:performance.now()-started,...this.agentModel.identity,error:reason});
      return unavailable(reason);
    }
  }

  private async evaluateChecks(checks: Check[], observation: Observation | undefined, existing: Map<string, CheckResult>, deadline:number) {
    const delay = Math.max(0, ...checks.map(check => check.window?.minDurationMs ?? 0));
    if (delay) await new Promise(resolve => setTimeout(resolve, delay));
    const needsNetwork = checks.some(check => this.verdicts.needsNetwork(check));
    const network = needsNetwork ? await this.traffic?.snapshot() : undefined;
    let visualObservation = observation;
    if (checks.some(check => check.kind === 'visual')) visualObservation = await this.observe({screenshot: true, tree: true});
    const results: CheckResult[] = [];let current=visualObservation;
    for (const check of checks) {
      if (check.window?.afterCheckId && !existing.has(check.window.afterCheckId)) {
        results.push({checkId: check.id, verdict: 'blocked', description: check.description, expected: check.expected, evidenceIds: [], reason: `Missing anchor check ${check.window.afterCheckId}`});
      } else if(check.kind==='visual'){
        results.push(await this.reviewObservation(check,visualObservation,deadline));
      } else if(check.kind==='ui_locator'&&(check.timeoutMs??0)>0){
        const end=Math.min(deadline,Date.now()+check.timeoutMs!);let result:CheckResult;
        while(true){result=this.verdicts.evaluate(check,current,network);if(result.verdict==='passed'||Date.now()>=end)break;await new Promise(resolve=>setTimeout(resolve,Math.min(100,Math.max(0,end-Date.now()))));if(Date.now()>=end)break;current=await this.observe({screenshot:false,tree:true});}
        results.push(result);
      } else results.push(this.verdicts.evaluate(check,current,network));
    }
    for (let i=0;i<results.length;i++)results[i]=this.collector.secrets.redact(results[i]!);
    for (const result of results) existing.set(result.checkId, result);
    return{results,observation:current};
  }

  async execute(testCase: TestCase, scenario?: Scenario, deadline = Date.now() + this.spec.timeoutMs): Promise<CaseResult> {
    if (testCase.preconditions.length || testCase.unresolved.length) return {
      caseId: testCase.id,
      scenarioId: scenario?.id ?? null,
      status: 'blocked',
      verdict: 'blocked',
      checks: [],
      error: [...testCase.preconditions, ...testCase.unresolved].join('; '),
    };
    this.caseId=testCase.id;const checkResults = new Map<string, CheckResult>();
    let current: Observation | undefined;
    try {
      current = await this.start(deadline, this.spec.restartApp, testCase.id);
      if(testCase.mode==='code'){
        if(!this.executeCode)throw new ActionRejectedError('Code tests must be run from their source through vela test');
        let sequence=0,active=true,tail=Promise.resolve();const operationErrors:unknown[]=[];
        const queued=<T>(operation:()=>Promise<T>):Promise<T>=>{
          if(!active)return Promise.reject(new ActionRejectedError('Test attempt has ended'));
          const result=tail.then(operation);tail=result.then(()=>{},error=>{operationErrors.push(error);});return result;
        };
        try{
          await this.executeCode(testCase,{
            signal:this.signal,deadline,
            action:(title,action)=>queued(async()=>{current=await this.perform(TestStepSchema.parse({id:`step_${++sequence}`,title,action}),current,deadline);}),
            observe:()=>queued(async()=>{if(Date.now()>=deadline)throw new ActionRejectedError('Test deadline reached');current=await this.observe({screenshot:false,tree:true});return current;}),
            check:input=>queued(async()=>{
              const check=CheckSchema.parse({...input,id:`check_${checkResults.size+1}`,phase:'final',sourceIds:[]});
              current=await this.observe({screenshot:false,tree:true});
              const evaluated=await this.evaluateChecks([check],current,checkResults,deadline);current=evaluated.observation;
              const result=evaluated.results[0]!;
              await this.collector.action('check_completed',{caseId:testCase.id,result});
              if(result.verdict!=='passed')throw new AssertionFailure(result);
            }),
          });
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
        current = await this.observe({screenshot: true, tree: true});
        current=(await this.evaluateChecks(testCase.checks.filter(check => check.phase === 'final'),current,checkResults,deadline)).observation;
      }
      const ordered = testCase.mode==='code'?[...checkResults.values()]:testCase.checks.map(check => checkResults.get(check.id) ?? ({
        checkId: check.id, verdict: 'blocked' as const, description: check.description,
        expected: check.expected, evidenceIds: [], reason: 'Check was not reached',
      }));
      return {caseId: testCase.id, scenarioId: scenario?.id ?? null, status: 'completed', verdict: aggregate(ordered), checks: ordered,...(testCase.mode==='code'?{codeCleanup:'complete' as const}:{})};
    } catch (error) {
      const rejected = error instanceof ActionRejectedError;
      const unknown = this.actionUnknown||error instanceof UnknownActionOutcomeError;
      const asserted=[...checkResults.values()].some(check=>check.verdict==='failed');
      return {
        caseId: testCase.id,
        scenarioId: scenario?.id ?? null,
        status: 'blocked',
        verdict: unknown||(testCase.mode==='code'&&(!(error instanceof CodeExecutionError)||error.cleanup!=='complete'))?'inconclusive':asserted?'failed':rejected?'blocked':'inconclusive',
        checks: [...checkResults.values()],
        error: this.collector.secrets.text(error instanceof Error ? error.message : String(error)),
        ...(testCase.mode==='code'?{codeCleanup:error instanceof CodeExecutionError?error.cleanup:'unknown' as const}:{}),
        ...(unknown ? {outcome: 'action_unknown' as const} : {}),
      };
    }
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
  signal?:AbortSignal;
  executeCode?:CodeExecutor;
  onCleanupFailure?:(id:string,session:DeviceSession)=>void;
  deviceAllocator?: DeviceAllocator;
  fixtureCompiler?: FixtureCompiler;
  verdictEngine?: VerdictEngine;
  reportBuilder?: ReportBuilder;
  trafficFactory?: (store: ArtifactStore, attemptId: string, device: Device, driver: Driver, project: Project, scenario?: Scenario) => TrafficProvider;
  secretResolver?: (name:string,project:Project)=>string|undefined;
  model?: ExplorationModel & Partial<ObservationReviewer>;
}

export class RunCoordinator {
  private readonly deviceAllocator: DeviceAllocator;
  private readonly fixtureCompiler: FixtureCompiler;
  private readonly verdictEngine: VerdictEngine;
  private readonly reportBuilder: ReportBuilder;
  private readonly trafficFactory?: RunCoordinatorOptions['trafficFactory'];
  private readonly secretResolver: NonNullable<RunCoordinatorOptions['secretResolver']>;
  private readonly model?:ExplorationModel & Partial<ObservationReviewer>;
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
    this.model=options.model;
    this.executeCode=options.executeCode;
    this.signal=options.signal??new AbortController().signal;
    this.onCleanupFailure=options.onCleanupFailure;
  }

  async run(input: RunSpec, project: Project, plan: TestPlan, scenario?: Scenario, baseline?: TestReport): Promise<TestReport> {
    const spec = RunSpecSchema.parse(input);
    if (spec.projectId !== project.id || spec.planId !== plan.id || plan.projectId !== project.id) throw new Error('RunSpec project/plan identity mismatch');
    this.profile.validateProject(project);
    if (plan.project.appId !== project.appId || plan.project.platform !== project.platform || plan.project.profileId !== project.profileId) throw new Error('Project identity changed after the TestPlan was frozen');
    if (spec.appId !== project.appId || spec.platform !== project.platform) throw new Error('RunSpec App identity differs from the project');
    if (Boolean(spec.scenarioId) !== Boolean(scenario) || scenario && spec.scenarioId !== scenario.id) throw new Error('RunSpec scenario identity mismatch');
    if (scenario && !spec.captureNetwork) throw new Error('Fixture scenarios require explicit network capture');
    const cases = this.fixtureCompiler.compile(project, plan, spec.caseIds, scenario);
    if(cases.some(testCase=>testCase.mode==='code')&&!this.executeCode)throw new ActionRejectedError('Code tests require their source configuration; use vela test');
    const selected = (await this.deviceAllocator.list()).find(device => device.id === spec.deviceId);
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
    let traffic: TrafficProvider | undefined;
    let stopCapture: (() => Promise<string[]>) | undefined;
    let network: NetworkObservation | undefined;
    const networkSupported = selected.platform === 'android';
    let video: EvidenceBundle['completeness']['video'] = spec.captureVideo ? 'partial' : 'not_requested';
    const cleanupErrors: unknown[] = [];
    try {
      owner=await DeviceSession.acquire(this.deviceAllocator,this.store,selected);
      driver=owner.driver;
      if (driver.appIdentity) {
        const identity = await driver.appIdentity(spec.appId, {strong: true});
        await this.store.event(attempt.id, 'app_identity', identity);
      } else collector.warn('Platform driver does not expose installed build identity');
      if (spec.captureNetwork) {
        if (networkSupported) {
          if (!this.trafficFactory) throw new Error('No TrafficProvider is configured for this Vela host');
          traffic = this.trafficFactory(this.store, attempt.id, selected, driver, project, scenario);
          await owner.addCleanup('network',()=>traffic!.close(),attempt.id);
          await traffic.start();
        } else collector.warn(`${selected.platform} network capture is unsupported; network checks cannot pass`);
      }
      if (spec.captureVideo) {
        try {
          await owner.addCleanup('recording',async()=>{
            if(!stopCapture)throw new Error('Recording startup outcome is unknown');
            const paths=await stopCapture!();collector.addArtifacts(paths);
            video=paths.some(file=>/\.(mp4|webm|mov)$/.test(file))?'complete':'partial';
            if(video==='partial')collector.warn('Recording produced no video artifact');
          },attempt.id);
          stopCapture = await driver.startCapture(this.store, attempt.id);
        }
        catch (error) {
          video = 'unsupported';
          collector.warn(`Video capture unavailable: ${error instanceof Error ? error.message : String(error)}`);
        }
      }
      const executor = new CaseExecutor(driver, collector, this.verdictEngine, spec, traffic,name=>this.secretResolver(name,project),project,this.profile,this.model,this.executeCode,this.signal);
      const deadline = Date.now() + spec.timeoutMs;
      for (const [index, testCase] of cases.entries()) {
        if (this.signal.aborted||Date.now() >= deadline) {
          attempt.results.push({caseId: testCase.id, scenarioId: scenario?.id ?? null, status: 'blocked', verdict: 'blocked', checks: [], error: this.signal.aborted?'Run cancelled':'Run timeout reached'});
          continue;
        }
        const unmet=testCase.dependsOn.filter(dependency=>attempt.results.find(result=>result.caseId===dependency)?.verdict!=='passed');
        if(unmet.length){attempt.results.push({caseId:testCase.id,scenarioId:scenario?.id??null,status:'blocked',verdict:'blocked',checks:[],error:`Dependencies did not pass: ${unmet.join(', ')}`});continue;}
        const result = await executor.execute(testCase, scenario, deadline);
        attempt.results.push(result);
        if (result.outcome === 'action_unknown'||testCase.mode==='code'&&result.codeCleanup!=='complete') {
          const reason=result.outcome==='action_unknown'?'A previous device action has an unknown outcome':'Previous test code cleanup did not complete';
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
      if(traffic)try{network=await traffic.snapshot();}catch(error){
        attempt.error=collector.secrets.text(`Final network evidence unavailable: ${error instanceof Error?error.message:String(error)}`);collector.warn(attempt.error);
        if(attempt.verdict==='passed')attempt.verdict='inconclusive';
      }
      if(owner)try{await owner.close();}catch(error){
        cleanupErrors.push(error);this.onCleanupFailure?.(attempt.id,owner);
        if(spec.captureVideo)video='partial';
      }
    }

    for(const testCase of cases)if(!attempt.results.some(result=>result.caseId===testCase.id))attempt.results.push({caseId:testCase.id,scenarioId:scenario?.id??null,status:'blocked',verdict:'inconclusive',checks:[],error:attempt.error??'Test was not executed'});
    attempt.endedAt = new Date().toISOString();
    attempt.cleanup = cleanupErrors.length
      ? {status: 'failed', reason: collector.secrets.text(cleanupErrors.map(error => error instanceof Error ? error.message : String(error)).join('; ')), updatedAt: attempt.endedAt}
      : {status: 'complete', updatedAt: attempt.endedAt};
    if (cleanupErrors.length && attempt.verdict === 'passed') attempt.verdict = 'inconclusive';
    if (cleanupErrors.length) attempt.status = 'blocked';
    const evidence = collector.bundle(network, video, spec.captureNetwork, networkSupported);
    attempt.evidenceBundleId = evidence.id;
    await this.store.put('evidence-bundles', evidence.id, evidence, true);
    await this.store.put('run-attempts', attempt.id, RunAttemptSchema.parse(attempt));
    await this.store.event(attempt.id, 'attempt_finished', {status: attempt.status, verdict: attempt.verdict, evidenceBundleId: evidence.id, cleanup: attempt.cleanup});
    const report = this.reportBuilder.build(attempt, evidence, baseline);
    await this.store.put('test-reports', report.id, report, true);
    return report;
  }
}
