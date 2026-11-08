export enum ObservationFailureCode {
  SessionChanged = 'NATIVE_OBSERVATION_SESSION_CHANGED',
  SessionStopping = 'NATIVE_OBSERVATION_SESSION_STOPPING',
  Busy = 'NATIVE_OBSERVATION_BUSY',
  RequestInvalid = 'NATIVE_OBSERVATION_REQUEST_INVALID',
  CaptureFailed = 'NATIVE_OBSERVATION_CAPTURE_FAILED',
  CaptureChanged = 'NATIVE_OBSERVATION_CAPTURE_CHANGED'
}
export enum CaptureStage {
  Window = 'window',
  Geometry = 'geometry',
  Layout = 'layout',
  Screenshot = 'screenshot',
  FinalRead = 'final_read',
  Cleanup = 'cleanup'
}
interface SDKFailure { code?: number; }
export interface CaptureDiagnostic { stage: CaptureStage; sdkCode?: number; }

export enum ComponentLookupShape {
  Null = 'null', Undefined = 'undefined', Invalid = 'invalid', TooMany = 'too_many'
}
export class NativeComponentLookupFailure extends Error {
  readonly shape: ComponentLookupShape;
  constructor(shape: ComponentLookupShape) { super('native component lookup response invalid'); this.shape = shape; }
}

// SDK and framework error descriptions can contain App data. Only a checked
// numeric SDK code may cross the local diagnostic boundary.
export function nativeSDKCode(error: Object): number | undefined {
  if (typeof error !== 'object' || error === null) { return undefined; }
  const code = (error as SDKFailure).code;
  return typeof code === 'number' && Number.isInteger(code) && code >= -2147483648 && code <= 2147483647 ? code : undefined;
}

export class NativeAPIFailure extends Error {
  readonly code?: number;
  readonly lookupAPI?: string;
  constructor(cause?: Object, api?: string) {
    super('native API completion unconfirmed');
    // Fixed tags distinguish the two lookup RPCs without App data or SDK text.
    if (api === 'On.accessibilityId') { this.lookupAPI = 'selector_create'; }
    if (api === 'On.inWindow') { this.lookupAPI = 'application_filter'; }
    if (api === 'Driver.findComponents') { this.lookupAPI = 'driver_find_components'; }
    if (cause !== undefined) { this.code = nativeSDKCode(cause); }
  }
}

export class NativeObservationFailure extends Error {
  readonly code: ObservationFailureCode;
  readonly diagnostics: Array<CaptureDiagnostic> = [];
  constructor(code: ObservationFailureCode, stage?: CaptureStage, cause?: Object) {
    super(code);
    this.code = code;
    if (stage !== undefined) { this.recordStage(stage, cause); }
  }
  recordStage(stage: CaptureStage, cause?: Object): void {
    // One primary failure plus one finally/cleanup failure is the full scope.
    if (this.diagnostics.length >= 2) { return; }
    this.diagnostics.push({ stage: stage, sdkCode: cause === undefined ? undefined : nativeSDKCode(cause) });
  }
}
