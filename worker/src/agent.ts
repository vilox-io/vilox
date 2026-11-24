import { op, OpError, runtime, type TestContext } from "./index.js";
import { randomUUID } from "node:crypto";
import { setTimeout as delay } from "node:timers/promises";
import type { AuthorOperationRunner } from "./author-operation.js";
import type { VisualTargetResult, NativeInput, GoalSpec, GoalResult, ObservationProjection, TextReading, AttemptAgentReadTextParams,AIActionResolution,AttemptAgentResolveParams,AttemptAgentCheckParams } from "./generated/protocol.js";
import type { Selector } from "./selector.js";

export type { VisualTargetResult } from "./generated/protocol.js";
export interface VisualLocateOptions { readonly precision?: "direct" | "refine" }
export interface AgentQueryOptions { readonly projection?: ObservationProjection; readonly observationId?: string }
export type AgentCheckOptions = Pick<AttemptAgentCheckParams, "observations" | "observationId">;
export interface AgentWaitOptions {
  readonly timeoutMs?: number;
  readonly intervalMs?: number;
  /** Structure by default; pixels are explicit, and autonomous predicates use none. */
  readonly projection?: ObservationProjection | "none";
}

export class VisualTargetError extends Error {
  constructor(readonly code: string) { super(code); this.name = "VisualTargetError"; }
}

function settledInput(value: unknown, inputId: string, operation?: string): NativeInput {
  const input = value as NativeInput | undefined;
  if (!input || input.inputId !== inputId || operation && input.operation !== operation ||
      !["settled_ok", "settled_error", "not_sent", "rejected_before_effect"].includes(input.settlement)) {
    runtime().fenced = true;
    throw new OpError("NATIVE_EXECUTION_INTERRUPTED", { inputId });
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
  type(text: string, options: { replace?: boolean } = {}): Promise<NativeInput> {
    return this.run(async () => {
      if (this.context.signal.aborted) throw new VisualTargetError("VISUAL_TARGET_CANCELLED");
      if (typeof text !== "string" || text.length > 16384)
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

export type AgentActOptions = Omit<GoalSpec, "goal">;
export type { GoalSpec, GoalResult } from "./generated/protocol.js";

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

  act(goal: string, options: AgentActOptions = {}): Promise<GoalResult> {
    return this.run(async () => {
      if (typeof goal !== "string" || !goal.trim()) throw new Error("AGENT_GOAL_REQUIRED");
      const operationId = randomUUID();
      const result = await op<GoalResult>("agent.act", { ...options, goal, operationId });
      if (!result || result.operationId !== operationId || !["completed", "explored"].includes(result.status) ||
          result.stage !== "finished" || result.code !== "" || !Array.isArray(result.inputs) || !Array.isArray(result.steps) || !Array.isArray(result.evidenceRefs))
        { runtime().fenced = true; throw new OpError("GOAL_RESULT_INVALID", result); }
      const refs = result.steps.flatMap(step => step.inputRefs);
      if (new Set(refs).size !== refs.length || result.inputs.length !== refs.length ||
          result.inputs.some(input => !refs.includes(input.inputId))) { runtime().fenced = true; throw new OpError("GOAL_RESULT_INVALID", result); }
      for (const input of result.inputs) settledInput(input, input.inputId);
      return result;
    });
  }

  resolve(description: string, options: Omit<AttemptAgentResolveParams,"description">): Promise<AIActionResolution> {
    return this.run(() => op<AIActionResolution>("agent.resolve", {...options,description}));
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

  async check(expectation: string, obligationId: string, options: AgentCheckOptions = {}): Promise<unknown> {
    if (!expectation.trim() || !obligationId.trim()) throw new Error("AGENT_CHECK_REQUIRES_EXPECTATION_AND_OBLIGATION");
    const { observations, observationId } = options;
    return op("agent.check", { obligationId, expectation, observations, observationId });
  }

  async query<T = unknown>(instruction: string, schema: Record<string, unknown>, options: AgentQueryOptions = {}): Promise<T> {
    if (!instruction.trim()) throw new Error("AGENT_QUERY_INSTRUCTION_REQUIRED");
    if (!schema || typeof schema !== "object" || Array.isArray(schema)) throw new Error("AGENT_QUERY_SCHEMA_REQUIRED");
    return op<T>("agent.query", { instruction, schema, projection: options.projection ?? "tree", ...(options.observationId === undefined ? {} : { observationId: options.observationId }) });
  }

  readText(options: AttemptAgentReadTextParams = {}): Promise<TextReading> {
    return this.run(() => op<TextReading>("agent.readText", options));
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
      // An abort between reads is still observed even before the next race.
      void interrupted.catch(() => {});
      // Node timers accept signed 32-bit delays. Long waits re-arm against the
      // same deadline; a timer chunk never becomes a fresh assertion budget.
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

  async watch<T = unknown>(
    instruction: string,
    schema: Record<string, unknown>,
    options: Pick<AgentQueryOptions, "projection"> & { durationMs?: number; intervalMs?: number; maxFrames?: number } = {},
  ): Promise<{ frames: AgentObservation[]; status: "complete" | "incomplete" }> {
    if (!instruction.trim()) throw new Error("AGENT_WATCH_INSTRUCTION_REQUIRED");
    if (!schema || typeof schema !== "object" || Array.isArray(schema)) throw new Error("AGENT_WATCH_SCHEMA_REQUIRED");
    const duration = Math.max(1, Math.min(options.durationMs ?? 2500, 60000));
    const interval = Math.max(25, Math.min(options.intervalMs ?? 500, 10000));
    const maxFrames = Math.max(1, Math.min(options.maxFrames ?? 6, 64));
    return op("agent.watch", {
      instruction,
      schema,
      projection: options.projection ?? "tree",
      durationMs: duration,
      intervalMs: interval,
      maxFrames,
    }) as Promise<{ frames: AgentObservation[]; status: "complete" | "incomplete" }>;
  }
}
