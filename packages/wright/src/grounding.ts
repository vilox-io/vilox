import {z} from 'zod';
import {ImageRegionSchema} from '@vilox/device/protocol';

export const VisualRegionSchema=ImageRegionSchema;
export const GroundingDecisionSchema=z.discriminatedUnion('status',[
 z.object({status:z.literal('found'),bounds:VisualRegionSchema,reason:z.string().min(1).max(2000)}).strict(),
 z.object({status:z.enum(['not_found','ambiguous']),reason:z.string().min(1).max(2000)}).strict(),
]);
export const GroundedTargetSchema=z.object({observationId:z.string().min(1),appId:z.string().min(1),imageHash:z.string().regex(/^[a-f0-9]{64}$/),reference:z.string().min(1),bounds:VisualRegionSchema,reason:z.string().min(1).max(2000)}).strict();
export type GroundedTarget=z.infer<typeof GroundedTargetSchema>;
export const GroundingSearchDecisionSchema=z.discriminatedUnion('status',[z.object({status:z.literal('search_area'),bounds:VisualRegionSchema,reason:z.string().min(1).max(2000)}).strict(),z.object({status:z.enum(['not_found','ambiguous']),reason:z.string().min(1).max(2000)}).strict()]);
export const GroundingRequestSchema=z.object({instruction:z.string().trim().min(1).max(4000),deep:z.boolean().default(true),maxModelCalls:z.number().int().min(1).max(3).default(3)}).strict().refine(value=>!value.deep||value.maxModelCalls>=2,'Deep grounding requires a search and a precise call');
