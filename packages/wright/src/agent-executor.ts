import { ExecutionGraphRegistration } from './contract.js';
import { executionId, immutable } from './identity.js';
import { ExecutionFault } from './runtime-fault.js';
import { GoalStrategyRegistry, type StrategyPorts } from './strategy.js';
import { TraceReplayer, performTraceAction } from './trace-replayer.js';
import { TraceError, freezeTraceProfile, executionArtifactGraphHash, traceIdentity, recordScopeTrace, validateTraceBindings, matchesTraceContext, type GoalTraceProfile } from './trace.js';
import type { GrantedGoalPort, ScopeContext, TraceStorePort, ExecutionGraphPort, TraceLookupQuery } from './ports.js';

export interface AgentExecutorOptions {
  registry: GoalStrategyRegistry; traces: TraceStorePort; graphs: ExecutionGraphPort;
  selection?: { id: string; source: 'explicit' | 'project-default' | 'frozen' };
  profiles: Readonly<Record<string, GoalTraceProfile>>;
  current: TraceLookupQuery['current'];
}
/** Real GrantedGoalPort; no Device session, second planner or local ledger. */
export class AgentExecutor implements GrantedGoalPort {
  readonly supportedModes = Object.freeze(['learn', 'replay', 'relearn'] as const);
  readonly #options: AgentExecutorOptions;
  constructor(options: AgentExecutorOptions) {
    this.#options = Object.freeze({ ...options, selection: options.selection && immutable({ ...options.selection }), current: immutable(structuredClone(options.current)),
      profiles: Object.freeze(Object.fromEntries(Object.entries(options.profiles).map(([id, profile]) => [id, freezeTraceProfile(profile)]))) });
  }
  async execute(goal: { id: string; text: string }, scope: ScopeContext) {
    const o = this.#options, mode = scope.grant.mode;
    scope.remaining();
    if (goal.id !== scope.scopeId || scope.bundle.manifest.scopes.find(s => s.id === goal.id)?.goal !== goal.text) throw new ExecutionFault('contract', 'Agent goal must be the frozen current scope goal');
    const profile = o.profiles[goal.id], metadata = o.selection && o.registry.metadata(o.selection.id);
    const blocked = (reason: string) => ({ status: 'blocked' as const, reason });
    // Inert metadata only: explicit replay+model rejection precedes store and import.
    if (mode === 'replay' && o.selection?.source === 'explicit' && metadata?.usesModel) return blocked('REPLAY_EXPLICIT_MODEL_STRATEGY_FORBIDDEN');
    if (!metadata) return blocked('STRATEGY_MISSING: exactly one registered strategy identity is required');
    if (metadata.apiVersion !== 2) return blocked('STRATEGY_API_UNSUPPORTED');
    if (!profile) return blocked('TRACE_PROFILE_MISSING');
    if (o.current.appId !== scope.bundle.manifest.appId || o.current.platform !== scope.bundle.manifest.platform) throw new ExecutionFault('contract', 'Granted trace target differs from the current frozen case');
    const registration = scope.executionGraph ?? o.graphs.resolve(scope.bundle);
    scope.remaining();
    const graph = registration && ExecutionGraphRegistration.parse(registration);
    if (graph && graph.artifactGraphHash !== executionArtifactGraphHash(scope.bundle)) throw new ExecutionFault('contract', 'Effective graph registration does not bind actual frozen artifacts');
    if (mode === 'replay' && !graph) return blocked('EXECUTION_GRAPH_UNQUALIFIED: 02c host registration required');
    if (mode === 'replay' && graph!.requiredModelPaths.length) return blocked('REPLAY_REQUIRED_MODEL_PATH: oracle/helper/visual dependency');
    let dataDeclared = false;
    try { validateTraceBindings(profile.dataPolicy, scope.parameters, scope.slots); dataDeclared = true; }
    catch (error) {
      if (!(error instanceof TraceError) || !['TRACE_DATA_UNDECLARED', 'TRACE_SLOT_TYPE'].includes(error.code)) throw error;
      if (mode === 'replay') return blocked(error.code);
    }
    const query = graph && dataDeclared ? { identity: traceIdentity(scope.bundle, goal.id, metadata, graph, profile), current: o.current } : undefined;
    if (mode !== 'relearn' && query) {
      let selected;
      try { selected = await o.traces.lookup(query); }
      catch (error) { throw new ExecutionFault('evidence', `Trace store/protocol error, not an ordinary miss: ${String(error)}`); }
      scope.remaining();
      if (selected.status === 'hit') {
        try {
          const replay = await new TraceReplayer().replay(selected.revision, scope, query);
          scope.remaining();
          if (replay.status === 'completed') return { status: 'completed' as const };
          if (mode === 'replay') return blocked(`TRACE_MISS: ${replay.reason}`);
          // Only a known preflight/precondition miss with no admitted replay step.
          if (scope.acknowledgedOperations().some(e => e.fact.kind === 'operation.intent' && (e.fact.operationKind === 'device_action' || e.fact.deviceRequest?.method === 'wait'))) throw new ExecutionFault('operation', 'Replay admission occurred; learning fallback forbidden');
        } catch (error) {
          if (error instanceof TraceError) throw new ExecutionFault(error.code === 'TRACE_CORRUPT' || error.code === 'TRACE_PROTOCOL' ? 'contract' : 'operation', `Replay stopped without restart/fallback: ${error.code}: ${error.message}`);
          throw error;
        }
      } else if (mode === 'replay') return blocked(`TRACE_${selected.status.toUpperCase()}: ${selected.reason}`);
    } else if (mode === 'replay') return blocked('TRACE_UNQUALIFIED');
    // Replay never reaches ANY strategy module/factory/validate, including misses.
    if (metadata.requiredCapabilities.some(c => !o.current.capabilities.includes(c))) return blocked('STRATEGY_CAPABILITY_UNSUPPORTED');
    if (metadata.requiredPorts.some(p => !scope.availablePorts.includes(p))) return blocked('STRATEGY_PORT_MISSING');
    // Declared guards belong to this scope's boundaries, not each decision/action.
    const entry = await scope.page.snapshot({ compact: false, maxElements: 3000 });
    if (!matchesTraceContext(entry.snapshot, profile.compatibility, profile.guards.before, Date.now())) return blocked('TRACE_CONTEXT_MISS: scope entry guard did not hold');
    const ports: StrategyPorts = Object.freeze({ page: scope.page, actions: scope.actions, signal: scope.signal, parameters: scope.parameters, slots: scope.slots, profile,
      remaining: scope.remaining, takeDecision: scope.takeDecision,
      ...(metadata.usesModel ? { requestModel: scope.requestModel } : {}),
      perform: async (step: Parameters<StrategyPorts['perform']>[0]) => { scope.remaining(); await performTraceAction(scope, step, profile.compatibility, profile.dataPolicy); scope.remaining(); },
    });
    let strategy;
    try { strategy = await o.registry.instantiate(metadata.id, ports); }
    catch (error) { if (error instanceof TraceError) throw new ExecutionFault('contract', `${error.code}: ${error.message}`); throw error; }
    const strategyContext = metadata.usesModel ? scope : Object.freeze({ ...scope,
      availablePorts: scope.availablePorts.filter(p => p !== 'model'), requestModel: async () => { throw new ExecutionFault('contract', 'Strategy model use was not declared by its immutable registration'); },
    });
    const result = await strategy.execute(goal, strategyContext); scope.remaining();
    if (!result || !['completed', 'blocked', 'unknown'].includes(result.status)) throw new ExecutionFault('contract', 'GoalStrategy returned an incompatible execution outcome');
    if (result.status !== 'completed') return result;
    const exit = await scope.page.snapshot({ compact: false, maxElements: 3000 });
    if (!matchesTraceContext(exit.snapshot, profile.compatibility, profile.guards.after, Date.now())) throw new ExecutionFault('operation', 'TRACE_POSTCONDITION: scope exit guard did not hold');
    if (query && scope.bundle.manifest.scopes.find(s => s.id === goal.id)!.cacheable && !graph!.requiredModelPaths.length) {
      let revision;
      try { revision = recordScopeTrace(scope, profile, metadata, graph!, o.current.buildHash); }
      catch (error) {
        if (error instanceof TraceError && ['TRACE_NOT_PORTABLE', 'TRACE_NO_STEPS', 'TRACE_DATA_UNDECLARED', 'TRACE_SLOT_TYPE'].includes(error.code)) return { status: 'completed' as const, reason: `Not cache eligible: ${error.code}` };
        throw new ExecutionFault('contract', `Candidate source verification failed: ${String(error)}`);
      }
      scope.remaining();
      try { await o.traces.storeCandidate(executionId('candidate', scope.grant.attemptId, scope.grant.generation, scope.scopeInstanceId), revision); }
      catch (error) { throw new ExecutionFault('evidence', `Immutable candidate storage failed: ${String(error)}`); }
      scope.remaining();
    }
    // The body resumes in source order, and CaseContext runs author checks separately.
    return { status: 'completed' as const };
  }
}
