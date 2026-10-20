import { op, type TestContext } from "./index.js";

export interface AgentActOptions {
  readonly selector?: { id?: string; text?: string; nodeId?: string };
  readonly operation?: "tap" | "type" | "swipe" | "key";
  readonly params?: Record<string, unknown>;
}

export interface AgentObservation {
  readonly observation: unknown;
  readonly captureSeq?: string;
}

export class Agent {
  constructor(private readonly context: TestContext) {}

  async act(goal: string, options: AgentActOptions = {}): Promise<unknown> {
    if (!goal.trim()) throw new Error("AGENT_GOAL_REQUIRED");
    if (!options.operation) throw new Error("AGENT_ACT_REQUIRES_ENGINE_PLAN");
    const params = { ...(options.params ?? {}) };
    if (options.selector) params.selector = options.selector;
    switch (options.operation) {
      case "tap": return this.context.ui.tap((params.selector ?? {}) as { id?: string; text?: string; nodeId?: string });
      case "type": return this.context.ui.type((params.selector ?? {}) as { id?: string; text?: string; nodeId?: string }, params.text as string);
      case "swipe": return this.context.ui.swipe(params);
      case "key": return this.context.ui.key(String(params.key ?? ""));
    }
  }

  async check(expectation: string, baseline: string): Promise<unknown> {
    if (!expectation.trim() || !baseline.trim()) throw new Error("AGENT_CHECK_REQUIRES_EXPECTATION_AND_BASELINE");
    return op("check.visual", { obligationId: `agent:${baseline}`, baseline, expectation });
  }

  async query<T = unknown>(_instruction: string, _schema: unknown): Promise<T> {
    throw new Error("AGENT_QUERY_REQUIRES_CONFIGURED_MODEL_PORT");
  }

  async waitFor<T = unknown>(predicate: (observation: unknown) => T | false, options: { timeoutMs?: number; intervalMs?: number } = {}): Promise<T> {
    const deadline = Date.now() + Math.max(1, Math.min(options.timeoutMs ?? 10000, 120000));
    const interval = Math.max(25, Math.min(options.intervalMs ?? 150, 5000));
    let last: unknown;
    while (Date.now() <= deadline) {
      last = await this.context.ui.observe();
      const value = predicate(last);
      if (value !== false) return value;
      await new Promise((resolve) => setTimeout(resolve, interval));
    }
    throw new Error(`AGENT_WAIT_TIMEOUT:${JSON.stringify(last).slice(0, 200)}`);
  }

  async watch<T = unknown>(
    _instruction: string,
    _schema: unknown,
    options: { durationMs?: number; intervalMs?: number; maxFrames?: number } = {},
  ): Promise<{ frames: AgentObservation[]; status: "complete" | "incomplete" }> {
    const duration = Math.max(1, Math.min(options.durationMs ?? 2500, 120000));
    const interval = Math.max(25, Math.min(options.intervalMs ?? 500, 10000));
    const maxFrames = Math.max(1, Math.min(options.maxFrames ?? 6, 64));
    const end = Date.now() + duration;
    const frames: AgentObservation[] = [];
    while (Date.now() <= end && frames.length < maxFrames) {
      const observation = await this.context.ui.observe();
      frames.push({ observation });
      if (frames.length < maxFrames) await new Promise((resolve) => setTimeout(resolve, interval));
    }
    return { frames, status: Date.now() >= end ? "complete" : "incomplete" };
  }
}
