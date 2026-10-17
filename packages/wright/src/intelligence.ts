import {testDefinitionHash} from './runtime-binding.js';
import {AgentProgressGuard} from './agent.js';
import {ActionRejectedError, type Driver} from '@vilox/device/integration';
import type {Device,Observation} from '@vilox/device/protocol';
import {
  CaseSchema,toProjectInput,freezeRunProject,
  ExplorationDecisionSchema,
  ExplorationInputSchema,
  ExplorationTraceSchema,
  FreezeExplorationInputSchema,
  RunSpecSchema,
  TestPlanSchema,
  TestRequestSchema,
  type ExplorationInput,
  type ExplorationTrace,
  type FreezeExplorationInput,
  type Project,
  type StepAction,
  type TestPlan,
  type TestRequest,
} from './contracts.js';
import {withAbort} from './execution.js';
import {focusedModelObservation,modelObservation,resolveFocusedVisualAction,type ModelObservation} from './observation.js';
import {digest, id} from './identity.js';
import type {ExplorationModel} from './model.js';
import type {TestProfile} from './profile.js';
import type {DeviceAllocator} from '@vilox/device/integration';
import {CaseExecutor, EvidenceCollector, UnknownActionOutcomeError, VerdictEngine, type ArtifactStore} from './runtime.js';
import {LocalDeviceAllocator,DeviceSession,OwnedDeviceAcquisition} from '@vilox/device/integration';
import {boundedModelContext} from './model-context.js';
import {z} from 'zod';
import {ScreenTextReadRequestSchema,ScreenTextLocateRequestSchema,projectScreenText} from './screen-text.js';
import type {ScreenTextProviderFactory} from './runtime-ports.js';
import {ExecutionBudget} from './budget.js';
import {createExplorationGraph,finalizeExplorationGraph,recordExplorationEdge,recordExplorationFailure,recordExplorationObservation} from './exploration-graph.js';

export interface ExplorationCoordinatorOptions { screenTextProviderFactory?:ScreenTextProviderFactory; deviceAllocator?: DeviceAllocator;signal?:AbortSignal;traceId?:string;onCleanupPending?:(id:string,device:Device,completion:Promise<void>)=>void;onCleanupFailure?:(id:string,session:DeviceSession)=>void }

export class ExplorationCoordinator {
  private readonly devices: DeviceAllocator;
  constructor(private readonly store: ArtifactStore, private readonly profile: TestProfile, private readonly model: ExplorationModel, private readonly options: ExplorationCoordinatorOptions = {}) {
    this.devices = options.deviceAllocator ?? new LocalDeviceAllocator();
  }

  async explore(raw: ExplorationInput, project: Project): Promise<ExplorationTrace> {
    project=freezeRunProject(project);
    const input = ExplorationInputSchema.parse(raw);
    this.profile.validateProject(project);
    if (input.projectId !== project.id) throw new Error('Exploration belongs to another project');
    const phoneStop=new AbortController(),parent=this.options.signal?AbortSignal.any([this.options.signal,phoneStop.signal]):phoneStop.signal;
    const overall=new ExecutionBudget('exploration',input.timeoutMs,parent),discovery=new ExecutionBudget('exploration device discovery',input.allocationTimeoutMs,overall.signal);
    let devices:Device[];
    try{devices=await withAbort(this.devices.list(),discovery.signal);}catch(error){overall.close();throw error;}finally{discovery.close();}
    const device = devices.find(candidate => candidate.id === input.deviceId);
    if (!device || device.status !== 'device') {overall.close();throw new Error(`Selected device is not ready: ${input.deviceId}`);}
    if (device.platform !== project.platform) {overall.close();throw new Error('Selected device platform differs from the project');}
    const traceId = this.options.traceId??id('exploration'), startedAt = new Date().toISOString(), deadline = overall.deadline;
    const collector = new EvidenceCollector(this.store, traceId), steps: ExplorationTrace['steps'] = [], graph=createExplorationGraph();
    const observationIds: string[] = [];
    let driver: Driver | undefined, owner:DeviceSession|undefined, current: Observation | undefined,acquisition:OwnedDeviceAcquisition|undefined,currentNodeId:string|undefined;
    let status: ExplorationTrace['status'] = 'blocked', summary: string | undefined, reason: string | undefined;
    const cleanupErrors: unknown[] = [];
    try {
      await this.store.event(traceId, 'exploration_started', {projectId: project.id, device, goal: input.goal, limits: {maxDecisions: input.maxDecisions, maxActions: input.maxActions, timeoutMs: input.timeoutMs,allocationTimeoutMs:input.allocationTimeoutMs,setupTimeoutMs:input.setupTimeoutMs,cleanupTimeoutMs:input.cleanupTimeoutMs}});
      overall.check();
      const allocation=new ExecutionBudget('exploration allocation',input.allocationTimeoutMs,overall.signal);
      try{acquisition=new OwnedDeviceAcquisition(this.devices,this.store,device,{signal:allocation.signal});owner=await withAbort(acquisition.result,allocation.signal);allocation.check();}finally{allocation.close();}
      driver=owner!.trackedDriver;
      driver.controlSignal?.addEventListener('abort',()=>phoneStop.abort(driver!.controlSignal!.reason),{once:true});
      const setup=new ExecutionBudget('exploration setup',input.setupTimeoutMs,overall.signal);
      try{if(driver.runTask)await setup.step(()=>driver!.runTask!({id:traceId,title:input.goal.slice(0,200),appId:project.appId,phase:'exploring'}));if(driver.prepare)await setup.step(()=>driver!.prepare!());if(driver.appIdentity)await this.store.event(traceId,'app_identity',await setup.step(()=>driver!.appIdentity!(project.appId,{strong:true})));}finally{setup.close();}
      const spec = RunSpecSchema.parse({
        id: id('explore_run'), projectId: project.id, planId: traceId, caseIds: ['intelligent_exploration'], deviceId: device.id,
        appId: project.appId, platform: project.platform, captureNetwork: false, captureVideo: false, restartApp: input.restartApp,
        caseTimeoutMs:input.timeoutMs,caseMaxActions:input.maxActions,createdAt:startedAt,
      });
      const executor = new CaseExecutor(driver, collector, new VerdictEngine(this.profile), spec,undefined,undefined,project,this.profile,this.model,undefined,overall.signal,undefined,owner!.ownership,this.options.screenTextProviderFactory?.(owner!.ownership));
      await executor.start(deadline, input.restartApp,undefined,{screenshot:false,tree:false});
      current = await executor.observeForModel(deadline);
      observationIds.push(current.id);currentNodeId=recordExplorationObservation(graph,current);
      const textTools=this.options.screenTextProviderFactory?[{name:'screen_text.read',description:'Read fresh literal OCR with explicit config. Data has screen_text authority only, never native coverage or business verdict.',effect:'read' as const,parameters:z.toJSONSchema(ScreenTextReadRequestSchema),result:{type:'object'}},{name:'screen_text.locate',description:'Read and locate one literal OCR candidate with explicit config and confidence. Exploration location is read-only; controlled OCR input belongs to SDK or Case execution.',effect:'read' as const,parameters:z.toJSONSchema(ScreenTextLocateRequestSchema),result:{type:'object'}}]:[];
      const history: {action: unknown; outcome: 'completed';result?:unknown}[] = [],progress=new AgentProgressGuard();let presented:ModelObservation=modelObservation(current);
      for (let decisionIndex = 0; decisionIndex < input.maxDecisions; decisionIndex++) {
        overall.check();
        const remaining = deadline - Date.now();
        if (remaining <= 0) { reason = 'Exploration deadline reached';recordExplorationFailure(graph,{kind:'deadline',reason,observationId:current?.id,decisionIndex});break; }
        const modelSignal=AbortSignal.any([overall.signal,AbortSignal.timeout(Math.max(1,remaining))]);
        const modelContext=boundedModelContext(project,presented,history);
        const started=performance.now();await this.store.event(traceId,'model_call_started',{role:'actor',identity:this.model.identity});
        let decision:ReturnType<typeof ExplorationDecisionSchema.parse>;
        try{decision = ExplorationDecisionSchema.parse(await withAbort(this.model.decide({
          project, goal: input.goal, constraints: input.constraints,tools:textTools.length?textTools:undefined,
          ...modelContext, remainingDecisions: input.maxDecisions - decisionIndex, remainingActions: input.maxActions - executor.actionCount,
          profileInstructions: this.profile.planningInstructions(project),
        },modelSignal),modelSignal));}
        catch(error){await this.store.event(traceId,'model_call_failed',{role:'actor',identity:this.model.identity,durationMs:performance.now()-started,...this.model.telemetry?.(),error:String(error)});throw error;}
        overall.check();
        await this.store.event(traceId,'model_call_completed',{role:'actor',identity:this.model.identity,durationMs:performance.now()-started,...this.model.telemetry?.()});
        await this.store.event(traceId, 'exploration_decision', {index: decisionIndex, decision});
        if(decision.status==='focus'){presented=await focusedModelObservation(current,presented,decision);await collector.visualFocus(current.id,presented);continue;}
        if(decision.status==='observe'){current=await executor.performAction(`observe_${decisionIndex}`,decision.reason,{type:'observe',screenshot:decision.screenshot,tree:true},current,deadline);presented=modelObservation(current);observationIds.push(current.id);currentNodeId=recordExplorationObservation(graph,current);continue;}
        if (decision.status === 'done') { status = 'completed'; summary = decision.summary; break; }
        if (decision.status === 'blocked') { status = 'blocked'; reason = decision.reason;recordExplorationFailure(graph,{kind:'blocked',reason,observationId:current.id,decisionIndex});break; }
        if(decision.status==='replan')throw new ActionRejectedError('Exploration has no frozen plan; use a planned Agent task to revise a plan');
        if(decision.status==='tool'){
          if(!textTools.some(tool=>tool.name===decision.name))throw new ActionRejectedError('This exploration exposes only screen text read/locate; no input tool was invoked');
          const intent=await collector.action('exploration_tool_started',{index:decisionIndex,name:decision.name,input:decision.input});let result:unknown;
          try{
            if(decision.name==='screen_text.read'){const read=await executor.readScreenTextForModel(ScreenTextReadRequestSchema.parse(decision.input),deadline);current=read.observation;result=projectScreenText(read.result);}
            else{const read=await executor.locateScreenTextForModel(ScreenTextLocateRequestSchema.parse(decision.input),deadline);current=read.observation;result=read.decision;}
            overall.check();observationIds.push(current.id);currentNodeId=recordExplorationObservation(graph,current);presented=executor.screenTextModelObservation(current);history.push({action:{type:'tool',name:decision.name,input:decision.input},outcome:'completed',result});
            await collector.action('exploration_tool_completed',{intentId:intent.id,name:decision.name,result});continue;
          }catch(error){await collector.action('exploration_tool_failed',{intentId:intent.id,name:decision.name,error:String(error),dispatched:false});throw error;}
        }
        const proposed=resolveFocusedVisualAction(decision.action,presented);progress.check(proposed,current);
        const beforeFrame=current,beforeNodeId=currentNodeId??recordExplorationObservation(graph,current);
        const stepId = `step_${decisionIndex + 1}`, before = current.id, stepStartedAt = new Date().toISOString();
        current = await executor.performAction(stepId, decision.rationale, proposed as StepAction, current, deadline);
        progress.record(proposed,beforeFrame);presented=modelObservation(current);
        observationIds.push(current.id);
        const endedAt=new Date().toISOString(),afterNodeId=recordExplorationObservation(graph,current);
        steps.push({id: stepId, action: proposed, rationale: decision.rationale, beforeObservationId: before, afterObservationId: current.id, startedAt: stepStartedAt, endedAt});
        recordExplorationEdge(graph,{fromNodeId:beforeNodeId,toNodeId:afterNodeId,stepId,action:proposed,rationale:decision.rationale,durationMs:Date.parse(endedAt)-Date.parse(stepStartedAt)});currentNodeId=afterNodeId;
        history.push({action: proposed, outcome: 'completed'});
      }
      if (status !== 'completed' && !reason) { reason = 'Exploration decision budget exhausted';recordExplorationFailure(graph,{kind:'blocked',reason,observationId:current?.id,decisionIndex:input.maxDecisions}); }
    } catch (error) {
      if (error instanceof UnknownActionOutcomeError) status = 'unknown';
      else if (overall.signal.aborted || error instanceof ActionRejectedError) status = 'blocked';
      else status = 'unknown';
      reason = error instanceof Error ? error.message : String(error);
      recordExplorationFailure(graph,{kind:status==='unknown'?'unknown':'error',reason,observationId:current?.id});
      await this.store.event(traceId, 'exploration_failed', {status, reason});
    } finally {
      if(acquisition)try{const pending=!acquisition.settled,closing=acquisition.close({timeoutMs:input.cleanupTimeoutMs,onCleanupFailure:async(session,error)=>{this.options.onCleanupFailure?.(traceId,session);await this.store.event(traceId,'exploration_cleanup_failed',{sessionId:session.id,error:String(error)});}});if(pending)this.options.onCleanupPending?.(traceId,device,acquisition.cleanupCompletion!);await closing;}catch(error){cleanupErrors.push(error);}
      overall.close();
    }
    if (cleanupErrors.length) {
      status = 'unknown';
      reason = [reason, ...cleanupErrors.map(error => error instanceof Error ? error.message : String(error))].filter(Boolean).join('; ');
      recordExplorationFailure(graph,{kind:'unknown',reason,observationId:current?.id});
    }
    const trace = ExplorationTraceSchema.parse({
      id: traceId, projectId: project.id, projectSnapshot:toProjectInput(project), project: {appId: project.appId, platform: project.platform, profileId: project.profileId}, device,
      goal: input.goal, constraints: input.constraints, status, steps,screenshots:collector.screenshots, observationIds: [...new Set([...observationIds, ...collector.observationIds])], graph:finalizeExplorationGraph(graph,observationIds.length),
      summary, reason, startedAt, endedAt: new Date().toISOString(), cleanup: cleanupErrors.length ? {status: 'failed', reason} : {status: 'complete'},
    });
    await this.store.put('explorations', trace.id, trace, true);
    await this.store.event(trace.id, 'exploration_finished', {status: trace.status, stepCount: trace.steps.length, cleanup: trace.cleanup});
    return trace;
  }
}

export function freezeExploration(raw: FreezeExplorationInput, trace: ExplorationTrace, project: Project, profile: TestProfile): {request: TestRequest; plan: TestPlan} {
  const input = FreezeExplorationInputSchema.parse(raw);
  profile.validateProject(project);
  if(trace.projectSnapshot&&digest(trace.projectSnapshot)!==digest(toProjectInput(project)))throw new Error('Frozen exploration project differs from the supplied configuration');
  if (trace.id !== input.explorationId || trace.projectId !== project.id || trace.project.appId !== project.appId || trace.project.platform !== project.platform || trace.project.profileId !== project.profileId) throw new Error('Exploration identity differs from the selected project');
  if (trace.status !== 'completed' || trace.cleanup.status !== 'complete' || !trace.steps.length) throw new Error('Only a completed, clean exploration with acknowledged actions can be frozen');
  const testCase = CaseSchema.parse({
    id: `case_${trace.id.slice(-12)}`, title: input.title, goal: trace.goal, platform: project.platform, profileData: undefined,
    preconditions: [], constraints: trace.constraints,
    steps: trace.steps.map(step => {const action=step.action;if(action.type!=='tap_visual')return{id:step.id,title:step.rationale,action};const image=trace.screenshots[step.beforeObservationId];if(!image||image.sha256!==action.imageHash||action.observationId!==step.beforeObservationId)throw new Error('Visual exploration cannot freeze without its exact screenshot anchor');return{id:step.id,title:step.rationale,action:{type:'tap_image',reference:image.path,imageHash:image.sha256,x:action.x,y:action.y}};}),
    checks: input.checks, sourceIds: input.sourceIds, unresolved: [],
  });
  profile.validateCase(testCase);
  const createdAt = new Date().toISOString(), request = TestRequestSchema.parse({
    id: id('request'), projectId: project.id, title: input.title, goal: trace.goal, constraints: trace.constraints,
    sourceIds: input.sourceIds, cases: [testCase], createdAt,
  });
  const plan = TestPlanSchema.parse({
    id: id('plan'), requestId: request.id, projectId: project.id,projectSnapshot:toProjectInput(project),
    project: {appId: project.appId, platform: project.platform, profileId: project.profileId}, title: input.title, cases: [testCase],
    sourceHash: digest({explorationId: trace.id, steps: trace.steps, checks: input.checks, sourceIds: input.sourceIds}), createdAt,
  });
  return {request, plan:TestPlanSchema.parse({...plan,definition:{hash:testDefinitionHash(plan,request.purpose,request.requirements),purpose:request.purpose,requirements:request.requirements}})};
}
