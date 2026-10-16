import {ActionRejectedError,sameTargetRegion} from '@vilox/device/integration';
import {z} from 'zod';
import type {Observation} from '@vilox/device/protocol';
import {ExplorationActionSchema,ImageAnchorActionSchema,Identifier,Timestamp,type ExplorationAction,type Project} from './contracts.js';
import {GoalPlanSchema} from './model.js';
import {SemanticReplaySchema,recordSemanticReplay} from './agent-replay.js';
import {digest} from './identity.js';

export const AgentTraceStepSchema=z.object({semantic:SemanticReplaySchema.optional(),action:z.union([ExplorationActionSchema,ImageAnchorActionSchema]),rationale:z.string(),beforeFingerprint:z.string().regex(/^[a-f0-9]{64}$/),afterFingerprint:z.string().regex(/^[a-f0-9]{64}$/)}).strict();
export const AgentTraceSchema=z.object({
  id:Identifier,projectId:Identifier,caseId:Identifier,stepId:Identifier,goal:z.string(),constraints:z.array(z.string()),environmentHash:z.string().regex(/^[a-f0-9]{64}$/),startFingerprint:z.string().regex(/^[a-f0-9]{64}$/),
  plan:GoalPlanSchema.optional(),originalPlan:GoalPlanSchema.optional(),
  checkpoints:z.array(z.object({afterAction:z.number().int().min(0),goalId:z.string(),expectation:z.string().min(1)}).strict()).default([]),
  actions:z.array(AgentTraceStepSchema),complete:z.boolean(),summary:z.string().optional(),model:z.object({provider:z.string(),model:z.string(),policyVersion:z.string()}).strict().optional(),createdAt:Timestamp,updatedAt:Timestamp,
}).strict();
export type AgentTrace=z.infer<typeof AgentTraceSchema>;
export type AgentTraceStep=z.infer<typeof AgentTraceStepSchema>;
export const AgentStopReasonSchema=z.enum(['done','prerequisite','model_blocked','checkpoint_unproved','decision_budget','model_budget','action_budget','rejected_limit','no_progress','action_unknown','cancelled','deadline','execution_failed']);
export type AgentStopReason=z.infer<typeof AgentStopReasonSchema>;
export class AgentStoppedError extends ActionRejectedError {
 override readonly code='AGENT_STOPPED';
 readonly diagnostic;
 constructor(readonly reason:Exclude<AgentStopReason,'done'>,message:string){super(message);this.diagnostic={reason,retryInput:false};}
}
export const AgentTerminalSchema=z.object({
 status:z.enum(['actor_completed','stopped']),reason:AgentStopReasonSchema,
 nativeActions:z.number().int().nonnegative(),outcomeUnknown:z.boolean(),
 businessAcceptance:z.literal('not_evaluated'),cleanup:z.literal('not_evaluated'),retryInput:z.literal(false),
 nextAction:z.object({kind:z.enum(['read_only','coordinate','user']),operation:z.literal('report.trace'),automatic:z.literal(false)}).strict(),
}).strict();
/** Actor termination is not an independent evaluator or a native stop receipt. */
export function agentTerminal(error:unknown,nativeActions:number,outcomeUnknown:boolean,signal:AbortSignal,expired:boolean,failed=error!==undefined){
 const code=(error as {code?:unknown})?.code;
 const reason:AgentStopReason=outcomeUnknown||code==='ACTION_OUTCOME_UNKNOWN'?'action_unknown':signal.aborted?(expired||(signal.reason as {code?:unknown})?.code==='TIMEOUT'?'deadline':'cancelled'):error instanceof AgentStoppedError?error.reason:expired||code==='TIMEOUT'?'deadline':failed?'execution_failed':'done';
 return AgentTerminalSchema.parse({status:reason==='done'?'actor_completed':'stopped',reason,nativeActions,outcomeUnknown:reason==='action_unknown',businessAcceptance:'not_evaluated',cleanup:'not_evaluated',retryInput:false,nextAction:{kind:reason==='action_unknown'?'coordinate':reason==='prerequisite'||reason==='model_blocked'?'user':'read_only',operation:'report.trace',automatic:false}});
}
export const AgentTraceIndexSchema=z.object({id:Identifier,traceId:Identifier,environmentHash:z.string().regex(/^[a-f0-9]{64}$/),startFingerprint:z.string().regex(/^[a-f0-9]{64}$/),updatedAt:Timestamp}).strict();
export type AgentTraceIndex=z.infer<typeof AgentTraceIndexSchema>;
export function observationFingerprint(observation:Observation){
 const byId=new Map(observation.elements.map(element=>[element.id,element]));
 const identity=(element:Observation['elements'][number])=>{
  const hidden=element.password||Boolean(element.packageName&&element.packageName!==observation.appId);
  return{role:element.role,className:element.className,resourceId:element.resourceId,packageName:element.packageName,heading:element.heading,textAvailable:element.textAvailable,
   ...Object.fromEntries((['text','description','placeholder','hint','stateDescription','errorText','paneTitle'] as const).map(key=>[key,hidden?'':element[key]]))};
 };
 const ancestors=(element:Observation['elements'][number])=>{const result:unknown[]=[],seen=new Set<string>();let parent=element.parentId;while(parent){if(seen.has(parent)||result.length>=128){result.push('invalid-ancestry');break;}seen.add(parent);const node=byId.get(parent);if(!node){result.push('missing-ancestor');break;}result.push(identity(node));parent=node.parentId;}return result;};
 return digest({appId:observation.appId,width:observation.width,height:observation.height,rotation:observation.rotation,treeScope:observation.treeScope,treeComplete:observation.treeComplete,elements:observation.elements.filter(element=>element.visible!==false).map(element=>({identity:element.packageName&&element.packageName!==observation.appId?{packageName:element.packageName,className:element.className}:identity(element),ancestors:ancestors(element),enabled:element.enabled,visible:element.visible,selected:element.selected,checked:element.checked,focused:element.focused,editable:element.editable,bounds:element.bounds.map(value=>Math.round(value))}))});
}
export function agentTraceId(project:Project,caseId:string,stepId:string,goal:string,constraints:readonly string[],startFingerprint:string,environmentHash:string){return'trace_'+digest({project:{id:project.id,appId:project.appId,platform:project.platform,profileId:project.profileId},caseId,stepId,goal,constraints,startFingerprint,environmentHash}).slice(0,32);}
export function agentTraceFamilyId(project:Project,caseId:string,stepId:string,goal:string,constraints:readonly string[]){return'trace_index_'+digest({project:{id:project.id,appId:project.appId,platform:project.platform,profileId:project.profileId},caseId,stepId,goal,constraints}).slice(0,32);}
export function traceAction(action:AgentTraceStep['action'],rationale:string,before:Observation,after:Observation,screenshot?:{path:string;sha256:string}):AgentTraceStep{
 let recorded:AgentTraceStep['action']=action;
 if(action.type==='tap_visual'){
  if(!screenshot||screenshot.sha256!==action.imageHash)throw new Error('Visual action has no matching persisted screenshot anchor');
  recorded=ImageAnchorActionSchema.parse({type:'tap_image',reference:screenshot.path,imageHash:screenshot.sha256,x:action.x,y:action.y});
 }
 return AgentTraceStepSchema.parse({semantic:action.type!=='tap_image'?recordSemanticReplay(action,before,after):undefined,action:recorded,rationale,beforeFingerprint:observationFingerprint(before),afterFingerprint:observationFingerprint(after)});
}


/** Shared actor guard: observing again is not evidence that a mutation made progress. */
export class AgentProgressGuard {
 private previous?:{signature:string;before:Observation};
 constructor(private readonly allowUnchangedRepeat=false){}
 private signature(action:ExplorationAction){return digest(Object.fromEntries(Object.entries(action).filter(([key])=>!['observationId','imageHash','timeoutMs','durationMs'].includes(key))));}
 check(action:ExplorationAction,current:Observation){
  if(this.allowUnchangedRepeat||action.type==='wait_for'||this.previous?.signature!==this.signature(action))return;
  const unchanged=action.type==='tap_visual'?Boolean(this.previous.before.screenshot&&current.screenshot&&sameTargetRegion(Buffer.from(this.previous.before.screenshot,'base64'),Buffer.from(current.screenshot,'base64'),action.x,action.y)):observationFingerprint(this.previous.before)===observationFingerprint(current);
  if(unchanged)throw new AgentStoppedError('no_progress','Repeated mutation has no observed progress; request observation or wait for the intended state');
 }
 record(action:ExplorationAction,before:Observation){if(action.type!=='wait_for')this.previous={signature:this.signature(action),before};}
}
