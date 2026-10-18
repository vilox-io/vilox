import {z} from 'zod';
import {digest,TestReportSchema,RunAttemptSchema,EvidenceBundleSchema,ExecutionReceiptSchema,RuntimeBindingSchema} from '@vilox/wright';
const numberSchema=z.number().int().nonnegative();

export const AcceptanceCapsuleSchema=z.object({
 schema:z.literal('vilox-acceptance-capsule-v1'),
 id:z.string().min(1),
 reportId:z.string().min(1),
 attemptId:z.string().min(1),
 projectId:z.string().min(1),
 planId:z.string().min(1),
 device:z.object({id:z.string().min(1),platform:z.string(),kind:z.string(),name:z.string(),status:z.string()}).strict(),
 definitionHash:z.string().regex(/^[a-f0-9]{64}$/),
 runtimeId:z.string().regex(/^[a-f0-9]{64}$/).optional(),
 runtimeBindingHash:z.string().regex(/^[a-f0-9]{64}$/).optional(),
 appIdentity:z.record(z.string(),z.unknown()).nullable(),
 installationContentVerified:z.boolean(),
 mock:z.object({admitted:z.boolean(),id:z.string().optional()}).strict(),
 network:z.object({configured:z.boolean(),flowCount:z.number().int().nonnegative(),receiptPresent:z.boolean()}).strict(),
 observation:z.object({count:z.number().int().nonnegative(),healthy:numberSchema,unavailable:z.number().int().nonnegative(),degraded:z.number().int().nonnegative()}).strict(),
 evidence:z.object({device:z.boolean(),screenshots:z.boolean(),network:z.string(),video:z.string(),artifactCount:z.number().int().nonnegative()}).strict(),
 acceptance:z.object({purpose:z.string(),status:z.string(),requirements:z.number().int().nonnegative()}).strict(),
 cleanup:z.enum(['complete','failed','unknown']),
 readiness:z.enum(['ready','blocked','unknown']),
 blockers:z.array(z.string()),
 nextActions:z.array(z.string()),
 capsuleHash:z.string().regex(/^[a-f0-9]{64}$/),
 createdAt:z.string().datetime(),
}).strict();
export type AcceptanceCapsule=z.infer<typeof AcceptanceCapsuleSchema>;

/** Build a stable, operator-facing readiness/evidence summary from one owned
 * report. It never changes the TestReport verdict or upgrades acceptance. */
export function buildAcceptanceCapsule(raw:{report:unknown;attempt:unknown;evidence:unknown;executionReceipt?:unknown;binding?:unknown;rows?:Array<{data?:unknown}>}):AcceptanceCapsule{
 const report=TestReportSchema.parse(raw.report),attempt=RunAttemptSchema.parse(raw.attempt),evidence=EvidenceBundleSchema.parse(raw.evidence);
 const receipt=raw.executionReceipt?ExecutionReceiptSchema.parse(raw.executionReceipt):undefined;
 const binding=raw.binding?RuntimeBindingSchema.parse(raw.binding):undefined;
 const health=(raw.rows??[]).map(row=>(row.data as any)?.health).filter(Boolean);
 const observation={count:evidence.observationIds.length,healthy:health.filter((value:any)=>value.status==='healthy').length,unavailable:health.filter((value:any)=>value.status==='unavailable').length,degraded:health.filter((value:any)=>value.status==='degraded').length};
 const blockers:string[]=[],nextActions:string[]=[];
 if(!receipt){blockers.push('execution_receipt_missing');nextActions.push('Inspect the run binding before treating this as an acceptance run.');}
 if(receipt&&!receipt.installationContentVerified){blockers.push('installation_content_unverified');nextActions.push('Verify the exact installed App content before a business run.');}
 if(!evidence.completeness.device){blockers.push('device_observation_missing');nextActions.push('Collect a fresh native observation in the owned session.');}
 if(observation.unavailable){blockers.push('observation_unavailable');nextActions.push('Resolve the Driver observation failure before input or verdict review.');}
 if(attempt.cleanup?.status!=='complete'){blockers.push('cleanup_unconfirmed');nextActions.push('Reconcile the retained cleanup before reusing the device.');}
 if(report.acceptance?.status==='not_business'||report.acceptance?.purpose!=='business')blockers.push('business_acceptance_not_declared');
 const readiness=blockers.length?'blocked':receipt?'ready':'unknown';
 const {id,platform,kind,name,status}=attempt.device,device={id,platform,kind,name,status};
 const content={schema:'vilox-acceptance-capsule-v1' as const,id:`capsule_${report.id}`,reportId:report.id,attemptId:attempt.id,projectId:report.projectId,planId:report.planId,device,definitionHash:receipt?.definitionHash??binding?.definitionHash??'0'.repeat(64),runtimeId:receipt?.hostRuntime??binding?.runtimeId,runtimeBindingHash:receipt?.runtimeBindingHash??binding?.hash,appIdentity:receipt?.appIdentity??null,installationContentVerified:receipt?.installationContentVerified??false,mock:{admitted:Boolean(receipt?.mockAdmission),...(receipt?.mockAdmission?{id:receipt.mockAdmission.id}: {})},network:{configured:Boolean(receipt?.network),flowCount:evidence.networkFlowIds.length,receiptPresent:Boolean(receipt?.network)},observation,evidence:{device:evidence.completeness.device,screenshots:evidence.completeness.screenshots,network:evidence.completeness.network,video:evidence.completeness.video,artifactCount:evidence.artifacts.length},acceptance:{purpose:report.acceptance?.purpose??'unspecified',status:report.acceptance?.status??'not_declared',requirements:report.acceptance?.requirements.length??0},cleanup:attempt.cleanup?.status??'unknown' as const,readiness,blockers,nextActions,createdAt:new Date().toISOString()};
 return AcceptanceCapsuleSchema.parse({...content,capsuleHash:digest(content)});
}
