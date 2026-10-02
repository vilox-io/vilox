import {z} from 'zod';
// Wire contract v1, not an implementation of OOPS routing or its workflows.
const identifier=z.string().min(1).max(200),openIdentifier=z.string().max(200).regex(/^[a-z0-9][a-z0-9._/-]*$/);
const sha=z.string().regex(/^[a-f0-9]{64}$/),timestamp=z.iso.datetime({offset:true});
const reference=z.object({artifact_id:identifier,content_sha256:sha}).strict();
export const OopsHandoff=z.object({
 contract_type:z.literal('artifact-handoff'),schema_version:z.literal(1),artifact_id:identifier,revision:z.number().int().min(0),artifact_kind:openIdentifier,
 content:z.object({ref:z.string().min(1).max(2000),media_type:z.string().min(1).max(200),sha256:sha}).strict(),
 producer:z.object({task_id:identifier,stage:openIdentifier,role:openIdentifier}).strict(),
 input_refs:z.array(reference).refine(items=>new Set(items.map(i=>JSON.stringify(i))).size===items.length),
 platform_scope:z.array(openIdentifier).refine(items=>new Set(items).size===items.length),
 source_context:z.object({repository_id:identifier.optional(),branch:z.string().nullable().optional(),commit:z.string().regex(/^[0-9a-fA-F]{7,64}$/).nullable().optional()}).strict().optional(),
 decision:z.object({state:z.enum(['not-required','pending','approved','rejected','superseded']),content_sha256:sha,semantic_scope:openIdentifier,decided_by:z.string().max(200).nullable().optional(),decided_at:timestamp.nullable().optional(),evidence_ref:z.string().max(2000).nullable().optional()}).strict(),
 supersedes:reference.optional(),created_at:timestamp,updated_at:timestamp,
 extensions:z.record(z.string().regex(/^[a-z0-9][a-z0-9.-]*\/[a-z0-9][a-z0-9._-]*$/),z.unknown()).optional(),
}).strict().refine(h=>h.decision.content_sha256===h.content.sha256,'Decision must bind the exact content')
 .refine(h=>h.decision.state!=='approved'||!!h.decision.decided_by?.trim()&&!!h.decision.decided_at,'Approved handoff needs decision provenance');
