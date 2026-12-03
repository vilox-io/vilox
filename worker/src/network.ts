import {asset} from "./author.js";
import { randomUUID } from "node:crypto";
import { ownOperation, sendOperation, op, OpError } from "./operation.js";
import { runtime } from "./runtime.js";
import { parseLosslessJSON, type LosslessJSONValue } from "./json.js";
import type {FlowDecodeOutput,FlowDecodeSection} from "./generated/protocol.js";
import type { AttemptNetRequestParams, AttemptNetCaptureParams, CheckResult, NetworkCapturedRequest, NetworkMockMutation, NetworkMockRegistration, NetworkRequestMatch, NetworkRequestResult, NetworkRule,NetworkRecording,AttemptNetRecordStartParams,AttemptNetDecodeParams,NetworkFlowDecodeResult,AttemptNetObserveParams,NetworkRequestObservation } from "./generated/protocol.js";

/** Live waits stop after at least times matches; they do not prove an exact count. */
export interface NetworkWaitOptions { times?: number; timeoutMs?: number; signal?: AbortSignal; recordingId?: never }
/** Reads the original fixed window only after recording.stop() has completed. */
export interface NetworkRecordedRequestOptions { recordingId: string; times?: number; signal?: AbortSignal; timeoutMs?: never }
export type NetworkAssertionOptions = (Omit<NetworkWaitOptions, "times"> & { times?: never }) | NetworkRecordedRequestOptions;
export type NetworkRequestMatcher = Pick<NetworkRequestMatch, "query" | "headers" | "body" | "schemaSources" | "schemaRoots" | "schemaDescriptorBase64">;
export interface NetworkRequestAssertion {
  toHaveBeenCalled(options?: NetworkAssertionOptions): Promise<CheckResult>;
  toHaveBeenCalledWith(matcher: NetworkRequestMatcher, options?: NetworkAssertionOptions): Promise<CheckResult>;
}
export interface NetworkMockHandle extends NetworkMockRegistration { stop(): Promise<NetworkMockMutation> }
export interface NetworkRecordingHandle extends NetworkRecording { stop(options?: {signal?: AbortSignal}): Promise<NetworkRecording> }
export interface NetworkDecodedFlowOutput extends Omit<FlowDecodeOutput, "sections"> {
  sections: Array<Omit<FlowDecodeSection, "data"> & {data?: Record<string, LosslessJSONValue>}>;
}
/** outputJSON preserves JSON numeric types and literals for attachment/export.
 * output exposes safe fields normally and exact numeric literals as JSONNumber. */
export interface NetworkDecodedFlowResult extends NetworkFlowDecodeResult { output: NetworkDecodedFlowOutput }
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
  assertion(obligationId = this.obligationId): NetworkRequestAssertion {
    const check = (match: NetworkRequestMatch, options: NetworkAssertionOptions = {}) => ownOperation(async () => {
      const result = await this.read(match, options, obligationId);
      if (!result.check) throw new OpError("NETWORK_ASSERTION_RESULT_INVALID", result);
      return result.check;
    });
    return {
      toHaveBeenCalled: options => check(this.match, options),
      toHaveBeenCalledWith: (matcher, options) => check({ ...this.match, ...matcher,
        ...(matcher.query ? { query: { ...this.match.query, ...matcher.query } } : {}),
        ...(matcher.headers ? { headers: { ...this.match.headers, ...matcher.headers } } : {}),
      }, options),
    };
  }
}
export function createNetworkScope() {
  const registrations = new Set<NetworkMockHandle>();
  const trackMock = (registration: NetworkMockRegistration): NetworkMockHandle => {
    let stopped: Promise<NetworkMockMutation> | undefined;
    const handle: NetworkMockHandle = { ...registration, stop: () => {
      if (!stopped) stopped = ownOperation(async () => {
        const value=await sendOperation<NetworkMockMutation>("net.unmock", { mockId: registration.mockId });
        registrations.delete(handle);
        return value;
      });
      return stopped;
    }};
    registrations.add(handle);
    return handle;
  };
  function mock(rules: NetworkRule[]): Promise<NetworkMockHandle>;
  function mock(ruleName: string, responseName: string): Promise<NetworkMockHandle>;
  function mock(input: NetworkRule[] | string, responseName?: string): Promise<NetworkMockHandle> {
    return ownOperation(async () => {
      const params = typeof input === "string"
        ? { selections: [{ ruleName: input, responseName: responseName as string }] }
        : { rules: input };
      return trackMock(await op<NetworkMockRegistration>("net.mock", params));
    });
  }
  return {
    request: (match: NetworkRequestMatch, obligationId?: string) => new NetworkRequestExpectation(structuredClone(match), obligationId),
    observe: (params: AttemptNetObserveParams, options: {signal?: AbortSignal} = {}): Promise<NetworkRequestObservation> =>
      ownOperation(() => sendOperation<NetworkRequestObservation>("net.observe", params, readSignal(options.signal))),
    capture: (match: NetworkRequestMatch, options: Omit<AttemptNetCaptureParams, "match"> & { signal?: AbortSignal } = {}): Promise<NetworkCapturedRequest> =>
      ownOperation(() => sendOperation<NetworkCapturedRequest>("net.capture", {
        match, ...(options.timeoutMs === undefined ? {} : {timeoutMs:options.timeoutMs}), ...(options.decode ? { decode: options.decode } : {}),
      }, readSignal(options.signal))),
    mock,
    decode: (flowId: string, decoder: Omit<AttemptNetDecodeParams,"flowId">, options: {signal?: AbortSignal} = {}): Promise<NetworkDecodedFlowResult> =>
      ownOperation(async () => {
        if(decoder.contextAsset!==undefined)asset(decoder.contextAsset);
        const result = await sendOperation<NetworkFlowDecodeResult>("net.decode", {flowId,...decoder},readSignal(options.signal));
        const output = parseLosslessJSON(result.outputJSON) as unknown as NetworkDecodedFlowOutput;
        return {...result, output};
      }),
    replay: (assetPath: string): Promise<NetworkMockHandle> => ownOperation(async () => {
      asset(assetPath); // Verify this exact file belongs to the frozen closure before dispatch.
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
      // Unstopped recordings belong to Engine attempt retirement, which marks
      // them cancelled. Waiting here for a streaming response would block exit.
      const outcomes = await Promise.allSettled([...registrations].reverse().map(handle => handle.stop()));
      const failure = outcomes.find(outcome => outcome.status === "rejected");
      if (failure?.status === "rejected") throw failure.reason;
    },
  };
}
