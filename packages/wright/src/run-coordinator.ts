import {definitionProject,verifyTestDefinition,ExecutionReceiptSchema} from './runtime-binding.js';
import {semanticAppIdentity} from './batch-preparation.js';
import {ExecutionBudget} from './budget.js';
import {diagnosticOperation, EnvironmentTransaction, ActionRejectedError, verifiedAppContent, establishedRuntimeContext, LocalDeviceAllocator, DeviceSession, OwnedDeviceAcquisition, type DeviceAllocator, type DeviceReservation, type Driver, } from '@vilox/device/integration';
import type {Device} from '@vilox/device/protocol';
import {toProjectInput, freezeRunProject, RunAttemptSchema, RunSpecSchema, aggregate, type EvidenceBundle, type NetworkObservation, type Project, type RunSpec, type Scenario, type TestPlan, type TestReport, } from './contracts.js';
import {digest, id} from './identity.js';
import type {ExplorationModel} from './model.js';
import type {TestProfile} from './profile.js';
import {type GroundingModel, type ObservationQuerier, type ObservationReviewer, type TimelineQuerier} from './model.js';
import {withAbort, type CodeExecutor} from './execution.js';

import {FixtureCompiler} from './planning.js';
import {EvidenceCollector} from './evidence.js';
import {VerdictEngine} from './verdict.js';
import {CaseExecutor} from './case-executor.js';
import {ReportBuilder} from './reporting.js';
import {CaseTrafficScope} from './traffic.js';
import type {ArtifactStore, RunCoordinatorOptions, TrafficProvider} from './runtime-ports.js';
import {MockAdmissionExecutionError,verifyMockAdmission} from './network-admission.js';

export class RunCoordinator {
  private readonly reservation?:DeviceReservation;
  private readonly session?:DeviceSession;
  private readonly batchId?:string;
  private readonly batchEnvironment?:RunCoordinatorOptions['batchEnvironment'];
  private readonly batchPreparation?:RunCoordinatorOptions['batchPreparation'];
  private readonly environmentSignature?:string;
  private readonly mockAdmission?:RunCoordinatorOptions['mockAdmission'];
  private readonly deviceAllocator: DeviceAllocator;
  private readonly fixtureCompiler: FixtureCompiler;
  private readonly verdictEngine: VerdictEngine;
  private readonly reportBuilder: ReportBuilder;
  private readonly trafficFactory?: RunCoordinatorOptions['trafficFactory'];
  private readonly secretResolver: NonNullable<RunCoordinatorOptions['secretResolver']>;
  private readonly model?:ExplorationModel & Partial<ObservationReviewer&ObservationQuerier&TimelineQuerier&GroundingModel>;
  private readonly executeCode?:CodeExecutor;
  private readonly screenTextProviderFactory?:RunCoordinatorOptions['screenTextProviderFactory'];
  private readonly signal:AbortSignal;
  private readonly onCleanupPending?:RunCoordinatorOptions['onCleanupPending'];
  private readonly onCleanupFailure?:RunCoordinatorOptions['onCleanupFailure'];

  constructor(private readonly store: ArtifactStore, private readonly profile: TestProfile, options: RunCoordinatorOptions = {}) {
    this.deviceAllocator = options.deviceAllocator ?? new LocalDeviceAllocator();
    this.fixtureCompiler = options.fixtureCompiler ?? new FixtureCompiler(profile);
    this.verdictEngine = options.verdictEngine ?? new VerdictEngine(profile);
    this.reportBuilder = options.reportBuilder ?? new ReportBuilder();
    this.trafficFactory = options.trafficFactory;
    this.secretResolver=options.secretResolver??(()=>undefined);
    if(options.reservation&&options.session)throw new Error('A run cannot own both a reservation and a batch session');
    this.reservation=options.reservation;this.session=options.session;this.batchId=options.batchId;this.environmentSignature=options.environmentSignature;
    this.mockAdmission=options.mockAdmission;
    if(options.batchEnvironment&&(!options.session||options.batchEnvironment.sessionId!==options.session.id||options.batchEnvironment.batchId!==options.batchId))throw new Error('A shared environment requires its exact batch-owned device session');
    this.batchEnvironment=options.batchEnvironment;
    if(options.batchPreparation&&(options.batchPreparation.sessionId!==options.session?.id||options.batchPreparation.batchId!==options.batchId))throw new Error('Preparation reuse requires the exact batch-owned device session');
    this.batchPreparation=options.batchPreparation;
    this.model=options.model;
    this.executeCode=options.executeCode;
    this.screenTextProviderFactory=options.screenTextProviderFactory;
    this.signal=options.signal??new AbortController().signal;
    this.onCleanupFailure=options.onCleanupFailure;this.onCleanupPending=options.onCleanupPending;
  }

  async run(input: RunSpec, project: Project, plan: TestPlan, scenario?: Scenario, baseline?: TestReport): Promise<TestReport> {
    project=freezeRunProject(project);
    plan=structuredClone(plan);scenario=scenario?structuredClone(scenario):undefined;
    const snapshot=toProjectInput(project);
    if(input.projectSnapshot&&digest(input.projectSnapshot)!==digest(snapshot)||plan.projectSnapshot&&digest(definitionProject(plan.projectSnapshot))!==digest(definitionProject(snapshot)))throw new Error('Frozen run business configuration differs from the supplied project');
    if(input.definitionHash&&input.definitionHash!==verifyTestDefinition(plan))throw new Error('Execution differs from the frozen TestDefinition');
    const spec=RunSpecSchema.parse({...input,projectSnapshot:snapshot}),budget=new ExecutionBudget('suite',spec.suiteTimeoutMs,this.signal);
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
    if(cases.some(testCase=>testCase.mode==='code')&&!this.executeCode)throw new ActionRejectedError('Code tests require their source configuration; use vilox test');
    if(scenario||spec.mockAdmission||this.mockAdmission){
      await this.store.put('run-specs',spec.id,spec,true);
      try{
        signal.throwIfAborted();
        if(!scenario)throw new MockAdmissionExecutionError('unexpected_admission');
        if(!spec.mockAdmission||!this.mockAdmission)throw new MockAdmissionExecutionError('missing_admission');
        const admitted=verifyMockAdmission(this.mockAdmission,{plan,project,scenario,caseIds:spec.caseIds,runtimeId:this.environmentSignature??''});
        if(spec.mockAdmission.id!==admitted.id||spec.mockAdmission.hash!==admitted.hash)throw new MockAdmissionExecutionError('reference_binding_mismatch',{id:admitted.id,hash:admitted.hash},admitted.status);
      }catch(error){
        await this.store.event(spec.id,'mock_admission_rejected',{mockAdmission:spec.mockAdmission,code:error instanceof MockAdmissionExecutionError?error.code:signal.aborted?'cancelled':'invalid_admission',admissionStatus:error instanceof MockAdmissionExecutionError?error.admissionStatus:undefined});
        throw error;
      }
    }
    signal.throwIfAborted();
    const discovery=new ExecutionBudget('device discovery',spec.allocationTimeoutMs,signal);let listed:Device[];try{listed=this.session?[this.session.device]:await withAbort(this.deviceAllocator.list(),discovery.signal);}finally{discovery.close();}
    const selected = listed.find(device => device.id === spec.deviceId);
    if (!selected || selected.status !== 'device') throw new Error(`Selected device is not ready: ${spec.deviceId}`);
    if (selected.platform !== spec.platform) throw new Error('Selected device platform differs from RunSpec');

    const attempt = RunAttemptSchema.parse({
      id: id('attempt'),
      specId: spec.id,
      projectId: project.id,
      planId: plan.id,
      mockAdmission:spec.mockAdmission,
      device: selected,
      status: 'running',
      verdict: 'inconclusive',
      results: [],
      startedAt: new Date().toISOString(),
    });
    await this.store.put('run-specs', spec.id, spec, true);
    await this.store.put('run-attempts', attempt.id, attempt);
    const collector = new EvidenceCollector(this.store, attempt.id);
    await this.store.event(attempt.id, 'attempt_started', {specId: spec.id, planId: plan.id, device: selected,mockAdmission:spec.mockAdmission});
    if(spec.mockAdmission)await collector.action('mock_admission_verified',{mockAdmission:spec.mockAdmission,runtimePreparationRequired:true,businessAcceptance:'not_evaluated'});
    if(this.batchId)await collector.action('batch_joined',{batchId:this.batchId,sessionId:this.session?.id});

    let owner:DeviceSession|undefined;
    let driver: Driver | undefined;
    let appIdentity:Record<string,unknown>|undefined;
    let runtimeContext:Record<string,unknown>|undefined;
    let traffic: TrafficProvider | undefined;
    let recording: import('@vilox/device/integration').Recording | undefined;
    let network: NetworkObservation | undefined;
    let executionReceiptId:string|undefined;
    let networkSupported = Boolean(this.trafficFactory);
    const media:{video:EvidenceBundle['completeness']['video']}={video:spec.captureVideo?'partial':'not_requested'};
    const cleanupErrors: unknown[] = [];
    let acquisition:OwnedDeviceAcquisition|undefined;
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
        if(this.session){budget.check();owner=this.session;return;}
        acquisition=new OwnedDeviceAcquisition(this.deviceAllocator,this.store,selected,{signal:budget.signal,reservation:this.reservation});
        owner=await acquisition.result;budget.check();
      });
      driver=owner!.trackedDriver;
      if(driver.controlSignal)signal=AbortSignal.any([signal,driver.controlSignal]);
      await owner!.addCleanup('observation_evidence:'+attempt.id,()=>collector.drainObservations(),attempt.id);
      await phase('setup',spec.setupTimeoutMs,async budget=>{
      if(driver!.runTask)await budget.step(()=>driver!.runTask!({id:attempt.id,title:plan.title,appId:spec.appId,phase:'preparing'}));
      if(this.batchPreparation){const preparation=await budget.step(()=>this.batchPreparation!.prepare());await collector.action('native_preparation_verified',preparation);}
      else if(driver!.prepare)await budget.step(()=>driver!.prepare!());
      if(this.batchEnvironment){const prepared=await budget.step(()=>owner!.run(()=>this.batchEnvironment!.prepare(spec.environment,budget.signal)));if(prepared)await collector.action('environment_prepared',prepared);}
      else if(spec.environment){const environment=new EnvironmentTransaction(selected,owner!.driver);await owner!.addCleanup(this.session?'environment:'+attempt.id:'environment',async()=>{try{const restored=await environment.close();await collector.action('environment_restored',restored);}catch(error){await collector.action('environment_restore_failed',{error:String(error)});throw error;}},attempt.id);const prepared=await budget.step(()=>owner!.run(()=>environment.apply(spec.environment!,budget.signal)));await collector.action('environment_prepared',prepared);}
      if(driver!.runtimeContext){
        let context:Record<string,unknown>|undefined,collected=false;
        try{context=await budget.step(()=>driver!.runtimeContext!(spec.appId));collected=true;}
        catch(error){budget.check();if(owner!.pendingWork>0)throw error;await collector.action('runtime_context_unavailable',{reason:'native_read_failed',error:String(error),cacheEligible:false});collector.warn('Native runtime context could not be established; Agent cache is disabled');}
        if(collected){const known=Boolean(context&&typeof context==='object'&&!Array.isArray(context)&&establishedRuntimeContext(context,selected));await collector.action('runtime_context',{context:context??null,cacheEligible:known});if(known)runtimeContext=structuredClone(context!);else collector.warn('Native runtime context is incomplete; Agent cache is disabled');}
      }else{await collector.action('runtime_context_unavailable',{reason:'unsupported',cacheEligible:false});collector.warn('Platform driver does not expose native runtime context; Agent cache is disabled');}
      if (driver!.appIdentity) {
        const identity = await budget.step(()=>driver!.appIdentity!(spec.appId, {strong: true}));appIdentity=identity;
        await this.store.event(attempt.id, 'app_identity', identity);
      } else collector.warn('Platform driver does not expose installed build identity');
      if(this.batchPreparation){const prepared=this.batchPreparation.verify(digest({appId:spec.appId,environment:spec.environment??null}),appIdentity,runtimeContext);await collector.action('batch_preparation_bound',prepared);}
      if (spec.captureNetwork) {
        budget.check();traffic=this.trafficFactory?.(this.store,attempt.id,selected,owner!.driver,project,scenario);networkSupported=Boolean(traffic);
        if(!traffic)throw new ActionRejectedError('Requested network capture has no provider for this device');
        await budget.step(()=>owner!.addCleanup(this.session?'network:'+attempt.id:'network',()=>traffic!.close(),attempt.id));
        await budget.step(()=>owner!.run(()=>traffic!.start()));
      }
      if (spec.captureVideo) {
        if(driver!.recordingSupported===false){media.video='unsupported';throw new ActionRejectedError('Requested recording is unsupported by this native driver');}
        budget.check();recording=owner!.driver.createRecording(this.store,attempt.id);
        await budget.step(()=>owner!.addCleanup(this.session?'recording:'+attempt.id:'recording',async()=>{
          const result=await recording!.stop();collector.addArtifacts(result.artifacts);media.video=result.completeness;
          if(result.completeness!=='complete'){collector.warn(result.reason??'Recording is incomplete');attempt.error=result.reason??'Requested recording is incomplete';}
        },attempt.id,()=>recording!.quiesce()));
        await budget.step(()=>owner!.run(()=>recording!.start()));
      }
      if(cases.some(testCase=>testCase.mode==='code')&&this.executeCode?.prepare)await budget.step(()=>this.executeCode!.prepare!(owner!.ownership,budget.signal));
      });
      executionReceiptId=id('execution_receipt');
      await this.store.put('execution-receipts',executionReceiptId,ExecutionReceiptSchema.parse({id:executionReceiptId,attemptId:attempt.id,definitionHash:verifyTestDefinition(plan),runtimeBindingId:spec.runtimeBindingId,runtimeBindingHash:spec.runtimeBindingHash,hostRuntime:this.environmentSignature,mockAdmission:spec.mockAdmission,deviceId:selected.id,deviceSessionId:owner!.id,controlConnection:owner!.device.connection,appIdentity:appIdentity??null,runtimeContext:runtimeContext??null,installationContentVerified:Boolean(appIdentity&&verifiedAppContent(appIdentity)),network:traffic?.receipt?.()??null,createdAt:new Date().toISOString()}),true);
      await collector.action('execution_bound',{executionReceiptId,definitionHash:verifyTestDefinition(plan),runtimeBindingId:spec.runtimeBindingId,mockAdmission:spec.mockAdmission,installationContentVerified:Boolean(appIdentity&&verifiedAppContent(appIdentity))});
      const caseTraffic=traffic?new CaseTrafficScope({start:()=>traffic!.start(),snapshot:()=>owner!.run(()=>traffic!.snapshot()),close:()=>traffic!.close()}):undefined;
      const executor = new CaseExecutor(driver, collector, this.verdictEngine, spec, caseTraffic,name=>this.secretResolver(name,project),project,this.profile,this.model,this.executeCode,signal,this.environmentSignature&&appIdentity&&verifiedAppContent(appIdentity)&&runtimeContext?digest({host:this.environmentSignature,app:semanticAppIdentity(appIdentity),runtime:runtimeContext,device:{platform:selected.platform,kind:selected.kind,os:selected.osVersion,model:selected.model},source:plan.sourceHash,networkRoute:project.networkRoute??null,scenario:scenario?digest(scenario):null,model:{default:project.model??null,roles:project.modelRoles??null},policy:this.profile.planningInstructions(project)}):undefined,owner!.ownership,this.screenTextProviderFactory?.(owner!.ownership));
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
        const caseStartedAt=new Date().toISOString();await collector.action('case_started',{caseId:testCase.id,title:testCase.title});
        if(driver.runTask)await driver.runTask({id:attempt.id,title:testCase.title,appId:spec.appId,phase:'executing'});
        const result = await executor.execute(testCase, scenario, caseDeadline);
        if(spec.diagnostics){const diagnosticSignal=AbortSignal.any([signal,AbortSignal.timeout(15000)]),until=new Date().toISOString();
          for(const request of [...(spec.diagnostics.performance?[{operation:'perf.sample' as const,metric:'memory' as const}]:[]),...(spec.diagnostics.crashes?[{operation:'crashes.list' as const,since:caseStartedAt,until}]:[])])try{
            if(owner!.pendingWork>0||result.outcome==='action_unknown'||testCase.mode==='code'&&result.codeCleanup!=='complete')throw new ActionRejectedError('Native ownership is unsettled; no diagnostic dispatched');
            diagnosticSignal.throwIfAborted();
            const data=await withAbort(owner!.run(()=>diagnosticOperation(selected,owner!.driver,{...request,deviceId:selected.id,appId:spec.appId},diagnosticSignal,owner!.ownership)),diagnosticSignal);await collector.action('native_diagnostic',{caseId:testCase.id,...data});
            if(request.operation==='crashes.list'&&'records'in data&&Array.isArray(data.records)&&data.records.length){result.verdict='failed';result.error=[result.error,'Native crash, ANR or fatal exception observed in this case window'].filter(Boolean).join('; ');}
          }catch(error){await collector.action('native_diagnostic_unavailable',{caseId:testCase.id,operation:request.operation,error:String(error)});}
        }
        await collector.action('case_completed',{caseId:testCase.id,verdict:result.verdict,codeCleanup:result.codeCleanup,error:result.error});
        attempt.results.push(result);
        if(testCase.execution?.serialGroup&&result.verdict!=='passed')serialFailures.add(testCase.execution.serialGroup);
        if (owner!.pendingWork>0||collector.pendingObservationWork>0||result.outcome === 'action_unknown'||testCase.mode==='code'&&result.codeCleanup!=='complete') {
          const reason=owner!.pendingWork>0?'Previous native work has not settled':collector.pendingObservationWork>0?'Previous observation evidence has not settled':result.outcome==='action_unknown'?'A previous device action has an unknown outcome':'Previous test code cleanup did not complete';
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
      if(traffic&&owner)try{network=await withAbort(owner.run(()=>traffic!.snapshot()),cleanup.signal);}catch(error){
        const unavailable=collector.secrets.text(`Final network evidence unavailable: ${String(error)}`);attempt.error=attempt.error?[attempt.error,unavailable].join('; '):unavailable;collector.warn(unavailable);
        if(attempt.verdict==='passed')attempt.verdict='inconclusive';
      }
      if(acquisition)try{const pending=!acquisition.settled,closing=acquisition.close({timeoutMs:Math.max(1,cleanup.deadline-Date.now()),onCleanupFailure:async(session,error)=>{this.onCleanupFailure?.(attempt.id,session);await collector.action('resource_cleanup_failed',{sessionId:session.id,error:String(error)});}});if(pending)this.onCleanupPending?.(attempt.id,selected,acquisition.cleanupCompletion!);await closing;}catch(error){
        cleanupErrors.push(error);
        if(spec.captureVideo)media.video='partial';
      }
      if(this.session&&owner)try{await owner.cleanupScope(attempt.id,Math.max(1,cleanup.deadline-Date.now()));}catch(error){cleanupErrors.push(error);if(spec.captureVideo)media.video='partial';}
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
    const reportBegan=performance.now(),report = this.reportBuilder.build(attempt, evidence, baseline,plan,executionReceiptId);
    await this.store.put('test-reports', report.id, report, true);
    await this.store.event(attempt.id,'report_persisted',{reportId:report.id,durationMs:performance.now()-reportBegan});
    return report;
  }
}
