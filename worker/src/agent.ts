import { op, OpError, runtime, type TestContext, type SecretRef } from "./index.js";
import { randomUUID } from "node:crypto";
import { setTimeout as delay } from "node:timers/promises";
import type { AuthorOperationRunner } from "./author-operation.js";
import type { VisualTargetResult, NativeInput } from "./generated/protocol.js";
import type { Selector } from "./selector.js";

export type { VisualTargetResult } from "./generated/protocol.js";
export interface VisualLocateOptions { readonly precision?: "direct" | "refine" }

export class VisualTargetError extends Error {
  constructor(readonly code: string) { super(code); this.name = "VisualTargetError"; }
}

function settledInput(value: unknown, inputId: string, operation?: string): NativeInput {
  const input = value as NativeInput | undefined;
  if (!input || input.inputId !== inputId || operation && input.operation !== operation ||
      !["settled_ok", "settled_error", "not_sent", "rejected_before_effect"].includes(input.settlement)) {
    runtime().fenced = true;
    throw new OpError("INPUT_UNCERTAIN", { inputId });
  }
  if (input.settlement !== "settled_ok") throw new OpError("NATIVE_INPUT_FAILED", input);
  return input;
}

function immutableTarget(value: VisualTargetResult): Readonly<VisualTargetResult> {
  const bounds = value?.bounds;
  if (!value?.targetId || !value.observationId || !value.captureSeq || !value.deviceId || !value.appContext ||
      !value.evidenceId || !value.screenshotRef || !/^[a-f0-9]{64}$/.test(value.imageHash) ||
      !["direct", "refine"].includes(value.precision) || typeof value.description !== "string" || !value.description.trim() ||
      !Number.isInteger(value.width) || !Number.isInteger(value.height) || value.width < 1 || value.height < 1 || value.width > 16384 || value.height > 16384 ||
      !Array.isArray(bounds) || bounds.length !== 4 || !bounds.every(Number.isInteger) ||
      bounds[0] < 0 || bounds[1] < 0 || bounds[2] <= bounds[0] || bounds[3] <= bounds[1] || bounds[2] > value.width || bounds[3] > value.height ||
      !Array.isArray(value.frames) || value.frames.length < 1 || value.frames.length > 3 || !Array.isArray(value.evidenceRefs) || value.evidenceRefs.length < 2 ||
      value.frames.some(frame => !frame?.evidenceId || !frame.sourceScreenshotRef || !["reference", "search", "precise"].includes(frame.role) ||
        !Number.isInteger(frame.sourceWidth) || !Number.isInteger(frame.sourceHeight) || frame.sourceWidth < 1 || frame.sourceHeight < 1 ||
        !Number.isInteger(frame.width) || !Number.isInteger(frame.height) || frame.width < 1 || frame.height < 1 ||
        !Array.isArray(frame.sourceBounds) || frame.sourceBounds.length !== 4 || !frame.sourceBounds.every(Number.isInteger) ||
        frame.sourceBounds[0] < 0 || frame.sourceBounds[1] < 0 || frame.sourceBounds[2] <= frame.sourceBounds[0] || frame.sourceBounds[3] <= frame.sourceBounds[1] ||
        frame.sourceBounds[2] > frame.sourceWidth || frame.sourceBounds[3] > frame.sourceHeight))
    throw new VisualTargetError("VISUAL_TARGET_RESULT_INVALID");
  const copy = structuredClone(value);
  const freeze = (item: unknown): void => { if (item && typeof item === "object") { for (const child of Object.values(item)) freeze(child); Object.freeze(item); } };
  freeze(copy);
  return copy;
}

/** Historical grounding evidence; actions always ask Engine to ground again. */
export class VisualTarget {
  private readonly result: Readonly<VisualTargetResult>;
  constructor(result: VisualTargetResult, private readonly context: TestContext, private readonly run: AuthorOperationRunner) {
    this.result = immutableTarget(result);
  }
  read(): Promise<Readonly<VisualTargetResult>> { return this.run(async () => this.result); }
  click(): Promise<NativeInput> {
    return this.run(async () => {
      if (this.context.signal.aborted) throw new VisualTargetError("VISUAL_TARGET_CANCELLED");
      const inputId = randomUUID();
      return settledInput(await op("agent.targetInput", { targetId: this.result.targetId, inputId, operation: "tap" }), inputId, "tap");
    });
  }
  type(text: string | SecretRef, options: { replace?: boolean } = {}): Promise<NativeInput> {
    return this.run(async () => {
      if (this.context.signal.aborted) throw new VisualTargetError("VISUAL_TARGET_CANCELLED");
      if (!(typeof text === "string" && text.length <= 16384) && !(text && typeof text === "object" && typeof text.$secret === "string" && text.$secret.length > 0))
        throw new VisualTargetError("VISUAL_TARGET_TEXT_INVALID");
      if (options.replace !== undefined && typeof options.replace !== "boolean") throw new VisualTargetError("VISUAL_TARGET_REPLACE_INVALID");
      const inputId = randomUUID();
      return settledInput(await op("agent.targetInput", { targetId: this.result.targetId, inputId, operation: "type", text, replace: options.replace ?? false }), inputId, "type");
    });
  }
}

export class AgentWaitError extends Error {
  constructor(readonly code: "AGENT_WAIT_INVALID" | "AGENT_WAIT_ABORTED" | "AGENT_WAIT_TIMEOUT") {
    super(code);
    this.name = "AgentWaitError";
  }
}

export interface AgentActOptions {
  readonly selector?: Selector;
  readonly operation?: "tap" | "type" | "swipe" | "key";
  readonly params?: Record<string, unknown>;
}

export interface AgentObservation<T = Record<string, unknown>> {
  readonly observation: unknown;
  readonly value: T;
  readonly publicExplanation: string;
  readonly evidenceRefs: string[];
}

export class Agent {
  constructor(private readonly context: TestContext, private readonly run: AuthorOperationRunner) {
    if (typeof run !== "function" || !context.signal || typeof context.signal.addEventListener !== "function")
      throw new TypeError("AUTHOR_OPERATION_LIFECYCLE_REQUIRED");
  }

  act(goal: string, options: AgentActOptions = {}): Promise<unknown> {
    return this.run(async () => {
      if (typeof goal !== "string" || !goal.trim()) throw new Error("AGENT_GOAL_REQUIRED");
      const inputId = randomUUID();
      const result = await op<{ action: string; result?: NativeInput }>("agent.act", {
        goal, inputId,
        hints: {
          ...(options.operation ? { operation: options.operation } : {}),
          ...(options.selector ? { selector: options.selector } : {}),
          ...(options.params ? { params: options.params } : {}),
        },
      });
      if (result?.action !== "finish" && result?.action !== "wait") settledInput(result?.result, inputId, result?.action);
      return result;
    });
  }

  locate(description: string, options: VisualLocateOptions = {}): Promise<VisualTarget> {
    return this.run(async () => {
      if (this.context.signal.aborted) throw new VisualTargetError("VISUAL_TARGET_CANCELLED");
      if (typeof description !== "string" || !description.trim() || [...description].length > 4000) throw new VisualTargetError("VISUAL_DESCRIPTION_REQUIRED");
      const precision = options.precision ?? "refine";
      if (precision !== "direct" && precision !== "refine") throw new VisualTargetError("VISUAL_PRECISION_INVALID");
      const result = await op<VisualTargetResult>("agent.locate", { description, precision });
      if (this.context.signal.aborted) throw new VisualTargetError("VISUAL_TARGET_CANCELLED");
      return new VisualTarget(result, this.context, this.run);
    });
  }

  async check(expectation: string, obligationId: string): Promise<unknown> {
    if (!expectation.trim() || !obligationId.trim()) throw new Error("AGENT_CHECK_REQUIRES_EXPECTATION_AND_OBLIGATION");
    return op("agent.check", { obligationId, expectation });
  }

  async query<T = unknown>(instruction: string, schema: Record<string, unknown>): Promise<T> {
    if (!instruction.trim()) throw new Error("AGENT_QUERY_INSTRUCTION_REQUIRED");
    if (!schema || typeof schema !== "object" || Array.isArray(schema)) throw new Error("AGENT_QUERY_SCHEMA_REQUIRED");
    return op<T>("agent.query", { instruction, schema });
  }

  async waitFor<T = unknown>(predicate: (observation: unknown) => T | false | Promise<T | false>, options: { timeoutMs?: number; intervalMs?: number } = {}): Promise<T> {
    return this.run(async () => {
      const timeout = options.timeoutMs ?? 10000, interval = options.intervalMs ?? 150;
      if (typeof predicate !== "function" || !Number.isInteger(timeout) || timeout < 1 || timeout > 120000 ||
          !Number.isInteger(interval) || interval < 25 || interval > 5000) throw new AgentWaitError("AGENT_WAIT_INVALID");
      const deadline = performance.now() + timeout, budget = new AbortController();
      const signal = AbortSignal.any([this.context.signal, budget.signal]);
      const reason = () => new AgentWaitError(this.context.signal.aborted ? "AGENT_WAIT_ABORTED" : "AGENT_WAIT_TIMEOUT");
      let onAbort!: () => void;
      const interrupted = new Promise<never>((_, reject) => {
        onAbort = () => reject(reason());
        if (signal.aborted) onAbort(); else signal.addEventListener("abort", onAbort, { once: true });
      });
      // An abort between reads is still observed even before the next race.
      void interrupted.catch(() => {});
      const timer = setTimeout(() => budget.abort(), timeout);
      const check = () => {
        if (signal.aborted) throw reason();
        if (performance.now() >= deadline) throw new AgentWaitError("AGENT_WAIT_TIMEOUT");
      };
      const within = <V>(read: () => Promise<V>) => Promise.race([Promise.resolve().then(() => { check(); return read(); }), interrupted]);
      try {
        for (;;) {
          check();
          const observation = await within(() => this.context.ui.observe());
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

  async watch<T = unknown>(
    instruction: string,
    schema: Record<string, unknown>,
    options: { durationMs?: number; intervalMs?: number; maxFrames?: number } = {},
  ): Promise<{ frames: AgentObservation[]; status: "complete" | "incomplete" }> {
    if (!instruction.trim()) throw new Error("AGENT_WATCH_INSTRUCTION_REQUIRED");
    if (!schema || typeof schema !== "object" || Array.isArray(schema)) throw new Error("AGENT_WATCH_SCHEMA_REQUIRED");
    const duration = Math.max(1, Math.min(options.durationMs ?? 2500, 60000));
    const interval = Math.max(25, Math.min(options.intervalMs ?? 500, 10000));
    const maxFrames = Math.max(1, Math.min(options.maxFrames ?? 6, 64));
    return op("agent.watch", {
      instruction,
      schema,
      durationMs: duration,
      intervalMs: interval,
      maxFrames,
    }) as Promise<{ frames: AgentObservation[]; status: "complete" | "incomplete" }>;
  }
}
