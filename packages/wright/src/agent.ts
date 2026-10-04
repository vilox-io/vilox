import {z} from 'zod';
import type {Observation} from '@vela/device/protocol';
import {ExplorationActionSchema,Identifier,Timestamp,type ExplorationAction,type Project} from './contracts.js';
import {digest} from './identity.js';

export const AgentTraceStepSchema=z.object({action:ExplorationActionSchema,rationale:z.string(),beforeFingerprint:z.string().regex(/^[a-f0-9]{64}$/),afterFingerprint:z.string().regex(/^[a-f0-9]{64}$/)}).strict();
export const AgentTraceSchema=z.object({
  id:Identifier,projectId:Identifier,caseId:Identifier,stepId:Identifier,goal:z.string(),constraints:z.array(z.string()),startFingerprint:z.string().regex(/^[a-f0-9]{64}$/),
  actions:z.array(AgentTraceStepSchema),complete:z.boolean(),summary:z.string().optional(),model:z.object({provider:z.string(),model:z.string(),policyVersion:z.string()}).strict().optional(),createdAt:Timestamp,updatedAt:Timestamp,
}).strict();
export type AgentTrace=z.infer<typeof AgentTraceSchema>;
export type AgentTraceStep=z.infer<typeof AgentTraceStepSchema>;
export function observationFingerprint(observation:Observation){return digest({appId:observation.appId,width:observation.width,height:observation.height,rotation:observation.rotation,elements:observation.elements.filter(element=>element.visible!==false).map(element=>({parentId:element.parentId,role:element.role,className:element.className,resourceId:element.resourceId,text:element.password?'':element.text,description:element.password?'':element.description,enabled:element.enabled,visible:element.visible,selected:element.selected,checked:element.checked,focused:element.focused,editable:element.editable,bounds:element.bounds.map(value=>Math.round(value))}))});}
export function agentTraceId(project:Project,caseId:string,stepId:string,goal:string,constraints:readonly string[],startFingerprint:string){return'trace_'+digest({project:{id:project.id,appId:project.appId,platform:project.platform,profileId:project.profileId},caseId,stepId,goal,constraints,startFingerprint}).slice(0,32);}
export function traceAction(action:ExplorationAction,rationale:string,before:Observation,after:Observation):AgentTraceStep{return AgentTraceStepSchema.parse({action,rationale,beforeFingerprint:observationFingerprint(before),afterFingerprint:observationFingerprint(after)});}
