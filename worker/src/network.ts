import {asset} from "./author.js";
import { randomUUID } from "node:crypto";
import { setTimeout as delay } from "node:timers/promises";
import { ownOperation, sendOperation, op, OpError } from "./operation.js";
import { runtime } from "./runtime.js";
import { duration } from "./duration.js";
import type { AttemptNetRequestParams, AttemptNetCaptureParams, AttemptNetDecodeParams, CheckResult, NetworkCapturedRequest, NetworkFlowDecodeResult, NetworkMockMutation, NetworkMockRegistration, NetworkRequestMatch, NetworkRequestResult, NetworkRule,NetworkRecording,AttemptNetRecordStartParams,AttemptNetObserveParams,NetworkRequestObservation } from "./generated/protocol.js";
import { Ajv2020 } from "ajv/dist/2020.js";
import type { ValidateFunction } from "ajv";
import schema from "./generated/schema.json" with { type: "json" };

let validateCheckResult: ValidateFunction | undefined;

function validCheckResult(value: unknown): value is CheckResult {
  if (!validateCheckResult) {
    const ajv = new Ajv2020({ strict: false, validateFormats: false });
    ajv.addSchema(schema);
    validateCheckResult = ajv.compile({ $ref: schema.$id + "#/$defs/CheckResult" });
  }
  return validateCheckResult(value) as boolean;
}

/** Live waits stop after at least times matches; they do not prove an exact count. */
export interface NetworkWaitOptions { times?: number; timeoutMs?: number; signal?: AbortSignal; recordingId?: never }
/** Reads the original fixed window only after recording.stop() has completed. */
export interface NetworkRecordedRequestOptions { recordingId: string; times?: number; signal?: AbortSignal; timeoutMs?: never }
export type NetworkAssertionOptions = (Omit<NetworkWaitOptions, "times"> & { times?: never }) | NetworkRecordedRequestOptions;
export type NetworkRequestMatcher = Pick<NetworkRequestMatch, "query" | "headers" | "body" | "schemaSources" | "schemaRoots" | "schemaDescriptorBase64">;
export interface NetworkRequestAssertion {
  toHaveBeenCalled(options?: NetworkAssertionOptions): Promise<CheckResult>;
  toHaveBeenCalledWith(matcher: NetworkRequestMatcher, options?: NetworkAssertionOptions): Promise<CheckResult>;
  toHaveNotBeenCalledWithin(options: { withinMs: number; signal?: AbortSignal }): Promise<CheckResult>;
  toHaveNotBeenCalledWithinWith(matcher: NetworkRequestMatcher, options: { withinMs: number; signal?: AbortSignal }): Promise<CheckResult>;
}
export interface NetworkMockHandle extends NetworkMockRegistration { stop(): Promise<NetworkMockMutation> }
export interface NetworkMockOptions { replace?: boolean }
export interface NetworkRecordingHandle extends NetworkRecording { stop(options?: {signal?: AbortSignal}): Promise<NetworkRecording> }
function readSignal(signal?: AbortSignal): AbortSignal {
  return signal ? AbortSignal.any([runtime().signal, signal]) : runtime().signal;
}
export class NetworkRequestExpectation {
  constructor(readonly match: NetworkRequestMatch, readonly obligationId = `network-${randomUUID()}`) {}
  wait(options: NetworkWaitOptions | NetworkRecordedRequestOptions = {}): Promise<NetworkRequestResult> { return this.read(this.match, options); }
  private read(match: NetworkRequestMatch, options: NetworkWaitOptions | NetworkRecordedRequestOptions, obligationId?: string): Promise<NetworkRequestResult> {
    const params: AttemptNetRequestParams = {match,
      ...(options.recordingId !== undefined ? {} : obligationId
        ? {timeoutMs: options.timeoutMs ?? runtime().context!.timeouts.assertionMs}
        : options.timeoutMs === undefined ? {} : {timeoutMs:options.timeoutMs}),
      ...(options.times === undefined ? {} : {times: options.times}),
      ...(options.recordingId === undefined ? {} : {recordingId: options.recordingId}),
      ...(obligationId === undefined ? {} : {obligationId})};
    return ownOperation(() => sendOperation<NetworkRequestResult>("net.request", params, readSignal(options.signal)));
  }
  private readAbsent(match: NetworkRequestMatch, withinMs: number, obligationId: string, signal?: AbortSignal): Promise<NetworkRequestResult> {
    if (!Number.isSafeInteger(withinMs) || withinMs < 1) throw new OpError("NETWORK_NEGATIVE_WINDOW_INVALID", { withinMs });
    return ownOperation(async () => {
      const combined = readSignal(signal);
      const recording = await sendOperation<NetworkRecording>("net.record.start", { match });
      await delay(withinMs, undefined, { signal: combined });
      await sendOperation<NetworkRecording>("net.record.stop", { recordingId: recording.recordingId }, combined);
      return sendOperation<NetworkRequestResult>("net.request", { match, recordingId: recording.recordingId, times: 0, obligationId }, combined);
    });
  }
  assertion(obligationId = this.obligationId): NetworkRequestAssertion {
    const check = (match: NetworkRequestMatch, options: NetworkAssertionOptions = {}) => ownOperation(async () => {
      const result = await this.read(match, options, obligationId);
      if (!result.check || !validCheckResult(result.check)) throw new OpError("NETWORK_ASSERTION_RESULT_INVALID", result);
      return result.check;
    });
    const checkAbsent = (match: NetworkRequestMatch, options: { withinMs: number; signal?: AbortSignal }) => ownOperation(async () => {
      const result = await this.readAbsent(match, options.withinMs, obligationId, options.signal);
      if (!result.check || !validCheckResult(result.check)) throw new OpError("NETWORK_ASSERTION_RESULT_INVALID", result);
      return result.check;
    });
    return {
      toHaveBeenCalled: options => check(this.match, options),
      toHaveBeenCalledWith: (matcher, options) => check({ ...this.match, ...matcher,
        ...(matcher.query ? { query: { ...this.match.query, ...matcher.query } } : {}),
        ...(matcher.headers ? { headers: { ...this.match.headers, ...matcher.headers } } : {}),
      }, options),
      toHaveNotBeenCalledWithin: options => checkAbsent(this.match, options),
      toHaveNotBeenCalledWithinWith: (matcher, options) => checkAbsent({ ...this.match, ...matcher,
        ...(matcher.query ? { query: { ...this.match.query, ...matcher.query } } : {}),
        ...(matcher.headers ? { headers: { ...this.match.headers, ...matcher.headers } } : {}),
      }, options),
    };
  }
}
export function createNetworkScope() {
  const registrations = new Set<NetworkMockHandle>();
  const retired = new WeakMap<NetworkMockHandle, NetworkMockMutation>();
  // Start, replace, replay and stop share one ordered stream. A rejected
  // request does not retire handles or prevent their later cleanup.
  let tail = Promise.resolve();
  function mutate<T>(action: () => Promise<T>): Promise<T> {
    return ownOperation(() => {
      const job = tail.then(action);
      tail = job.then(() => undefined, () => undefined);
      return job;
    });
  }
  const trackMock = (registration: NetworkMockRegistration): NetworkMockHandle => {
    let stopped: Promise<NetworkMockMutation> | undefined;
    const handle: NetworkMockHandle = { ...registration, stop: () => {
      if (!stopped) stopped = mutate(async () => {
        const replacement = retired.get(handle);
        if (replacement) return replacement;
        const value = await sendOperation<NetworkMockMutation>("net.unmock", { mockId: registration.mockId });
        registrations.delete(handle);
        return value;
      });
      return stopped;
    }};
    registrations.add(handle);
    return handle;
  };
  function mock(rules: NetworkRule[], options: { replace: true }): Promise<NetworkMockHandle | undefined>;
  function mock(rules: NetworkRule[], options?: { replace?: false }): Promise<NetworkMockHandle>;
  function mock(rules: NetworkRule[], options: NetworkMockOptions): Promise<NetworkMockHandle | undefined>;
  function mock(ruleName: string, responseName: string, options?: NetworkMockOptions): Promise<NetworkMockHandle>;
  function mock(
    input: NetworkRule[] | string,
    responseNameOrOptions?: string | NetworkMockOptions,
    options?: NetworkMockOptions,
  ): Promise<NetworkMockHandle | undefined> {
    const replace = (typeof responseNameOrOptions === "string" ? options : responseNameOrOptions)?.replace === true;
    return mutate(async () => {
      const params = typeof input === "string"
        ? { selections: [{ ruleName: input, responseName: responseNameOrOptions as string }] }
        : { rules: input };
      const result = await op<(NetworkMockRegistration & NetworkMockMutation) | NetworkMockMutation>(
        "net.mock", replace ? { ...params, replace: true } : params,
      );
      if (replace) {
        for (const handle of registrations) retired.set(handle, { version: result.version });
        registrations.clear();
      }
      if ("mockId" in result) return trackMock(result);
      if (replace && Array.isArray(input) && input.length === 0) return;
      throw new OpError("MOCK_REGISTRATION_MISSING", {});
    });
  }
  return {
    request: (match: NetworkRequestMatch, obligationId?: string) => new NetworkRequestExpectation(structuredClone(match), obligationId),
    expectHit: (obligationId: string, options: { rule: string; within?: string }): Promise<CheckResult> =>
      ownOperation(() => op<CheckResult>("check.network", {
        obligationId,
        rule: options.rule,
        timeoutMs: duration(options.within ?? `${runtime().context!.timeouts.assertionMs}ms`),
      })),
    observe: (params: AttemptNetObserveParams, options: {signal?: AbortSignal} = {}): Promise<NetworkRequestObservation> =>
      ownOperation(() => sendOperation<NetworkRequestObservation>("net.observe", params, readSignal(options.signal))),
    capture: (match: NetworkRequestMatch, options: Omit<AttemptNetCaptureParams, "match"> & { signal?: AbortSignal } = {}): Promise<NetworkCapturedRequest> =>
      ownOperation(() => sendOperation<NetworkCapturedRequest>("net.capture", {
        match, ...(options.timeoutMs === undefined ? {} : {timeoutMs:options.timeoutMs}), ...(options.decode ? { decode: options.decode } : {}),
      }, readSignal(options.signal))),
    decode: (flowId: string, decoder: Omit<AttemptNetDecodeParams, "flowId">, options: {signal?: AbortSignal} = {}): Promise<NetworkFlowDecodeResult> =>
      ownOperation(() => sendOperation<NetworkFlowDecodeResult>("net.decode", {flowId, ...decoder}, readSignal(options.signal))),
    mock,
    replay: (assetPath: string): Promise<NetworkMockHandle> => mutate(async () => {
      asset(assetPath);
      return trackMock(await op<NetworkMockRegistration>("net.replay", {assetPath}));
    }),
    record: (options: AttemptNetRecordStartParams = {}): Promise<NetworkRecordingHandle> => ownOperation(async () => {
      const recording = await op<NetworkRecording>("net.record.start", options);
      let stopped: Promise<NetworkRecording> | undefined;
      const handle: NetworkRecordingHandle = {...recording,stop: (options = {}) => {
        if (!stopped) stopped = ownOperation(async () => {
          try {return await sendOperation<NetworkRecording>("net.record.stop",{recordingId:recording.recordingId},readSignal(options.signal));}
          catch(error) {
            // Cancelling a wait does not erase the Engine's fixed recording
            // window. A later explicit stop may read that same window again.
            stopped = undefined;
            throw error;
          }
        });
        return stopped;
      }};
      return handle;
    }),
    cleanup: async () => {
      // Engine also reclaims registrations at attempt close. Ordinary author
      // teardown remains observable while this context still owns the rules.
      // Unstopped recordings belong to the Engine's attempt close, which marks
      // them cancelled. Waiting here for a streaming response would block exit.
      const outcomes = await Promise.allSettled([...registrations].reverse().map(handle => handle.stop()));
      const failure = outcomes.find(outcome => outcome.status === "rejected");
      if (failure?.status === "rejected") throw failure.reason;
    },
  };
}
