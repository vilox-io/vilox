import {SelectorSchema} from '@vela/device/selectors';
import { z } from 'zod';
import { placementById } from './placements.js';
import {Platform,type Device} from '@vela/device/protocol';
export {Platform,DeviceSchema,ActionSchema} from '@vela/device/protocol';
export type {Device,Element,Observation,Action} from '@vela/device/protocol';

export const ContractSectionsSchema=z.array(z.enum(['analysis','suite','planningBatch','scenario','action','placementRecipes','splashRecipeContract','placements','capabilities'])).min(1).max(9).refine(items=>new Set(items).size===items.length,'Contract sections must be unique').optional();

export const ModelConfigSchema = z.object({
  kind: z.enum(['host', 'openai']).default('host'),
  model: z.string().optional(), baseUrl: z.string().url().optional(),
  apiKeyEnv: z.string().default('OPENAI_API_KEY'),
  maxOutputTokens: z.number().int().min(128).max(32768).default(4096),
});
export const ProjectSchema = z.object({
  id: z.string().regex(/^[a-zA-Z0-9_-]+$/), name: z.string().min(1),
  appId: z.string().min(1), platform: Platform.default('android'),
  allowedAppIds:z.array(z.string().regex(/^[A-Za-z0-9_.-]+$/)).max(20).optional(),
  repositoryPath:z.string().optional(),businessProfile:z.enum(['generic','bilibili']).default('generic'),
  fixtureRoots:z.array(z.string()).max(8).default([]),
  deviceId: z.string().optional(), model: ModelConfigSchema.default(() => ModelConfigSchema.parse({})),
  schemaPath: z.string().optional(), schemaSnapshot:z.object({reference:z.string(),hash:z.string(),moduleCommits:z.record(z.string(),z.string()),failedModules:z.record(z.string(),z.string())}).optional(), context: z.string().default(''),
  maxActions: z.number().int().min(1).max(500).default(40),
  timeoutSeconds: z.number().min(10).max(7200).default(600),
});
export type Project = z.infer<typeof ProjectSchema>;

export const InterceptionFailureSchema=z.object({id:z.string().regex(/^[a-f0-9]{24}$/),scenarioId:z.string(),attribution:z.literal('failure_time_only').optional(),host:z.string().max(260),kind:z.literal('tls_handshake'),reason:z.enum(['certificate_rejected','handshake_failed','diagnostic_limit']),firstAt:z.string().datetime(),lastAt:z.string().datetime(),count:z.number().int().positive()}).strict();
export type InterceptionFailure=z.infer<typeof InterceptionFailureSchema>;
export interface NetworkObservation {flows:NetworkFlow[];inflight:number;droppedFlows:number;observedRequestsComplete?:boolean;archiveError?:string;interceptionFailures?:InterceptionFailure[];droppedInterceptionFailures?:number;}

export const JsonValue: z.ZodType<unknown> = z.lazy(() => z.union([
  z.null(), z.boolean(), z.number().finite(), z.string(), z.array(JsonValue), z.record(z.string(), JsonValue),
]));
export const PatchSchema = z.object({
  op: z.enum(['add', 'replace', 'remove', 'test', 'assert_unset', 'assert_no_view_ad', 'assert_no_feed_ad', 'inject_feed_item', 'inject_story_item']), path: z.string(), value: JsonValue.optional(),
  selector:z.object({collection:z.string().startsWith('/'),field:z.string().startsWith('/'),equals:z.union([z.string(),z.boolean(),z.number().int().min(-Number.MAX_SAFE_INTEGER).max(Number.MAX_SAFE_INTEGER)])}).strict().optional(),
});
export type Patch = z.infer<typeof PatchSchema>;
export const RuleSchema = z.object({
  id: z.string().min(1), host: z.string().min(1), path: z.string().startsWith('/'),
  method: z.enum(['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS']).default('POST'),
  protocol: z.enum(['json', 'grpc']).default('json'), mode:z.enum(['replace','overlay','pb_patch','json_patch','event_ack']).optional(),
  body: JsonValue, requestFields: z.record(z.string(), JsonValue).default({}), queryFields:z.record(z.string(),z.string()).default({}),
  marker:z.string().regex(/^vela-[a-zA-Z0-9-]{8,80}$/).optional(),
  schemaHash:z.string().optional(), patches:z.array(PatchSchema).default([]),
  status: z.number().int().min(100).max(599).default(200),
  grpcStatus: z.number().int().min(0).max(16).default(0),
  biliStatus:z.number().int().min(-2147483648).max(2147483647).optional(),
  headers: z.record(z.string(), z.string()).default({}),
  trailers: z.record(z.string(), z.string()).default({}),
  delayMs: z.number().int().min(0).max(120000).default(0),
  required: z.boolean().default(true),
});
export type MockRule = z.infer<typeof RuleSchema>;
export const CheckSchema = z.object({
  id: z.string(), kind: z.enum(['ui_text', 'ui_element', 'ui_geometry', 'foreground', 'visual', 'network_count', 'network_field', 'event_count', 'view_ad_exposure', 'feed_ad_exposure', 'mock_hit']),
  window:z.object({afterCheckId:z.string().optional(),afterAction:z.boolean().optional(),minDurationMs:z.number().int().min(0).max(120000)}).strict().optional(),
  geometry:z.object({relativeTo:SelectorSchema,relation:z.enum(['inside','non_overlap','centered_x','centered_y']),tolerancePx:z.number().min(0).max(100)}).strict().optional(),
  fieldRefs:z.array(z.object({into:z.enum(['eventFilters','eventFields']),field:z.string().startsWith('/'),fromRule:z.string().min(1),inputField:z.string(),jsonField:z.string().optional(),asString:z.boolean().optional()}).strict()).max(20).optional(),
  requiresMock:z.boolean().optional().describe('True for a business assertion that requires the generated input to have been delivered; false for setup or an independent outgoing-request check.'),
  elementSelector:SelectorSchema.optional(),
  elementState:z.enum(['enabled','visible','selected','checked','focused','editable']).optional(),
  textSource:z.enum(['text','description','either']).optional(),
  description: z.string().min(1), target: z.string().default(''),
  direction: z.enum(['request','response']).default('response'),
  operator: z.enum(['equals', 'contains', 'absent', 'gte', 'lte']).default('equals'),
  expected: JsonValue.optional().describe('For ui_text and foreground, use the literal string to match (for example "For You"), never true/false. For ui_element presence or elementState, use a boolean. Network field values retain their actual JSON type.'), field: z.string().default(''),
  phase: z.enum(['final', 'after_step']).default('final'), stepIndex: z.number().int().min(0).optional(),
  eventConditions:z.array(z.object({field:z.string().startsWith('/'),op:z.enum(['exists','not_exists','not_equals','contains','not_contains','gte','lte','gt','lt']),value:JsonValue.optional()}).strict().superRefine((c,ctx)=>{
    if(c.op==='exists'||c.op==='not_exists'){if(c.value!==undefined)ctx.addIssue({code:'custom',message:'Existence conditions have no comparison value',path:['value']});}
    else if(c.value===undefined)ctx.addIssue({code:'custom',message:'Comparison value is required',path:['value']});
    else if(['gte','lte','gt','lt'].includes(c.op)&&typeof c.value!=='number')ctx.addIssue({code:'custom',message:'Numeric condition requires a number',path:['value']});
    else if(['contains','not_contains'].includes(c.op)&&typeof c.value!=='string')ctx.addIssue({code:'custom',message:'String condition requires a string',path:['value']});
  })).optional(),
  eventFilters:z.record(z.string(),JsonValue).optional(),eventFields:z.record(z.string(),JsonValue).optional(),eventFieldMode:z.enum(['strict','string']).optional(),
  eventJsonFields:z.array(z.object({field:z.string().startsWith('/'),values:z.record(z.string(),JsonValue)}).strict()).optional(),
  adCardType:z.number().int().min(0).optional(),
  ruleId: z.string().optional(), ruleRef:z.literal('scenario').optional(), sourceIds: z.array(z.string()).default([]),
}).superRefine((check,ctx)=>{
  if(['ui_text','foreground'].includes(check.kind)){
    if(check.expected!==undefined&&typeof check.expected!=='string')ctx.addIssue({code:'custom',message:'Text/foreground checks require a string expected value, not a presence boolean. Use the exact required text, or use ui_element with an explicit selector for a boolean state.',path:['expected']});
    if(!['equals','contains','absent'].includes(check.operator))ctx.addIssue({code:'custom',message:'Text/foreground checks support equals, contains or absent; numeric comparisons require a numeric check.',path:['operator']});
  }
  if(check.kind==='ui_element'&&check.expected!==undefined&&typeof check.expected!=='boolean')ctx.addIssue({code:'custom',message:'Element presence/state checks require a boolean expected value.',path:['expected']});
  if(check.kind==='ui_element'&&!check.elementSelector)ctx.addIssue({code:'custom',message:'UI element checks require an explicit elementSelector; target prose is not a selector. Use a supported semantic selector or leave the requirement unresolved.',path:['elementSelector']});
  if(check.kind==='ui_geometry'&&(!check.elementSelector||!check.geometry))ctx.addIssue({code:'custom',message:'Geometry check requires two explicit selectors and a relation'});
  if(check.window&&!['visual','network_count','network_field','event_count','mock_hit','view_ad_exposure','feed_ad_exposure'].includes(check.kind))ctx.addIssue({code:'custom',message:'Observation windows require network or timed visual evidence'});
  if(check.window?.afterCheckId&&check.window.afterAction)ctx.addIssue({code:'custom',message:'An observation window needs one explicit anchor'});
  if(check.fieldRefs?.length&&check.kind!=='event_count')ctx.addIssue({code:'custom',message:'Input field references apply only to event identity/field relationships'});
  if(check.ruleRef&&!['network_count','network_field','event_count','feed_ad_exposure','mock_hit'].includes(check.kind))ctx.addIssue({code:'custom',message:'Scene rule references require a network check'});
  if(check.ruleId&&check.ruleRef)ctx.addIssue({code:'custom',message:'Choose a fixed rule ID or the current scenario binding, not both',path:['ruleRef']});
  if(check.kind!=='view_ad_exposure'&&check.kind!=='feed_ad_exposure')return;
  if(check.operator!=='equals')ctx.addIssue({code:'custom',message:'Ad exposure requires exact event counts',path:['operator']});
  if(check.kind==='view_ad_exposure'&&check.target&&!/^\d+$/.test(check.target))ctx.addIssue({code:'custom',message:'View ad exposure target must be a numeric aid',path:['target']});
  if(check.kind==='feed_ad_exposure'&&(!(check.ruleId||check.ruleRef)||check.target))ctx.addIssue({code:'custom',message:'Feed ad exposure requires a ruleId or scenario binding and no target',path:['ruleId']});
  const expected=check.expected;
  if(!expected||typeof expected!=='object'||Array.isArray(expected)||Object.keys(expected).length===0||Object.keys(expected).length>8||Object.entries(expected).some(([event,count])=>!/^[a-z][a-z0-9_]{0,63}$/.test(event)||typeof count!=='number'||!Number.isInteger(count)||count<1||count>100))ctx.addIssue({code:'custom',message:'Ad exposure requires 1..8 event names with positive exact counts',path:['expected']});
});
export type Check = z.infer<typeof CheckSchema>;
export const CaseSchema = z.object({
  platform:Platform.optional(),
  execution:z.object({launch:z.enum(['reuse','restart']),reason:z.string().min(1),sourceIds:z.array(z.string()).min(1)}).strict().optional(),
  id: z.string(), title: z.string(), goal: z.string(),
  placementId:z.string().refine(id=>Boolean(placementById(id)),'Unknown advertising placement').optional(),
  resourceKeys:z.array(z.string().min(1)).optional().describe('Explicit shared mutable resources. Empty means source-reviewed independent; omitted means unknown and runs exclusively.'),
  resourceBasis:z.string().min(1).optional(),
  fieldBindings:z.array(z.object({semanticKey:z.string().min(1),platform:Platform,protocol:z.enum(['http_json','grpc_pb']),wirePath:z.string().min(1),consumer:z.string().min(1),sourceIds:z.array(z.string()).min(1)})).default([]),
  design:z.object({category:z.enum(['normal','boundary','exception','state','regression','exploratory']),basis:z.enum(['requirement','invariant','hypothesis']),rationale:z.string().min(1),dataStrategy:z.enum(['live','generated']),dataGoal:z.string(),evidenceIds:z.array(z.string()).default([])}).optional(),
  preconditions: z.array(z.string()).default([]).describe('Unresolved prerequisites: any nonempty value blocks execution. Compile observable prerequisites into initial steps and checks. Put prohibitions and task restrictions in constraints instead.'), constraints:z.array(z.string()).default([]).describe('Restrictions that must be preserved during execution, such as no purchases or no text input.'), steps: z.array(z.string()).min(1),
  checks: z.array(CheckSchema).min(1), sourceIds: z.array(z.string()).default([]),
  unresolved: z.array(z.string()).default([]),
}).superRefine((c,ctx)=>{
  if(c.execution?.sourceIds.some(key=>!c.sourceIds.includes(key)))ctx.addIssue({code:'custom',message:'Startup policy must cite a case source',path:['execution','sourceIds']});
  const seen=new Set<string>();
  for(const [i,check] of c.checks.entries()){
    if(seen.has(check.id))ctx.addIssue({code:'custom',message:'Duplicate check ID',path:['checks',i,'id']});seen.add(check.id);
    if(check.phase==='after_step'&&(check.stepIndex===undefined||check.stepIndex>=c.steps.length))ctx.addIssue({code:'custom',message:'Checkpoint must reference an existing step',path:['checks',i,'stepIndex']});
    if(check.window?.afterCheckId){const anchor=c.checks.find(a=>a.id===check.window!.afterCheckId);if(!anchor||anchor.phase!=='after_step'||anchor.id===check.id||check.phase==='after_step'&&anchor.stepIndex!>=check.stepIndex!)ctx.addIssue({code:'custom',message:'Window must follow an earlier frozen checkpoint',path:['checks',i,'window']});}
  }
  for(const [i,binding] of c.fieldBindings.entries())if(binding.sourceIds.some(key=>!c.sourceIds.includes(key)))ctx.addIssue({code:'custom',message:'Field binding must cite a case source',path:['fieldBindings',i,'sourceIds']});
  if(c.resourceKeys!==undefined&&!c.resourceBasis)ctx.addIssue({code:'custom',message:'Concurrent resource classification requires an evidence basis',path:['resourceBasis']});
});
export type TestCase = z.infer<typeof CaseSchema>;
export const SuiteSchema = z.object({
  id: z.string(), title: z.string(), projectId: z.string(), cases: z.array(CaseSchema).min(1),
  sourceHash: z.string(), sourceName: z.string(), createdAt: z.string(),
  campaignBatchOf:z.string().optional(),
  requirementCoverage:z.array(z.object({requirementId:z.string().min(1),disposition:z.enum(['covered','deferred']),reason:z.string().min(1),checks:z.array(z.object({caseId:z.string(),checkId:z.string()}).strict())}).strict()).optional().describe('Map each specified analysis requirement to concrete checks, or explicitly defer it. Source topic coverage alone is insufficient.'),
  coverage: z.array(z.object({ sourceId: z.string(), caseIds: z.array(z.string()), reason: z.string(), disposition:z.enum(['covered','not_applicable','deferred']).optional() })),
});
export type Suite = z.infer<typeof SuiteSchema>;
export const ScenarioSchema = z.object({
  id: z.string(), name: z.string(), projectId: z.string(), baselineHash: z.string(),
  rules: z.array(RuleSchema), patches: z.array(z.object({ ruleId: z.string(), patches: z.array(PatchSchema) })).default([]),
  caseIds: z.array(z.string()).default([]), notes: z.string().default(''),
  strictHosts: z.array(z.string()).default([]), createdAt: z.string(), hash: z.string(),
});
export type Scenario = z.infer<typeof ScenarioSchema>;
export interface SourceTopic { id: string; text: string; path: string[]; notes?: string; image?: string; locator?: {sheet:string;row:number}; cells?: {ref:string;value:string;kind?:string;formula?:string}[]; links?: {ref:string;target:string}[]; }
export interface SourceDocument { name: string; hash: string; topics: SourceTopic[]; images: Record<string, string>; }
export type Verdict = 'passed' | 'failed' | 'blocked' | 'inconclusive';
export interface CheckResult { reviewRequired?:boolean;observedAt?:string;checkId: string; verdict: Verdict; description: string; expected?: unknown; actual?: unknown; evidenceIds: string[]; reason: string; }
export interface RunEvent { id: string; at: string; type: string; data: unknown; }
export interface CaseResult { caseId: string; scenarioId: string | null; status: 'completed' | 'blocked' | 'cancelled'; verdict: Verdict; checks: CheckResult[]; error?: string; }
export interface RunRecord { id: string; projectId: string; suiteId: string; caseId?:string; executionMode?:'host'|'model'; device: Device; startedAt: string; endedAt?: string; status: 'running' | 'completed' | 'blocked' | 'cancelled'; verdict: Verdict; contractHash: string; results: CaseResult[]; error?: string; cleanup?:{status:'complete'|'failed';resources?:string[];reason?:string;evidenceError?:string;updatedAt:string}; }
export interface NetworkFlow { streamState?:string;droppedFrames?:number;webSocketFrames?:{sequence:number;direction:string;at:string;opcode:number;final:boolean;compressed:boolean;length:number;text?:string;payload?:string;truncated:boolean;warning?:string}[]; schemaHash?:string; upstreamSha256?:string; upstreamJson?:unknown; appliedPatches?:Patch[]; patchSkipped?:string; decodeError?:string; contentType?:string; protocol?:string; requestHeaders?:Record<string,string[]>; responseHeaders?:Record<string,string[]>; id: string; scenarioId: string; ruleId?: string; method: string; url: string; startedAt: string; endedAt?: string; status: number; grpcStatus?: string; requestJson?: unknown; requestComplete?:boolean;requestError?:string; responseJson?: unknown; error?: string; truncated?: boolean; complete: boolean; }

export function aggregate(results: Pick<CheckResult, 'verdict'>[]): Verdict {
  if (results.some(r => r.verdict === 'failed')) return 'failed';
  if (results.some(r => r.verdict === 'blocked')) return 'blocked';
  if (!results.length || results.some(r => r.verdict === 'inconclusive')) return 'inconclusive';
  return 'passed';
}
