import { op, type TestContext } from "./index.js";
import { setTimeout as delay } from "node:timers/promises";
import type { AuthorOperationRunner } from "./runtime.js";
import type { ObservationProjection, AttemptAgentCheckParams, CheckResult } from "./generated/protocol.js";

export type AgentCheckOptions = Pick<AttemptAgentCheckParams, "observations" | "observationId" | "reference" | "referenceScope" | "requireExisting">;
export interface AgentWaitOptions {
  readonly timeoutMs?: number;
  readonly intervalMs?: number;
  /** Structure by default; pixels are explicit, and autonomous predicates use none. */
  readonly projection?: ObservationProjection | "none";
}

export class AgentWaitError extends Error {
  constructor(readonly code: "AGENT_WAIT_INVALID" | "AGENT_WAIT_ABORTED" | "AGENT_WAIT_TIMEOUT") {
    super(code);
    this.name = "AgentWaitError";
  }
}

export class Agent {
  constructor(private readonly context: TestContext, private readonly run: AuthorOperationRunner) {
    if (typeof run !== "function" || !context.signal || typeof context.signal.addEventListener !== "function")
      throw new TypeError("AUTHOR_OPERATION_LIFECYCLE_REQUIRED");
  }

  async check(expectation: string, obligationId: string, options: AgentCheckOptions = {}): Promise<CheckResult> {
    if (!expectation.trim() || !obligationId.trim()) throw new Error("AGENT_CHECK_REQUIRES_EXPECTATION_AND_OBLIGATION");
    const { observations, observationId, reference, referenceScope, requireExisting } = options;
    return op<CheckResult>("agent.check", { obligationId, expectation, observations, observationId, reference, referenceScope, requireExisting });
  }

  async waitFor<T = unknown>(predicate: (observation: unknown) => T | false | Promise<T | false>, options: AgentWaitOptions = {}): Promise<T> {
    return this.run(async () => {
      const timeout = options.timeoutMs ?? this.context.timeouts.assertionMs, interval = options.intervalMs ?? 150, projection = options.projection ?? "tree";
      if (typeof predicate !== "function" || !Number.isSafeInteger(timeout) || timeout < 1 || timeout > 9223372036854 ||
          !Number.isInteger(interval) || interval < 25 || interval > 5000 ||
          !["tree", "pixels", "combined", "none"].includes(projection)) throw new AgentWaitError("AGENT_WAIT_INVALID");
      const deadline = performance.now() + Math.min(timeout, this.context.timeouts.remainingMs()), budget = new AbortController();
      const signal = AbortSignal.any([this.context.signal, budget.signal]);
      const reason = () => new AgentWaitError(this.context.signal.aborted ? "AGENT_WAIT_ABORTED" : "AGENT_WAIT_TIMEOUT");
      let onAbort!: () => void;
      const interrupted = new Promise<never>((_, reject) => {
        onAbort = () => reject(reason());
        if (signal.aborted) onAbort(); else signal.addEventListener("abort", onAbort, { once: true });
      });
      void interrupted.catch(() => {});
      let timer: ReturnType<typeof setTimeout> | undefined;
      const arm = () => { const remaining = deadline - performance.now(); if (remaining <= 0) budget.abort(); else timer = setTimeout(arm, Math.min(remaining, 2147483647)); };
      arm();
      const check = () => {
        if (signal.aborted) throw reason();
        if (performance.now() >= deadline) throw new AgentWaitError("AGENT_WAIT_TIMEOUT");
      };
      const within = <V>(read: () => Promise<V>) => Promise.race([Promise.resolve().then(() => { check(); return read(); }), interrupted]);
      try {
        for (;;) {
          check();
          const observation = projection === "none" ? undefined : await within(() => this.context.ui.observe({ projection, signal }));
          check();
          const value = await within(async () => predicate(observation));
          check();
          if (value !== false) return value;
          await within(() => delay(Math.min(interval, Math.max(0, deadline - performance.now())), undefined, { signal }));
        }
      } finally {
        clearTimeout(timer);
        signal.removeEventListener("abort", onAbort);
        budget.abort();
      }
    });
  }
}
