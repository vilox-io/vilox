import {z} from 'zod';
import {digest} from '@vilox/wright';

export const CaptureWorkspaceSchema=z.object({
 schema:z.literal('vilox-capture-workspace-v1'),
 id:z.string().min(1),
 state:z.enum(['not_configured','starting','ready','unreachable','recovery-required','stopped']),
 owner:z.object({daemonId:z.string().optional(),ownerPid:z.number().int().positive().optional(),workerId:z.string().optional(),workerPid:z.number().int().positive().optional()}).strict(),
 route:z.object({proxy:z.string().optional(),addresses:z.array(z.unknown()).default([])}).strict(),
 ca:z.object({fingerprint256:z.string().optional(),generated:z.boolean(),installed:z.enum(['unknown','confirmed','not_applicable']),trusted:z.enum(['unknown','confirmed','failed']),handshakeVisible:z.enum(['unknown','confirmed','failed']),flowObserved:z.boolean()}).strict(),
 selection:z.object({id:z.string(),rules:z.number().int().nonnegative()}).optional(),
 cleanupConfirmed:z.boolean().optional(),
 blockers:z.array(z.string()),
 nextActions:z.array(z.string()),
 workspaceHash:z.string().regex(/^[a-f0-9]{64}$/),
}).strict();
export type CaptureWorkspace=z.infer<typeof CaptureWorkspaceSchema>;
export function buildCaptureWorkspace(status:any):CaptureWorkspace{
 const state=status?.state??'not_configured',reachable=status?.reachable===true,worker=Boolean(status?.workerId);
 const blockers:string[]=[],nextActions:string[]=[];
 if(state==='not_configured')nextActions.push('Configure the resident proxy before starting a capture workspace.');
 if(state==='unreachable'){blockers.push('proxy_control_unreachable');nextActions.push('Inspect the original proxy owner and cleanup receipt; do not start another owner.');}
 if(status?.cleanupConfirmed===false){blockers.push('cleanup_unconfirmed');nextActions.push('Reconcile the original proxy cleanup before reuse.');}
 if(state==='ready'&&!reachable){blockers.push('proxy_health_unconfirmed');nextActions.push('Read worker health through the Service owner.');}
 const content={schema:'vilox-capture-workspace-v1' as const,id:`capture_${status?.daemonId??'unconfigured'}`,state,owner:{daemonId:status?.daemonId,ownerPid:status?.ownerPid,workerId:status?.workerId,workerPid:status?.workerPid},route:{proxy:status?.proxy,addresses:status?.addresses??[]},ca:{fingerprint256:status?.caFingerprint256,generated:Boolean(status?.caFingerprint256),installed:'unknown' as const,trusted:'unknown' as const,handshakeVisible:reachable?'unknown' as const:'unknown' as const,flowObserved:false},selection:status?.selection,cleanupConfirmed:status?.cleanupConfirmed,blockers,nextActions};
 return CaptureWorkspaceSchema.parse({...content,workspaceHash:digest(content)});
}
