import {z} from 'zod';
import {Identifier,Timestamp,type TestPlan} from './contracts.js';
import {AgentTraceSchema,type AgentTrace} from './agent.js';
import {digest} from './identity.js';

/** A user-facing, read-only view of an existing Wright Agent trace.
 * Execution still goes through the normal RunCoordinator with agentCache:
 * strict; this record never becomes a second macro runner. */
export const ReplayProfileStepSchema=z.object({
 id:Identifier,
 action:z.unknown(),
 rationale:z.string(),
 beforeFingerprint:z.string().regex(/^[a-f0-9]{64}$/),
 afterFingerprint:z.string().regex(/^[a-f0-9]{64}$/),
 semantic:z.unknown().optional(),
}).strict();
export const ReplayProfileSchema=z.object({
 id:Identifier,
 name:z.string().min(1),
 projectId:Identifier,
 caseId:Identifier,
 stepId:Identifier,
 appId:z.string().min(1),
 environmentHash:z.string().regex(/^[a-f0-9]{64}$/),
 startFingerprint:z.string().regex(/^[a-f0-9]{64}$/),
 steps:z.array(ReplayProfileStepSchema),
 checkpoints:z.array(z.unknown()),
 complete:z.literal(true),
 sourceTraceId:Identifier,
 sourceUpdatedAt:Timestamp,
 profileHash:z.string().regex(/^[a-f0-9]{64}$/),
}).strict();
export type ReplayProfile=z.infer<typeof ReplayProfileSchema>;

export function replayProfileFromTrace(raw:unknown,plan?:Pick<TestPlan,'projectId'|'project'>):ReplayProfile{
 const trace=AgentTraceSchema.parse(raw);
 if(!trace.complete)throw new Error('Only a complete Agent trace can become a ReplayProfile');
 if(plan&&plan.projectId!==trace.projectId)throw new Error('Replay trace and plan project identities differ');
 const content={
  id:trace.id,name:trace.goal,projectId:trace.projectId,caseId:trace.caseId,stepId:trace.stepId,
  appId:plan?.project.appId??'',environmentHash:trace.environmentHash,startFingerprint:trace.startFingerprint,
  steps:trace.actions,checkpoints:trace.checkpoints,complete:true as const,sourceTraceId:trace.id,sourceUpdatedAt:trace.updatedAt,
 };
 return ReplayProfileSchema.parse({...content,profileHash:digest(content)});
}
