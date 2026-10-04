import { DeviceBatchStep, isActionSnapshotFresh, type RuntimeSnapshot, type OperationReceipt } from '@vela/device/protocol';
import { suggestSelector } from '@vela/device/selectors';
import { TraceRevision, TraceStep, TraceDataPolicy, TraceCompatibility, TraceGuards, NativeAbsenceProof, evaluateUIConditionProof, sameUIConditionSelector,
  type CaseBundle, type TraceIdentity, type TraceText, type StrategyRegistration, type ExecutionGraphRegistration } from './contract.js';
import { uiProofFromSnapshot } from './controlled-page.js';
import { canonicalJson, jsonHash, executionId, immutable } from './identity.js';
import type { AcknowledgedFact } from './scope-eligibility.js';
import type { AttemptGrant, ScopeContext, Json, TraceLookupQuery } from './ports.js';

export class TraceError extends Error {
  constructor(readonly code: string, message: string) { super(message); this.name = 'TraceError'; }
}
export function traceFail(code: string, message: string): never { throw new TraceError(code, message); }
export interface GoalTraceProfile {
  dataPolicy: TraceDataPolicy; compatibility: TraceCompatibility; guards: TraceGuards; maxWaitMs: number;
}
export function freezeTraceProfile(input: GoalTraceProfile): GoalTraceProfile {
  if (!Number.isSafeInteger(input.maxWaitMs) || input.maxWaitMs < 100 || input.maxWaitMs > 60000) traceFail('TRACE_POLICY', 'An explicit bounded UI wait policy is required');
  return immutable({ dataPolicy: TraceDataPolicy.parse(input.dataPolicy), compatibility: TraceCompatibility.parse(input.compatibility), guards: TraceGuards.parse(input.guards), maxWaitMs: input.maxWaitMs });
}
/** Actual immutable artifacts, not the source sketch's compiled/ready flags. */
export function executionArtifactGraphHash(bundle: CaseBundle): string {
  return jsonHash({ body: bundle.manifest.body, files: bundle.files.filter(f => f.role === 'body' || f.role === 'helper' || f.role === 'fixture'), checks: bundle.manifest.checks, fixtures: bundle.manifest.fixtures });
}
function guardPolicy(guards: TraceGuards) { return { semantics: 'scope-boundaries-v1' as const, scope: guards, steps: 'observed-positive-v1' as const }; }
export function traceIdentity(bundle: CaseBundle, scopeId: string, strategy: StrategyRegistration, graph: ExecutionGraphRegistration, profile: GoalTraceProfile): TraceIdentity {
  const m = bundle.manifest, scope = m.scopes.find(s => s.id === scopeId);
  if (!scope) traceFail('TRACE_IDENTITY', 'Unknown frozen goal scope');
  const paths = profile.dataPolicy.pathParameters;
  const sorted = (files: CaseBundle['files']) => [...files].sort((a, b) => a.path.localeCompare(b.path));
  return immutable({ caseId: m.caseId, caseVersionId: m.versionId, scopeId, scopeHash: jsonHash(scope),
    bodyHash: bundle.files.find(f => f.role === 'body' && f.path === m.body.file)!.artifact.hash,
    helperGraphHash: jsonHash(sorted(bundle.files.filter(f => f.role === 'helper'))),
    checkGraphHash: jsonHash({ checks: m.checks, groups: m.groups }),
    fixtureGraphHash: jsonHash({ definitions: m.fixtures, files: sorted(bundle.files.filter(f => m.fixtures.some(d => d.files.includes(f.path)))) }),
    parameterIdentityHash: jsonHash(paths.map(name => [name, m.parameters.values[name]])), strategyHash: jsonHash(strategy), executionGraphHash: graph.effectiveGraphHash,
    dataPolicyHash: jsonHash(profile.dataPolicy), compatibilityHash: jsonHash({ compatibility: profile.compatibility, maxWaitMs: profile.maxWaitMs }), guardHash: jsonHash(guardPolicy(profile.guards)) });
}
export function validateTraceBindings(policy: TraceDataPolicy, parameters: Readonly<Record<string, Json>>, slots: Readonly<Record<string, Json>>) {
  if (policy.dependence !== 'declared' || canonicalJson([...policy.pathParameters].sort()) !== canonicalJson(Object.keys(parameters).sort()) || canonicalJson(policy.slots.map(s => s.name).sort()) !== canonicalJson(Object.keys(slots).sort())) traceFail('TRACE_DATA_UNDECLARED', 'All parameter dependence and runtime slots must be explicitly declared');
  for (const slot of policy.slots) if (typeof slots[slot.name] !== slot.type || slot.type === 'number' && !Number.isFinite(slots[slot.name]) || slot.type === 'string' && slots[slot.name] === '') traceFail('TRACE_SLOT_TYPE', `Missing/incorrectly typed slot: ${slot.name}`);
}
export function bindTraceText(parts: TraceText, policy: TraceDataPolicy, slots: Readonly<Record<string, Json>>): string {
  return parts.map(part => {
    if (part.kind === 'literal') return part.value;
    const definition = policy.slots.find(s => s.name === part.name);
    if (!definition || typeof slots[part.name] !== definition.type) traceFail('TRACE_SLOT_TYPE', `Missing/incorrectly typed slot: ${part.name}`);
    return String(slots[part.name]);
  }).join('');
}
/** Replace actual values with typed names; never put slot values in public templates. */
function portableText(text: string, policy: TraceDataPolicy, slots: Readonly<Record<string, Json>>): TraceText {
  const bindings = policy.slots.map(s => ({ name: s.name, value: String(slots[s.name]) })).sort((a, b) => b.value.length - a.value.length);
  if (new Set(bindings.map(b => b.value)).size !== bindings.length) traceFail('TRACE_NOT_PORTABLE', 'Equal runtime slot values have ambiguous data provenance');
  const parts: TraceText = []; let literal = '';
  for (let i = 0; i < text.length;) {
    const binding = bindings.find(b => b.value && text.startsWith(b.value, i));
    if (binding) { if (literal) parts.push({ kind: 'literal', value: literal }); literal = ''; parts.push({ kind: 'slot', name: binding.name }); i += binding.value.length; }
    else literal += text[i++]!;
  }
  if (literal || !parts.length) parts.push({ kind: 'literal', value: literal });
  return parts;
}
function assertNoSlotLiterals(step: unknown, policy: TraceDataPolicy, slots: Readonly<Record<string, Json>>) {
  const strings = (value: unknown): string[] => typeof value === 'string' ? [value] : Array.isArray(value) ? value.flatMap(strings) : value && typeof value === 'object' ? Object.entries(value).flatMap(([key, item]) => key === 'name' && (value as { kind?: string }).kind === 'slot' ? [] : strings(item)) : [];
  for (const slot of policy.slots) {
    const value = String(slots[slot.name]);
    if (value && strings(step).some(s => s.includes(value))) traceFail('TRACE_NOT_PORTABLE', 'Runtime data in selectors/conditions/literals is not a portable dependency');
  }
}
export function compatibleTrace(revision: TraceRevision, query: TraceLookupQuery): boolean {
  const c = revision.compatibility, now = query.current;
  return canonicalJson(revision.identity) === canonicalJson(query.identity) && c.appId === now.appId && c.platform === now.platform && c.deviceProtocolVersion === now.deviceProtocolVersion && c.actionVersion === now.actionVersion &&
    c.requiredCapabilities.every(p => now.capabilities.includes(p)) && (c.builds.policy === 'any' || c.builds.hashes.includes(now.buildHash));
}
export function matchesTraceContext(snapshot: Readonly<RuntimeSnapshot>, compatibility: TraceCompatibility, conditions: TraceGuards['before'], currentTimeMs?: number): boolean {
  // Immutable historical proof must not expire during source reconstitution.
  // Live readers use the same age/skew contract as Device's guarded actions.
  if (currentTimeMs !== undefined && !isActionSnapshotFresh(snapshot.at, currentTimeMs)) return false;
  const g = compatibility.geometry;
  if (snapshot.treeError || snapshot.appId !== compatibility.appId || snapshot.width !== g.width || snapshot.height !== g.height || g.rotation !== undefined && snapshot.rotation !== g.rotation) return false;
  return conditions.every(condition => {
    // A proof for another selector cannot prove this absence. Positive conditions
    // use Device's actual predicate/geometry semantics, including partial trees.
    const native = NativeAbsenceProof.safeParse(snapshot.absenceProof);
    const absenceProof = native.success && sameUIConditionSelector(native.data.selector, condition.selector) ? native.data : undefined;
    try { return evaluateUIConditionProof(uiProofFromSnapshot(condition, { ...snapshot, absenceProof } as RuntimeSnapshot)).status === 'matched'; }
    catch { return false; } // Malformed/ambiguous proof is never a context match.
  });
}
/** Positive visible semantic context only; never infer absence from missing nodes
 * or retain runtime slots/IDs. Business matchers still run against current evidence. */
function observedGuards(snapshot: RuntimeSnapshot, profile: GoalTraceProfile, slots: Readonly<Record<string, Json>>): TraceGuards['before'] {
  const conditions = new Map<string, TraceGuards['before'][number]>();
  for (const element of snapshot.elements) {
    const selector = suggestSelector(element, snapshot.elements);
    if (!selector) continue;
    const condition = { selector, state: 'visible' as const };
    if (!matchesTraceContext(snapshot, profile.compatibility, [condition])) continue;
    try { assertNoSlotLiterals(condition, profile.dataPolicy, slots); }
    catch (error) { if (error instanceof TraceError && error.code === 'TRACE_NOT_PORTABLE') continue; throw error; }
    conditions.set(canonicalJson(condition), condition);
  }
  if (!conditions.size || conditions.size > 30) traceFail('TRACE_NOT_PORTABLE', 'Observed step context must have 1–30 unique portable positive guards');
  return [...conditions.entries()].sort(([a], [b]) => a.localeCompare(b)).map(([, condition]) => condition);
}
type NativeOperation = { intent: Extract<AcknowledgedFact['fact'], { kind: 'operation.intent' }>; receipt: Extract<AcknowledgedFact['fact'], { kind: 'operation.receipt' }>; sdk: OperationReceipt; sequence: number };
function nativeOperations(facts: readonly AcknowledgedFact[], scopeInstanceId: string): NativeOperation[] {
  for (const e of facts) if (e.receipt.factId !== e.fact.factId || e.receipt.payloadHash !== jsonHash(e.fact)) traceFail('TRACE_ACK', 'Trace source is not an acknowledged fact');
  return facts.filter(e => e.fact.kind === 'operation.intent' && e.fact.scopeInstanceId === scopeInstanceId).flatMap(entry => {
    const intent = entry.fact as NativeOperation['intent'];
    const settled = facts.find(e => e.fact.kind === 'operation.receipt' && e.fact.operationId === intent.operationId);
    if (!settled || settled.fact.kind !== 'operation.receipt' || settled.fact.status !== 'completed') traceFail('TRACE_NOT_PORTABLE', 'Incomplete/unknown/rejected scope work cannot become a candidate');
    if (!intent.deviceRequest) return [];
    const receipt = settled.fact, sdk = receipt.sdkReceipt as unknown as OperationReceipt, request = intent.deviceRequest;
    if (!sdk || sdk.id !== intent.operationId || receipt.nativeReceiptId !== sdk.id || sdk.sessionId !== request.sessionId || sdk.method !== request.method || sdk.status !== 'completed' || !sdk.endedAt || sdk.requestHash !== intent.inputHash || intent.inputHash !== jsonHash({ method: request.method, input: request.input }) || settled.receipt.serverSequence <= entry.receipt.serverSequence) traceFail('TRACE_PROTOCOL', 'Candidate must agree with the exact controlled intent and native ACK');
    return [{ intent, receipt, sdk, sequence: entry.receipt.serverSequence }];
  }).sort((a, b) => a.sequence - b.sequence);
}
function snapshotOf(op: NativeOperation): RuntimeSnapshot | undefined {
  const method = op.intent.deviceRequest!.method;
  const result = op.sdk.result as { observation?: RuntimeSnapshot } | undefined;
  return method === 'snapshot' || method === 'wait' ? op.sdk.result as RuntimeSnapshot : result?.observation;
}
export interface TraceRecordingInput {
  bundle: CaseBundle; grant: AttemptGrant; scopeId: string; scopeInstanceId: string; occurrence: number; slots: Readonly<Record<string, Json>>;
  profile: GoalTraceProfile; strategy: StrategyRegistration; graph: ExecutionGraphRegistration; sourceBuildHash: string; facts: readonly AcknowledgedFact[];
}
/** Source facts, never a strategy's claimed receipt or caller-supplied step list. */
function operationBinding(op: NativeOperation) {
  return { operationId: op.intent.operationId, inputHash: op.intent.inputHash, intentFactId: op.intent.factId, receiptFactId: op.receipt.factId, sdkReceiptHash: jsonHash(op.sdk) };
}
export function recordTraceRevision(input: TraceRecordingInput): TraceRevision {
  const { profile, slots } = input;
  validateTraceBindings(profile.dataPolicy, input.bundle.manifest.parameters.values, slots);
  if (input.graph.artifactGraphHash !== executionArtifactGraphHash(input.bundle)) traceFail('TRACE_GRAPH', 'Registered graph does not bind the actual bundle artifacts');
  const operations = nativeOperations(input.facts, input.scopeInstanceId), steps: TraceStep[] = [], bindings: TraceRevision['source']['operations'] = [];
  // A safe zero-admission replay miss may leave preflight reads in this scope.
  // Entry proof must precede ALL portable work; it cannot be borrowed from a later
  // intermediate state. Reconstitution uses the same acknowledged read-only prefix.
  const firstStep = operations.findIndex(op => op.intent.deviceRequest!.method !== 'snapshot');
  const entry = operations.slice(0, firstStep < 0 ? operations.length : firstStep).find(op => matchesTraceContext(snapshotOf(op)!, profile.compatibility, profile.guards.before)), exit = operations.at(-1);
  assertNoSlotLiterals(profile.guards, profile.dataPolicy, slots);
  if (!entry || !exit || entry.intent.deviceRequest!.method !== 'snapshot' || exit.intent.deviceRequest!.method !== 'snapshot' ||
    !matchesTraceContext(snapshotOf(entry)!, profile.compatibility, profile.guards.before) || !matchesTraceContext(snapshotOf(exit)!, profile.compatibility, profile.guards.after)) traceFail('TRACE_NOT_PORTABLE', 'ACKed scope entry/exit observations must satisfy the immutable boundary policy');
  for (let i = 0; i < operations.length; i++) {
    const op = operations[i]!, request = op.intent.deviceRequest!;
    if (request.method === 'snapshot') continue;
    const preceding = operations.slice(0, i).reverse().find(p => snapshotOf(p));
    const before = preceding && snapshotOf(preceding);
    const afterOp = operations.slice(i).find(p => snapshotOf(p));
    const after = afterOp && snapshotOf(afterOp);
    if (!before || !after || operations.slice(operations.indexOf(preceding!) + 1, i).some(p => p.intent.operationKind === 'device_action') || operations.slice(i + 1, operations.indexOf(afterOp!)).some(p => p.intent.operationKind === 'device_action')) traceFail('TRACE_NOT_PORTABLE', 'Every step needs its own acknowledged current before/after observations');
    const guards = { before: observedGuards(before, profile, slots), after: observedGuards(after, profile, slots) };
    let step: TraceStep;
    if (request.method === 'wait') {
      const condition = request.input as { selector: TraceGuards['before'][number]['selector']; state: TraceGuards['before'][number]['state']; timeoutMs: number; stableMs: number };
      if (condition.timeoutMs > profile.maxWaitMs) traceFail('TRACE_POLICY', 'Wait exceeds frozen policy');
      step = TraceStep.parse({ ...guards, kind: 'wait', condition: { selector: condition.selector, state: condition.state }, timeoutMs: condition.timeoutMs, stableMs: condition.stableMs });
    } else if (request.method === 'batch') {
      const raw = request.input as { steps: unknown[] }, result = op.sdk.result as { steps?: { index: number; kind: string }[] };
      if (raw.steps.length !== 1 || result?.steps?.length !== 1 || result.steps[0]?.index !== 0 || result.steps[0]?.kind !== (raw.steps[0] as { kind: string }).kind) traceFail('TRACE_PROTOCOL', 'Only fully acknowledged single controlled steps can be recorded');
      const action = DeviceBatchStep.parse(raw.steps[0]);
      if (action.kind === 'tap') step = { ...guards, kind: 'tap', selector: action.selector, timeoutMs: action.timeoutMs };
      else if (action.kind === 'fill') step = { ...guards, kind: 'fill', selector: action.selector, text: portableText(action.text, profile.dataPolicy, slots), timeoutMs: action.timeoutMs };
      else if (action.kind === 'back') step = { ...guards, kind: 'back' };
      else if (action.kind === 'open_url') step = { ...guards, kind: 'open_url', url: portableText(action.url, profile.dataPolicy, slots) };
      else traceFail('TRACE_NOT_PORTABLE', 'Raw coordinate/unsupported batch actions are not portable');
    } else {
      const action = (request.input as { action: { type: string; ref?: string; text?: string; url?: string }; snapshotId: string }).action;
      if (action.type === 'back') step = { ...guards, kind: 'back' };
      else if (action.type === 'open_url') step = { ...guards, kind: 'open_url', url: portableText(action.url!, profile.dataPolicy, slots) };
      else if (action.type === 'tap' || action.type === 'fill') {
        if ((request.input as { snapshotId: string }).snapshotId !== before.id) traceFail('TRACE_PROTOCOL', 'Semantic action must bind the actual latest observation');
        const element = before.elements.find(e => e.ref === action.ref), selector = element && suggestSelector(element, before.elements);
        if (!selector) traceFail('TRACE_NOT_PORTABLE', 'Visual/model target cannot be re-resolved semantically');
        step = action.type === 'tap' ? { ...guards, kind: 'tap', selector, timeoutMs: 5000 } : { ...guards, kind: 'fill', selector, text: portableText(action.text!, profile.dataPolicy, slots), timeoutMs: 5000 };
      } else traceFail('TRACE_NOT_PORTABLE', 'Visual coordinates/gesture/ref-only actions require relearning, not strict replay');
    }
    assertNoSlotLiterals(step, profile.dataPolicy, slots); steps.push(TraceStep.parse(step));
    bindings.push(operationBinding(op));
  }
  if (!steps.length) traceFail('TRACE_NO_STEPS', 'A successful goal with no actual portable operations is not a trace');
  return immutable(TraceRevision.parse({ schemaVersion: 2, revisionId: executionId('trace', input.grant.attemptId, input.grant.generation, input.scopeInstanceId),
    identity: traceIdentity(input.bundle, input.scopeId, input.strategy, input.graph, profile), strategy: input.strategy, graph: input.graph, maxWaitMs: profile.maxWaitMs, dataPolicy: profile.dataPolicy, compatibility: profile.compatibility, steps,
    guardPolicy: guardPolicy(profile.guards),
    source: { attemptId: input.grant.attemptId, generation: input.grant.generation, ownerId: input.grant.ownerId, scopeInstanceId: input.scopeInstanceId, occurrence: input.occurrence,
      bundleHash: input.bundle.hash, manifestHash: input.bundle.manifestArtifact.hash, sourceBuildHash: input.sourceBuildHash, operations: bindings,
      boundaries: { entry: operationBinding(entry), exit: operationBinding(exit) } } }));
}
export function recordScopeTrace(scope: ScopeContext, profile: GoalTraceProfile, strategy: StrategyRegistration, graph: ExecutionGraphRegistration, sourceBuildHash: string) {
  return recordTraceRevision({ ...scope, profile, strategy, graph, sourceBuildHash, facts: scope.acknowledgedOperations() });
}
/** Repository-side reconstitution: templates must describe the actual acknowledged
 * source operations, even if an untrusted worker submits different candidate bytes. */
export function verifyTraceSource(revision: TraceRevision, input: Omit<TraceRecordingInput, 'profile'> & { maxWaitMs: number }) {
  const rebuilt = recordTraceRevision({ ...input, profile: { dataPolicy: revision.dataPolicy, compatibility: revision.compatibility, guards: revision.guardPolicy.scope, maxWaitMs: input.maxWaitMs } });
  if (canonicalJson(rebuilt) !== canonicalJson(revision)) traceFail('TRACE_SOURCE_MISMATCH', 'Candidate bytes do not describe the actual ACKed controlled actions/source');
}
