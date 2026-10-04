import { CheckResult, type AttemptFact, type CaseManifest, type CheckGroupInstance, type CheckInstance, type FrozenCheck, type EvidenceRef } from './contract.js';
import { executionId, immutable, jsonHash } from './identity.js';
import { groupCheckInstances } from './obligations.js';
import { registeredMatchers, type EvidenceValue, type RegisteredMatchers, type MatcherResult } from './matchers.js';
import type { AttemptGrant, Json, OracleRegistration } from './ports.js';
import type { WorkOwner } from './controlled-page.js';
import { ExecutionFault } from './runtime-fault.js';

/** Data is visible for diagnostics; authenticity is checked by reference ownership,
 * not a caller-created string, copied object or structural TypeScript type. */
export interface ScopeHandle {
  readonly schemaVersion: 2; readonly attemptId: string; readonly generation: number;
  readonly scopeId: string; readonly scopeInstanceId: string; readonly occurrence: number; readonly parameterHash: string;
}
export interface NamedCheckContext {
  readonly id: string; readonly expected: Json;
  captureUI(options?: { wait?: boolean; timeoutMs?: number; stableMs?: number }): Promise<EvidenceValue>;
  capture(input?: Json): Promise<EvidenceValue>;
  expect(evidence: EvidenceValue): RegisteredMatchers;
}
export interface CheckGroupContext {
  check(id: string, callback: (check: NamedCheckContext) => void | Promise<void>): Promise<CheckResult>;
  useFixture<T extends Json = Json>(id: string): Promise<T>;
}
export interface ChecksPort {
  run(id: string, options: { verifies: readonly ScopeHandle[] }, callback: (group: CheckGroupContext) => void | Promise<void>): Promise<void>;
}
export interface CheckLedgerHost {
  readonly manifest: CaseManifest; readonly grant: AttemptGrant; readonly signal: AbortSignal; readonly oracles: readonly OracleRegistration[];
  guard(owner?: WorkOwner): void;
  reject(error: ExecutionFault, owner?: WorkOwner): never;
  acknowledge(fact: Omit<AttemptFact, 'schemaVersion' | 'attemptId' | 'generation' | 'factId' | 'at'> | Record<string, unknown>): Promise<void>;
  validateHandles(groupId: string, handles: readonly ScopeHandle[]): string[];
  task<T>(owner: WorkOwner, body: () => Promise<T>): Promise<T>;
  pending(owner: WorkOwner): boolean;
  noteError(error: unknown, owner?: WorkOwner): Promise<void>;
  captureUI(check: FrozenCheck, instance: CheckInstance, group: CheckGroupInstance, options: { wait?: boolean; timeoutMs?: number; stableMs?: number }): Promise<EvidenceValue>;
  capture(check: FrozenCheck, instance: CheckInstance, group: CheckGroupInstance, input: Json): Promise<EvidenceValue>;
  validateEvidence(value: EvidenceValue, instance: CheckInstance, group: CheckGroupInstance): void;
  useFixture<T extends Json = Json>(id: string, owner: WorkOwner): Promise<T>;
}
export class CheckLedger {
  private readonly occurrences = new Map<string, number>();
  private readonly results = new Map<string, CheckResult>();
  readonly checks: ChecksPort;
  constructor(private readonly host: CheckLedgerHost) {
    this.checks = Object.freeze({ run: (id: string, options: { verifies: readonly ScopeHandle[] }, callback: (group: CheckGroupContext) => void | Promise<void>) => this.run(id, options, callback) });
  }
  summarize(): readonly CheckResult[] { return immutable([...this.results.values()]); }
  private run(id: string, options: { verifies: readonly ScopeHandle[] }, callback: (group: CheckGroupContext) => void | Promise<void>): Promise<void> {
    this.host.guard();
    const template = this.host.manifest.groups.find(g => g.id === id);
    if (!template) this.host.reject(new ExecutionFault('contract', `Unknown frozen group: ${id}`));
    const scopeInstanceIds = this.host.validateHandles(id, options.verifies);
    const occurrence = (this.occurrences.get(id) ?? 0) + 1; this.occurrences.set(id, occurrence);
    const group: CheckGroupInstance = immutable({ schemaVersion: 2, attemptId: this.host.grant.attemptId, generation: this.host.grant.generation, groupId: id, occurrence, scopeInstanceIds,
      groupInstanceId: executionId('group', this.host.grant.attemptId, this.host.grant.generation, id, occurrence) });
    const owner = { groupInstanceId: group.groupInstanceId };
    return this.host.task(owner, async () => {
      for (const fixtureId of template.fixtureIds) await this.host.useFixture(fixtureId, {});
      await this.host.acknowledge({ ...group, kind: 'group.begin' });
      for (const fixtureId of template.fixtureIds) await this.host.useFixture(fixtureId, owner);
      let closed = false;
      const guard = () => { this.host.guard(owner); if (closed) this.host.reject(new ExecutionFault('late_registration', 'A check group callback registered work after returning'), owner); };
      const chosen = new Set<string>(), sealed: string[] = [];
      const instances = groupCheckInstances(this.host.manifest, group);
      const api: CheckGroupContext = Object.freeze({
        useFixture: <T extends Json = Json>(fixtureId: string) => { guard(); return this.host.useFixture<T>(fixtureId, owner); },
        check: (checkId: string, body: (check: NamedCheckContext) => void | Promise<void>) => {
          guard();
          const instance = instances.find(c => c.checkId === checkId);
          if (!instance || chosen.has(checkId)) this.host.reject(new ExecutionFault('contract', 'Unknown/duplicate named check instance'), owner);
          chosen.add(checkId);
          return this.runCheck(instance, group, body).then(result => { sealed.push(result.checkInstanceId); return result; });
        },
      });
      try { await callback(api); }
      catch (error) { await this.host.noteError(error, owner); }
      finally {
        closed = true;
        if (this.host.pending({ groupInstanceId: group.groupInstanceId, checkInstanceId: '*' })) await this.host.noteError(new ExecutionFault('pending_work', 'Group returned with pending owned checks'), owner);
        await this.host.acknowledge({ kind: 'group.seal', groupInstanceId: group.groupInstanceId, status: sealed.length === template.checkIds.length ? 'completed' : 'blocked', checkInstanceIds: [...sealed] });
      }
    });
  }
  private runCheck(instance: CheckInstance, group: CheckGroupInstance, body: (check: NamedCheckContext) => void | Promise<void>): Promise<CheckResult> {
    const frozen = this.host.manifest.checks.find(c => c.id === instance.checkId)!;
    const owner = { groupInstanceId: group.groupInstanceId, checkInstanceId: instance.checkInstanceId };
    return this.host.task(owner, async () => {
      await this.host.acknowledge({ ...instance, kind: 'check.begin' });
      let closed = false, corrupted = false;
      const matchers: MatcherResult[] = [], evidence = new Map<string, EvidenceRef>();
      const guard = () => { this.host.guard(owner); if (closed) this.host.reject(new ExecutionFault('late_registration', 'Matcher/capture registered after named check returned'), owner); };
      const collect = (value: EvidenceValue) => { this.host.validateEvidence(value, instance, group); for (const ref of value.evidence) evidence.set(ref.evidenceId, ref); return value; };
      const api: NamedCheckContext = Object.freeze({ id: frozen.id, expected: immutable(structuredClone(frozen.expectation.expected)),
        captureUI: async (options: { wait?: boolean; timeoutMs?: number; stableMs?: number } = {}) => { guard(); return collect(await this.host.captureUI(frozen, instance, group, options)); },
        capture: async (input: Json = null) => { guard(); return collect(await this.host.capture(frozen, instance, group, input)); },
        expect: (value: EvidenceValue) => {
          guard(); collect(value);
          return registeredMatchers({ check: frozen, evidence: value, signal: this.host.signal, oracles: this.host.oracles, guard,
            record: result => {
              if (matchers.some(m => m.id === result.id)) { corrupted = true; this.host.reject(new ExecutionFault('contract', 'Duplicate matcher write cannot replace an earlier failure'), owner); }
              matchers.push(result);
            }, reject: error => { corrupted = true; return this.host.reject(error, owner); }, task: body => this.host.task(owner, body),
          });
        },
      });
      try { await body(api); }
      catch (error) { corrupted = true; await this.host.noteError(error, owner); }
      finally {
        closed = true;
        if (this.host.pending({ ...owner, checkInstanceId: '*nested*' })) { corrupted = true; await this.host.noteError(new ExecutionFault('pending_work', 'Check returned with pending owned matcher/evidence work'), owner); }
      }
      const refs = [...evidence.values()], complete = refs.length > 0 && frozen.expectation.requiredEvidenceKinds.every(kind => refs.some(e => e.kind === kind)) && refs.every(e => e.integrity === 'complete' && (e.kind !== 'event_window' || e.windowComplete));
      const full = matchers.length === frozen.matcherIds.length && frozen.matcherIds.every(id => matchers.some(m => m.id === id));
      const uncertain = corrupted || matchers.some(m => m.verdict === 'uncertain') || !complete && refs.length > 0 || !full && refs.length > 0;
      const verdict = uncertain ? 'uncertain' : !full || !complete ? 'blocked' : matchers.some(m => m.verdict === 'failed') ? 'failed' : 'passed';
      const result = immutable(CheckResult.parse({ ...instance, checkKind: frozen.kind, expectedVersionId: frozen.expectation.versionId, expectationHash: jsonHash(frozen.expectation), requiredEvidenceKinds: [...frozen.expectation.requiredEvidenceKinds],
        verdict, evidenceStatus: complete ? 'complete' : refs.length ? 'partial' : 'missing', evidence: refs, matchers,
        ...(!full ? { reason: 'Full frozen matcher set was not executed' } : corrupted ? { reason: 'Callback/owned evidence work did not settle safely' } : {}) }));
      await this.host.acknowledge({ kind: 'check.seal', checkInstanceId: instance.checkInstanceId, result });
      this.results.set(instance.checkInstanceId, result);
      return result;
    });
  }
}
