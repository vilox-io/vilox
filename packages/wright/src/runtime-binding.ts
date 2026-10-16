import {z} from 'zod';
import {EnvironmentSettingsSchema,DeviceConnectionSchema} from '@vilox/device/integration';
import {Identifier,Timestamp,RunProjectSnapshotSchema,NetworkRouteSchema,type Project} from './project.js';
import {MockAdmissionReferenceSchema,type TestPlan,type TestDefinitionSchema} from './contracts.js';
import {digest} from './identity.js';

/** Runtime choices never alter the reviewed business definition. */
export function definitionProject(project:Project|z.infer<typeof RunProjectSnapshotSchema>){
  const {networkRoute:_route,deviceId:_device,schemaPath:_schemaPath,updatedAt:_at,...semantic}=project as Project;
  return semantic;
}
export function testDefinitionHash(plan:Pick<TestPlan,'projectId'|'projectSnapshot'|'project'|'cases'|'sourceHash'>,purpose:z.infer<typeof TestDefinitionSchema>['purpose']='unspecified',requirements:z.infer<typeof TestDefinitionSchema>['requirements']=[]){
  return digest({projectId:plan.projectId,project:plan.project,configuration:plan.projectSnapshot?definitionProject(plan.projectSnapshot):null,cases:plan.cases,sourceHash:plan.sourceHash,purpose,requirements});
}
export function verifyTestDefinition(plan:TestPlan){
  const expected=testDefinitionHash(plan,plan.definition?.purpose,plan.definition?.requirements);
  if(plan.definition&&plan.definition.hash!==expected)throw new Error('Frozen TestDefinition content differs from its identity');return expected;
}
export const RuntimeBindingInputSchema=z.object({planId:Identifier,deviceId:z.string().min(1),networkRoute:NetworkRouteSchema.nullable().optional(),environment:EnvironmentSettingsSchema.optional()}).strict();
export const RuntimeBindingSchema=z.object({id:Identifier,planId:Identifier,definitionHash:z.string().regex(/^[a-f0-9]{64}$/),runtimeId:z.string().regex(/^[a-f0-9]{64}$/),deviceId:z.string().min(1),projectSnapshot:RunProjectSnapshotSchema,environment:EnvironmentSettingsSchema.optional(),createdAt:Timestamp,hash:z.string().regex(/^[a-f0-9]{64}$/)}).strict();
export type RuntimeBinding=z.infer<typeof RuntimeBindingSchema>;
export const ExecutionReceiptSchema=z.object({id:Identifier,attemptId:Identifier,definitionHash:z.string().regex(/^[a-f0-9]{64}$/),runtimeBindingId:Identifier.optional(),runtimeBindingHash:z.string().regex(/^[a-f0-9]{64}$/).optional(),hostRuntime:z.string().regex(/^[a-f0-9]{64}$/).optional(),mockAdmission:MockAdmissionReferenceSchema.optional(),deviceId:z.string().min(1),deviceSessionId:Identifier,controlConnection:DeviceConnectionSchema.optional(),appIdentity:z.record(z.string(),z.unknown()).nullable(),runtimeContext:z.record(z.string(),z.unknown()).nullable(),installationContentVerified:z.boolean(),network:z.record(z.string(),z.unknown()).nullable(),createdAt:Timestamp}).strict().superRefine((receipt,context)=>{if(receipt.controlConnection&&receipt.controlConnection.deviceId!==receipt.deviceId)context.addIssue({code:'custom',message:'Execution control connection belongs to another device'});if(Boolean(receipt.runtimeBindingId)!==Boolean(receipt.runtimeBindingHash))context.addIssue({code:'custom',message:'Execution binding requires both identity and content hash'});});
export type ExecutionReceipt=z.infer<typeof ExecutionReceiptSchema>;
export function verifyRuntimeBinding(binding:RuntimeBinding,plan:TestPlan,runtimeId:string){
  const {hash,...content}=RuntimeBindingSchema.parse(binding);
  if(hash!==digest(content)||content.planId!==plan.id||content.definitionHash!==verifyTestDefinition(plan)||content.runtimeId!==runtimeId)throw new Error('RuntimeBinding identity, definition or installed runtime differs');
  if(!plan.projectSnapshot||digest(definitionProject(binding.projectSnapshot))!==digest(definitionProject(plan.projectSnapshot)))throw new Error('RuntimeBinding changed the frozen business configuration');
  return binding;
}
