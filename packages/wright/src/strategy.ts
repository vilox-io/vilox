import {z} from 'zod';
import { StrategyRegistration, TraceText, UICondition, type TraceAction } from './contract.js';
import { bytesHash, canonicalJson, immutable } from './identity.js';
import { TraceError, type GoalTraceProfile } from './trace.js';
import type { ScopeContext, Json } from './ports.js';
import type { ControlledPage, ControlledActions } from './controlled-page.js';
export type FrozenGoal = { id: string; text: string };
export type ScopeExecutionOutcome = { status: 'completed' | 'blocked' | 'unknown'; reason?: string };
export interface GoalStrategy { execute(goal: FrozenGoal, context: ScopeContext): Promise<ScopeExecutionOutcome> }
export interface StrategyPorts {
  readonly page: ControlledPage; readonly actions: ControlledActions; readonly signal: AbortSignal;
  readonly parameters: Readonly<Record<string, Json>>; readonly slots: Readonly<Record<string, Json>>;
  readonly profile: GoalTraceProfile;
  remaining(maximum?: number): number; takeDecision(): void;
  requestModel?: (input: Json) => Promise<Json>;
  /** Portable action request; scope guards are checked at entry/exit, and replay
   * step guards are derived from acknowledged current observations, not supplied. */
  perform(action: TraceAction): Promise<void>;
}
export interface StrategyModule {
  apiVersion: 2; implementationHash: string;
  createStrategy(ports: StrategyPorts): GoalStrategy | Promise<GoalStrategy>;
  validate?(ports: StrategyPorts): void | Promise<void>;
}
export interface StrategyModulePort {
  load(metadata: StrategyRegistration, signal: AbortSignal): Promise<{ bytes: Uint8Array; exports: StrategyModule }>;
}
/** Registry metadata operations are inert. Import/factory/validate happen ONLY in
 * instantiate(), after Agent's mode, port, graph and trace-miss checks. */
export class GoalStrategyRegistry {
  readonly #entries = new Map<string, { metadata: StrategyRegistration; module: StrategyModulePort }>();
  register(input: StrategyRegistration, module: StrategyModulePort) {
    const metadata = immutable(StrategyRegistration.parse(input)), old = this.#entries.get(metadata.id);
    if (old) {
      if (canonicalJson(old.metadata) !== canonicalJson(metadata) || old.module !== module) throw new TraceError('STRATEGY_ID_CONFLICT', 'Immutable strategy registration cannot be replaced');
      return;
    }
    if (!module?.load) throw new TraceError('STRATEGY_MODULE_MISSING', 'A real module loader is required');
    this.#entries.set(metadata.id, { metadata, module });
  }
  metadata(id: string): StrategyRegistration | undefined { return this.#entries.get(id)?.metadata; }
  async instantiate(id: string, ports: StrategyPorts): Promise<GoalStrategy> {
    const entry = this.#entries.get(id);
    if (!entry) throw new TraceError('STRATEGY_MISSING', 'No registered goal strategy');
    if (entry.metadata.apiVersion !== 2) throw new TraceError('STRATEGY_API_UNSUPPORTED', 'Unsupported strategy API');
    ports.remaining();
    const loaded = await entry.module.load(entry.metadata, ports.signal);
    ports.remaining();
    if (loaded.bytes.byteLength !== entry.metadata.module.size || bytesHash(loaded.bytes) !== entry.metadata.module.hash || loaded.exports.apiVersion !== 2 || loaded.exports.implementationHash !== entry.metadata.implementationHash || typeof loaded.exports.createStrategy !== 'function') throw new TraceError('STRATEGY_IDENTITY', 'Loaded strategy does not match its frozen immutable implementation');
    await loaded.exports.validate?.(ports); ports.remaining();
    const strategy = await loaded.exports.createStrategy(ports); ports.remaining();
    if (!strategy || typeof strategy.execute !== 'function') throw new TraceError('STRATEGY_API_UNSUPPORTED', 'Factory must return GoalStrategy.execute, not ExecutionStrategy.decide');
    return strategy;
  }
}
const goalAction = z.discriminatedUnion('kind', [
  z.object({ kind: z.literal('tap'), selector: UICondition.shape.selector, timeoutMs: z.number().int().min(100).max(30000) }).strict(),
  z.object({ kind: z.literal('fill'), selector: UICondition.shape.selector, text: TraceText, timeoutMs: z.number().int().min(100).max(30000) }).strict(),
  z.object({ kind: z.literal('back') }).strict(),
  z.object({ kind: z.literal('open_url'), url: TraceText }).strict(),
]);
export const GoalDecision = z.discriminatedUnion('status', [
  z.object({ status: z.literal('done') }).strict(),
  z.object({ status: z.literal('blocked'), reason: z.string().min(1) }).strict(),
  z.object({ status: z.literal('action'), action: goalAction }).strict(),
  // Explicit UI condition, never spec.checks[0] or a bare sleep/model reason.
  z.object({ status: z.literal('wait'), condition: UICondition, timeoutMs: z.number().int().min(100).max(60000), stableMs: z.number().int().min(0).max(3000) }).strict(),
]);
/** The ONLY decision loop. AgentExecutor selects this or replay, never wraps it. */
export function createBoundedModelStrategy(ports: StrategyPorts): GoalStrategy {
  return { execute: async goal => {
    if (!ports.requestModel) return { status: 'blocked', reason: 'MODEL_PORT_MISSING' };
    const history: Json[] = [];
    while (true) {
      ports.takeDecision(); ports.remaining();
      const observation = await ports.page.snapshot({ compact: false, maxElements: 3000 });
      const raw = await ports.requestModel({ goal, parameters: { ...ports.parameters }, slots: { ...ports.slots }, observation: JSON.parse(JSON.stringify(observation.snapshot)) as Json, history });
      ports.remaining();
      const parsed = GoalDecision.safeParse(raw);
      if (!parsed.success) return { status: 'blocked', reason: 'STRATEGY_DECISION_INVALID: explicit semantic action/UI wait required' };
      const decision = parsed.data;
      if (decision.status === 'done') return { status: 'completed' }; // NOT a business pass.
      if (decision.status === 'blocked') return { status: 'blocked', reason: decision.reason };
      if (decision.status === 'wait' && decision.timeoutMs > ports.profile.maxWaitMs) return { status: 'blocked', reason: 'STRATEGY_WAIT_POLICY' };
      const action: TraceAction = decision.status === 'action' ? decision.action : { kind: 'wait', condition: decision.condition, timeoutMs: decision.timeoutMs, stableMs: decision.stableMs };
      await ports.perform(action); ports.remaining();
      history.push({ status: decision.status, completed: true });
    }
  } };
}
