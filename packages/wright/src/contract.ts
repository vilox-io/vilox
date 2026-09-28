import {z} from 'zod';
import {DeviceBatchStep,WaitCondition} from '@vela/device/protocol';
const identity=z.string().regex(/^[A-Za-z0-9_.-]{1,120}$/);
export const Expectation=z.object({
 id:identity,description:z.string().min(1),source:z.string().min(1),
 condition:WaitCondition,
}).strict();
export const RegressionCase=z.object({
 id:identity,title:z.string().min(1),timeoutMs:z.number().int().min(1000).max(600000).default(120000),
 steps:z.array(DeviceBatchStep).max(100),checks:z.array(Expectation).min(1),
 goal:z.string().trim().min(1).max(8000).optional(),texts:z.array(z.string().max(4000)).max(100).default([]),maxDecisions:z.number().int().min(1).max(50).default(10),
}).strict().superRefine((v,ctx)=>{if(new Set(v.checks.map(c=>c.id)).size!==v.checks.length)ctx.addIssue({code:'custom',message:'Check IDs must be unique'});});
export const RegressionSuite=z.object({
 schemaVersion:z.literal(1),kind:z.literal('vela.device-regression'),id:identity,
 appId:z.string().regex(/^(tv\.danmaku\.|com\.bilibili\.)[A-Za-z0-9_.]+$/),
 platform:z.enum(['android','ios','harmony']),
 cases:z.array(RegressionCase).min(1).max(10000),
}).strict().superRefine((v,ctx)=>{if(new Set(v.cases.map(c=>c.id)).size!==v.cases.length)ctx.addIssue({code:'custom',message:'Case IDs must be unique'});});
export type RegressionSuiteInput=z.input<typeof RegressionSuite>;
export type CaseResult={caseId:string;verdict:'passed'|'failed'|'blocked'|'uncertain'|'cancelled';checks:Array<{id:string;source:string;verdict:string;snapshotId?:string;reason?:string}>;sessionId:string;error?:string;durationMs:number;decisions?:import('./strategy.js').AgentDecision[]};
export const verdictExit={passed:0,failed:1,blocked:2,uncertain:3,cancelled:4} as const;
