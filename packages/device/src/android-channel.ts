import {z} from 'zod';
import {ActionRejectedError} from './errors.js';

const port=z.string().regex(/^tcp:[1-9][0-9]{0,4}$/).refine(value=>Number(value.slice(4))<=65535);
const requestId=z.string().regex(/^[A-Za-z0-9_-]{1,128}$/);
export const AndroidChannelReconcileInputSchema=z.object({requestId,expectedGeneration:z.number().int().positive(),expectedHelperInstance:z.string().min(1).max(128)}).strict();
export type AndroidChannelReconcileInput=z.infer<typeof AndroidChannelReconcileInputSchema>;
const Request=z.object({requestId:z.string(),command:z.string(),generation:z.number().int().nonnegative(),stage:z.enum(['connect','write_intent','response','unconfirmed']),dispatched:z.enum(['no','possible']),code:z.string().optional()}).strict();
export const AndroidChannelReceiptSchema=z.object({
 requestId,expectedGeneration:z.number().int().positive(),expectedHelperInstance:z.string().min(1),
 status:z.enum(['started','proved','failed']),from:port,to:port.optional(),generation:z.number().int().positive(),
 startedAt:z.string().datetime(),finishedAt:z.string().datetime().optional(),code:z.string().optional(),
 nativeQuiescent:z.boolean(),inputReplayed:z.literal(false),businessOutcome:z.literal('unchanged'),
 retiredPrevious:z.boolean(),candidateCleanupPending:z.boolean(),
 settlement:z.object({protocol:z.literal(1),requestId:z.string(),status:z.enum(['settled','fenced'])}).strict().optional(),
 healthRequestId:z.string().min(1).optional(),
}).strict();
export type AndroidChannelReceipt=z.infer<typeof AndroidChannelReceiptSchema>;
export const AndroidChannelStateSchema=z.object({
 version:z.literal(1),deviceId:z.string().min(1),sessionId:z.string().optional(),ownerPid:z.number().int().positive(),
 generation:z.number().int().nonnegative(),local:port.optional(),
 helper:z.object({instance:z.string().min(1),collectorRevision:z.number().int().positive()}).strict().optional(),
 phase:z.enum(['idle','allocating','ready','unconfirmed','reconciling','closed']),
 pending:Request.optional(),lastRequest:Request.optional(),unknownRequests:z.array(Request),reconciliations:z.array(AndroidChannelReceiptSchema),
}).strict();
export type AndroidChannelState=z.infer<typeof AndroidChannelStateSchema>;

/** A rejected recovery cannot authorize another native input or clear an old result. */
export class AndroidChannelRecoveryError extends ActionRejectedError {
 override readonly code='RECOVERY_REQUIRED';
 constructor(message:string,readonly diagnostic:{deviceId:string;generation:number;helperInstance?:string;requestId?:string;stage:string},options?:ErrorOptions){super(message,options);}
}
