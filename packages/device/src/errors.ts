export class ActionRejectedError extends Error {readonly dispatched=false;}

/** The driver rejected a changed semantic target before dispatching input. */
export class TargetChangedError extends ActionRejectedError {}
