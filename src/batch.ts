import {z} from 'zod';
import type {Element} from './contracts.js';
import {SelectorSchema} from '@vela/device/selectors';
export {SelectorSchema,selectElements} from '@vela/device/selectors';
export type {Selector} from '@vela/device/selectors';
const target={selector:SelectorSchema,timeoutMs:z.number().int().min(0).max(10000).default(3000)};
export const VisualAnchorRequest=z.object({observationId:z.string().min(1),x:z.number().min(0).max(1),y:z.number().min(0).max(1),searchRadiusPx:z.number().int().min(0).max(256).default(0)}).strict();
export const BatchVisualTargetsSchema=z.array(VisualAnchorRequest.extend({name:z.string().regex(/^[A-Za-z][A-Za-z0-9_-]{0,63}$/)}).strict()).min(1).max(12).superRefine((targets,context)=>{
 const names=new Set<string>();
 for(const [index,target] of targets.entries()){
  if(names.has(target.name))context.addIssue({code:'custom',path:[index,'name'],message:'Visual target names must be unique within the batch'});
  names.add(target.name);
 }
});
export const BatchStepsSchema=z.array(z.discriminatedUnion('type',[
 z.object({type:z.literal('scroll_to'),selector:SelectorSchema,container:SelectorSchema,direction:z.enum(['up','down','left','right']).default('up'),maxSwipes:z.number().int().min(0).max(20).default(8),timeoutMs:z.number().int().min(1).max(40000).default(20000)}).strict(),
 z.object({type:z.literal('tap'),...target}).strict(),
 z.object({type:z.literal('tap_visual'),anchorId:z.string().min(1)}).strict(),
 z.object({type:z.literal('wait_for_visual'),anchorId:z.string().min(1),timeoutMs:z.number().int().min(0).max(10000).default(3000)}).strict(),
 z.object({type:z.literal('open_url'),url:z.url().max(4000)}).strict(),
 z.object({type:z.literal('wait_for'),...target}).strict(),
 z.object({type:z.literal('type'),...target,text:z.string().max(4000)}).strict(),
 z.object({type:z.literal('fill'),...target,text:z.string().max(4000)}).strict(),
 z.object({type:z.literal('long_press'),...target,durationMs:z.number().int().min(300).max(3000).default(700)}).strict(),
 z.object({type:z.literal('double_tap'),...target}).strict(),
 z.object({type:z.literal('wait'),milliseconds:z.number().int().min(0).max(10000)}).strict(),
 z.object({type:z.literal('background'),milliseconds:z.number().int().min(0).max(30000)}).strict(),
 z.object({type:z.literal('back')}).strict(),
 z.object({type:z.literal('observe'),screenshot:z.boolean().default(false),tree:z.boolean().default(true)}).strict().refine(s=>s.tree||s.screenshot,'Screenshot-only observation requires screenshot=true'),
 z.object({type:z.literal('swipe'),fromX:z.number().min(0).max(1),fromY:z.number().min(0).max(1),toX:z.number().min(0).max(1),toY:z.number().min(0).max(1),durationMs:z.number().int().min(100).max(3000)}).strict(),
 z.object({type:z.literal('check'),checkId:z.string().min(1),reuseObservation:z.boolean().default(true)}).strict(),
])).min(1).max(12);
export type BatchStep=z.infer<typeof BatchStepsSchema>[number];
