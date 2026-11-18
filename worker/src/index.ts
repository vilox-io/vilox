// The public author API is a stable barrel. Runtime state belongs to the fresh
// attempt isolate; implementation modules never create a second SDK identity.
export const VERSION = "1.1.1";
export {runtime,installRuntime,hash} from "./runtime.js";
export type {Source,TestOptions,Registration,AuthorHook,AuthorFailure,Asset,Runtime} from "./runtime.js";
export {test,beforeEach,afterEach,defineConfig,asset,data,executeRegistration,finalizeRegistrations} from "./author.js";
export {OpError,op} from "./operation.js";
export {Locator,locatorId} from "./locator.js";
export type {TextLocatorOptions,RoleLocatorOptions,LocatorFilter,NativeActionOptions,NativeReadOptions,NativeWaitOptions} from "./locator.js";
export {expect} from "./expect.js";
export type {ValueAssertion,AssertionOptions,LocatorAssertion,UiStateQuery,UiStateAssertionOptions,UiStateAssertion} from "./expect.js";
export {fixture,makeContext} from "./context.js";
export type {Fixture,TestContext,BackendOptions,SettledNativeInput} from "./context.js";
export type {InterruptionRequest,InterruptionSource,InterruptionPolicy,InterruptionCapture,InterruptionResult} from "./interruption.js";
export {duration} from "./duration.js";
export {CollectError} from "./collect.js";
export type {CollectOptions,CollectResult,CollectField,CollectAttribute,CollectedRow} from "./collect.js";
export {SelectorError} from "./selector.js";
export type {Selector,TextMatch} from "./selector.js";
export {WebPage,WebLocator} from "./webview.js";
export type {WebViews,WebLocatorAssertion} from "./webview.js";
export {Agent,VisualTarget,VisualTargetError} from "./agent.js";
export type {AgentActOptions,AgentCheckOptions,AgentQueryOptions,AgentWaitOptions,AgentObservation,GoalSpec,GoalResult,VisualLocateOptions,VisualTargetResult} from "./agent.js";
export type {AgentCheckObservationReference,AgentCheckObservations} from "./generated/protocol.js";
export type {TextReading,RecognizedTextLine,TextReaderIdentity,NetworkRule} from "./generated/protocol.js";
export * from "./engine-port.js";
export * from "./planning.js";
export * from "./replay.js";
export * from "./reporting.js";

export {NetworkRequestExpectation} from "./network.js";
export {JSONNumber,parseLosslessJSON} from "./json.js";
export type {LosslessJSONValue} from "./json.js";
export type {NetworkDecodedFlowResult,NetworkDecodedFlowOutput} from "./network.js";
export type {NetworkWaitOptions,NetworkRecordedRequestOptions,NetworkAssertionOptions,NetworkRequestMatcher,NetworkRequestAssertion,NetworkMockHandle,NetworkRecordingHandle} from "./network.js";
export type {RequestBodyMatch,RequestBodyArrayMatch,NetworkRequestMatch,NetworkCapturedRequest,NetworkRequestResult,NetworkCaptureDecode,NetworkRequestObservation,AttemptNetObserveParams,NetworkEnvironment} from "./generated/protocol.js";

export {AILockError} from "./ai-lock.js";
export type {LockedAI} from "./ai-lock.js";
export type {AILockFile,AILockEntry,AIActionResolution} from "./generated/protocol.js";
export type {AppSDK} from "./app-sdk.js";
export type {AppSDKConnectParams,AppSDKCallParams,AppSDKCallResult,AppSDKSession,AppSDKTool} from "./generated/protocol.js";
