import { CertificateSetup, CertificateSetupError } from '../certificate/CertificateSetup';
import { NativeHarmonyCertificateMaterialRequest, NativeHarmonyCertificateReadRequest, NativeHarmonyCertificateResult } from '../protocol/Generated';
import util from '@ohos.util';
import { abilityDelegatorRegistry } from '@kit.TestKit';
import { NativeCommand, NativeExecutionReply, NativeExecutionStatus, NativeSessionStopResult, NativeHello, NativeCandidate, NativeAppContext,
  NativeActRequest, NativeActResult, NativeActQuery, NativeActQueryResult,
  NativePreparationDisposeRequest, NativePreparationDisposeResult } from '../protocol/Generated';
import { ExecutionSession, ExecutionTask, ExecutionAdmissionFailure } from './ExecutionSession';
import { Bootstrap } from './Connection';
import { NativeExecutor, Capture } from './NativeExecutor';
import { UiTestBackend } from './UiTestBackend';
import { NativeObservationFailure, ObservationFailureCode, CaptureStage, nativeSDKCode } from './NativeReadError';
import { actNow } from './NativeAct';
import { CaptureClient, CaptureConsentPresenter } from '../networkcapture/CaptureClient';
import { captureCode, CaptureStatusLifetime, CaptureReadAbandoned } from '../networkcapture/Journal';
import { runtimeBootIdentity } from './RuntimeBoot';
import { NativeNetworkCapturePrepareRequest, NativeNetworkCaptureMutationRequest, NativeNetworkCaptureStopRequest,
  NativeNetworkCaptureStatusRequest, NativeNetworkCaptureRoutingRequest, NativeNetworkCaptureEventsRequest,
  NativeNetworkCaptureSourceFenceRequest, NativeNetworkCaptureSourceRetirementRequest } from '../protocol/Generated';

interface ActRecord { fingerprint: string; promise?: Promise<NativeActResult>; result?: NativeActResult; }
function canonical(value: Object): string {
  if (value === null || typeof value !== 'object') { return JSON.stringify(value); }
  if (Array.isArray(value)) { return '[' + (value as Array<Object>).map((item: Object): string => canonical(item)).join(',') + ']'; }
  const object = value as Record<string, Object>;
  return '{' + Object.keys(object).sort().map((key: string): string => JSON.stringify(key) + ':' + canonical(object[key])).join(',') + '}';
}

// Owns one execution session and one SDK lane for its entire lifetime. HTTP
// connections own no mutable UI state and cannot turn EOF into cancellation.
export class NativeRuntime {
  private session: ExecutionSession;
  private executor: NativeExecutor;
  private config: Bootstrap;
  private driver: UiTestBackend;
  private opening: boolean = false;
  private disposing: boolean = false;
  private network: CaptureClient;
  private certificates: CertificateSetup;
  private output: (message: string) => void;
  // Receipts live for this entire session. Opening a new session discards the
  // ledger atomically with replacing the executor; no count-based eviction can
  // make an accepted action eligible for a second injection.
  private actions: Map<string, ActRecord> = new Map();
  constructor(config: Bootstrap, driver: UiTestBackend, files: string,
    output: (message: string) => void, presentConsent: CaptureConsentPresenter) {
    this.config = config; this.driver = driver;
    this.certificates = new CertificateSetup(files);
    this.output = output;
    this.network = new CaptureClient({ deviceId: config.deviceId, preparationId: config.preparationId,
      allowedApps: config.allowedApps }, files, presentConsent);
    this.session = new ExecutionSession(util.generateRandomUUID(true));
    this.executor = new NativeExecutor(this.session, config.allowedApps, driver, output);
  }
  async networkCapture(method: string, request: Object, lifetime?: CaptureStatusLifetime): Promise<Object> {
    if (this.disposing) { throw new ExecutionAdmissionFailure('NATIVE_PREPARATION_DISPOSING'); }
    try {
      if (method === 'routing') { return await this.network.routing(request as NativeNetworkCaptureRoutingRequest); }
      if (method === 'prepare') { return await this.network.prepare(request as NativeNetworkCapturePrepareRequest); }
      if (method === 'consent') { return await this.network.consent(request as NativeNetworkCaptureMutationRequest); }
      if (method === 'start' || method === 'stop') {
        return await this.network.mutation(method, request as NativeNetworkCaptureMutationRequest | NativeNetworkCaptureStopRequest);
      }
      if (method === 'status') { return await this.network.status(request as NativeNetworkCaptureStatusRequest, lifetime); }
      if (method === 'events') { return await this.network.events(request as NativeNetworkCaptureEventsRequest); }
      if (method === 'fence') { return await this.network.sourceFence(request as NativeNetworkCaptureSourceFenceRequest); }
      if (method === 'retire-source') { return await this.network.retireSource(request as NativeNetworkCaptureSourceRetirementRequest); }
      throw new Error('NETWORK_CAPTURE_METHOD_UNSUPPORTED');
    } catch (error) {
      if (error instanceof CaptureReadAbandoned) { throw error; }
      throw new ExecutionAdmissionFailure(captureCode(error as Error, 'HARMONY_CAPTURE_PLATFORM_OPERATION_FAILED'));
    }
  }
  async certificate(method: string, input: NativeHarmonyCertificateMaterialRequest | NativeHarmonyCertificateReadRequest): Promise<NativeHarmonyCertificateResult> {
    if (this.disposing || input.deviceId !== this.config.deviceId || input.preparationId !== this.config.preparationId) {
      throw new ExecutionAdmissionFailure('HARMONY_CERTIFICATE_CONTROLLER_CHANGED');
    }
    const task = this.session.beginRead(input.sessionId);
    try {
      this.session.check(task);
      let operationId: string;
      if (method === 'material') {
        const request = input as NativeHarmonyCertificateMaterialRequest;
        await this.certificates.receive(request.caMaterial, { deviceId: this.config.deviceId,
          preparationId: this.config.preparationId, caSha256: this.config.harmonyCaSha256 }, (): void => this.session.check(task));
        operationId = request.caMaterial.operationId;
      } else {
        operationId = (input as NativeHarmonyCertificateReadRequest).operationId;
      }
      const exact = this.certificates.operation(operationId);
      if (exact.record.request.deviceId !== this.config.deviceId || exact.record.request.preparationId !== this.config.preparationId) {
        throw new ExecutionAdmissionFailure('HARMONY_CERTIFICATE_OPERATION_OWNER_CHANGED');
      }
      if (method === 'query') { await this.certificates.query(exact.record.request); }
      this.session.check(task);
      return { protocolVersion: '2.0.0', deviceId: this.config.deviceId, preparationId: this.config.preparationId,
        sessionId: input.sessionId, caMaterial: this.certificates.operation(operationId) };
    } catch (error) {
      if (error instanceof ExecutionAdmissionFailure) { throw error; }
      throw new ExecutionAdmissionFailure(error instanceof CertificateSetupError ? (error as CertificateSetupError).reason : 'HARMONY_CERTIFICATE_OPERATION_UNCONFIRMED');
    } finally { this.session.finish(task); }
  }
  private async qualifySDK(): Promise<void> {
    // AbilityDelegator's shell executor belongs to the original aa-test
    // observer, which can die while this HTTP server and UiTest survive.
    // Qualify that original SDK channel before admitting a new binding or
    // session; an HTTP hello alone cannot establish execution readiness.
    let result: abilityDelegatorRegistry.ShellCmdResult | undefined;
    let sdkCode: number | undefined;
    try {
      result = await abilityDelegatorRegistry.getAbilityDelegator().executeShellCommand('echo ' + this.config.preparationId, 0);
    } catch (error) { sdkCode = nativeSDKCode(error as Object); }
    const confirmed = result !== undefined && result.exitCode === 0 && result.stdResult === this.config.preparationId + '\n';
    this.output('VILOX_SDK_QUALIFICATION ' + JSON.stringify({ preparationId: this.config.preparationId,
      sessionId: this.session.id, confirmed: confirmed, exitCode: result?.exitCode, sdkCode: sdkCode }));
    if (!confirmed) {
      this.session.requireRestart();
      throw new ExecutionAdmissionFailure('HARMONY_TEST_OBSERVER_UNAVAILABLE');
    }
  }
  async hello(deviceId: string, verifySDK: boolean = false): Promise<NativeHello> {
    if (deviceId !== this.config.deviceId) { throw new ExecutionAdmissionFailure('NATIVE_DEVICE_CHANGED'); }
    if (verifySDK) {
      const task = this.session.beginRead(this.session.id);
      try { await this.qualifySDK(); this.session.check(task); }
      finally { this.session.finish(task); }
    }
    const result: NativeHello = { protocolVersion: '2.0.0', deviceId: deviceId, platform: 'harmony',
      session: this.session.status(), capabilities: this.executor.capabilities() };
    const boot = runtimeBootIdentity();
    if (boot !== undefined) { result.bootIdentity = boot; }
    return result;
  }
  status(id: string): NativeExecutionStatus { this.session.requireSession(id); return this.session.status(); }
  stop(id: string): NativeSessionStopResult { return this.session.stop(id); }
  prepareDispose(request: NativePreparationDisposeRequest): NativePreparationDisposeResult {
    if (request.deviceId !== this.config.deviceId || request.preparationId !== this.config.preparationId) {
      throw new ExecutionAdmissionFailure('NATIVE_PREPARATION_OWNER_CHANGED');
    }
    this.session.requireSession(request.sessionId);
    if (this.disposing || this.opening) { throw new ExecutionAdmissionFailure('NATIVE_PREPARATION_DISPOSING'); }
    const status = this.session.status();
    if (status.state !== 'idle' && status.state !== 'stopped') {
      throw new ExecutionAdmissionFailure('NATIVE_PREPARATION_NOT_SETTLED');
    }
    this.disposing = true;
    this.session.stop(request.sessionId);
    return { deviceId: request.deviceId, preparationId: request.preparationId, sessionId: request.sessionId, state: 'accepted' };
  }
  async dispose(): Promise<void> {
    if (!this.disposing || this.session.status().state !== 'stopped') {
      throw new ExecutionAdmissionFailure('NATIVE_PREPARATION_NOT_SETTLED');
    }
    await this.executor.close();
  }
  async open(id: string): Promise<NativeHello> {
    this.session.requireSession(id);
    if (this.disposing || this.opening || this.session.status().state !== 'stopped') {
      throw new ExecutionAdmissionFailure('NATIVE_SESSION_NOT_STOPPED');
    }
    this.opening = true;
    try {
      // Keep the stopped session and its receipts until its original SDK
      // observer has qualified; opening cannot repair a dead observer.
      await this.qualifySDK();
      await this.executor.close();
      this.session = new ExecutionSession(util.generateRandomUUID(true));
      this.executor = new NativeExecutor(this.session, this.config.allowedApps, this.driver, this.output);
      this.actions.clear();
      return await this.hello(this.config.deviceId);
    } catch (error) {
      // Failed cleanup cannot open admission to resources whose lifetime is
      // uncertain. Only an owned platform executor restart can replace them.
      this.session.requireRestart();
      throw error as Error;
    } finally { this.opening = false; }
  }
  private actResult(request: NativeActRequest, failure: string): NativeActResult {
    return { actionId: request.actionId, sessionId: request.sessionId, effect: 'not_applied', failure: failure,
      timing: { resolve: 0, wait: 0, act: 0, verify: 0 } };
  }
  // One admission-bounded wait for a cleanup promise. The race rejects with
  // TIMEOUT when the owning task deadline arrives first; the original cleanup
  // rejection passes through unchanged. The underlying promise is never
  // cancelled or retried, so a lost race means its settlement is unconfirmed.
  private async cleanupWithinDeadline(task: ExecutionTask): Promise<void> {
    const cleanup = this.driver.cleanup(true);
    if (task.deadline === undefined) { await cleanup; return; }
    let timer: number = -1;
    try {
      const timeout = new Promise<void>((resolve, reject): void => {
        timer = setTimeout((): void => { reject(new ExecutionAdmissionFailure('TIMEOUT')); },
          Math.max(0, task.deadline! - actNow()));
      });
      await Promise.race([cleanup, timeout]);
    } finally { clearTimeout(timer); }
  }
  async act(request: NativeActRequest): Promise<NativeActResult> {
    if (request.sessionId !== this.session.id) { return this.actResult(request, 'SESSION_CHANGED'); }
    const fingerprint = canonical(JSON.parse(JSON.stringify(request)) as Object);
    const prior = this.actions.get(request.actionId);
    if (prior !== undefined) {
      if (prior.fingerprint !== fingerprint) { return this.actResult(request, 'INVALID_REQUEST'); }
      return prior.promise!;
    }
    const record: ActRecord = { fingerprint: fingerprint };
    this.actions.set(request.actionId, record);
    record.promise = this.runAct(request).then((result: NativeActResult): NativeActResult => { record.result = result; return result; });
    return record.promise;
  }
  private async runAct(request: NativeActRequest): Promise<NativeActResult> {
    let task: ExecutionTask;
    try {
      const params: Record<string, Object> = {};
      const command: NativeCommand = { protocolVersion: request.protocolVersion, requestId: request.actionId,
        sessionId: request.sessionId, sequence: request.sequence, timeoutMs: request.timeoutMs, operation: 'act', params: params };
      task = this.session.begin(command);
      task.deadline = actNow() + request.timeoutMs;
    } catch (error) {
      const code = error instanceof ExecutionAdmissionFailure ? error.code : '';
      return this.actResult(request, code === 'NATIVE_SESSION_CHANGED' ? 'SESSION_CHANGED' : code === 'NATIVE_SESSION_BUSY' ?
        'SESSION_BUSY' : code === 'NATIVE_SEQUENCE_REJECTED' ? 'SEQUENCE_CONSUMED' : 'SESSION_STOPPING');
    }
    // Admission settles in this finally whatever the executor or cleanup does:
    // a hung SDK promise loses its task lane at the deadline instead of holding
    // the session forever.
    let uncertain = false;
    try {
      let result: NativeActResult;
      try { result = await this.executor.act(request, task); }
      catch (error) {
        result = this.actResult(request, task.inFlight ? 'INJECTION_UNCONFIRMED' : 'INJECTION_FAILED');
        result.effect = task.inFlight ? 'unknown' : task.completedEffects > 0 ? 'applied' : 'not_applied';
      }
      uncertain = task.inFlight || task.resourceUncertain;
      if (!uncertain) {
        try { await this.cleanupWithinDeadline(task); }
        catch (error) {
          uncertain = true;
          // Resource closure uncertainty closes admission, but cannot erase a
          // settled SDK input completion from the receipt.
          if (result.failure === undefined) { result.failure = 'CAPTURE_FAILED'; }
        }
      }
      if (result.failure === undefined && this.session.status().state === 'stopping') { result.failure = 'CANCELLED'; }
      if (result.failure === undefined && task.deadline !== undefined && actNow() >= task.deadline) { result.failure = 'TIMEOUT'; }
      return result;
    } finally { this.session.finish(task, uncertain || task.inFlight || task.resourceUncertain); }
  }
  async queryAct(request: NativeActQuery): Promise<NativeActQueryResult> {
    this.session.requireSession(request.sessionId);
    const record = this.actions.get(request.actionId);
    if (record === undefined) { return { actionId: request.actionId, status: 'unknown' }; }
    if (record.result === undefined && request.waitMs !== undefined && request.waitMs > 0) {
      let timer: number = -1;
      try {
        await Promise.race([record.promise!, new Promise<void>((resolve: () => void): void => { timer = setTimeout(resolve, request.waitMs!); })]);
      } finally { clearTimeout(timer); }
    }
    return record.result === undefined ? { actionId: request.actionId, status: 'running' } :
      { actionId: request.actionId, status: 'finished', result: record.result };
  }
  async execute(command: NativeCommand): Promise<NativeExecutionReply> {
    let task: ExecutionTask;
    try {
      task = this.session.begin(command);
      task.deadline = actNow() + command.timeoutMs;
    }
    catch (error) {
      const code = error instanceof ExecutionAdmissionFailure ? error.code : 'NATIVE_REQUEST_INVALID';
      return this.session.reply(command, 'rejected', code);
    }
    let uncertain = false;
    // Admission settles in this finally whatever the executor or cleanup does.
    try {
      let result: NativeExecutionReply;
      try { this.session.check(task); result = await this.executor.execute(command, task); }
      catch (error) {
        uncertain = task.inFlight || task.resourceUncertain;
        const timedOut = error instanceof ExecutionAdmissionFailure && error.code === 'TIMEOUT';
        const stopped = this.session.status().state === 'stopping';
        result = this.session.reply(command, uncertain || stopped ? 'interrupted' : task.completedEffects > 0 ? 'failed' : 'rejected',
          uncertain ? 'NATIVE_SDK_COMPLETION_UNCONFIRMED' : stopped ? 'NATIVE_SESSION_STOPPING' : timedOut ? 'TIMEOUT' : 'NATIVE_OPERATION_FAILED', task.completedEffects > 0);
      }
      uncertain = uncertain || task.resourceUncertain;
      if (!uncertain) {
        try { await this.cleanupWithinDeadline(task); }
        catch (error) {
          uncertain = true;
          result = this.session.reply(command, 'interrupted', 'NATIVE_CLEANUP_UNCONFIRMED', task.completedEffects > 0);
        }
      }
      if (this.session.status().state === 'stopping' && result.status !== 'interrupted') {
        result = this.session.reply(command, 'interrupted', 'NATIVE_SESSION_STOPPING', task.completedEffects > 0);
      }
      if (!uncertain && result.status === 'completed' && actNow() >= task.deadline!) {
        result = this.session.reply(command, task.completedEffects > 0 ? 'failed' : 'rejected', 'TIMEOUT', task.completedEffects > 0);
      }
      return result;
    } finally { this.session.finish(task, uncertain || task.inFlight || task.resourceUncertain); }
  }
  private async read<T>(id: string, action: (current: () => void) => Promise<T>, current?: () => void): Promise<T> {
    let task: ExecutionTask;
    try { task = this.session.beginRead(id); }
    catch (error) {
      const code = error instanceof ExecutionAdmissionFailure && error.code === 'NATIVE_SESSION_CHANGED' ?
        ObservationFailureCode.SessionChanged : error instanceof ExecutionAdmissionFailure && error.code === 'NATIVE_SESSION_BUSY' ?
        ObservationFailureCode.Busy : ObservationFailureCode.SessionStopping;
      throw new NativeObservationFailure(code);
    }
    const check = (): void => { this.session.check(task); if (current) { current(); } };
    let uncertain = false;
    // Admission settles in this finally whatever the read or cleanup does. The
    // cleanup wait shares the owning deadline when one exists; a lost race or a
    // cleanup rejection both make resource closure unconfirmed.
    try {
      let result: T | undefined;
      let failure: Object | undefined;
      try { result = await action(check); }
      catch (error) {
        failure = this.session.status().state === 'stopping' ? new NativeObservationFailure(ObservationFailureCode.SessionStopping) : error as Object;
      }
      try { await this.cleanupWithinDeadline(task); }
      catch (error) {
        uncertain = true;
        if (failure instanceof NativeObservationFailure) { failure.recordStage(CaptureStage.Cleanup, error); }
        else { failure = new NativeObservationFailure(ObservationFailureCode.CaptureFailed, CaptureStage.Cleanup, error); }
      }
      try {
        if (failure !== undefined) { throw failure as Error; }
        check(); this.executor.commitRead(); return result as T;
      } finally { this.executor.discardRead(); }
    } finally { this.session.finish(task, uncertain || task.inFlight || task.resourceUncertain); }
  }
  async observe(id: string, projection: string, current?: () => void): Promise<Capture> {
    return this.read(id, (check: () => void) => this.executor.observe(projection, check), current);
  }
  async candidate(id: string, fields: Array<string>, current?: () => void): Promise<NativeCandidate> {
    return this.read(id, (check: () => void) => this.executor.candidate(fields, check), current);
  }
  async appContext(id: string, current?: () => void): Promise<NativeAppContext> {
    const app = await this.read(id, async (check: () => void) => {
      check(); const app = await this.executor.appContext(id, check); check(); return app;
    }, current);
    return { deviceId: this.config.deviceId, sessionId: id, appContext: app };
  }
}
