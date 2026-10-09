import {ExecutionBudget} from './budget.js';
import {diagnosticOperation, EnvironmentTransaction, ActionRejectedError, verifiedAppContent, establishedRuntimeContext, LocalDeviceAllocator, DeviceSession, OwnedDeviceAcquisition, type DeviceAllocator, type DeviceReservation, type Driver, } from '@vela/device/integration';
import type {Device} from '@vela/device/protocol';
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
  private readonly onCleanupPending?:RunCoordinatorOptions['onCleanupPending'];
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
    this.onCleanupFailure=options.onCleanupFailure;this.onCleanupPending=options.onCleanupPending;
  }

  async run(input: RunSpec, project: Project, plan: TestPlan, scenario?: Scenario, baseline?: TestReport): Promise<TestReport> {
    project=freezeRunProject(project);
    const snapshot=toProjectInput(project);
    if(input.projectSnapshot&&digest(input.projectSnapshot)!==digest(snapshot)||plan.projectSnapshot&&digest(plan.projectSnapshot)!==digest(snapshot))throw new Error('Frozen run project differs from the supplied project configuration');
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
    let runtimeContext:Record<string,unknown>|undefined;
    let traffic: TrafficProvider | undefined;
    let recording: import('@vela/device/integration').Recording | undefined;
    let network: NetworkObservation | undefined;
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
        acquisition=new OwnedDeviceAcquisition(this.deviceAllocator,this.store,selected,{signal:budget.signal,reservation:this.reservation});
        owner=await acquisition.result;budget.check();
      });
      driver=owner!.trackedDriver;
      await phase('setup',spec.setupTimeoutMs,async budget=>{
      if(driver!.prepare)await budget.step(()=>driver!.prepare!());
      if(spec.environment){const environment=new EnvironmentTransaction(selected,owner!.driver);await owner!.addCleanup('environment',async()=>{try{const restored=await environment.close();await collector.action('environment_restored',restored);}catch(error){await collector.action('environment_restore_failed',{error:String(error)});throw error;}},attempt.id);const prepared=await budget.step(()=>owner!.run(()=>environment.apply(spec.environment!,budget.signal)));await collector.action('environment_prepared',prepared);}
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
      const executor = new CaseExecutor(driver, collector, this.verdictEngine, spec, caseTraffic,name=>this.secretResolver(name,project),project,this.profile,this.model,this.executeCode,signal,this.environmentSignature&&appIdentity&&verifiedAppContent(appIdentity)&&runtimeContext?digest({host:this.environmentSignature,app:appIdentity,runtime:runtimeContext,device:{platform:selected.platform,kind:selected.kind,os:selected.osVersion,model:selected.model},source:plan.sourceHash,networkRoute:project.networkRoute??null,scenario:scenario?digest(scenario):null,model:{default:project.model??null,roles:project.modelRoles??null},policy:this.profile.planningInstructions(project)}):undefined,owner!.ownership);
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
      if(traffic&&owner)try{network=await withAbort(owner.run(()=>traffic!.snapshot()),cleanup.signal);}catch(error){
        attempt.error=collector.secrets.text(`Final network evidence unavailable: ${String(error)}`);collector.warn(attempt.error);
        if(attempt.verdict==='passed')attempt.verdict='inconclusive';
      }
      if(acquisition)try{const pending=!acquisition.settled,closing=acquisition.close({timeoutMs:Math.max(1,cleanup.deadline-Date.now()),onCleanupFailure:async(session,error)=>{this.onCleanupFailure?.(attempt.id,session);await collector.action('resource_cleanup_failed',{sessionId:session.id,error:String(error)});}});if(pending)this.onCleanupPending?.(attempt.id,selected,acquisition.cleanupCompletion!);await closing;}catch(error){
        cleanupErrors.push(error);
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
