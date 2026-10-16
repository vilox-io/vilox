import {z} from 'zod';
export const RunControlStateSchema=z.object({protocol:z.literal(1),nativeBootId:z.string().min(1),state:z.enum(['connected','disconnected','stopped','disabled']),sessionId:z.string(),leaseEpoch:z.number().int().nonnegative(),peer:z.string(),task:z.string(),appId:z.string(),taskPhase:z.string(),lastSeenAgeMs:z.number().nonnegative(),blocked:z.boolean(),nativeQuiescent:z.boolean(),historyAvailable:z.boolean(),history:z.array(z.unknown()).optional()}).strict();
export type RunControlState=z.infer<typeof RunControlStateSchema>;
export interface RunTask {id:string;title:string;appId:string;phase:string}
