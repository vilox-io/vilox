import {z} from 'zod';
import type {Element} from './contracts.js';
import {SelectorSchema} from './device-kit/locator.js';
export {SelectorSchema,selectElements} from './device-kit/locator.js';
export type {Selector} from './device-kit/locator.js';
const target={selector:SelectorSchema,timeoutMs:z.number().int().min(0).max(10000).default(3000)};
export const BatchStepsSchema=z.array(z.discriminatedUnion('type',[
 z.object({type:z.literal('scroll_to'),selector:SelectorSchema,container:SelectorSchema,direction:z.enum(['up','down','left','right']).default('up'),maxSwipes:z.number().int().min(0).max(20).default(8),timeoutMs:z.number().int().min(1).max(40000).default(20000)}).strict(),
 z.object({type:z.literal('tap'),...target}).strict(),
 z.object({type:z.literal('wait_for'),...target}).strict(),
 z.object({type:z.literal('type'),...target,text:z.string().max(4000)}).strict(),
 z.object({type:z.literal('fill'),...target,text:z.string().max(4000)}).strict(),
 z.object({type:z.literal('long_press'),...target,durationMs:z.number().int().min(300).max(3000).default(700)}).strict(),
 z.object({type:z.literal('double_tap'),...target}).strict(),
 z.object({type:z.literal('wait'),milliseconds:z.number().int().min(0).max(10000)}).strict(),
 z.object({type:z.literal('background'),milliseconds:z.number().int().min(0).max(30000)}).strict(),
 z.object({type:z.literal('back')}).strict(),
 z.object({type:z.literal('observe'),screenshot:z.boolean().default(false)}).strict(),
 z.object({type:z.literal('swipe'),fromX:z.number().min(0).max(1),fromY:z.number().min(0).max(1),toX:z.number().min(0).max(1),toY:z.number().min(0).max(1),durationMs:z.number().int().min(100).max(3000)}).strict(),
 z.object({type:z.literal('check'),checkId:z.string().min(1)}).strict(),
])).min(1).max(12);
export type BatchStep=z.infer<typeof BatchStepsSchema>[number];
