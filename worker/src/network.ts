import { randomUUID } from "node:crypto";
import { ownOperation, sendOperation, op, OpError } from "./operation.js";
import { runtime } from "./runtime.js";
import type { AttemptNetRequestParams, AttemptNetCaptureParams, CheckResult, NetworkCapturedRequest, NetworkMockMutation, NetworkMockRegistration, NetworkRequestMatch, NetworkRequestResult, NetworkRule } from "./generated/protocol.js";

export interface NetworkWaitOptions { times?: number; timeoutMs?: number; signal?: AbortSignal }
export type NetworkRequestMatcher = Pick<NetworkRequestMatch, "query" | "headers" | "body" | "schemaSources" | "schemaRoots">;
export interface NetworkRequestAssertion {
  toHaveBeenCalled(options?: NetworkWaitOptions): Promise<CheckResult>;
  toHaveBeenCalledWith(matcher: NetworkRequestMatcher, options?: NetworkWaitOptions): Promise<CheckResult>;
}
export interface NetworkMockHandle extends NetworkMockRegistration { stop(): Promise<NetworkMockMutation> }
function readSignal(signal?: AbortSignal): AbortSignal {
  return signal ? AbortSignal.any([runtime().signal, signal]) : runtime().signal;
}
export class NetworkRequestExpectation {
  constructor(readonly match: NetworkRequestMatch, readonly obligationId = `network-${randomUUID()}`) {}
  wait(options: NetworkWaitOptions = {}): Promise<NetworkRequestResult> { return this.read(this.match, options); }
  private read(match: NetworkRequestMatch, options: NetworkWaitOptions, obligationId?: string): Promise<NetworkRequestResult> {
    const params: AttemptNetRequestParams = {match,
      ...(options.timeoutMs === undefined ? {} : {timeoutMs:options.timeoutMs}),
      ...(options.times === undefined ? {} : {times: options.times}),
      ...(obligationId === undefined ? {} : {obligationId})};
    return ownOperation(() => sendOperation<NetworkRequestResult>("net.request", params, readSignal(options.signal)));
  }
  assertion(obligationId = this.obligationId): NetworkRequestAssertion {
    const check = (match: NetworkRequestMatch, options: NetworkWaitOptions = {}) => ownOperation(async () => {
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
  return {
    request: (match: NetworkRequestMatch, obligationId?: string) => new NetworkRequestExpectation(structuredClone(match), obligationId),
    capture: (match: NetworkRequestMatch, options: Omit<AttemptNetCaptureParams, "match"> & { signal?: AbortSignal } = {}): Promise<NetworkCapturedRequest> =>
      ownOperation(() => sendOperation<NetworkCapturedRequest>("net.capture", {
        match, ...(options.timeoutMs === undefined ? {} : {timeoutMs:options.timeoutMs}), ...(options.decode ? { decode: options.decode } : {}),
      }, readSignal(options.signal))),
    mock: (rules: NetworkRule[]): Promise<NetworkMockHandle> => ownOperation(async () => {
      const registration = await op<NetworkMockRegistration>("net.mock", { rules });
      let stopped: Promise<NetworkMockMutation> | undefined;
      const handle: NetworkMockHandle = { ...registration, stop: () => {
        if (!stopped) stopped = op<NetworkMockMutation>("net.unmock", { mockId: registration.mockId }).then(value => { registrations.delete(handle); return value; });
        return stopped;
      } };
      registrations.add(handle);
      return handle;
    }),
    cleanup: async () => {
      // Engine also reclaims registrations at attempt close. Ordinary author
      // teardown remains observable while this context still owns the rules.
      const outcomes = await Promise.allSettled([...registrations].reverse().map(handle => handle.stop()));
      const failure = outcomes.find(outcome => outcome.status === "rejected");
      if (failure?.status === "rejected") throw failure.reason;
    },
  };
}
