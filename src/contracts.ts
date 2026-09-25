import { z } from 'zod';
import { placementById } from './placements.js';

export const Platform = z.enum(['android', 'ios', 'harmony']);
export const DeviceSchema = z.object({
  id: z.string(), platform: Platform, name: z.string(),
  kind: z.enum(['physical', 'simulator']), status: z.string(),
  wdaUrl: z.string().url().optional(),
});
export type Device = z.infer<typeof DeviceSchema>;
export const ModelConfigSchema = z.object({
  kind: z.enum(['host', 'openai']).default('host'),
  model: z.string().optional(), baseUrl: z.string().url().optional(),
  apiKeyEnv: z.string().default('OPENAI_API_KEY'),
  maxOutputTokens: z.number().int().min(128).max(32768).default(4096),
});
export const ProjectSchema = z.object({
  id: z.string().regex(/^[a-zA-Z0-9_-]+$/), name: z.string().min(1),
  appId: z.string().min(1), platform: Platform.default('android'),
  repositoryPath:z.string().optional(),contextProvider:z.enum(['generic','kntr-oops']).default('generic'),
  fixtureRoots:z.array(z.string()).max(8).default([]),
  deviceId: z.string().optional(), model: ModelConfigSchema.default(() => ModelConfigSchema.parse({})),
  schemaPath: z.string().optional(), schemaSnapshot:z.object({reference:z.string(),hash:z.string(),moduleCommits:z.record(z.string(),z.string()),failedModules:z.record(z.string(),z.string())}).optional(), context: z.string().default(''),
  maxActions: z.number().int().min(1).max(500).default(40),
  timeoutSeconds: z.number().min(10).max(7200).default(600),
});
export type Project = z.infer<typeof ProjectSchema>;

export const JsonValue: z.ZodType<unknown> = z.lazy(() => z.union([
  z.null(), z.boolean(), z.number().finite(), z.string(), z.array(JsonValue), z.record(z.string(), JsonValue),
]));
export const PatchSchema = z.object({
  op: z.enum(['add', 'replace', 'remove', 'test', 'assert_no_view_ad', 'assert_no_feed_ad', 'inject_feed_item', 'inject_story_item']), path: z.string(), value: JsonValue.optional(),
  selector:z.object({collection:z.string().startsWith('/'),field:z.string().startsWith('/'),equals:z.union([z.string(),z.boolean(),z.number().int().min(-Number.MAX_SAFE_INTEGER).max(Number.MAX_SAFE_INTEGER)])}).strict().optional(),
});
export type Patch = z.infer<typeof PatchSchema>;
export const RuleSchema = z.object({
  id: z.string().min(1), host: z.string().min(1), path: z.string().startsWith('/'),
  method: z.enum(['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS']).default('POST'),
  protocol: z.enum(['json', 'grpc']).default('json'), mode:z.enum(['replace','overlay','pb_patch','json_patch','event_ack']).optional(),
  body: JsonValue, requestFields: z.record(z.string(), JsonValue).default({}), queryFields:z.record(z.string(),z.string()).default({}),
  marker:z.string().regex(/^mtest-[a-zA-Z0-9-]{8,80}$/).optional(),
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
  id: z.string(), kind: z.enum(['ui_text', 'ui_element', 'foreground', 'visual', 'network_count', 'network_field', 'event_count', 'view_ad_exposure', 'feed_ad_exposure', 'mock_hit']),
  elementSelector:z.object({resourceId:z.string().min(1).optional(),text:z.string().min(1).optional(),description:z.string().min(1).optional(),className:z.string().min(1).optional()}).strict().refine(s=>Object.keys(s).length>0).optional(),
  textSource:z.enum(['text','description','either']).optional(),
  description: z.string().min(1), target: z.string().default(''),
  direction: z.enum(['request','response']).default('response'),
  operator: z.enum(['equals', 'contains', 'absent', 'gte', 'lte']).default('equals'),
  expected: JsonValue.optional(), field: z.string().default(''),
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
  ruleId: z.string().optional(), sourceIds: z.array(z.string()).default([]),
}).superRefine((check,ctx)=>{
  if(check.kind!=='view_ad_exposure'&&check.kind!=='feed_ad_exposure')return;
  if(check.operator!=='equals')ctx.addIssue({code:'custom',message:'Ad exposure requires exact event counts',path:['operator']});
  if(check.kind==='view_ad_exposure'&&check.target&&!/^\d+$/.test(check.target))ctx.addIssue({code:'custom',message:'View ad exposure target must be a numeric aid',path:['target']});
  if(check.kind==='feed_ad_exposure'&&(!check.ruleId||check.target))ctx.addIssue({code:'custom',message:'Feed ad exposure requires a ruleId and no target',path:['ruleId']});
  const expected=check.expected;
  if(!expected||typeof expected!=='object'||Array.isArray(expected)||Object.keys(expected).length===0||Object.keys(expected).length>8||Object.entries(expected).some(([event,count])=>!/^[a-z][a-z0-9_]{0,63}$/.test(event)||typeof count!=='number'||!Number.isInteger(count)||count<1||count>100))ctx.addIssue({code:'custom',message:'Ad exposure requires 1..8 event names with positive exact counts',path:['expected']});
});
export type Check = z.infer<typeof CheckSchema>;
export const CaseSchema = z.object({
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
  const seen=new Set<string>();
  for(const [i,check] of c.checks.entries()){
    if(seen.has(check.id))ctx.addIssue({code:'custom',message:'Duplicate check ID',path:['checks',i,'id']});seen.add(check.id);
    if(check.phase==='after_step'&&(check.stepIndex===undefined||check.stepIndex>=c.steps.length))ctx.addIssue({code:'custom',message:'Checkpoint must reference an existing step',path:['checks',i,'stepIndex']});
  }
  for(const [i,binding] of c.fieldBindings.entries())if(binding.sourceIds.some(key=>!c.sourceIds.includes(key)))ctx.addIssue({code:'custom',message:'Field binding must cite a case source',path:['fieldBindings',i,'sourceIds']});
  if(c.resourceKeys!==undefined&&!c.resourceBasis)ctx.addIssue({code:'custom',message:'Concurrent resource classification requires an evidence basis',path:['resourceBasis']});
});
export type TestCase = z.infer<typeof CaseSchema>;
export const SuiteSchema = z.object({
  id: z.string(), title: z.string(), projectId: z.string(), cases: z.array(CaseSchema).min(1),
  sourceHash: z.string(), sourceName: z.string(), createdAt: z.string(),
  campaignBatchOf:z.string().optional(),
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
export interface SourceTopic { id: string; text: string; path: string[]; notes?: string; image?: string; }
export interface SourceDocument { name: string; hash: string; topics: SourceTopic[]; images: Record<string, string>; }
export interface Element { packageName?:string;scrollable?:boolean; id: string; text: string; description: string; resourceId: string; className: string; clickable: boolean; bounds: [number, number, number, number]; }
export interface Observation { id: string; deviceId: string; at: string; width: number; height: number; appId: string; screenshot?: string; tree: string; treeFormat?:'xml'|'json'; treeSource?:string;deviceSnapshotId?:string;deviceCapturedAtMs?:number; timings?:Record<string,number>; warnings?:string[]; elements: Element[]; treeError?: string; }

export const ActionSchema = z.discriminatedUnion('type', [
  z.object({ type: z.literal('tap'), observationId: z.string(), elementId: z.string() }),
  z.object({ type: z.literal('tap_point'), observationId: z.string(), x: z.number().min(0).max(1), y: z.number().min(0).max(1) }),
  z.object({ type: z.literal('swipe'), observationId: z.string(), fromX: z.number().min(0).max(1), fromY: z.number().min(0).max(1), toX: z.number().min(0).max(1), toY: z.number().min(0).max(1), durationMs: z.number().int().min(100).max(3000) }),
  z.object({ type: z.literal('type'), observationId: z.string(), text: z.string().max(4000) }),
  z.object({ type: z.literal('back'), observationId: z.string() }),
  z.object({ type: z.literal('wait'), milliseconds: z.number().min(0).max(10000) }),
  z.object({ type: z.literal('observe') }),
]);
export type Action = z.infer<typeof ActionSchema>;
export type Verdict = 'passed' | 'failed' | 'blocked' | 'inconclusive';
export interface CheckResult { checkId: string; verdict: Verdict; description: string; expected?: unknown; actual?: unknown; evidenceIds: string[]; reason: string; }
export interface RunEvent { id: string; at: string; type: string; data: unknown; }
export interface CaseResult { caseId: string; scenarioId: string | null; status: 'completed' | 'blocked' | 'cancelled'; verdict: Verdict; checks: CheckResult[]; error?: string; }
export interface RunRecord { id: string; projectId: string; suiteId: string; caseId?:string; executionMode?:'host'|'model'; device: Device; startedAt: string; endedAt?: string; status: 'running' | 'completed' | 'blocked' | 'cancelled'; verdict: Verdict; contractHash: string; results: CaseResult[]; error?: string; }
export interface NetworkFlow { schemaHash?:string; upstreamSha256?:string; upstreamJson?:unknown; appliedPatches?:Patch[]; patchSkipped?:string; decodeError?:string; contentType?:string; protocol?:string; requestHeaders?:Record<string,string[]>; responseHeaders?:Record<string,string[]>; id: string; scenarioId: string; ruleId?: string; method: string; url: string; startedAt: string; endedAt?: string; status: number; grpcStatus?: string; requestJson?: unknown; requestComplete?:boolean;requestError?:string; responseJson?: unknown; error?: string; truncated?: boolean; complete: boolean; }

export function aggregate(results: Pick<CheckResult, 'verdict'>[]): Verdict {
  if (results.some(r => r.verdict === 'failed')) return 'failed';
  if (results.some(r => r.verdict === 'blocked')) return 'blocked';
  if (!results.length || results.some(r => r.verdict === 'inconclusive')) return 'inconclusive';
  return 'passed';
}
