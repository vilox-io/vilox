import {ScreenTextConfigSchema} from '@vilox/device/integration';
import {z} from 'zod';
import {ScreenTextQuerySchema,ObservationSessionRequestSchema} from '@vilox/wright';

export const DebugSnapshotInputSchema=z.object({sessionId:z.string().min(1),timeoutMs:z.number().int().min(100).max(60000),observation:ObservationSessionRequestSchema}).strict();

export const DebugScreenTextInputSchema=z.object({
  sessionId:z.string().min(1),
  config:ScreenTextConfigSchema,
  timeoutMs:z.number().int().min(100).max(60000),
  queries:z.array(ScreenTextQuerySchema).min(1).max(32).optional(),
  pollIntervalMs:z.number().int().min(100).max(10000).optional(),
}).strict().refine(value=>value.pollIntervalMs===undefined||value.queries!==undefined,{message:'Condition polling requires explicit positive text queries'});
