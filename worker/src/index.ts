// The public author API is a stable barrel. Runtime state belongs to the fresh
// attempt isolate; implementation modules never create a second SDK identity.
export const VERSION = "0.7.3";
export {runtime,installRuntime} from "./runtime.js";
export type {TestOptions,Registration,AuthorHook,AuthorFailure,Runtime} from "./runtime.js";
export {test,beforeEach,afterEach,defineConfig,asset,data,hash,executeRegistration,finalizeRegistrations} from "./author.js";
export {parseLosslessJSON,stringifyLosslessJSON,JSONNumber} from "./json.js";
export type {LosslessJSONValue} from "./json.js";
export {OpError,op} from "./operation.js";
export { matchImageText } from "./vision.js";
export type { ImageTextLocator, ImageTextMatch, ImageTextMatchOptions, ImageTextOptions, OCROptions, OCRItem, OCRResult } from "./vision.js";
export type { CapabilityRequirement, ProjectProvider } from "./generated/protocol.js";
export {Locator} from "./locator.js";
export type {TextLocatorOptions,RoleLocatorOptions,LocatorFilter,NativeActionOptions,NativeReadOptions,NativeWaitOptions} from "./locator.js";
export {expect} from "./expect.js";
export type {ValueAssertion,RejectionAssertion,AssertionOptions,LocatorAssertion,UiStateQuery,UiStateAssertionOptions,UiStateAssertion} from "./expect.js";
export type {VisualTarget,VisualHealthOptions,VisualHealthAssertion} from "./expect.js";
export {measureVisualHealth} from "./visual-health.js";
export type {VisualHealthMeasureOptions,VisualHealthMeasurement} from "./visual-health.js";
export {buildLayoutSnapshot,ratioSnapshot} from "./layout-snapshot.js";
export type {LayoutSnapshotDocument,LayoutSnapshotOptions,LayoutSnapshotNode} from "./layout-snapshot.js";
export {fixture,makeContext} from "./context.js";
export type {Fixture,TestContext,BackendOptions,SettledNativeInput,ImageLocateOptions,ImageLocateResult,ScreenshotFrame,GroundingBox,GroundingRequest,GroundingMatch,GroundingResult} from "./context.js";
export type {TemplateMatch,TemplateMatchBounds,TemplateMatchOptions,TemplateMatchPoint,TemplateMatchResult,TemplateRegion} from "./template.js";
export type {ResourceData,ResourceContent} from "./resource.js";
export type {InterruptionRequest,InterruptionSource,InterruptionPolicy,InterruptionCapture,InterruptionResult} from "./interruption.js";
export {duration} from "./duration.js";
export {SelectorError} from "./selector.js";
export type {Selector,TextMatch} from "./selector.js";
export {WebPage,WebLocator} from "./webview.js";
export type {WebViews,WebLocatorAssertion} from "./webview.js";
export {Agent} from "./agent.js";
export type {AgentCheckOptions,AgentWaitOptions} from "./agent.js";
export type {AgentCheckObservationReference,AgentCheckObservations} from "./generated/protocol.js";
export type {NetworkRule} from "./generated/protocol.js";

export {NetworkRequestExpectation} from "./network.js";
export type {NetworkWaitOptions,NetworkRecordedRequestOptions,NetworkAssertionOptions,NetworkRequestMatcher,NetworkRequestAssertion,NetworkMockHandle,NetworkRecordingHandle} from "./network.js";
export type {RequestBodyMatch,RequestBodyArrayMatch,NetworkRequestMatch,NetworkCapturedRequest,NetworkRequestResult,NetworkCaptureDecode,NetworkRequestObservation,AttemptNetObserveParams,NetworkEnvironment,NetworkFlowFact,NetworkFlowError} from "./generated/protocol.js";
