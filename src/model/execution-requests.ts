import { randomUUID } from 'node:crypto';
import { z } from 'zod';
import { AttemptFact, ExecutionFault, Identity, JsonValue, ModelUsage, ModelRequestOutcome, canonicalJson, jsonHash, immutable,
  type AttemptGrant, type Json, type ModelPort, type ScopedModelRequest } from '@vela/wright';
import { WorkspaceDatabase } from '../workspace-db.js';
import { RunRepository } from '../control/run-repository.js';
import { ExecutionModelSettings, ExecutionModelPolicy, ExecutionModelReply } from './execution-contracts.js';

export class ModelExecutionError extends ExecutionFault {
  constructor(readonly code: string, readonly outcome: 'rejected' | 'unknown', message = code) {
    super(outcome === 'unknown' ? 'operation' : /MISMATCH|CONFLICT|CORRUPT|INVALID|UNCONFIRMED|DUPLICATE/.test(code) ? 'contract' : 'unsupported', message); this.name = 'ModelExecutionError';
  }
}
/** The existing ModelGateway supplies the only provider callback. */
export type ExecutionModelSend = (input: { policy: ExecutionModelPolicy; request: ScopedModelRequest; signal: AbortSignal; timeoutMs: number; markDispatched(): void }) => Promise<ExecutionModelReply>;
type Row = Record<string, unknown>;
function rejected(code: string): never { throw new ModelExecutionError(code, 'rejected'); }
function uncertain(code: string): never { throw new ModelExecutionError(code, 'unknown'); }

/** Application-owned admission/receipts. No credential lookup or second provider client. */
export class ExecutionModelRequests {
  readonly runs: RunRepository;
  readonly instanceId = randomUUID();
  readonly #pending = new Map<string, Promise<Json>>();
  readonly #stops = new Map<string, () => void>();
  readonly auditFailures: string[] = [];
  #closed = false;
  constructor(readonly database: WorkspaceDatabase, private send: ExecutionModelSend) { this.runs = new RunRepository(database); }

  /** Trusted composition/Control entry only; never expose registration to a worker. */
  register(grant: AttemptGrant, input: ExecutionModelSettings): ExecutionModelPolicy {
    if (this.#closed) rejected('MODEL_SERVICE_CLOSED');
    const settings = ExecutionModelSettings.parse(input), { attempt, run } = this.owner(grant, true);
    if (settings.strategy.apiVersion !== 2 || !settings.strategy.usesModel) rejected('MODEL_STRATEGY_UNSUPPORTED');
    const bundle = this.runs.assets.getSnapshot(run.projectId, run.snapshotId).bundles.find(b => b.caseId === attempt.caseId)!;
    const configuration = { schemaVersion: 2 as const, attemptId: grant.attemptId, generation: grant.generation, ownerId: grant.ownerId,
      projectId: run.projectId, runId: run.runId, bundleHash: bundle.hash, mode: run.request.mode,
      scopeGoals: Object.fromEntries(bundle.manifest.scopes.map(s => [s.id, s.goal])), settings };
    const configHash = jsonHash(configuration);
    return this.database.transaction(() => {
      this.owner(grant, true);
      const old = this.database.db.prepare('SELECT * FROM model_policies WHERE attempt_id=? AND generation=?').get(grant.attemptId, grant.generation);
      if (old) {
        if (old.configuration_hash !== configHash) rejected('MODEL_POLICY_CONFLICT');
        return this.policyRow(old);
      }
      const now = Date.now(), policy = ExecutionModelPolicy.parse({ ...configuration, createdAtMs: now, deadlineAtMs: now + settings.budgets.timeoutMs });
      this.database.db.prepare('INSERT INTO model_policies VALUES(?,?,?,?,?)').run(grant.attemptId, grant.generation, configHash, jsonHash(policy), canonicalJson(policy));
      return immutable(policy);
    });
  }

  port(input: AttemptGrant): ModelPort {
    if (this.#closed) rejected('MODEL_SERVICE_CLOSED');
    const grant = immutable(structuredClone(input)); this.policy(grant);
    const outcomes = new Map<string, ModelRequestOutcome>();
    return Object.freeze({
      request: async (request: ScopedModelRequest, signal: AbortSignal) => {
        if (canonicalJson(request.grant) !== canonicalJson(grant)) rejected('MODEL_BOUND_GRANT_MISMATCH');
        try { return await this.request(request, signal); }
        finally { if (!this.#closed) { const result = this.outcome(request.requestId, grant); if (result) outcomes.set(request.requestId, result); } }
      },
      outcome: (id: string) => outcomes.get(id),
    });
  }

  private owner(grant: AttemptGrant, open: boolean) {
    const attempt = this.runs.getAttempt(grant.attemptId), run = this.runs.getRun(attempt.runId);
    if (!attempt.active || attempt.generation !== grant.generation || attempt.ownerId !== grant.ownerId || run.request.mode !== grant.mode || open && attempt.phase !== 'open') rejected('MODEL_OWNER_FENCED');
    return { attempt, run };
  }
  private policyRow(row: Row) {
    const policy = ExecutionModelPolicy.parse(JSON.parse(String(row.payload)));
    if (jsonHash(policy) !== row.payload_hash || policy.attemptId !== row.attempt_id || policy.generation !== Number(row.generation)) rejected('MODEL_POLICY_CORRUPTED');
    return immutable(policy);
  }
  private policy(grant: AttemptGrant) {
    this.owner(grant, false);
    const row = this.database.db.prepare('SELECT * FROM model_policies WHERE attempt_id=? AND generation=?').get(grant.attemptId, grant.generation);
    if (!row) rejected('MODEL_POLICY_MISSING');
    const policy = this.policyRow(row!);
    if (policy.ownerId !== grant.ownerId || policy.mode !== grant.mode) rejected('MODEL_POLICY_MISMATCH');
    return policy;
  }
  private row(id: string) { return this.database.db.prepare('SELECT * FROM model_requests WHERE request_id=?').get(id); }
  private fact(attemptId: string, category: string, key: string, edge: string) {
    const row = this.database.db.prepare('SELECT payload,payload_hash FROM attempt_facts WHERE attempt_id=? AND category=? AND entity_key=? AND edge=?').get(attemptId, category, key, edge);
    if (!row) return undefined;
    const fact = AttemptFact.parse(JSON.parse(String(row.payload)));
    if (jsonHash(fact) !== row.payload_hash) rejected('MODEL_SOURCE_CORRUPTED');
    return fact;
  }
  private validateIntent(request: ScopedModelRequest, policy: ExecutionModelPolicy) {
    Identity.parse(request.requestId); Identity.parse(request.scopeInstanceId); JsonValue.parse(request.input);
    if (!Number.isSafeInteger(request.timeoutMs) || request.timeoutMs < 1 || !Number.isSafeInteger(request.modelCallOrdinal) || request.modelCallOrdinal < 1) rejected('MODEL_REQUEST_INVALID');
    const intent = this.fact(request.grant.attemptId, 'operation', request.requestId, 'intent');
    const scope = this.fact(request.grant.attemptId, 'scope', request.scopeInstanceId, 'begin');
    if (!intent || intent.kind !== 'operation.intent' || intent.operationKind !== 'model_request' || intent.generation !== request.grant.generation ||
      intent.scopeInstanceId !== request.scopeInstanceId || intent.inputHash !== jsonHash(request.input) || !scope || scope.kind !== 'scope.begin' || scope.generation !== request.grant.generation || !Object.hasOwn(policy.scopeGoals, scope.scopeId)) rejected('MODEL_INTENT_MISMATCH');
    const goal = request.input && typeof request.input === 'object' && !Array.isArray(request.input) ? request.input.goal : undefined;
    if (!goal || typeof goal !== 'object' || Array.isArray(goal) || goal.id !== scope.scopeId || goal.text !== policy.scopeGoals[scope.scopeId]) rejected('MODEL_GOAL_MISMATCH');
    return scope;
  }

  private async request(input: ScopedModelRequest, signal: AbortSignal): Promise<Json> {
    if (this.#closed) rejected('MODEL_SERVICE_CLOSED');
    const request = immutable(structuredClone(input)), policy = this.policy(request.grant);
    if (policy.mode === 'replay') rejected('MODEL_REPLAY_FORBIDDEN');
    const scope = this.validateIntent(request, policy), requestHash = jsonHash({ grant: request.grant, scopeInstanceId: request.scopeInstanceId,
      input: request.input, limits: request.limits, modelCallOrdinal: request.modelCallOrdinal });
    const reserved = this.database.transaction(() => {
      const old = this.row(request.requestId);
      if (old) {
        if (old.request_hash !== requestHash || old.policy_hash !== jsonHash(policy)) rejected('MODEL_REQUEST_ID_CONFLICT');
        return { row: old, fresh: false };
      }
      this.owner(request.grant, true);
      if (this.fact(request.grant.attemptId, 'scope', scope.scopeInstanceId, 'seal')) rejected('MODEL_SCOPE_CLOSED');
      const count = Number(this.database.db.prepare("SELECT COUNT(*) n FROM model_requests WHERE attempt_id=? AND generation=? AND status<>'denied'").get(request.grant.attemptId, request.grant.generation)!.n);
      const error = canonicalJson(request.limits) !== canonicalJson(policy.settings.budgets) ? 'MODEL_LIMITS_MISMATCH'
        : signal.aborted ? 'MODEL_CANCELLED'
        : Date.now() >= policy.deadlineAtMs ? 'MODEL_DEADLINE'
        : count >= policy.settings.budgets.maxModelCalls || request.modelCallOrdinal > policy.settings.budgets.maxModelCalls ? 'MODEL_BUDGET_EXHAUSTED' : undefined;
      const now = new Date().toISOString();
      try {
        this.database.db.prepare(`INSERT INTO model_requests(request_id,attempt_id,generation,scope_instance_id,owner_id,request_hash,policy_hash,ordinal,sender_id,status,sent,usage,error_code,created_at,updated_at)
          VALUES(?,?,?,?,?,?,?,?,?,?,0,?,?,?,?)`).run(request.requestId, request.grant.attemptId, request.grant.generation, request.scopeInstanceId, request.grant.ownerId,
          requestHash, jsonHash(policy), request.modelCallOrdinal, this.instanceId, error ? 'denied' : 'admitted', canonicalJson({ status: 'not_sent' }), error ?? null, now, now);
      } catch (failure) {
        if (this.database.db.prepare('SELECT request_id FROM model_requests WHERE attempt_id=? AND generation=? AND ordinal=?').get(request.grant.attemptId, request.grant.generation, request.modelCallOrdinal)) rejected('MODEL_ORDINAL_CONFLICT');
        throw failure;
      }
      this.event(request.requestId, error ? 'denied' : 'admitted', { code: error ?? null });
      return { row: this.row(request.requestId)!, fresh: true };
    });
    if (reserved.row.status === 'completed') {
      const reply = ExecutionModelReply.parse(JSON.parse(String(reserved.row.reply)));
      if (jsonHash(reply) !== reserved.row.reply_hash) rejected('MODEL_REPLY_CORRUPTED');
      return immutable(reply.value);
    }
    if (reserved.row.status === 'denied' || reserved.row.status === 'failed') rejected(String(reserved.row.error_code));
    if (!reserved.fresh) {
      const pending = this.#pending.get(request.requestId);
      if (pending) return pending;
      uncertain('MODEL_REQUEST_UNRESOLVED'); // Another owner/restart may have sent it. Never resend.
    }
    const pending = this.dispatch(request, policy, signal); this.#pending.set(request.requestId, pending);
    try { return await pending; } finally { this.#pending.delete(request.requestId); }
  }

  private async dispatch(request: ScopedModelRequest, policy: ExecutionModelPolicy, signal: AbortSignal): Promise<Json> {
    const controller = new AbortController(), timeoutMs = Math.max(1, Math.min(request.timeoutMs, policy.deadlineAtMs - Date.now()));
    let timer: ReturnType<typeof setTimeout> | undefined, abort: (() => void) | undefined;
    let finished = false;
    const markDispatched = () => this.database.transaction(() => {
      this.owner(request.grant, true);
      if (controller.signal.aborted || signal.aborted || Date.now() >= policy.deadlineAtMs || this.fact(request.grant.attemptId, 'scope', request.scopeInstanceId, 'seal')) rejected('MODEL_ADMISSION_CLOSED');
      const changed = this.database.db.prepare("UPDATE model_requests SET status='sent',sent=1,usage=?,updated_at=? WHERE request_id=? AND status='admitted' AND sender_id=?").run(canonicalJson({ status: 'unknown' }), new Date().toISOString(), request.requestId, this.instanceId);
      if (changed.changes !== 1) rejected('MODEL_DUPLICATE_DISPATCH');
      this.event(request.requestId, 'sent', {});
    });
    try {
      const stopped = new Promise<never>((_resolve, reject) => {
        const stop = (code: string) => { controller.abort(); reject(new ModelExecutionError(code, this.row(request.requestId)?.sent ? 'unknown' : 'rejected')); };
        abort = () => stop('MODEL_CANCELLED');
        this.#stops.set(request.requestId, () => stop('MODEL_SERVICE_CLOSED'));
        signal.addEventListener('abort', abort, { once: true });
        timer = setTimeout(() => stop('MODEL_DEADLINE'), timeoutMs);
        if (signal.aborted) abort();
      });
      const raw = Promise.resolve().then(() => {
        if (controller.signal.aborted) rejected('MODEL_CANCELLED');
        this.owner(request.grant, true);
        return this.send({ policy, request, signal: controller.signal, timeoutMs, markDispatched });
      });
      void raw.then(value => {
        if (finished && !this.#closed) {
          const reply = ExecutionModelReply.safeParse(value);
          try { this.event(request.requestId, 'late_response', { usage: reply.success ? reply.data.usage : { status: 'unknown' } }); }
          catch { this.auditFailures.push('MODEL_LATE_AUDIT_UNAVAILABLE'); }
        }
      }, () => {});
      const reply = ExecutionModelReply.parse(await Promise.race([raw, stopped]));
      const { attempt } = this.owner(request.grant, false);
      if (controller.signal.aborted || ['sealed', 'terminal'].includes(attempt.phase)) uncertain('MODEL_LATE_RESPONSE');
      const changed = this.database.transaction(() => {
        const current = this.owner(request.grant, false).attempt;
        if (['sealed', 'terminal'].includes(current.phase)) uncertain('MODEL_LATE_RESPONSE');
        const result = this.database.db.prepare("UPDATE model_requests SET status='completed',reply=?,reply_hash=?,usage=?,updated_at=? WHERE request_id=? AND status='sent' AND sender_id=?")
          .run(canonicalJson(reply), jsonHash(reply), canonicalJson(reply.usage), new Date().toISOString(), request.requestId, this.instanceId);
        if (result.changes === 1) this.event(request.requestId, 'completed', { usage: reply.usage, responseModel: reply.responseModel ?? null });
        return result.changes;
      });
      if (changed !== 1) uncertain('MODEL_COMPLETION_UNCONFIRMED');
      finished = true; return immutable(reply.value);
    } catch (error) {
      const sent = this.row(request.requestId)?.sent === 1;
      const known = error instanceof ModelExecutionError && error.outcome === 'rejected' && error.code !== 'MODEL_OWNER_FENCED';
      const code = error instanceof ModelExecutionError ? error.code : error instanceof z.ZodError ? 'MODEL_REPLY_INVALID' : 'MODEL_TRANSPORT_FAILED';
      this.database.transaction(() => {
        const result = this.database.db.prepare("UPDATE model_requests SET status=?,error_code=?,usage=?,updated_at=? WHERE request_id=? AND status IN ('admitted','sent') AND sender_id=?")
          .run(sent && !known ? 'unknown' : 'failed', code, canonicalJson({ status: sent ? 'unknown' : 'not_sent' }), new Date().toISOString(), request.requestId, this.instanceId);
        if (result.changes === 1) this.event(request.requestId, sent && !known ? 'unknown' : 'failed', { code });
      });
      finished = true;
      throw new ModelExecutionError(code, sent && !known ? 'unknown' : 'rejected');
    } finally {
      finished = true; this.#stops.delete(request.requestId); if (timer) clearTimeout(timer); if (abort) signal.removeEventListener('abort', abort);
    }
  }

  outcome(requestId: string, grant: AttemptGrant): ModelRequestOutcome | undefined {
    if (this.#closed) return undefined;
    const row = this.row(requestId);
    if (!row || row.attempt_id !== grant.attemptId || Number(row.generation) !== grant.generation || row.owner_id !== grant.ownerId) return undefined;
    return immutable(ModelRequestOutcome.parse({ requestId, status: row.status === 'completed' ? 'completed' : ['failed', 'denied'].includes(String(row.status)) ? 'rejected' : 'unknown', usage: ModelUsage.parse(JSON.parse(String(row.usage))) }));
  }
  history(attemptId: string) {
    if (this.#closed) rejected('MODEL_SERVICE_CLOSED');
    return this.database.db.prepare('SELECT request_id,scope_instance_id,ordinal,status,sent,usage,error_code,created_at,updated_at FROM model_requests WHERE attempt_id=? ORDER BY ordinal').all(attemptId)
      .map(row => ({ ...row, sent: row.sent === 1, usage: ModelUsage.parse(JSON.parse(String(row.usage))) }));
  }
  private event(requestId: string, type: string, data: Json) {
    this.database.db.prepare('INSERT INTO model_events(request_id,type,payload,created_at) VALUES(?,?,?,?)').run(requestId, type, canonicalJson(data), new Date().toISOString());
  }
  async close() {
    this.#closed = true;
    for (const stop of this.#stops.values()) stop();
    await Promise.allSettled([...this.#pending.values()]);
  }
}
