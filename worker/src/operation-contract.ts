import type { AttemptOperationRequest } from "./generated/protocol.js";

/** Keep SDK call sites tied to the same discriminated contract as Engine RPC. */
export type OperationArgs<Request = AttemptOperationRequest> = Request extends {
  operation: infer Operation extends string;
  params: infer Params extends object;
} ? {} extends Params ? [operation: Operation, params?: Params] : [operation: Operation, params: Params] : never;

export type OperationCall = <T = unknown>(...args: OperationArgs) => Promise<T>;
export type OperationParams<Operation extends AttemptOperationRequest["operation"]> =
  Extract<AttemptOperationRequest, { operation: Operation }>["params"];

type NativeRequest<Request = AttemptOperationRequest> = Request extends {
  operation: infer Operation;
  params: infer Params extends { inputId: string };
} ? { operation: Operation; params: Omit<Params, "inputId"> } : never;

/** Compound identity is minted once by the author; Engine owns every actual
 * child input, bounded wait and collection step under that operation. */
export type NativeOperationArgs = OperationArgs<Extract<AttemptOperationRequest,
  { operation: "native.action" | "native.scroll" | "native.collect" }>>;

/** Native input identity is minted once by the lifecycle owner, never by callers. */
export type NativeInputArgs = OperationArgs<NativeRequest>;
export type NativeInputCall = (...args: NativeInputArgs) => Promise<unknown>;
export type NativeInputParams<Operation extends NativeRequest["operation"]> =
  Extract<NativeRequest, { operation: Operation }>["params"];
