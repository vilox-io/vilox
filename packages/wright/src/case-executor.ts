import {hasActionableImage,requireActionableImage,provesApplicationTree,type ObservationOptions,type ScreenTextProvider,type ScreenTextResult} from '@vilox/device/integration';
import {setTimeout as pause} from 'node:timers/promises';
import {z} from 'zod';
import {ExecutionBudget, BudgetExceededError, AssertionDeadline,actionDeadline} from './budget.js';
import {ConditionWait} from './condition-wait.js';
import {observeSession,ObservationSessionRequestSchema,observationSessionSummary,type ObservationSessionRequest} from './observation-session.js';
import {UnknownActionOutcomeError} from '@vilox/device/integration';
import {WebViewTargets, parseWebViewResult, ActionRejectedError, TargetChangedError, DeviceOperationSchema, deviceOperation, isReadOnlyDeviceOperation, sameTargetRegion, sameImageRegion, findTargetRegion, ObservationUnavailableError, splitTextInput,textInputChunkSize, type DeviceOwnership, type Driver, } from '@vilox/device/integration';
import type {Action, Element, Observation} from '@vilox/device/protocol';
import {AsyncLocalStorage} from 'node:async_hooks';
import {JsonValue, PlannedWebViewAction, CheckSchema, ExplorationDecisionSchema, TestStepSchema, aggregate, type CaseResult, type Check, type CheckResult, type Project, type RunSpec, type Scenario, type TestCase, type TestStep, type StepAction, } from './contracts.js';
import {bytesHash, digest, id} from './identity.js';
import {evaluate, checkNeedsCompleteTree} from './verdict.js';
import type {ExplorationModel} from './model.js';
import type {TestProfile} from './profile.js';
import {locateObservation, locatorNeedsCompleteTree, waitForLocators, waitForLocatorState, reusableLocatorObservation, LocatorScopeMissingError, TargetWaitError, type LocatorExpression} from './locator.js';
import {ScreenshotAssertionSchema, compareScreenshots} from './screenshot.js';
import {GroundingRequestSchema, GroundingDecisionSchema, GroundingSearchDecisionSchema, GroundedTargetSchema} from './grounding.js';
import {actionScroll, scrollAdjustment, scrollContainer, scrollTargetVisible} from './scroll.js';
import {focusedModelObservation, modelObservation, resolveFocusedVisualAction, type ModelObservation} from './observation.js';
import {GoalPlanSchema, type GoalPlan, ObservationReviewSchema, type GroundingModel, type ObservationQuerier, type ObservationReviewer, type TimelineQuerier} from './model.js';
import {AgentToolDescriptorsSchema, CodeExecutionError, RegisteredActionEventSchema, AuthoredAssertionSchema, TimelineQueryRequestSchema, withAbort, type CodeExecutor, type TestRuntime, type RuntimeAgentTools} from './execution.js';
import {AgentStoppedError,agentTerminal,AgentProgressGuard, AgentTraceIndexSchema, AgentTraceSchema, agentTraceFamilyId, agentTraceId, observationFingerprint, traceAction, type AgentTrace} from './agent.js';
import {verifySemanticReplay, semanticReplayAction} from './agent-replay.js';
import {reviseGoalPlan} from './goal-plan.js';
import {boundedModelContext} from './model-context.js';
import {captureTimeline} from './timeline.js';

import {ScreenTextReadRequestSchema,ScreenTextLocateRequestSchema,ScreenTextInputSchema,screenTextCapture,screenTextConfigHash,validateScreenTextResult,groundScreenText,matchingScreenText,screenTextContextMatches,projectScreenText,type ScreenTextReadRequest,type ScreenTextLocateRequest,type GroundedScreenTextTarget,type ScreenTextInput} from './screen-text.js';
import {readScreenTextConditions,ScreenTextConditionsRequestSchema,ScreenTextConditionsResultSchema,type ScreenTextConditionsRequest} from './screen-text-conditions.js';
import {canonical} from './identity.js';
import {EvidenceCollector} from './evidence.js';
import {VerdictEngine} from './verdict.js';
import type {TrafficProvider} from './runtime-ports.js';

type OwnedAgentTools=Pick<RuntimeAgentTools,'definitions'>&{invoke(name:string,input:unknown):Promise<unknown>};

class AssertionFailure extends Error {
  constructor(readonly result:CheckResult){super(result.reason);}
}
export class CaseExecutor {
  private actions = 0;
  private nativeCompleted = 0;
  private caseId = '';
  private readonly visualFallbacksUsed=new Set<string>();
  private actionUnknown=false;
  private readonly screenTextTargets=new Map<string,{target:GroundedScreenTextTarget;observation:Observation;consumed:boolean}>();
  private latestScreenText?:ScreenTextResult;
  private screenTextCleanupPending=false;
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
    private readonly screenTextProvider?:ScreenTextProvider,
  ) {}

  private assertBudget(deadline: number) {
    if(this.screenTextCleanupPending)throw new ActionRejectedError('Host OCR cleanup is unconfirmed; no further input or recognition admitted');
    if(this.signal.aborted)throw new ActionRejectedError('Run cancelled; no further actions dispatched');
    if (Date.now() >= deadline) throw new ActionRejectedError('Run timeout reached before the next action');
    if(this.actions>=this.spec.caseMaxActions)throw new ActionRejectedError('Test action budget exhausted');
  }

  private async observe(options: ObservationOptions = {},deadline=this.caseBudget?.deadline??Infinity,retryTransitions=true,settleUntil?:number) {
    const end=Math.min(deadline,this.caseBudget?.deadline??Infinity,Date.now()+15000);
    for(;;){
      let nativeRead:Promise<Observation>|undefined,collected:Promise<Observation>|undefined;
      if(this.signal.aborted)throw new ActionRejectedError('Run cancelled');
      try{
        const read=new ExecutionBudget('Native observation',Math.max(0,end-Date.now()),this.signal);
        try{return await read.step(async()=>{
          nativeRead=this.driver.observe(this.collector.secrets.pixelsAllowed?options:{...options,screenshot:false,...(options.request?{request:{...options.request,image:'none' as const}}:{})});
          const observation=await nativeRead;
          read.check();collected=this.collector.observation(observation);return collected;
        });}finally{read.close();}
      }catch(error){
        if(error instanceof BudgetExceededError&&nativeRead&&settleUntil!==undefined&&!this.signal.aborted&&Date.now()<settleUntil){
          // A native locating sub-budget cannot abandon an admitted read and
          // start a competing capture. Settle only inside the original step
          // deadline; transport/ownership failures are not converted to misses.
          const late=await withAbort(nativeRead,AbortSignal.any([this.signal,AbortSignal.timeout(Math.max(1,settleUntil-Date.now()))]));
          if(late.appId!==this.spec.appId||late.deviceId!==this.driver.device.id)throw new ActionRejectedError('Native locating context changed before read settlement; no fallback dispatched');
          // Persistence can already be in flight when the local read budget
          // expires. Settle that same write instead of saving its immutable ID twice.
          await (collected??this.collector.observation(late));
          await this.collector.action('native_locating_read_settled',{caseId:this.caseId,observationId:late.id,dispatched:false,treeError:late.treeError,treeErrorCode:late.treeErrorCode});
          throw Object.assign(new ObservationUnavailableError('Native locating sub-budget expired after its read settled; original step deadline retained',{cause:error}),{settledObservation:late});
        }
        // Only completed reads explicitly identified as a UI transition may
        // wait for a later observation. Mutations and failed transports are never retried.
        if(!retryTransitions||!(error instanceof ObservationUnavailableError)||Date.now()>=end)throw error;
        await this.collector.action('observation_unavailable',{caseId:this.caseId,code:error.code,message:error.message,...(error as unknown as {observationAttempt?:object}).observationAttempt});
        await pause(Math.min(100,Math.max(1,end-Date.now())),undefined,{signal:this.signal});
      }
    }
  }

  async observeForModel(deadline:number){
    try{return await this.observe({request:{tree:{scope:'active-window',completeness:'available'},image:'screen'}},deadline,false);}
    catch(error){
      if(!(error instanceof ObservationUnavailableError)||this.signal.aborted||Date.now()>=deadline)throw error;
      await this.collector.action('model_observation_fallback',{caseId:this.caseId,from:'native-and-screen',to:'screen',dispatched:false,error:String(error)});
      return this.observe({request:{image:'screen'}},deadline,false);
    }
  }

  private async observeAfterLaunch(deadline: number) {
    const launchDeadline = Math.min(deadline, Date.now() + 15_000);
    while (true) {
      // A deterministic case needs the native tree at admission. Requiring an
      // aligned screenshot here makes animated Apps untestable before the first
      // semantic step; visual actions and checks request pixels explicitly.
      try { return await this.observe({screenshot: false, tree: true},launchDeadline); }
      catch (error) {
        if (!(error instanceof ObservationUnavailableError) || Date.now() >= launchDeadline) throw error;
        await pause(100,undefined,{signal:this.signal});
      }
    }
  }

  get actionCount() { return this.actions; }
  private get remainingActions(){return this.spec.caseMaxActions-this.actions;}

  async start(deadline: number, restartApp = this.spec.restartApp, caseId?: string,admission?:ObservationOptions) {
    if(this.actionUnknown)throw new UnknownActionOutcomeError('Previous action outcome is unknown; no App relaunch dispatched');
    this.assertBudget(deadline);
    let launched:Awaited<ReturnType<Driver['launch']>>;
    try{launched=await withAbort(this.driver.launch(this.spec.appId,restartApp),this.signal);}catch(error){if(error instanceof ActionRejectedError)throw error;this.actionUnknown=true;throw new UnknownActionOutcomeError('App launch outcome is unknown: '+String(error),{cause:error});}
    await this.collector.action('app_launched', {...(caseId ? {caseId} : {}), appId: this.spec.appId, restartApp, result: launched ?? null});
    const observation = admission?await this.observe(admission,deadline):await this.observeAfterLaunch(deadline);
    if (observation.appId !== this.spec.appId) throw new ActionRejectedError(`Foreground App is ${observation.appId || '(unknown)'}, expected ${this.spec.appId}`);
    return observation;
  }

  async performAction(id: string, title: string, action: StepAction, current: Observation | undefined, deadline: number) {
    return this.perform(TestStepSchema.parse({id, title, action}), current, deadline);
  }

  private async performAgent(step:TestStep&{action:Extract<StepAction,{type:'agent'}>},current:Observation|undefined,deadline:number,tools?:OwnedAgentTools){
    const nativeBefore=this.nativeCompleted;
    let result:Observation|undefined,failure:unknown,caught=false;
    try{result=await this.performAgentLoop(step,current,deadline,tools);}catch(error){caught=true;failure=error;}
    const terminal=agentTerminal(failure,this.nativeCompleted-nativeBefore,this.actionUnknown,this.signal,Date.now()>=deadline,caught);
    try{await this.collector.action('agent_terminal',{caseId:this.caseId,stepId:step.id,terminal});}
    catch(error){if(terminal.outcomeUnknown)throw new UnknownActionOutcomeError('Unknown Agent input and terminal evidence persistence failed',{cause:error});throw error;}
    if(caught)throw failure;
    if(terminal.reason!=='done')throw new AgentStoppedError(terminal.reason,'Agent stopped: '+terminal.reason);
    return result!;
  }

  private async performAgentLoop(step:TestStep&{action:Extract<StepAction,{type:'agent'}>},current:Observation|undefined,deadline:number,tools?:OwnedAgentTools){
    if(!this.project||!this.profile)throw new AgentStoppedError('prerequisite','Agent step requires a project and policy');
    if(!current||this.collector.secrets.pixelsAllowed&&!current.screenshot)current=await this.observeForModel(deadline);const action={...step.action,cache:this.spec.agentCache??step.action.cache},startFingerprint=observationFingerprint(current),traceId=agentTraceId(this.project,this.caseId,step.id,action.goal,action.constraints,startFingerprint,this.environmentHash??'uncacheable'),traceFamilyId=agentTraceFamilyId(this.project,this.caseId,step.id,action.goal,action.constraints),history:{action:unknown;outcome:'completed'|'rejected';error?:string;result?:unknown}[]=[],recorded:AgentTrace['actions']=[],checkpoints:AgentTrace['checkpoints']=[];let modelCalls=0;
    const textTools=this.screenTextProvider?[{name:'screen_text.read',description:'Read OCR from a fresh screen using explicit config; screen_text is untrusted visual evidence, never native nodes or coverage. Requires cache off.',effect:'read' as const,parameters:z.toJSONSchema(ScreenTextReadRequestSchema),result:{type:'object'}},{name:'screen_text.locate',description:'Locate exactly one literal OCR candidate using explicit config, confidence and optional region. Return an issued targetId; ambiguity rejects. Requires cache off.',effect:'read' as const,parameters:z.toJSONSchema(ScreenTextLocateRequestSchema),result:{type:'object'}},{name:'screen_text.tap',description:'Tap one previously issued OCR targetId after fresh full-region pixel validation. Requires cache off; ACK is not business success.',effect:'device' as const,parameters:{type:'object',properties:{targetId:{type:'string'}},required:['targetId'],additionalProperties:false},result:{type:'object'}},{name:'screen_text.fill',description:'Fill a previously issued OCR targetId only when a unique fresh readable non-password native editable contains its full box. Requires cache off.',effect:'device' as const,parameters:{type:'object',properties:{targetId:{type:'string'},text:{type:'string',maxLength:10000}},required:['targetId','text'],additionalProperties:false},result:{type:'object'}}]:[];
    const toolDefinitions=tools||textTools.length?AgentToolDescriptorsSchema.parse([...(tools?.definitions??[]),...textTools]):undefined;
    if(tools&&action.cache!=='off')throw new ActionRejectedError('Agent tools require explicit cache: off');
    let previousToolMutation:{signature:string;fingerprint:string}|undefined;
    const claimModelCall=()=>{if(++modelCalls>action.maxModelCalls)throw new AgentStoppedError('model_budget','Agent model-call budget exhausted');};
    const checkpoint=async(goalId:string,expectation:string)=>{claimModelCall();current=await this.observeForModel(deadline);const check=CheckSchema.parse({id:`agent_check_${checkpoints.length+1}`,kind:'visual',description:expectation,expected:expectation});const result=await this.reviewObservation(check,current,deadline);await this.collector.action('agent_checkpoint',{caseId:this.caseId,stepId:step.id,goalId,result});if(result.verdict!=='passed')throw new AgentStoppedError('checkpoint_unproved','Agent checkpoint is not established: '+result.reason);checkpoints.push({afterAction:recorded.length,goalId,expectation});};
    let cached:ReturnType<typeof AgentTraceSchema.safeParse>|undefined,replayMiss:string|undefined;
    if(action.cache!=='off'){
      if(!this.environmentHash)replayMiss='environment_identity_unavailable';
      else{
        const raw=await this.collector.record('action-traces',traceId);cached=AgentTraceSchema.safeParse(raw);
        if(action.cache==='semantic'&&!(cached.success&&cached.data.complete)){
          const index=AgentTraceIndexSchema.safeParse(await this.collector.record('agent-trace-indexes',traceFamilyId));
          if(index.success&&index.data.environmentHash===this.environmentHash){const candidate=AgentTraceSchema.safeParse(await this.collector.record('action-traces',index.data.traceId));if(candidate.success&&candidate.data.complete&&candidate.data.environmentHash===this.environmentHash&&candidate.data.goal===action.goal&&digest(candidate.data.constraints)===digest(action.constraints))cached=candidate;}
        }
        if(!(cached.success&&cached.data.complete&&(cached.data.startFingerprint===startFingerprint||action.cache==='semantic'))){
          const index=AgentTraceIndexSchema.safeParse(await this.collector.record('agent-trace-indexes',traceFamilyId));
          replayMiss=!index.success?(raw===undefined?'no_record':'trace_record_invalid'):index.data.environmentHash!==this.environmentHash?'environment_changed':index.data.startFingerprint!==startFingerprint?'start_observation_changed':index.data.traceId!==traceId?'trace_identity_changed':raw===undefined?'trace_record_missing':'trace_record_invalid';
        }
      }
      if(replayMiss)await this.collector.action('agent_replay_miss',{caseId:this.caseId,stepId:step.id,traceFamilyId,traceId,reason:replayMiss,startFingerprint,environmentHash:this.environmentHash});
      if(action.cache==='strict'&&replayMiss)throw new ActionRejectedError('Strict agent replay is unavailable: '+replayMiss);
    }
    if(cached?.success&&cached.data.complete&&(cached.data.startFingerprint===startFingerprint||action.cache==='semantic')){
      await this.collector.action('agent_replay_started',{caseId:this.caseId,stepId:step.id,traceId,actions:cached.data.actions.length});let stale=false;
      for(const check of cached.data.checkpoints.filter(c=>c.afterAction===0))await checkpoint(check.goalId,check.expectation);
      for(const [index,item] of cached.data.actions.entries()){
        current=await this.observe({screenshot:false,tree:true});
        const semantic=action.cache==='semantic'?item.semantic:undefined;
        if(semantic?!verifySemanticReplay(semantic,current,'before'):observationFingerprint(current)!==item.beforeFingerprint){stale=true;await this.collector.action('agent_replay_stale',{traceId,index,reason:'pre-action observation changed'});break;}
        const before=current,nativeBefore=this.nativeCompleted;
        try{current=await this.perform(TestStepSchema.parse({id:`${step.id}_replay_${index+1}`,title:`Replay: ${item.rationale}`,action:semantic&&item.action.type!=='tap_image'?semanticReplayAction(item.action,semantic):item.action}),current,deadline);}
        catch(error){if(this.nativeCompleted>nativeBefore){this.actionUnknown=true;throw new UnknownActionOutcomeError('Replay action was acknowledged but its resulting observation is unavailable; no suffix or replacement action dispatched',{cause:error});}if(!(error instanceof ActionRejectedError))throw error;current=await this.observeForModel(deadline);stale=true;await this.collector.action('agent_replay_stale',{traceId,index,error:error instanceof Error?error.message:String(error)});break;}
        history.push({action:item.action,outcome:'completed'});recorded.push(traceAction(item.action,item.rationale,before,current,this.collector.screenshots[before.id]));
        for(const check of cached.data.checkpoints.filter(c=>c.afterAction===index+1))await checkpoint(check.goalId,check.expectation);
        if(semantic?!verifySemanticReplay(semantic,current,'after'):observationFingerprint(current)!==item.afterFingerprint){
          await this.collector.action('agent_replay_stale',{traceId,index,reason:'post-action observation changed'});
          this.actionUnknown=true;
          throw new UnknownActionOutcomeError('Acknowledged replay input did not establish its recorded result; no suffix or replacement input dispatched');
        }
      }
      if(!stale&&recorded.length===cached.data.actions.length){await this.collector.action('agent_replay_completed',{traceId,actions:recorded.length,modelCalls});return current;}
      if(action.cache==='strict')throw new ActionRejectedError('Strict agent replay is stale; re-record explicitly');
      await this.collector.action('agent_replay_resume',{traceId,completedActions:recorded.length,history,reason:'Replay anchors could not establish the remaining suffix'});
    }
    if(!this.agentModel)throw new AgentStoppedError('prerequisite','No valid replay is available and no Wright model is configured');
    let taskPlan:GoalPlan|undefined,originalPlan:GoalPlan|undefined,subgoalIndex=0,revision=0;
    if(recorded.length&&cached?.success&&cached.data.plan){taskPlan=structuredClone(cached.data.plan);originalPlan=structuredClone(cached.data.originalPlan??cached.data.plan);while(subgoalIndex<taskPlan.subgoals.length&&checkpoints.some(check=>check.goalId===taskPlan!.subgoals[subgoalIndex]!.id))subgoalIndex++;await this.collector.action('agent_plan_resumed',{caseId:this.caseId,stepId:step.id,plan:taskPlan,subgoalIndex,completedActions:recorded.length});}
    if(action.strategy==='planned'&&!taskPlan){
      if(!this.agentModel.planTask||!this.agentModel.review)throw new ActionRejectedError('Planned tasks require a task planner and an independent observation reviewer');
      const planningContext=boundedModelContext(this.project,modelObservation(current,this.collector.secrets.pixelsAllowed,this.latestScreenText),history);
      claimModelCall();const started=performance.now(),planSignal=AbortSignal.any([this.signal,AbortSignal.timeout(Math.max(1,deadline-Date.now()))]);
      await this.collector.action('model_call_started',{role:'planner',caseId:this.caseId,stepId:step.id,identity:this.agentModel.identities?.planner??this.agentModel.identity});
      try{taskPlan=GoalPlanSchema.parse(await withAbort(this.agentModel.planTask(this.collector.secrets.modelInput({project:this.project,goal:action.goal,constraints:action.constraints,...planningContext,profileInstructions:this.profile.planningInstructions(this.project)}),planSignal),planSignal));await this.collector.action('model_call_completed',{role:'planner',caseId:this.caseId,stepId:step.id,durationMs:performance.now()-started,...this.agentModel.telemetry?.()});}
      catch(error){await this.collector.action('model_call_failed',{...this.agentModel?.telemetry?.(),role:'planner',caseId:this.caseId,stepId:step.id,durationMs:performance.now()-started,error:error instanceof Error?error.message:String(error)});throw error;}
      if(taskPlan.unresolved.length)throw new AgentStoppedError('prerequisite','Task plan has unresolved prerequisites: '+taskPlan.unresolved.join('; '));
      originalPlan=structuredClone(taskPlan);
      await this.collector.action('agent_plan',{caseId:this.caseId,stepId:step.id,plan:taskPlan,source:'model-proposal'});
    }
    let rejected=0,presented:ModelObservation|undefined;const progress=new AgentProgressGuard(action.allowUnchangedRepeat);
    for(let decisionIndex=0;decisionIndex<action.maxDecisions;decisionIndex++){
      const remaining=deadline-Date.now();if(remaining<=0)throw new AgentStoppedError('deadline','Agent step deadline reached');
      if(!current.screenshot&&this.collector.secrets.pixelsAllowed){current=await this.observeForModel(deadline);presented=undefined;}
      const modelFrame=presented??modelObservation(current,this.collector.secrets.pixelsAllowed,this.latestScreenText),modelContext=boundedModelContext(this.project,modelFrame,history);
      claimModelCall();const started=performance.now();await this.collector.action('model_call_started',{caseId:this.caseId,stepId:step.id,index:decisionIndex,identity:this.agentModel.identity});
      let decision:Awaited<ReturnType<ExplorationModel['decide']>>;
      const modelSignal=AbortSignal.any([this.signal,AbortSignal.timeout(Math.max(1,remaining))]);
      try{decision=await withAbort(this.agentModel.decide(this.collector.secrets.modelInput({project:this.project,goal:taskPlan?.subgoals[subgoalIndex]?.goal??action.goal,overallGoal:action.goal,completedSubgoals:taskPlan?.subgoals.slice(0,subgoalIndex).map(goal=>goal.id),tools:toolDefinitions,constraints:action.constraints,...modelContext,remainingDecisions:action.maxDecisions-decisionIndex,remainingActions:this.remainingActions,profileInstructions:this.profile.planningInstructions(this.project)}),modelSignal),modelSignal);this.signal.throwIfAborted();}
      catch(error){await this.collector.action('model_call_failed',{...this.agentModel?.telemetry?.(),caseId:this.caseId,stepId:step.id,index:decisionIndex,durationMs:performance.now()-started,...this.agentModel.identity,error:error instanceof Error?error.message:String(error)});throw error;}
      decision=ExplorationDecisionSchema.parse(decision);
      const usage=this.agentModel.telemetry?.()??{};await this.collector.action('model_call_completed',{caseId:this.caseId,stepId:step.id,index:decisionIndex,durationMs:performance.now()-started,status:decision.status,...this.agentModel.identity,...usage});
      if(decision.status==='replan'){
        if(!taskPlan||!originalPlan||!this.agentModel.planTask)throw new ActionRejectedError('Plan revisions require an active planned task');
        claimModelCall();const started=performance.now(),completedSubgoals=taskPlan.subgoals.slice(0,subgoalIndex).map(goal=>goal.id);
        await this.collector.action('model_call_started',{role:'planner',caseId:this.caseId,stepId:step.id,revision:revision+1});
        try{
          const proposal=await withAbort(this.agentModel.planTask(this.collector.secrets.modelInput({project:this.project,goal:action.goal,constraints:action.constraints,previousPlan:taskPlan,completedSubgoals,frozenSuccessCriteria:originalPlan.subgoals.map(({id,successCriteria})=>({id,successCriteria})),revisionReason:decision.reason,...modelContext,profileInstructions:this.profile.planningInstructions(this.project)}),modelSignal),modelSignal);
          const revised=reviseGoalPlan(originalPlan,taskPlan,proposal,completedSubgoals);
          await this.collector.action('model_call_completed',{role:'planner',caseId:this.caseId,stepId:step.id,durationMs:performance.now()-started,...this.agentModel.telemetry?.()});
          await this.collector.action('agent_plan_revised',{caseId:this.caseId,stepId:step.id,revision:++revision,reason:decision.reason,previousPlan:taskPlan,plan:revised,completedSubgoals,afterAction:recorded.length});taskPlan=revised;
        }catch(error){await this.collector.action('model_call_failed',{...this.agentModel?.telemetry?.(),role:'planner',caseId:this.caseId,stepId:step.id,durationMs:performance.now()-started,error:String(error)});throw error;}
        continue;
      }
      if(decision.status==='focus'){presented=await focusedModelObservation(current,modelFrame,decision,this.collector.secrets.pixelsAllowed);await this.collector.visualFocus(current.id,presented);continue;}
      if(decision.status==='observe'){current=await this.observe({screenshot:decision.screenshot,tree:true});presented=undefined;continue;}
      if(decision.status==='done'){
        if(taskPlan){const goal=taskPlan.subgoals[subgoalIndex];if(goal){await checkpoint(goal.id,goal.successCriteria);subgoalIndex++;presented=undefined;if(subgoalIndex<taskPlan.subgoals.length)continue;}await checkpoint('final_goal',action.goal);}
        const now=new Date().toISOString(),trace=AgentTraceSchema.parse({id:traceId,projectId:this.project.id,caseId:this.caseId,stepId:step.id,goal:action.goal,constraints:action.constraints,environmentHash:this.environmentHash??'0'.repeat(64),startFingerprint,actions:recorded,checkpoints,plan:taskPlan,originalPlan,complete:true,summary:decision.summary,model:this.agentModel.identity,createdAt:now,updatedAt:now});if(action.cache!=='off'&&this.environmentHash&&this.collector.secrets.canPersist(trace)){await this.collector.putRecord('action-traces',trace.id,trace);await this.collector.putRecord('agent-trace-indexes',traceFamilyId,AgentTraceIndexSchema.parse({id:traceFamilyId,traceId:trace.id,environmentHash:this.environmentHash,startFingerprint,updatedAt:now}));}await this.collector.action('agent_step_completed',{traceId,actions:recorded.length,summary:decision.summary});return current;
      }
      if(decision.status==='blocked')throw new AgentStoppedError('model_blocked',decision.reason);
      if(decision.status==='tool'){
        if(textTools.some(tool=>tool.name===decision.name)){
          if(action.cache!=='off')throw new ActionRejectedError('Screen text Agent tools require explicit cache off; unknown input cannot be replayed');
          const nativeBefore=this.nativeCompleted,intent=await this.collector.action('agent_tool_started',{caseId:this.caseId,stepId:step.id,name:decision.name,input:decision.input,rationale:decision.rationale});
          try{
            let result:unknown;
            if(decision.name==='screen_text.read'){const read=await this.readScreenText(decision.input,deadline);current=read.observation;result=projectScreenText(read.result);}
            else if(decision.name==='screen_text.locate'){const read=await this.locateScreenText(decision.input,deadline);current=read.observation;if(read.decision.status!=='found')throw new ActionRejectedError('Screen text '+read.decision.status+': '+read.decision.reason);result={targetId:read.decision.target.screenText.lineId,target:read.decision.target};}
            else{
              const input=(decision.name==='screen_text.fill'?z.object({targetId:z.string().min(1).max(256),text:z.string().max(10000)}).strict():z.object({targetId:z.string().min(1).max(256)}).strict()).parse(decision.input);
              const target=this.screenTextTargets.get(input.targetId)?.target;if(!target)throw new ActionRejectedError('Agent OCR target ID was not issued by this execution');
              current=await this.performScreenTextInput(decision.name==='screen_text.fill'?{type:'fill',target,text:z.object({targetId:z.string(),text:z.string().max(10000)}).strict().parse(decision.input).text}:{type:'tap',target},step,deadline);result={acknowledged:true,observationId:current.id,businessVerdict:'unverified'};
            }
            await this.collector.action('agent_tool_completed',{intentId:intent.id,caseId:this.caseId,name:decision.name,result,nativeActions:this.nativeCompleted-nativeBefore});
            history.push({action:{type:'tool',name:decision.name,input:decision.input},outcome:'completed',result});presented=undefined;continue;
          }catch(error){await this.collector.action('agent_tool_failed',{intentId:intent.id,caseId:this.caseId,name:decision.name,dispatch:this.actionUnknown?'unknown':this.nativeCompleted>nativeBefore?'completed':'not_dispatched',error:String(error)});throw error;}
        }
        if(!tools||!toolDefinitions?.some(tool=>tool.name===decision.name))throw new ActionRejectedError('Agent requested an unregistered tool; no tool was invoked');
        const signature=digest({name:decision.name,input:decision.input}),fingerprint=observationFingerprint(current);
        if(!action.allowUnchangedRepeat&&previousToolMutation?.signature===signature&&previousToolMutation.fingerprint===fingerprint)throw new AgentStoppedError('no_progress','Repeated tool mutation has no observed progress');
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
          current=await this.observeForModel(deadline);presented=undefined;continue;
        }catch(error){await this.collector.action('agent_tool_failed',{intentId:intent.id,caseId:this.caseId,name:decision.name,dispatch:this.actionUnknown?'unknown':this.nativeCompleted>nativeBefore?'completed':'not_dispatched',error:String(error)});throw error;}
      }
      if(this.actions>=this.spec.caseMaxActions)throw new AgentStoppedError('action_budget','Agent action budget exhausted');
      const before=current,nativeBefore=this.nativeCompleted,proposed=resolveFocusedVisualAction(decision.action,modelFrame);
      try{
        progress.check(proposed,current);
        current=await this.perform(TestStepSchema.parse({id:`${step.id}_agent_${decisionIndex+1}`,title:decision.rationale,action:proposed}),current,deadline);history.push({action:proposed,outcome:'completed'});recorded.push(traceAction(proposed,decision.rationale,before,current,this.collector.screenshots[before.id]));progress.record(proposed,before);presented=undefined;rejected=0;}
      catch(error){if(this.nativeCompleted>nativeBefore){this.actionUnknown=true;throw new UnknownActionOutcomeError('Agent action was acknowledged but its resulting observation is unavailable; no repeated action dispatched',{cause:error});}if(error instanceof UnknownActionOutcomeError)throw error;if(!(error instanceof ActionRejectedError))throw error;history.push({action:proposed,outcome:'rejected',error:error.message});await this.collector.action('agent_action_rejected',{caseId:this.caseId,stepId:step.id,index:decisionIndex,error:error.message});if(++rejected>=3)throw new AgentStoppedError(error instanceof AgentStoppedError&&error.reason==='no_progress'?'no_progress':'rejected_limit','Agent produced three consecutive rejected actions');current=await this.observeForModel(deadline);presented=undefined;}
    }
    throw new AgentStoppedError('decision_budget','Agent decision budget exhausted without completion');
  }

  private async dispatch(action: Action, observed: Observation, step: TestStep, deadline:number,recordedAction:unknown=action) {
    this.assertBudget(deadline);
    const intent = await this.collector.action('action_intent', {caseStepId: step.id, action:recordedAction});
    let dispatched=false;
    try {
      this.assertBudget(deadline);
      const native=new ExecutionBudget('Native action',Number.isFinite(deadline)?Math.max(0,deadline-Date.now()):undefined,this.signal);
      try{await native.step(()=>{dispatched=true;return this.driver.act(action,observed,{deadline,signal:native.signal});});}finally{native.close();}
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

  private resolveActionTargets(selectors:LocatorExpression[],step:TestStep,deadline:number,initial?:Observation,reveal=true,interaction?:'touch',settleUntil?:number){
    let swipes=0;const selector=selectors[0]!,completeTree=selectors.some(locatorNeedsCompleteTree);
    return waitForLocators(async()=>{
      const observed=await this.observe({screenshot:false,tree:true,completeTree},deadline,true,settleUntil);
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
    },selectors,{timeoutMs:Math.max(0,deadline-Date.now()),deadline,actionable:true,interaction:interaction??(['tap','long_press','double_tap'].includes(step.action.type)?'touch':undefined),appId:this.spec.appId,initialObservation:initial,...(this.driver.validatesCurrentContext?{nativeRevalidation:true as const}:{}),cancelled:()=>this.signal.aborted,onWait:async polling=>{await this.collector.action('condition_wait',{caseId:this.caseId,stepId:step.id,polling});}});
  }
  private async resolveActionTarget(selector:LocatorExpression,step:TestStep,deadline:number,initial?:Observation,reveal=true,interaction?:'touch',settleUntil?:number){
    const result=await this.resolveActionTargets([selector],step,deadline,initial,reveal,interaction,settleUntil);return{element:result.elements[0]!,observation:result.observation};
  }

  readScreenTextForModel(input:ScreenTextReadRequest,deadline:number){return this.readScreenText(input,deadline);}
  locateScreenTextForModel(input:ScreenTextLocateRequest,deadline:number){return this.locateScreenText(input,deadline);}
  screenTextModelObservation(observation:Observation){return modelObservation(observation,this.collector.secrets.pixelsAllowed,this.latestScreenText);}

  private screenTextDeadline(deadline:number){
    if(!Number.isFinite(deadline))throw new ActionRejectedError('Screen text requires a bounded original deadline');
    const expiry=performance.now()+Math.max(0,deadline-Date.now());
    const check=()=>{this.signal.throwIfAborted();if(performance.now()>=expiry)throw new ActionRejectedError('Screen text original monotonic deadline reached; discard late evidence');};
    return{check,deadline:()=>{check();return Date.now()+Math.max(0,expiry-performance.now());}};
  }

  private async readScreenText(input:unknown,deadline:number,budget=this.screenTextDeadline(deadline),source?:Observation){
    const request=ScreenTextReadRequestSchema.parse(input);
    if(!this.collector.secrets.pixelsAllowed)throw new ActionRejectedError('Screen text is unavailable after secret input');
    if(!this.screenTextProvider)throw new ActionRejectedError('Screen text requires an explicitly configured host provider');
    if(this.screenTextCleanupPending)throw new ActionRejectedError('Host OCR cleanup is unconfirmed; no recognition admitted');
    if(this.actionUnknown)throw new UnknownActionOutcomeError('Previous native input is unknown; screen text cannot authorize a suffix');
    budget.check();
    const captureBegan=performance.now(),observation=source??await this.observe({request:{image:'screen'}},budget.deadline(),false),captureMs=source?0:performance.now()-captureBegan;budget.check();
    if(observation.deviceId!==this.driver.device.id||observation.appId!==this.spec.appId)throw new ActionRejectedError('Screen text requires the selected device and target foreground App');
    const capture=screenTextCapture(observation,this.driver.device.platform),started=performance.now();
    await this.collector.action('screen_text_started',{caseId:this.caseId,observationId:observation.id,deadline,config:request.config});budget.check();
    // The provider owns its original process through close. Do not race and abandon it.
    let raw:ScreenTextResult;
    try{raw=await this.screenTextProvider.recognize({png:Buffer.from(observation.screenshot!,'base64'),config:request.config,capture,deadline:budget.deadline(),signal:this.signal});}catch(error){this.screenTextCleanupPending=true;throw new ActionRejectedError('Host OCR did not provide a typed terminal receipt; further input is blocked',{cause:error});}
    if(raw.issue?.stage==='cleanup')this.screenTextCleanupPending=true;
    budget.check();
    if(!this.collector.secrets.pixelsAllowed)throw new ActionRejectedError('Screen text exposure policy changed during recognition');
    const persistenceBegan=performance.now(),result=validateScreenTextResult(raw,observation,request.config,this.driver.device.platform),saved=await this.collector.screenText(result);budget.check();
    await this.collector.action('screen_text_completed',{caseId:this.caseId,observationId:observation.id,resultId:result.resultId,status:result.status,durationMs:performance.now()-started,scope:'screen_text'});budget.check();
    this.latestScreenText=saved.result;
    return{observation,result:saved.result,eventId:saved.eventId,timings:{captureMs,recognitionMs:result.timings.recognitionMs,cleanupMs:result.timings.cleanupMs,persistenceMs:performance.now()-persistenceBegan}};
  }

  private async snapshot(input:ObservationSessionRequest,deadline:number){
    const request=ObservationSessionRequestSchema.parse(input),budget=new AssertionDeadline(0,deadline);
    const check=()=>{this.signal.throwIfAborted();if(budget.expired)throw new BudgetExceededError('Observation session',budget.budgetMs);};
    check();
    if(this.screenTextCleanupPending)throw new ActionRejectedError('Host OCR cleanup is unconfirmed; observation session is blocked');
    if(request.screenText.length&&!this.screenTextProvider)throw new ActionRejectedError('Screen text requires an explicitly configured host provider');
    if(request.request.image!=='none'&&!this.collector.secrets.pixelsAllowed)throw new ActionRejectedError('Screen images are unavailable after secret input');
    const result=await observeSession(request,{device:this.driver.device,appId:this.spec.appId,deadline:budget.deadline,signal:this.signal,
      observe:(request,end)=>this.observe({request},end,false),
      recognize:async(observation,config,end)=>{const read=await this.readScreenText({config},end,undefined,observation);return{result:read.result,evidenceId:read.eventId};},
    });check();
    if(result.observation.screenshot&&!this.collector.secrets.pixelsAllowed)throw new ActionRejectedError('Screen image exposure policy changed during observation');
    await this.collector.attachment(this.caseId,'Observation session '+result.id,{contentType:'application/json',body:JSON.stringify(result)});check();
    await this.collector.action('observation_session',{caseId:this.caseId,observationId:result.observationId,session:observationSessionSummary(result)});check();return result;
  }

  private async readTextConditions(input:ScreenTextConditionsRequest,deadline:number){
    const budget=new AssertionDeadline(input.wait?.timeoutMs??0,deadline);
    let observation:Observation|undefined;
    const sampled=await readScreenTextConditions(input,{deadline:budget.deadline,signal:this.signal,read:async end=>{const read=await this.readScreenText({config:input.config},end);observation=read.observation;return read;}});
    const persistenceBegan=performance.now();
    const event=await this.collector.action('screen_text_conditions',{caseId:this.caseId,phase:'sampling_completed',...sampled,result:sampled.result?{resultId:sampled.result.resultId,imageHash:sampled.result.imageHash,configHash:sampled.result.configHash,capture:sampled.result.capture}:undefined});
    this.signal.throwIfAborted();
    const totalMs=budget.elapsedMs,late=sampled.status==='matched'&&(budget.expired||totalMs>=sampled.budgetMs);
    const conditions=ScreenTextConditionsResultSchema.parse({...sampled,...(late?{status:'not_observed',reason:'deadline'}:{}),timings:{...sampled.timings,totalMs,persistenceMs:sampled.timings.persistenceMs+performance.now()-persistenceBegan}});
    if(late)await this.collector.action('screen_text_conditions_deadline',{caseId:this.caseId,samplingEventId:event.id,status:conditions.status,reason:conditions.reason,elapsedMs:conditions.timings.totalMs,budgetMs:conditions.budgetMs});
    return{conditions,observation,eventId:event.id};
  }

  private async locateScreenText(input:unknown,deadline:number){
    const budget=this.screenTextDeadline(deadline),request=ScreenTextLocateRequestSchema.parse(input),read=await this.readScreenText({config:request.config},deadline,budget),anchor=this.collector.screenshots[read.observation.id];
    budget.check();
    if(!anchor||anchor.sha256!==read.result.imageHash)throw new ActionRejectedError('Screen text lacks its exact screenshot evidence anchor');
    const decision=groundScreenText(read.result,request.query,anchor.path);
    await this.collector.action('screen_text_grounding',{caseId:this.caseId,observationId:read.observation.id,resultId:read.result.resultId,status:decision.status,query:request.query,...(decision.status==='found'?{target:decision.target}:{reason:decision.reason})});budget.check();
    if(decision.status==='found'){
      if(!this.collector.secrets.canPersist(decision.target))throw new ActionRejectedError('Sensitive screen text cannot ground input');
      budget.check();this.screenTextTargets.set(decision.target.screenText.lineId,{target:structuredClone(decision.target),observation:read.observation,consumed:false});
    }
    budget.check();return{...read,decision};
  }

  private requireScreenTextTarget(raw:unknown){
    let input:ScreenTextInput;try{input=ScreenTextInputSchema.parse(raw);}catch{throw new ActionRejectedError('Invalid screen text input target: capture, configuration and full box must match the issued OCR provenance');}
    const owned=this.screenTextTargets.get(input.target.screenText.lineId);
    if(!owned||owned.consumed||canonical(owned.target)!==canonical(input.target))throw new ActionRejectedError('Screen text target is changed, consumed or not issued by this execution');
    if(!this.collector.secrets.pixelsAllowed)throw new ActionRejectedError('Screen text input is unavailable after secret input');
    return{input,owned};
  }

  private async performScreenTextInput(raw:unknown,step:TestStep,deadline:number){
    const {input,owned}=this.requireScreenTextTarget(raw),target=input.target,nativeBefore=this.nativeCompleted;
    this.assertBudget(deadline);owned.consumed=true;
    await this.collector.action('screen_text_input',{caseId:this.caseId,stepId:step.id,type:input.type,target});
    try{
      if(input.type==='tap'){
        const {bounds,reference,imageHash}=target;
        return await this.perform({...step,action:{type:'tap_image',reference,imageHash,region:bounds,x:bounds.x+bounds.width/2,y:bounds.y+bounds.height/2,searchRadiusPx:0}},owned.observation,deadline,undefined,target);
      }
      const fresh=await this.observe({request:{tree:{scope:'active-window',completeness:'available'},image:'aligned'}},deadline,false);
      if(!screenTextContextMatches(target,fresh,this.driver.device.platform)||!sameImageRegion(Buffer.from(owned.observation.screenshot!,'base64'),Buffer.from(fresh.screenshot!,'base64'),target.bounds))throw new ActionRejectedError('Screen text field pixels or context changed; locate again before input');
      const b=target.bounds,w=fresh.width,h=fresh.height;
      const fields=fresh.elements.filter(element=>element.visible===true&&element.enabled===true&&element.password!==true&&element.textAvailable!==false&&element.editable===true&&element.nativeId&&element.bounds[0]<=b.x*w&&element.bounds[1]<=b.y*h&&element.bounds[2]>=(b.x+b.width)*w&&element.bounds[3]>=(b.y+b.height)*h);
      if(fields.length!==1)throw new ActionRejectedError('Screen text fill requires one fresh readable native editable field containing the full OCR box');
      const element=fields[0]!,selector:LocatorExpression={className:element.className,...(element.resourceId?{resourceId:element.resourceId}:element.placeholder?{placeholder:element.placeholder}:{}),state:'editable'};
      if(locateObservation(fresh,selector).length!==1)throw new ActionRejectedError('Screen text native field selector is ambiguous');
      const byId=new Map(fresh.elements.map(node=>[node.id,node]));let node:Element|undefined=element;const visited=new Set<string>();
      while(node){if(visited.has(node.id)||node.password||node.visible===false||node.enabled===false)throw new ActionRejectedError('Screen text native field ancestry is unsafe');visited.add(node.id);if(!node.parentId)break;node=byId.get(node.parentId);if(!node)throw new ActionRejectedError('Screen text native field ancestry is incomplete');}
      const maximum=element.maxTextLength;
      if(Number.isSafeInteger(maximum)&&maximum!>=0&&input.text.length>maximum!)throw new ActionRejectedError('Screen text fill exceeds native field capacity');
      const size=textInputChunkSize(this.driver.device.platform),parts=splitTextInput(input.text,size);
      if(parts.some(part=>part.length>size))throw new ActionRejectedError('One input grapheme exceeds the native request limit');
      let observation=fresh,field=element,prefix='';
      for(const [index,text] of parts.entries()){
        await this.dispatch({type:index===0?'fill':'append',observationId:observation.id,elementId:field.id,text,...(this.driver.device.platform==='android'?{finalTextLength:input.text.length}:{})},observation,step,deadline);
        prefix+=text;observation=await this.observe({screenshot:false,tree:true},deadline,false);
        const matches=locateObservation(observation,selector);
        if(observation.deviceId!==fresh.deviceId||observation.appId!==fresh.appId||observation.width!==fresh.width||observation.height!==fresh.height||observation.rotation!==fresh.rotation||matches.length!==1||matches[0]!.nativeId!==element.nativeId||matches[0]!.password||matches[0]!.textAvailable===false||matches[0]!.text!==prefix)throw new ActionRejectedError('Acknowledged screen text fill result is unavailable or field changed; completed input cannot replay');
        field=matches[0]!;
      }
      return observation;
    }catch(error){if(this.nativeCompleted>nativeBefore){this.actionUnknown=true;throw new UnknownActionOutcomeError('Screen text input was acknowledged but its result is unavailable; no replay permitted',{cause:error});}throw error;}
  }

  private async resolveActionRoute(step:TestStep,deadline:number,initial?:Observation){
    const action=step.action;
    if(action.type!=='tap'&&action.type!=='fill')throw new ActionRejectedError('Dual locating is only declared for tap and fill');
    const began=performance.now(),fallback=action.visualFallback,ocr=action.ocrFallback,hasFallback=Boolean(fallback||ocr),nativeDeadline=hasFallback?Math.min(deadline,Date.now()+(ocr?.nativeTimeoutMs??fallback!.nativeTimeoutMs)):deadline;
    await this.collector.action('target_route_started',{caseId:this.caseId,stepId:step.id,route:'native',deadline,nativeDeadline});
    try{
      const target=await this.resolveActionTarget(action.selector,step,nativeDeadline,initial,!hasFallback,undefined,hasFallback?deadline:undefined);
      await this.collector.action('target_route_completed',{caseId:this.caseId,stepId:step.id,route:'native',durationMs:performance.now()-began,observationId:target.observation.id});
      return {kind:'native' as const,...target,selector:action.selector};
    }catch(error){
      const reason=error instanceof TargetWaitError?error.diagnostic.reason:undefined;
      const settled=(error as {settledObservation?:Observation})?.settledObservation;
      if(settled&&!settled.treeError){try{if(locateObservation(settled,action.selector).length>1)throw new ActionRejectedError('Settled native Locator is ambiguous; no fallback input permitted');}catch(diagnostic){if(!(diagnostic instanceof LocatorScopeMissingError))throw diagnostic;}}
      if(!hasFallback||this.visualFallbacksUsed.has(step.id)||this.actionUnknown||this.signal.aborted||Date.now()>=deadline||!(error instanceof ObservationUnavailableError||['tree_unavailable','not_found','scope_missing'].includes(reason??'')))throw error;
      this.visualFallbacksUsed.add(step.id);
      await this.collector.action('target_route_fallback',{caseId:this.caseId,stepId:step.id,from:'native',to:ocr?'screen_text':'visual',dispatched:false,reason:reason??'observation_unavailable',durationMs:performance.now()-began,error:String(error),remainingMs:deadline-Date.now()});
      if(ocr){
        const ocrStarted=performance.now();
        const located=this.screenTextProvider?await this.locateScreenText({query:ocr.query,config:ocr.config},deadline):undefined;
        const decision=located?.decision??{status:'unavailable' as const,reason:'No explicit host screen text provider'};
        await this.collector.action('target_route_completed',{caseId:this.caseId,stepId:step.id,route:'screen_text',status:decision.status,durationMs:performance.now()-ocrStarted,remainingMs:deadline-Date.now()});
        if(decision.status==='found')return{kind:'screen_text' as const,target:decision.target,observation:located!.observation};
        if(!fallback||!['not_found','unavailable'].includes(decision.status))throw new ActionRejectedError('Screen text '+decision.status+': '+decision.reason);
        this.assertBudget(deadline);
        await this.collector.action('target_route_fallback',{caseId:this.caseId,stepId:step.id,from:'screen_text',to:'visual',dispatched:false,reason:decision.status,remainingMs:deadline-Date.now()});
      }
      const located=await this.locateVisual({instruction:fallback!.instruction,deep:false,maxModelCalls:1},deadline);
      if(action.type==='tap')return {kind:'visual' as const,...located};
      // Visual location identifies the field; text mutation still needs an exact
      // readable, non-password native binding. Never type into an assumed focus.
      const observation=await this.observe({screenshot:false,tree:true},deadline),{bounds}=located.target;
      if(observation.appId!==located.observation.appId||observation.width!==located.observation.width||observation.height!==located.observation.height)throw new ActionRejectedError('Visual input context changed before native binding');
      const fields=observation.elements.filter(element=>element.visible!==false&&element.enabled!==false&&!element.password&&element.textAvailable!==false&&(element.editable===true||element.role==='textbox')&&element.nativeId&&((element.bounds[0]+element.bounds[2])/2/observation.width)>=bounds.x&&((element.bounds[0]+element.bounds[2])/2/observation.width)<=bounds.x+bounds.width&&((element.bounds[1]+element.bounds[3])/2/observation.height)>=bounds.y&&((element.bounds[1]+element.bounds[3])/2/observation.height)<=bounds.y+bounds.height);
      if(fields.length!==1)throw new ActionRejectedError('Visual input requires exactly one readable native field in the grounded region; no input dispatched');
      const element=fields[0]!,selector:LocatorExpression={className:element.className,...(element.resourceId?{resourceId:element.resourceId}:element.placeholder?{placeholder:element.placeholder}:{}),state:'editable'};
      if(locateObservation(observation,selector).length!==1)throw new ActionRejectedError('Visual input native identity is ambiguous; no input dispatched');
      const fresh=await this.observe({request:{image:'screen'}},deadline);
      if(fresh.appId!==observation.appId||fresh.width!==observation.width||fresh.height!==observation.height||!fresh.screenshot||!sameImageRegion(Buffer.from(located.observation.screenshot!,'base64'),Buffer.from(fresh.screenshot,'base64'),bounds))throw new ActionRejectedError('Visual input target changed before native binding');
      await this.collector.action('target_route_completed',{caseId:this.caseId,stepId:step.id,route:'visual-native-input',durationMs:performance.now()-began,observationId:observation.id,imageObservationId:located.observation.id});
      return {kind:'native' as const,element,observation,selector};
    }
  }

  private async locateVisual(input:unknown,deadline:number){
              const request=GroundingRequestSchema.parse(input);let current:Observation;
              if((!this.agentModel?.query&&!this.agentModel?.locate)||!this.project)throw new ActionRejectedError('Visual locating requires an explicitly configured insight model');
              if(!this.collector.secrets.pixelsAllowed)throw new ActionRejectedError('Visual locating is unavailable after secret input');
              current=await this.observe({request:{image:'screen'}},deadline);
              requireActionableImage(current);if(current.appId!==this.project.appId)throw new ActionRejectedError('Visual locating requires current target-App pixels');
              let presented=modelObservation(current,true);const anchor=this.collector.screenshots[current.id];if(!anchor||!presented.imageHash)throw new ActionRejectedError('Visual locating screenshot evidence is missing');
              const modelSignal=AbortSignal.any([this.signal,AbortSignal.timeout(Math.max(1,deadline-Date.now()))]);
              const stages:('search'|'precise')[]=request.deep?['search','precise']:['precise'];let result:z.infer<typeof GroundingDecisionSchema>|undefined,calls=0;
              for(const stage of stages){
                if(++calls>request.maxModelCalls)throw new ActionRejectedError('Grounding exhausted its model budget');
                const started=performance.now(),identity=this.agentModel.identities?.insight??this.agentModel.identity;
                await this.collector.action('model_call_started',{role:'insight',purpose:'locate',stage,caseId:this.caseId,identity,instruction:request.instruction,observationId:current.id,imageHash:presented.imageHash});
                let completed=false;
                try{
                  const schema=stage==='search'?GroundingSearchDecisionSchema:GroundingDecisionSchema;
                  const modelInput={project:{appId:this.project.appId,platform:this.project.platform},instruction:request.instruction,observation:presented};
                  const decision=schema.parse(this.collector.secrets.redact(await withAbort(this.agentModel.locate?this.agentModel.locate({...modelInput,stage},modelSignal):this.agentModel.query!({...modelInput,instruction:stage==='search'?`Find a bounded search area for exactly one visible target: ${request.instruction}. Return search_area, not_found or ambiguous. The area must have both dimensions at least 5% and at most 64% image area. Do not return a final target.`:`Precisely locate exactly one visible target: ${request.instruction}. Return tight normalized bounds in this supplied image. Do not infer test success.`,schema:z.toJSONSchema(schema)},modelSignal),modelSignal)));modelSignal.throwIfAborted();
                  await this.collector.action('model_call_completed',{role:'insight',purpose:'locate',stage,caseId:this.caseId,identity,durationMs:performance.now()-started,...this.agentModel.telemetry?.(),result:decision});completed=true;
                  if(decision.status==='not_found'||decision.status==='ambiguous')throw new ActionRejectedError(`Visual target ${decision.status}: ${decision.reason}`);
                  if(decision.status==='search_area'){presented=await focusedModelObservation(current,presented,{status:'focus',observationId:current.id,imageHash:presented.imageHash!,region:decision.bounds,reason:decision.reason},true);await this.collector.visualFocus(current.id,presented);}
                  else result=decision;
                }catch(error){if(!completed)await this.collector.action('model_call_failed',{...this.agentModel?.telemetry?.(),role:'insight',purpose:'locate',stage,caseId:this.caseId,identity,durationMs:performance.now()-started,error:String(error)});throw error;}
              }
              if(!result||result.status!=='found')throw new ActionRejectedError('Grounding did not produce a precise target');
              const rect=presented.visualFrame?.rect??{x:0,y:0,width:1,height:1},bounds={x:rect.x+result.bounds.x*rect.width,y:rect.y+result.bounds.y*rect.height,width:result.bounds.width*rect.width,height:result.bounds.height*rect.height};
              if(bounds.width*current.width<1-1e-6||bounds.height*current.height<1-1e-6)throw new ActionRejectedError('Visual target region is smaller than one native coordinate unit');
              return {observation:current,target:GroundedTargetSchema.parse({observationId:current.id,appId:current.appId,imageHash:anchor.sha256,reference:anchor.path,bounds,reason:result.reason})};

  }

  private async perform(step: TestStep, current: Observation | undefined, deadline: number,tools?:OwnedAgentTools,screenTextTarget?:GroundedScreenTextTarget): Promise<Observation> {
    if(this.signal.aborted)throw new ActionRejectedError('Run cancelled');
    if(this.actionUnknown)throw new UnknownActionOutcomeError('Previous action outcome is unknown; no further actions dispatched');
    if (Date.now() >= deadline) throw new ActionRejectedError('Run timeout reached before the next step');
    const policy=this.project?.perception,selected=step.action;
    // A frozen opt-in policy may supplement a plain literal text target. Scoped,
    // role, id, regex and compound selectors retain their exact native semantics.
    if(policy&&(selected.type==='tap'||selected.type==='fill')&&!selected.ocrFallback&&!selected.visualFallback&&Object.keys(selected.selector).length===1&&'text'in selected.selector&&typeof selected.selector.text==='string')step={...step,action:{...selected,ocrFallback:{nativeTimeoutMs:policy.nativeTimeoutMs,config:policy.ocr.config,query:{text:selected.selector.text,match:'exact',minConfidence:policy.ocr.minConfidence}}}};
    const action = step.action;
    if(this.driver.runTask)await this.driver.runTask({id:step.id,title:step.title,appId:this.spec.appId,phase:action.type==='wait_for'||action.type==='wait'?'waiting':action.type==='observe'?'observing':'executing'});
    if(action.type==='tap_visual'||action.type==='tap_image'){
      if(!this.collector.secrets.pixelsAllowed)throw new ActionRejectedError('Visual actions are unavailable after secret input');
      let observed=action.type==='tap_image'?await this.observe({request:{image:'screen'}},deadline):current&&hasActionableImage(current)?current:await this.observe({request:{image:'screen'}},deadline);
      if(screenTextTarget&&!screenTextContextMatches(screenTextTarget,observed,this.driver.device.platform))throw new ActionRejectedError('Screen text capture context changed; no input dispatched');
      if(!observed.screenshot)throw new ActionRejectedError('Visual action requires a stable screenshot');
      if(observed.appId!==this.spec.appId)throw new ActionRejectedError('Visual target belongs to another foreground App');
      let x=action.x,y=action.y;
      if(action.type==='tap_visual'){
        if(observed.id!==action.observationId||bytesHash(Buffer.from(observed.screenshot,'base64'))!==action.imageHash)throw new ActionRejectedError('Visual target belongs to a different observation');
        const fresh=await this.observe({request:{image:'screen'}},deadline);
        if(fresh.appId!==observed.appId||fresh.width!==observed.width||fresh.height!==observed.height||!fresh.screenshot||!sameTargetRegion(Buffer.from(observed.screenshot,'base64'),Buffer.from(fresh.screenshot,'base64'),x,y))throw new ActionRejectedError('Visual target changed during model reasoning; locate the target again');
        observed=fresh;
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
      return this.observe({request:{image:'screen'}},deadline);
    }
    if(action.type==='wait'){this.assertBudget(deadline);this.actions++;const began=performance.now();await this.collector.action('wait_started',{caseId:this.caseId,caseStepId:step.id,milliseconds:action.milliseconds});await pause(action.milliseconds,undefined,{signal:this.signal});await this.collector.action('wait_completed',{caseId:this.caseId,caseStepId:step.id,durationMs:performance.now()-began});return this.observe({screenshot:false,tree:true},deadline);}
    if (action.type === 'observe') return this.observe({screenshot: action.screenshot, tree: action.tree,request:action.request});
    if(action.type==='agent')return this.performAgent(step as TestStep&{action:Extract<StepAction,{type:'agent'}>},current,deadline,tools);

    if (action.type === 'webview') {await this.executeWebView(action.action,step.id,deadline);return action.action.type==='click'||action.action.type==='fill'||!current?this.observe({screenshot:false,tree:true}):current;}

    if(action.type==='scroll'){
      const end=actionDeadline(action.timeoutMs,deadline),target=await this.resolveActionTarget(action.selector,step,end,current,false);
      if(target.element.scrollable!==true)throw new ActionRejectedError('Scroll target is not a platform-confirmed scroll container');
      await this.dispatch({type:'scroll',observationId:target.observation.id,elementId:target.element.id,direction:action.direction,distance:action.distance,durationMs:action.durationMs},target.observation,step,end);
      return this.observe({screenshot:false,tree:true},end);
    }
    if(action.type==='scroll_to'){
      const end=actionDeadline(action.timeoutMs,deadline),completeTree=locatorNeedsCompleteTree(action.selector)||Boolean(action.container&&locatorNeedsCompleteTree(action.container));let observation=reusableLocatorObservation(current,{appId:this.spec.appId,completeTree})?current:undefined;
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
      const end=actionDeadline(action.timeoutMs,deadline);let target=await this.resolveActionTarget(action.selector,step,end);
      if((target.element.checkable!==true&&!['checkbox','switch','radio'].includes(target.element.role??''))||typeof target.element.checked!=='boolean')throw new ActionRejectedError('The native element does not expose checked state');
      if(target.element.checked===action.checked)return target.observation;
      target=await this.resolveActionTarget(action.selector,step,end,target.observation,true,'touch');
      if((target.element.checkable!==true&&!['checkbox','switch','radio'].includes(target.element.role??''))||typeof target.element.checked!=='boolean')throw new ActionRejectedError('The native element does not expose checked state');
      if(target.element.checked===action.checked)return target.observation;
      await this.dispatch({type:'tap',observationId:target.observation.id,elementId:target.element.id},target.observation,step,end);
      let observed:Observation|undefined,actual:unknown;
      while(Date.now()<end){
        const sample=await this.observe({screenshot:false,tree:true,completeTree:locatorNeedsCompleteTree(action.selector)},end);
        if(Date.now()>=end)break;
        observed=sample;const matches=observed.appId===this.spec.appId?locateObservation(observed,action.selector):[];actual=matches.length===1?matches[0]!.checked:undefined;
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
      const end=actionDeadline(action.timeoutMs,deadline);let initial=current;
      while(true){
        const targets=await this.resolveActionTargets(action.type==='pinch'?[action.selector]:[action.selector,action.target],step,end,initial),[source,target]=targets.elements;
        if(action.type==='drag'&&source!.id===target!.id)throw new ActionRejectedError('Drag requires a distinct destination');
        const gesture:Action=action.type==='pinch'
          ?{type:'pinch',observationId:targets.observation.id,elementId:source!.id,scale:action.scale,durationMs:action.durationMs}
          :{type:'drag',observationId:targets.observation.id,elementId:source!.id,targetId:target!.id,durationMs:action.durationMs};
        try{await this.dispatch(gesture,targets.observation,step,end);}
        catch(error){
          if(!(error instanceof TargetChangedError)||error.dispatched!==false||this.signal.aborted||Date.now()>=end)throw error;
          await this.collector.action('target_revalidation_rejected',{caseId:this.caseId,stepId:step.id,code:error.code,dispatched:false,diagnostic:error.diagnostic});
          initial=undefined;await pause(Math.min(100,Math.max(0,end-Date.now())),undefined,{signal:this.signal});continue;
        }
        return this.observe({screenshot:false,tree:true},end);
      }
    }
    if(action.type==='wait_for'){
      const end=actionDeadline(action.timeoutMs,deadline);
      const began=performance.now(),completeTree=action.state==='hidden'||action.state==='detached'||locatorNeedsCompleteTree(action.selector)||Boolean(action.failOn?.some(condition=>locatorNeedsCompleteTree(condition.selector)));
      await this.collector.action('locator_wait_started',{caseId:this.caseId,caseStepId:step.id,selector:action.selector,state:action.state,timeoutMs:action.timeoutMs,failOn:action.failOn});
      try{
        const result=await waitForLocatorState(()=>this.observe({screenshot:false,tree:true,completeTree},end),action.selector,{state:action.state,timeoutMs:Math.max(0,end-Date.now()),deadline:end,appId:this.spec.appId,cancelled:()=>this.signal.aborted,failOn:action.failOn,onWait:async polling=>{await this.collector.action('condition_wait',{caseId:this.caseId,stepId:step.id,polling});}});
        await this.collector.action('locator_wait_completed',{caseId:this.caseId,caseStepId:step.id,observationId:result.id,durationMs:performance.now()-began});return result;
      }catch(error){await this.collector.action('locator_wait_failed',{caseId:this.caseId,caseStepId:step.id,durationMs:performance.now()-began,error:error instanceof Error?error.message:String(error),...(error instanceof TargetWaitError?{diagnostic:error.diagnostic,observationId:error.diagnostic.observationId}:{})});throw error;}
    }
    if (['tap', 'fill', 'fill_secret', 'long_press', 'double_tap'].includes(action.type)) {
      const targetAction = action as Extract<typeof action, {selector: unknown; timeoutMs: number}>;
      const end=actionDeadline(targetAction.timeoutMs,deadline);let initial=current;
      while(true){
        const routed=(action.type==='tap'||action.type==='fill')?await this.resolveActionRoute(step,end,initial):undefined;
        if(routed?.kind==='screen_text')return this.performScreenTextInput(action.type==='fill'?{type:'fill',target:routed.target,text:action.text}:{type:'tap',target:routed.target},step,end);
        if(routed?.kind==='visual'){
          const {bounds,reference,imageHash}=routed.target;
          return this.perform({...step,action:{type:'tap_image',reference,imageHash,region:bounds,x:bounds.x+bounds.width/2,y:bounds.y+bounds.height/2,searchRadiusPx:0}},routed.observation,end);
        }
        const target=routed??await this.resolveActionTarget(targetAction.selector,step,end,initial,action.type!=='fill_secret');
        const inputSelector=routed?.selector??targetAction.selector;
        if(action.type==='fill_secret'&&target.element.password!==true)throw new ActionRejectedError('Secrets may only be filled into a platform-confirmed password field');
        if(action.type==='fill_secret'&&(this.spec.captureVideo||this.spec.captureNetwork))throw new ActionRejectedError('Secret input cannot run while video, log or network recording is enabled');
        const secret=action.type==='fill_secret'?this.secretResolver(action.secretName):undefined;
        if(action.type==='fill_secret'&&secret===undefined)throw new ActionRejectedError(`Missing secret ${action.secretName}`);
        const finalTextLength=action.type==='fill'?action.text.length:action.type==='fill_secret'?secret!.length:undefined;
        const capacity=target.element.maxTextLength;
        if(finalTextLength!==undefined&&Number.isSafeInteger(capacity)&&capacity!>=0&&finalTextLength>capacity!)throw new ActionRejectedError(`Requested input exceeds the native field capacity of ${capacity} UTF-16 code units; no input was dispatched`);
        if(action.type==='fill_secret'){this.collector.secrets.protect(secret!);this.collector.warn('Screenshots withheld after sensitive input');}
        const chunkSize=textInputChunkSize(this.driver.device.platform),fillParts=action.type==='fill'?splitTextInput(action.text,chunkSize):undefined;if(fillParts?.some(text=>text.length>chunkSize))throw new ActionRejectedError('One Unicode grapheme exceeds the native input request limit');
        const deviceAction: Action = action.type === 'tap'
          ? {type: 'tap', observationId: target.observation.id, elementId: target.element.id}
          : action.type === 'fill'||action.type==='fill_secret'
            ? {type: 'fill', observationId: target.observation.id, elementId: target.element.id, text: action.type==='fill'?fillParts![0]!:secret!,...(this.driver.device.platform==='android'?{finalTextLength}:{}),...(action.type==='fill_secret'?{sensitive:true as const}:{})}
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
        if(action.type==='fill'&&fillParts!.length>1){
          let latest=await this.observe({screenshot:false,tree:true},end),prefix=fillParts![0]!;
          const confirmPrefix=(observation:Observation)=>{
            const matches=locateObservation(observation,inputSelector);
            if(observation.appId!==this.spec.appId||matches.length!==1||matches[0]!.password||matches[0]!.textAvailable===false||matches[0]!.text!==prefix)throw new Error('Long input prefix was not confirmed; no completed input is replayed');
          };
          confirmPrefix(latest);
          for(const text of fillParts!.slice(1)){
            let initialAppend:Observation|undefined=latest;
            while(true){
              const appendTarget=await this.resolveActionTarget(inputSelector,step,end,initialAppend);
              if(appendTarget.element.password||appendTarget.element.textAvailable===false)throw new ActionRejectedError('Long input continuation requires a readable non-password field');
              if(appendTarget.element.text!==prefix)throw new Error('Long input prefix changed before continuation; no input dispatched');
              if(Number.isSafeInteger(appendTarget.element.maxTextLength)&&appendTarget.element.maxTextLength!>=0&&action.text.length>appendTarget.element.maxTextLength!)throw new ActionRejectedError('The native field capacity changed before input continuation; no prefix was replayed');
              try{await this.dispatch({type:'append',observationId:appendTarget.observation.id,elementId:appendTarget.element.id,text,...(this.driver.device.platform==='android'?{finalTextLength:action.text.length}:{})},appendTarget.observation,step,end);}
              catch(error){if(!(error instanceof TargetChangedError)||error.dispatched!==false||this.signal.aborted||Date.now()>=end)throw error;await this.collector.action('target_revalidation_rejected',{caseId:this.caseId,stepId:step.id,code:error.code,dispatched:false,diagnostic:error.diagnostic});initialAppend=undefined;await pause(Math.min(100,Math.max(0,end-Date.now())),undefined,{signal:this.signal});continue;}
              prefix+=text;latest=await this.observe({screenshot:false,tree:true},end);confirmPrefix(latest);break;
            }
          }
          return latest;
        }
        // Semantic input is confirmed from native state. Pixel evidence is acquired
        // separately by visual actions/checks, which keep their own strict budget.
        return this.observe({screenshot: false, tree: true},end);
      }
    }

    const observed = current ?? await this.observe({screenshot: false, tree: true});
    const deviceAction: Action = action.type === 'open_url'
      ? {type: 'open_url', observationId: observed.id, url: action.url,...(action.androidActivity?{androidActivity:action.androidActivity}:{})}
      : action.type === 'swipe'
        ? {type: 'swipe', observationId: observed.id, fromX: action.fromX, fromY: action.fromY, toX: action.toX, toY: action.toY, durationMs: action.durationMs}
        : action.type === 'background'
            ? {type: 'background', observationId: observed.id, milliseconds: action.milliseconds}
            : {type: 'back', observationId: observed.id};
    await this.dispatch(deviceAction,observed,step,deadline);
    return this.observe({screenshot: false, tree: true});
  }

  private async reviewObservation(check:Check,observation:Observation|undefined,deadline:number):Promise<CheckResult>{
    const base={checkId:check.id,description:check.description,expected:check.expected,evidenceIds:observation?[observation.id]:[],observedAt:observation?.at};
    const unavailable=(reason:string):CheckResult=>({...base,verdict:'inconclusive',reason,reviewRequired:true});
    if(!this.agentModel?.review||!this.project)return unavailable('No observation reviewer is configured');
    if(!observation||!hasActionableImage(observation)||!this.collector.secrets.pixelsAllowed)return unavailable('Visual evidence is missing or suppressed by the secret policy');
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
      if(Date.now()>deadline)throw new ActionRejectedError('Visual review arrived after the assertion deadline');
      if(result.observationId!==observation.id)throw new Error('Reviewer cited a different observation');
      await this.collector.action('model_call_completed',{role:'reviewer',caseId:this.caseId,checkId:check.id,durationMs:performance.now()-started,...(this.agentModel.identities?.reviewer??this.agentModel.identity),...this.agentModel.telemetry?.(),result});
      return{...base,verdict:result.verdict,reason:result.reason,actual:{method:'model_review',evidence:result.evidence,model:this.agentModel.identities?.reviewer??this.agentModel.identity},reviewRequired:result.verdict==='inconclusive'};
    }catch(error){
      const reason=error instanceof Error?error.message:String(error);
      await this.collector.action('model_call_failed',{...this.agentModel?.telemetry?.(),role:'reviewer',caseId:this.caseId,checkId:check.id,durationMs:performance.now()-started,...(this.agentModel.identities?.reviewer??this.agentModel.identity),error:reason});
      return unavailable(reason);
    }
  }

  /** Screen semantics belong to the frozen App, even when another App exposes
   * identical text or controls. Explicit foreground/network checks have their
   * own declared scope and must not inherit this UI-only restriction. */
  private uiScopeFailure(check:Check,observation:Observation|undefined):CheckResult|undefined{
    if(!['ui_locator','ui_text','ui_element','ui_geometry'].includes(check.kind)||observation?.appId&&observation.appId===this.spec.appId)return;
    return{checkId:check.id,description:check.description,expected:check.expected,verdict:'inconclusive',
      actual:{expectedAppId:this.spec.appId,observedAppId:observation?.appId??null},evidenceIds:observation?[observation.id]:[],observedAt:observation?.at,
      reason:observation?.appId?`UI assertion scope changed: expected ${this.spec.appId}, observed ${observation.appId}; foreign-App semantics cannot establish the result`:'UI assertion scope is unavailable: the observation has no foreground App identity'};
  }

  private async evaluateChecks(checks: Check[], observation: Observation | undefined, existing: Map<string, CheckResult>, deadline:number) {
    const delay = Math.max(0, ...checks.map(check => check.window?.minDurationMs ?? 0));
    if (delay) await pause(delay,undefined,{signal:this.signal});
    const needsNetwork = checks.some(check => this.verdicts.needsNetwork(check)&&check.timeoutMs===undefined);
    let network = needsNetwork&&this.traffic ? await withAbort(this.traffic.snapshot(),this.signal) : undefined;
    let visualObservation = observation;
    const pixels=checks.some(check=>check.kind==='visual'&&check.timeoutMs===undefined),native=checks.some(check=>['ui_text','ui_element','ui_geometry','ui_locator'].includes(check.kind)),complete=checks.some(check=>check.kind!=='ui_locator'&&!this.uiScopeFailure(check,visualObservation)&&checkNeedsCompleteTree(check));
    if(pixels||native&&!visualObservation?.tree||complete&&(!visualObservation||!provesApplicationTree(visualObservation)))visualObservation=await this.observe({request:{...(native||complete?{tree:{scope:complete?'app':'active-window',completeness:complete?'complete':'available'}}:{}),image:pixels?'screen':'none'}},deadline);
    const results: CheckResult[] = [];let current=visualObservation,sharedObservation:Observation|undefined,sharedText:{configHash:string;read:Awaited<ReturnType<CaseExecutor['readScreenText']>>}|undefined;
    const immediateLocator=(check:Check)=>check.kind==='ui_locator'&&(check.timeoutMs??0)===0&&!check.window;
    for (const [index,check] of checks.entries()) {
      if(!immediateLocator(check))sharedObservation=undefined;
      if(check.kind!=='screen_text_present'||(check.timeoutMs??0)>0)sharedText=undefined;
      if (check.window?.afterCheckId && !existing.has(check.window.afterCheckId)) {
        results.push({checkId: check.id, verdict: 'blocked', description: check.description, expected: check.expected, evidenceIds: [], reason: `Missing anchor check ${check.window.afterCheckId}`});
      } else if(check.kind==='screen_text_present'){
        const base={checkId:check.id,description:check.description,expected:true,evidenceIds:[] as string[]};
        try{
          const budget=new AssertionDeadline(check.timeoutMs??0,deadline);
          if((check.timeoutMs??0)>0){
            const read=await this.readTextConditions({config:check.screenText!.config,queries:[check.screenText!.query],wait:{timeoutMs:check.timeoutMs!,pollIntervalMs:check.pollIntervalMs??200}},budget.deadline);current=read.observation??current;
            const passed=read.conditions.status==='matched'&&budget.accepts();
            results.push({...base,evidenceIds:[...read.conditions.samples.map(sample=>sample.observationId),read.eventId],observedAt:read.observation?.at,verdict:passed?'passed':'inconclusive',actual:read.conditions,reason:passed?'Positive literal text appeared in a current capture within the original assertion budget; business outcome remains independent':'No positive OCR evidence was established within the original budget; absence cannot be inferred'});
          }else{
          const configHash=screenTextConfigHash(check.screenText!.config);
          if(sharedText?.configHash!==configHash)sharedText={configHash,read:await this.readScreenText({config:check.screenText!.config},budget.deadline)};
          const read=sharedText.read;current=read.observation;
          if(!budget.accepts())throw new ActionRejectedError('Positive screen text evidence arrived after its assertion budget');
          const result=read.result,matches=result.status==='completed'?matchingScreenText(result,check.screenText!.query):[],present=matches.length>0;
          results.push({...base,evidenceIds:[read.observation.id,read.eventId],observedAt:read.observation.at,verdict:present?'passed':'inconclusive',actual:{scope:'screen_text',resultId:result.resultId,imageHash:result.imageHash,configHash:result.configHash,status:result.status,matchedLineIds:matches.map(line=>line.id)},reason:present?'Positive literal text was recognized in this exact screen capture; native coverage and business outcome remain independent':'No positive OCR evidence was established; zero lines cannot prove absence'});
          }
        }catch(error){results.push({...base,verdict:'inconclusive',reason:error instanceof Error?error.message:String(error)});}
      } else if(check.kind==='screenshot'){
        const base={checkId:check.id,description:check.description,expected:check.screenshot,actual:undefined as unknown,evidenceIds:current?[current.id]:[]};
        try{
          const reference=check.screenshot!,started=performance.now(),budget=new AssertionDeadline(reference.options.timeoutMs,deadline),end=budget.deadline;
          if(!this.collector.secrets.pixelsAllowed)throw new ActionRejectedError('Screenshot comparison needs readable target-App pixels');
          const baseline=await this.collector.readImage(reference.reference);if(bytesHash(baseline)!==reference.sha256)throw new ActionRejectedError('Screenshot baseline content changed');
          const samples:Array<{observationId?:string;changedPixels?:number;matched?:boolean;reason?:string;code?:string;withinBudget:boolean;passed:boolean;elapsedMs:number}>=[];
          let comparison:ReturnType<typeof compareScreenshots>|undefined,comparedObservation:Observation|undefined,acquisitionTimeout:string|undefined;
          const polling=new ConditionWait(budget,{source:'pixels',intervalMs:100,once:reference.options.timeoutMs===0,signal:this.signal});
          const sampled=await polling.run(async()=>{
            if(Date.now()>=deadline)throw new ActionRejectedError('Screenshot case deadline reached');
            try{current=await this.observe({request:{image:'screen'}},end);}
            catch(error){
              if(!(error instanceof BudgetExceededError))throw error;
              acquisitionTimeout='Screenshot acquisition reached its deadline before a sample was received: '+error.message;
              samples.push({reason:acquisitionTimeout,code:error.code,withinBudget:false,passed:false,elapsedMs:performance.now()-started});return{state:'stop',value:undefined} as const;
            }
            if(current.appId!==this.spec.appId)throw new ActionRejectedError('Screenshot comparison lost the foreground target App');
            if(!current.screenshot&&current.treeError)throw new ActionRejectedError('Screenshot observation failed: '+current.treeError);
            if(current.screenshot){comparison=compareScreenshots(baseline,Buffer.from(current.screenshot,'base64'),reference.options);comparedObservation=current;}
            // Zero requests one fresh capture without polling. Positive budgets include
            // acquisition and comparison; a slow native read cannot pass after expiry.
            const withinBudget=budget.accepts();
            samples.push({observationId:current.id,...(current.screenshot?{changedPixels:comparison!.changedPixels,matched:comparison!.passed}:{reason:'pixels_unavailable'}),withinBudget,passed:Boolean(current.screenshot&&comparison!.passed&&withinBudget),elapsedMs:performance.now()-started});
            return{state:current.screenshot&&comparison!.passed?'matched':'pending',value:undefined} as const;
          });
          const passed=sampled.reason==='matched',verdict=passed?'passed':acquisitionTimeout?'inconclusive':samples.some(sample=>sample.matched===false&&sample.withinBudget)?'failed':'inconclusive';
          const {diff,...stats}=comparison??{},diffPath=diff?await this.collector.imageArtifact('screenshot_diff',diff):undefined,actualImage=comparedObservation?this.collector.screenshots[comparedObservation.id]:undefined;
          const actual={method:'pixel_comparison',...stats,passed,polling:sampled.summary,timeoutMs:reference.options.timeoutMs,elapsedMs:performance.now()-started,samples,baseline:reference.reference,baselineHash:reference.sha256,actual:actualImage?.path,actualHash:actualImage?.sha256,diff:diffPath,diffHash:diff?bytesHash(diff):undefined},event=await this.collector.action('screenshot_comparison',{caseId:this.caseId,checkId:check.id,observationId:comparedObservation?.id,...actual});
          results.push({...base,actual,evidenceIds:[...samples.flatMap(sample=>sample.observationId?[sample.observationId]:[]),event.id],verdict,reason:passed?'Screenshot pixels satisfy the frozen baseline and explicit tolerances':acquisitionTimeout??(verdict==='inconclusive'?'No target-App screenshot was compared within the assertion budget':comparison?.passed?'Matching pixels arrived after the assertion budget':comparison?.dimensionsMatched?'Screenshot pixels differ beyond the allowed tolerances':'Screenshot dimensions differ from the baseline')});
        }catch(error){results.push({...base,verdict:'inconclusive',reason:error instanceof Error?error.message:String(error)});}
      } else if(this.verdicts.needsNetwork(check)&&check.timeoutMs!==undefined){
        const budget=new AssertionDeadline(check.timeoutMs,deadline);
        let result:CheckResult={checkId:check.id,description:check.description,expected:check.expected,evidenceIds:[],verdict:'inconclusive',reason:'No network sample within the assertion budget'},lastValid:CheckResult|undefined;
        const samples:Array<{elapsedMs:number;withinBudget:boolean;verdict:string;evaluatedVerdict?:string;evidenceIds:string[];reason?:string;code?:string}>=[];
        const polling=new ConditionWait(budget,{source:'network',intervalMs:check.pollIntervalMs??250,once:check.timeoutMs===0,signal:this.signal});
        if(!this.traffic)result=this.verdicts.evaluate(check,current,undefined);
        else await polling.run(async()=>{
          const read=new ExecutionBudget('Network assertion',budget.remainingMs,this.signal);
          try{
            network=await read.step(()=>this.traffic!.snapshot());
            result=this.verdicts.evaluate(check,current,network);
            const sampled=result,timely=budget.accepts();
            if(timely&&result.verdict!=='passed')lastValid=result;
            const reason=timely?result.reason:'Network evidence arrived after the assertion deadline; late evidence cannot pass';
            if(!timely)result={...(lastValid??result),verdict:'inconclusive',reason:lastValid?.reason??reason};
            samples.push({elapsedMs:budget.elapsedMs,withinBudget:timely,verdict:result.verdict,evaluatedVerdict:sampled.verdict,evidenceIds:sampled.evidenceIds,reason});
          }catch(error){
            if(!(error instanceof BudgetExceededError))throw error;
            const reason='Network acquisition reached the assertion deadline: '+error.message;
            result={...(lastValid??result),verdict:'inconclusive',reason:lastValid?.reason??reason};
            samples.push({elapsedMs:budget.elapsedMs,withinBudget:false,verdict:'inconclusive',evidenceIds:[],reason,code:error.code});return{state:'stop',value:undefined} as const;
          }finally{read.close();}
          return{state:result.verdict==='passed'?'matched':'pending',value:undefined} as const;
        });
        if(polling.summary().reason==='deadline'&&result.verdict==='passed')result={...(lastValid??result),verdict:'inconclusive',reason:lastValid?.reason??'Network evidence arrived after the assertion deadline; late evidence cannot pass'};
        const event=await this.collector.action('assertion_samples',{caseId:this.caseId,checkId:check.id,timeoutMs:check.timeoutMs,source:'network',samples,polling:polling.summary()});
        results.push({...result,evidenceIds:[...result.evidenceIds,event.id]});
      } else if(check.kind==='visual'&&check.timeoutMs!==undefined||check.kind==='ui_locator'){
        const timeoutMs=check.timeoutMs??0,budget=new AssertionDeadline(timeoutMs,deadline);
        const share=immediateLocator(check);let groupComplete=checkNeedsCompleteTree(check),reused=false;
        if(share)for(let sibling=index+1;sibling<checks.length&&immediateLocator(checks[sibling]!);sibling++)groupComplete ||= checkNeedsCompleteTree(checks[sibling]!);
        let result:CheckResult={checkId:check.id,description:check.description,expected:check.expected,evidenceIds:[],verdict:'inconclusive',reason:'No observation within the assertion budget'},lastValid:CheckResult|undefined;
        const samples:Array<{observationId?:string;elapsedMs:number;withinBudget:boolean;verdict:string;reason?:string;code?:string}>=[];
        const polling=new ConditionWait(budget,{source:check.kind==='visual'?'visual':'native',intervalMs:check.kind==='visual'?check.pollIntervalMs??3000:100,once:timeoutMs===0,signal:this.signal});
        await polling.run(async()=>{
          try{
            reused=share&&reusableLocatorObservation(sharedObservation,{appId:this.spec.appId,completeTree:groupComplete});
            current=reused?sharedObservation!:await this.observe(check.kind==='visual'?{request:{image:'screen'}}:{screenshot:false,tree:true,completeTree:groupComplete||checkNeedsCompleteTree(check)||samples.length>0&&result.verdict==='inconclusive'},budget.deadline);
            if(share)sharedObservation=current;
          }
          catch(error){
            if(!(error instanceof BudgetExceededError))throw error;
            const reason='Observation acquisition reached the assertion deadline before a sample was received: '+error.message;
            result=lastValid?{...lastValid,verdict:'inconclusive'}:{checkId:check.id,description:check.description,expected:check.expected,evidenceIds:samples.flatMap(sample=>sample.observationId?[sample.observationId]:[]),verdict:'inconclusive',reason};
            samples.push({elapsedMs:budget.elapsedMs,withinBudget:false,verdict:'inconclusive',reason,code:error.code});return{state:'stop',value:undefined} as const;
          }
          const timely=budget.accepts();
          const scopeFailure=this.uiScopeFailure(check,current);
          result=scopeFailure??(check.kind==='visual'&&timely?await this.reviewObservation(check,current,budget.deadline):this.verdicts.evaluate(check,current,network));
          const accepted=timely&&budget.accepts();
          if(accepted&&result.verdict!=='passed')lastValid=result;
          const reason=accepted?result.reason:'Observation or review completed after the assertion deadline; late evidence cannot pass';
          samples.push({observationId:current.id,elapsedMs:budget.elapsedMs,withinBudget:accepted,verdict:result.verdict,reason});
          if(!accepted)result={...(lastValid??result),verdict:'inconclusive',reason:lastValid?.reason??reason};
          return{state:scopeFailure?'stop':result.verdict==='passed'?'matched':'pending',value:undefined} as const;
        });
        if(polling.summary().reason==='deadline'&&result.verdict==='passed')result={...(lastValid??result),verdict:'inconclusive',reason:lastValid?.reason??'Observation or review completed after the assertion deadline; late evidence cannot pass'};
        const event=await this.collector.action('assertion_samples',{caseId:this.caseId,checkId:check.id,timeoutMs,samples,polling:polling.summary(),...(share?{sharedObservation:reused}: {})});
        result={...result,evidenceIds:[...result.evidenceIds,event.id]};
        results.push(result);
      } else if(check.kind==='visual'){
        results.push(await this.reviewObservation(check,visualObservation,deadline));
      } else results.push(this.uiScopeFailure(check,current)??this.verdicts.evaluate(check,current,network));
      // Keep each finished check even if a later sample in this group fails.
      const result=this.collector.secrets.check(results[results.length-1]!);
      if(result.verdict==='passed'&&!result.evidenceIds.length&&network&&this.verdicts.needsNetwork(check)){
        // A proved zero count still needs the evaluated complete observation window.
        const event=await this.collector.action('network_assertion_snapshot',{caseId:this.caseId,checkId:check.id,result,network});
        result.evidenceIds=[event.id];
      }
      results[results.length-1]=result;existing.set(result.checkId,result);
    }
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
    this.caseId=testCase.id;this.actions=0;this.nativeCompleted=0;this.visualFallbacksUsed.clear();this.screenTextTargets.clear();this.latestScreenText=undefined;this.caseBudget=new ExecutionBudget('case '+testCase.id,Math.max(0,deadline-Date.now()),this.runSignal);const checkResults = new Map<string, CheckResult>();
    let current: Observation | undefined;let codeStarted=false,codeCompleted=false,registeredHang:string|undefined,declaredWaitFailure=false,blockingCheckpoint:string|undefined;
    try {
      if(this.traffic?.beginCase)await withAbort(this.traffic.beginCase(),this.signal);
      const first=testCase.steps[0]?.action,independent=testCase.mode==='code'||first?.type==='agent'||first?.type==='tap_visual'||first?.type==='tap_image'||first?.type==='observe'&&first.request?.image==='screen'||(first?.type==='tap'||first?.type==='fill')&&Boolean(first.visualFallback||first.ocrFallback);
      current = await this.start(deadline, this.spec.restartApp&&(!testCase.execution?.serialGroup||!this.startedSerialGroups.has(testCase.execution.serialGroup)), testCase.id,independent?{screenshot:false,tree:false}:undefined);
      if(testCase.execution?.serialGroup)this.startedSerialGroups.add(testCase.execution.serialGroup);
      if(testCase.mode==='code'){
        if(!this.executeCode)throw new ActionRejectedError('Code tests must be run from their source through vilox test');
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
            if(error instanceof TargetWaitError&&error.diagnostic.reason==='failure_condition')declaredWaitFailure=true;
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
            observe:options=>queued(async()=>{if(Date.now()>=deadline)throw new ActionRejectedError('Test deadline reached');current=await this.observe({screenshot:options?.screenshot===true,tree:options?.tree??true,completeTree:options?.completeTree===true,request:options?.request},deadline);if(options?.scope!=='device'&&current.appId!==this.spec.appId)throw new ActionRejectedError('Locator observation belongs to another foreground App');return current;}),
            snapshot:input=>queued(async()=>{const value=await this.snapshot(input,deadline);current=value.observation;return value;}),
            query:request=>queued(async()=>{
              if(!this.agentModel?.query||!this.project)throw new ActionRejectedError('Observation query requires an explicitly configured insight model');
              current=await this.observeForModel(deadline);if(current.appId!==this.project.appId)throw new ActionRejectedError('Observation query belongs to another foreground App');const started=performance.now(),identity=this.agentModel.identities?.insight??this.agentModel.identity;
              await this.collector.action('model_call_started',{role:'insight',caseId:testCase.id,identity,instruction:request.instruction});
              try{const result=await withAbort(this.agentModel.query(this.collector.secrets.modelInput({project:{appId:this.project.appId,platform:this.project.platform},instruction:request.instruction,schema:request.schema,observation:modelObservation(current,this.collector.secrets.pixelsAllowed,this.latestScreenText)}),this.signal),this.signal);this.signal.throwIfAborted();
                const safe=this.collector.secrets.redact(result);await this.collector.action('model_call_completed',{role:'insight',caseId:testCase.id,durationMs:performance.now()-started,identity,...this.agentModel.telemetry?.(),result:safe});return safe;
              }catch(error){await this.collector.action('model_call_failed',{...this.agentModel?.telemetry?.(),role:'insight',caseId:testCase.id,durationMs:performance.now()-started,identity,error:error instanceof Error?error.message:String(error)});throw error;}
            }),
            locate:input=>queued(async()=>{const result=await this.locateVisual(input,deadline);current=result.observation;return result.target;}),
            screenText:input=>queued(async()=>{const read=await this.readScreenText(input,deadline);current=read.observation;return read.result;}),
            screenTextConditions:input=>queued(async()=>{const read=await this.readTextConditions(ScreenTextConditionsRequestSchema.parse(input),deadline);current=read.observation??current;return read.conditions;}),
            locateScreenText:input=>queued(async()=>{const read=await this.locateScreenText(input,deadline);current=read.observation;if(read.decision.status!=='found')throw new ActionRejectedError('Screen text '+read.decision.status+': '+read.decision.reason);return read.decision.target;}),
            screenTextInput:input=>queued(async()=>{if(toolContext.getStore()?.effect==='read')throw new ActionRejectedError('Read-only Agent tools cannot dispatch screen text input');current=await this.performScreenTextInput(input,TestStepSchema.parse({id:`step_${++sequence}`,title:'Screen text input',action:{type:'observe',request:{image:'screen'}}}),deadline);}),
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
              }catch(error){await this.collector.action('model_call_failed',{...this.agentModel?.telemetry?.(),role:'insight',caseId:testCase.id,durationMs:performance.now()-started,identity,temporal:true,error:error instanceof Error?error.message:String(error)});throw error;}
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
              if(check.kind!=='ui_locator'&&check.kind!=='visual'&&check.kind!=='screenshot'&&check.kind!=='screen_text_present'&&!this.verdicts.needsNetwork(check))current=await this.observe({screenshot:false,tree:true});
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
          if (checkpoints.length) {
            const evaluated=await this.evaluateChecks(checkpoints,current,checkResults,deadline);current=evaluated.observation;
            for(const result of evaluated.results)await this.collector.action('check_completed',{caseId:testCase.id,result});
            const stopped=evaluated.results.find(result=>result.verdict!=='passed');
            if(stopped){blockingCheckpoint=stopped.checkId;throw new AssertionFailure(stopped);}
          }
        }
        const finalChecks=testCase.checks.filter(check=>check.phase==='final');
        // Locator and OCR assertions acquire their own fresh phase snapshots.
        // Pure network assertions do not need a native tree to enter this phase.
        if(finalChecks.length&&finalChecks[0]!.kind!=='ui_locator'&&!finalChecks.every(check=>check.kind==='screen_text_present'||this.verdicts.needsNetwork(check)))current=await this.observe({screenshot:false,tree:true});
        current=(await this.evaluateChecks(finalChecks,current,checkResults,deadline)).observation;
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
      const waitFailed=declaredWaitFailure||error instanceof TargetWaitError&&error.diagnostic.reason==='failure_condition';
      // A child read can reject at the same deadline before the case abort timer fires.
      const timedOut=Date.now()>=deadline||this.caseBudget.expired||this.caseBudget.signal.reason instanceof BudgetExceededError&&this.caseBudget.signal.reason.phase===this.caseBudget.phase;
      const codeCleanup=!codeStarted||codeCompleted?'complete' as const:error instanceof CodeExecutionError?error.cleanup:'unknown' as const;
      return {
        caseId: testCase.id,
        scenarioId: scenario?.id ?? null,
        status: 'blocked',
        verdict: unknown||(testCase.mode==='code'&&codeCleanup!=='complete')?'inconclusive':timedOut||asserted||waitFailed?'failed':error instanceof AssertionFailure?error.result.verdict:rejected?'blocked':'inconclusive',
        checks: testCase.mode==='code'?[...checkResults.values()]:testCase.checks.map(check=>checkResults.get(check.id)??({checkId:check.id,verdict:'blocked' as const,description:check.description,expected:check.expected,evidenceIds:[],reason:blockingCheckpoint?'Check was not reached after checkpoint '+blockingCheckpoint:'Check was not reached'})),
        error: this.collector.secrets.text(error instanceof Error ? error.message : String(error)),
        ...(testCase.mode==='code'?{codeCleanup}:{}),
        ...(unknown ? {outcome: 'action_unknown' as const} : {}),
      };
    } finally {this.caseBudget.close();this.caseBudget=undefined;}
  }
}
