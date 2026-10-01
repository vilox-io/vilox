export class ActionRejectedError extends Error {readonly dispatched=false;}

/** The driver rejected a changed semantic target before dispatching input. */
export class TargetChangedError extends ActionRejectedError {}

/** A completed read during a window transition; it is safe to observe again within a caller's wait budget. */
export class ObservationUnavailableError extends Error {}
