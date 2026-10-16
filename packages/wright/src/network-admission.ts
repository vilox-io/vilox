import {z} from 'zod';
import {createHash} from 'node:crypto';
import {digest} from './identity.js';
import {type Project,type TestPlan,type Scenario,type MockAdmissionReference} from './contracts.js';
import {definitionProject,verifyTestDefinition} from './runtime-binding.js';
import {validateScenario} from './scenarios.js';

const sha=z.string().regex(/^[a-f0-9]{64}$/),identity=z.string().min(1).max(256);
export const MockAdmissionInputSchema=z.object({planId:identity,scenarioId:identity,caseIds:z.array(identity).min(1).max(1000).optional(),timeoutMs:z.number().int().min(100).max(120000).default(10000)}).strict();
export type MockAdmissionInput=z.input<typeof MockAdmissionInputSchema>;
export const MockAdmissionResultSchema=z.object({
 protocolVersion:z.literal(1),scope:z.literal('offline_mock_admission'),id:identity,
 planId:identity,definitionHash:sha,caseIds:z.array(identity).min(1),scenarioId:identity,scenarioHash:sha,runtimeId:sha,
 status:z.enum(['admitted','rejected','failed','cancelled','timed_out']),
 schemaMode:z.enum(['compiled','not_required']).optional(),schemaHash:sha.optional(),sceneInputSha256:sha.optional(),nativeBinarySha256:sha.optional(),profileId:identity.optional(),profileIdentityHash:sha.optional(),
 startedAt:z.string().datetime(),finishedAt:z.string().datetime(),durationMs:z.number().nonnegative(),
 issues:z.array(z.object({stage:z.string().min(1).max(64),code:z.string().min(1).max(64),correction:z.string().min(1).max(300),ruleIndex:z.number().int().nonnegative().optional()}).strict()).max(20),
 cleanup:z.object({status:z.enum(['complete','pending']),resourceId:identity.optional()}).strict(),
 receipt:z.object({sceneHashNamespace:z.literal('vilox.native.scene-input.sha256.v1'),profileHashNamespace:z.literal('vilox.native.profile.sha256.v1'),nativeBinaryHashNamespace:z.literal('vilox.native.executable-file.sha256.v1'),rules:z.array(z.object({index:z.number().int().nonnegative(),responseEncoding:z.enum(['native_encoded','not_applicable']),upstreamPatchValidation:z.enum(['required','not_applicable'])}).strict()).max(10000),runtimePreparationRequired:z.literal(true),businessAcceptance:z.literal('not_evaluated')}).strict().optional(),
 hash:sha,
}).strict().superRefine((value,ctx)=>{
 if(value.status==='admitted'&&(!value.receipt||value.cleanup.status!=='complete'||value.issues.length||!value.schemaMode||!value.sceneInputSha256||!value.nativeBinarySha256||!value.profileId||!value.profileIdentityHash))ctx.addIssue({code:'custom',message:'Admission requires complete bound identity and confirmed cleanup'});
 if(value.schemaMode==='compiled'&&!value.schemaHash||value.schemaMode==='not_required'&&value.schemaHash!==undefined)ctx.addIssue({code:'custom',message:'Admission schema mode and graph identity differ'});
 if(new Set(value.caseIds).size!==value.caseIds.length)ctx.addIssue({code:'custom',message:'Admission cases must be unique'});
 if(value.status!=='admitted'&&value.receipt)ctx.addIssue({code:'custom',message:'Unsuccessful admission cannot issue a receipt'});
 const {hash,...content}=value;if(digest(content)!==hash)ctx.addIssue({code:'custom',message:'Admission result identity differs'});
});
export type MockAdmissionResult=z.infer<typeof MockAdmissionResultSchema>;
/** Hashes exactly the compact native Scene wire bytes, not Scenario.hash. */
export function nativeSceneInputHash(scenario:Scenario,profileId:string):string{
 return createHash('sha256').update(JSON.stringify({id:scenario.id,profileId,rules:scenario.rules,strictHosts:scenario.strictHosts})).digest('hex');
}
export class MockAdmissionExecutionError extends Error{
 constructor(readonly code:string,readonly reference?:MockAdmissionReference,readonly admissionStatus?:MockAdmissionResult['status']){super('Offline Mock admission refused before device discovery: '+code);}
}
/** The owning host supplies the result; callers cannot use a different runtime's receipt. */
export function verifyMockAdmission(raw:unknown,binding:{plan:TestPlan;project:Project;scenario:Scenario;caseIds:string[];runtimeId:string}):MockAdmissionResult{
 const parsed=MockAdmissionResultSchema.safeParse(raw);
 if(!parsed.success)throw new MockAdmissionExecutionError('invalid_admission');
 const result=parsed.data,reference={id:result.id,hash:result.hash};
 const refuse=(code:string):never=>{throw new MockAdmissionExecutionError(code,reference,result.status);};
 const {plan,project,scenario,caseIds,runtimeId}=binding;
 let definitionHash:string;try{definitionHash=verifyTestDefinition(plan);validateScenario(scenario);}catch{return refuse('frozen_identity_changed');}
 if(!plan.projectSnapshot||plan.projectId!==project.id||scenario.projectId!==project.id||digest(definitionProject(plan.projectSnapshot))!==digest(definitionProject(project)))return refuse('project_binding_mismatch');
 if(result.planId!==plan.id||result.definitionHash!==definitionHash)return refuse('definition_binding_mismatch');
 if(result.scenarioId!==scenario.id||result.scenarioHash!==scenario.hash)return refuse('scenario_binding_mismatch');
 if(digest(result.caseIds)!==digest(caseIds)||new Set(caseIds).size!==caseIds.length||caseIds.some(id=>!plan.cases.some(testCase=>testCase.id===id)||!scenario.caseIds.includes(id)))return refuse('case_binding_mismatch');
 if(!sha.safeParse(runtimeId).success||result.runtimeId!==runtimeId)return refuse('runtime_binding_mismatch');
 if(result.status!=='admitted')return refuse('admission_'+result.status);
 const profileId=project.profileId??'core';
 if(result.profileId!==profileId)return refuse('profile_binding_mismatch');
 if(result.sceneInputSha256!==nativeSceneInputHash(scenario,profileId))return refuse('scene_binding_mismatch');
 if(result.schemaMode==='compiled'){
  if(!project.schemaPath||!project.schemaSnapshot||result.schemaHash!==project.schemaSnapshot.hash)return refuse('schema_binding_mismatch');
 }else if(project.schemaPath!==undefined||project.schemaSnapshot!==undefined||scenario.rules.some(rule=>rule.protocol==='grpc'||Boolean(rule.schemaHash)))return refuse('schema_binding_mismatch');
 if(result.receipt!.rules.length!==scenario.rules.length||result.receipt!.rules.some((rule,index)=>rule.index!==index))return refuse('rule_coverage_mismatch');
 return result;
}
/** Calls the owning Service; never creates a proxy or operates a device. */
export async function admitMock(connection:{call<T=unknown>(method:string,input:unknown):Promise<T>},input:MockAdmissionInput):Promise<MockAdmissionResult>{
 const request=MockAdmissionInputSchema.parse(input),result=MockAdmissionResultSchema.parse(await connection.call('scenario.admit',request));
 if(result.planId!==request.planId||result.scenarioId!==request.scenarioId||request.caseIds&&digest(request.caseIds)!==digest(result.caseIds))throw new Error('Admission response differs from the requested plan, Scenario or cases');
 return result;
}
