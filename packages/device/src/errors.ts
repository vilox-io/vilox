import type {TargetGeometry} from './viewport.js';

export class ActionRejectedError extends Error {readonly dispatched=false;readonly code:string='ACTION_REJECTED';}

/** The driver rejected a changed semantic target before dispatching input. */
export interface TargetChangeDiagnostic {observationId:string;previousObservationId:string;elementId:string;candidates:Array<{elementId:string;nativeId?:string;bounds:readonly number[];identityMatched:boolean;ancestryMatched:boolean;stateMatched:boolean;geometry:TargetGeometry}>}
export class TargetChangedError extends ActionRejectedError {
  override readonly code='TARGET_CHANGED';
  constructor(message:string,readonly diagnostic?:TargetChangeDiagnostic){super(message);}
}

/** A completed read during a window transition; it is safe to observe again within a caller's wait budget. */
export class ObservationUnavailableError extends Error {readonly code='OBSERVATION_UNAVAILABLE';}

export class DeviceBusyError extends ActionRejectedError {override readonly code='DEVICE_BUSY';}
export class DeviceRecoveryRequiredError extends ActionRejectedError {override readonly code='RECOVERY_REQUIRED';}

export class UnknownActionOutcomeError extends Error {readonly code='ACTION_OUTCOME_UNKNOWN';constructor(message:string,options?:ErrorOptions){super(message,options);this.name='UnknownActionOutcomeError';}}

export class UnsupportedDeviceOperation extends Error {readonly code='UNSUPPORTED_CAPABILITY';}
