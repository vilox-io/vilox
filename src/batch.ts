import {z} from 'zod';
import type {Element} from './contracts.js';
export const SelectorSchema=z.object({resourceId:z.string().min(1).optional(),text:z.string().min(1).optional(),description:z.string().min(1).optional(),className:z.string().min(1).optional()}).strict().refine(s=>Object.keys(s).length>0,'A selector must contain an exact observed identity');
export type Selector=z.infer<typeof SelectorSchema>;
export function selectElements(elements:Element[],selector:Selector){return elements.filter(e=>Object.entries(selector).every(([k,v])=>e[k as keyof Element]===v));}
const target={selector:SelectorSchema,timeoutMs:z.number().int().min(0).max(10000).default(3000)};
export const BatchStepsSchema=z.array(z.discriminatedUnion('type',[
 z.object({type:z.literal('tap'),...target}).strict(),
 z.object({type:z.literal('wait_for'),...target}).strict(),
 z.object({type:z.literal('type'),...target,text:z.string().max(4000).regex(/^[\x20-\x7e]*$/,'Batch typing currently requires ASCII; no input has been sent')}).strict(),
 z.object({type:z.literal('back')}).strict(),
 z.object({type:z.literal('observe'),screenshot:z.boolean().default(false)}).strict(),
 z.object({type:z.literal('swipe'),fromX:z.number().min(0).max(1),fromY:z.number().min(0).max(1),toX:z.number().min(0).max(1),toY:z.number().min(0).max(1),durationMs:z.number().int().min(100).max(3000)}).strict(),
 z.object({type:z.literal('check'),checkId:z.string().min(1)}).strict(),
])).min(1).max(12);
export type BatchStep=z.infer<typeof BatchStepsSchema>[number];
