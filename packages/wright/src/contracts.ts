import {ScreenTextFallbackSchema,ScreenTextLocateRequestSchema} from './screen-text.js';
import {WebViewSelector,EnvironmentSettingsSchema,ObservationRequestSchema} from '@vilox/device/integration';
import {DeviceSchema, Platform,KeySchema,ScrollDirectionSchema,ImageRegionSchema,AndroidActivitySchema} from '@vilox/device/protocol';
import {z} from 'zod';
import {LocatorSchema,TextPatternSchema} from './locator.js';
import {ScreenshotCheckSchema} from './screenshot.js';

export {ActionSchema, DeviceSchema, Platform} from '@vilox/device/protocol';
export type {Action, Device, Element, Observation} from '@vilox/device/protocol';

export * from './project.js';
import {Identifier,Timestamp,RunProjectSnapshotSchema} from './project.js';

export interface SourceTopic {
  id: string;
  text: string;
  path: string[];
  notes?: string;
  image?: string;
  locator?: {sheet: string; row: number};
  cells?: {ref: string; value: string; kind?: string; formula?: string}[];
  links?: {ref: string; target: string}[];
}
export interface SourceDocument {
  name: string;
  hash: string;
  topics: SourceTopic[];
  images: Record<string, string>;
}

export const JsonValue: z.ZodType<unknown> = z.lazy(() => z.union([
  z.null(), z.boolean(), z.number().finite(), z.string(), z.array(JsonValue), z.record(z.string(), JsonValue),
]));

export const PatchSchema = z.object({
  op: Identifier,
  path: z.string(),
  value: JsonValue.optional(),
  selector: z.object({
    collection: z.string().startsWith('/'),
    field: z.string().startsWith('/'),
    equals: z.union([z.string(), z.boolean(), z.number().int().min(-Number.MAX_SAFE_INTEGER).max(Number.MAX_SAFE_INTEGER)]),
  }).strict().optional(),
}).strict();
export type Patch = z.infer<typeof PatchSchema>;

export const RuleSchema = z.object({
  enabled:z.boolean().optional(),
  id: Identifier,
  host: z.string().min(1),
  path: z.string().startsWith('/'),
  method: z.enum(['GET', 'POST', 'PUT', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS']).default('POST'),
  protocol: z.enum(['json', 'grpc']).default('json'),
  mode: Identifier.optional(),
  body: JsonValue,
  requestFields: z.record(z.string().regex(/^\/(?:[^~]|~[01])*$/, 'Request field keys require a non-root JSON Pointer with valid ~0/~1 escapes'), JsonValue).default({}),
  queryFields: z.record(z.string(), z.string()).default({}),
  marker: z.string().regex(/^vilox-[A-Za-z0-9-]{8,80}$/).optional(),
  schemaHash: z.string().optional(),
  patches: z.array(PatchSchema).default([]),
  status: z.number().int().min(100).max(599).default(200),
  grpcStatus: z.number().int().min(0).max(16).default(0),
  headers: z.record(z.string(), z.string()).default({}),
  trailers: z.record(z.string(), z.string()).default({}),
  delayMs: z.number().int().min(0).max(120000).default(0),
  required: z.boolean().default(true),
}).strict();
export type MockRule = z.infer<typeof RuleSchema>;

export const ScenarioSchema = z.object({
  id: Identifier,
  name: z.string().min(1),
  projectId: Identifier,
  baselineHash: z.string(),
  rules: z.array(RuleSchema),
  patches: z.array(z.object({ruleId: Identifier, patches: z.array(PatchSchema)}).strict()).default([]),
  caseIds: z.array(Identifier).default([]),
  notes: z.string().default(''),
  strictHosts: z.array(z.string()).default([]),
  createdAt: Timestamp,
  hash: z.string(),
}).strict().superRefine((scenario, context) => {
  const rules = new Set<string>();
  for (const [index, rule] of scenario.rules.entries()) {
    if (rules.has(rule.id)) context.addIssue({code: 'custom', path: ['rules', index, 'id'], message: 'Duplicate rule ID'});
    rules.add(rule.id);
  }
  if (new Set(scenario.caseIds).size !== scenario.caseIds.length) context.addIssue({code: 'custom', path: ['caseIds'], message: 'Duplicate case ID'});
});
export type Scenario = z.infer<typeof ScenarioSchema>;

const EventConditionSchema = z.object({
  field: z.string().startsWith('/'),
  op: z.enum(['exists', 'not_exists', 'not_equals', 'contains', 'not_contains', 'gte', 'lte', 'gt', 'lt']),
  value: JsonValue.optional(),
}).strict().superRefine((condition, context) => {
  if (['exists', 'not_exists'].includes(condition.op) && condition.value !== undefined) context.addIssue({code: 'custom', path: ['value'], message: 'Existence conditions do not accept a value'});
  if (!['exists', 'not_exists'].includes(condition.op) && condition.value === undefined) context.addIssue({code: 'custom', path: ['value'], message: 'Comparison value is required'});
  if (['gte', 'lte', 'gt', 'lt'].includes(condition.op) && typeof condition.value !== 'number') context.addIssue({code: 'custom', path: ['value'], message: 'Numeric condition requires a number'});
  if (['contains', 'not_contains'].includes(condition.op) && typeof condition.value !== 'string') context.addIssue({code: 'custom', path: ['value'], message: 'String condition requires a string'});
});

export const CheckSchema = z.object({
  id: Identifier,
  kind: z.enum(['ui_text', 'ui_element', 'ui_locator', 'ui_geometry', 'screenshot', 'screen_text_present', 'foreground', 'visual', 'network_count', 'network_field', 'event_count', 'mock_hit', 'profile']),
  screenshot:ScreenshotCheckSchema.optional(),
  screenText:ScreenTextLocateRequestSchema.optional(),
  profileCheck: Identifier.optional(),
  profileData: JsonValue.optional(),
  description: z.string().min(1),
  target: z.string().default(''),
  operator: z.enum(['equals', 'contains', 'absent', 'gte', 'lte']).default('equals'),
  expected: JsonValue.optional(),
  direction: z.enum(['request', 'response']).default('response'),
  field: z.string().default(''),
  phase: z.enum(['final', 'after_step']).default('final'),
  afterStepId: Identifier.optional(),
  window: z.object({
    afterCheckId: Identifier.optional(),
    afterAction: z.boolean().optional(),
    minDurationMs: z.number().int().min(0).max(120000),
  }).strict().optional(),
  elementSelector: LocatorSchema.optional(),
  elementState: z.enum(['enabled', 'visible', 'selected', 'checked', 'focused', 'editable']).optional(),
  locatorProperty: z.enum(['present', 'visible', 'enabled', 'selected', 'checked', 'focused', 'editable', 'text', 'value', 'count']).optional(),
  timeoutMs: z.number().int().min(0).max(30000).optional(),
  pollIntervalMs:z.number().int().min(100).max(10000).optional(),
  textSource: z.enum(['text', 'description', 'either']).default('either'),
  geometry: z.object({
    relativeTo: LocatorSchema,
    relation: z.enum(['inside', 'non_overlap', 'centered_x', 'centered_y']),
    tolerancePx: z.number().min(0).max(100).default(2),
  }).strict().optional(),
  fieldRefs: z.array(z.object({
    into: z.enum(['eventFilters', 'eventFields']),
    field: z.string().startsWith('/'),
    fromRule: z.string().min(1),
    inputField: z.string(),
    jsonField: z.string().optional(),
    asString: z.boolean().optional(),
  }).strict()).max(20).optional(),
  requiresMock: z.boolean().optional(),
  eventConditions: z.array(EventConditionSchema).optional(),
  eventFilters: z.record(z.string(), JsonValue).optional(),
  eventFields: z.record(z.string(), JsonValue).optional(),
  eventFieldMode: z.enum(['strict', 'string']).optional(),
  eventJsonFields: z.array(z.object({field: z.string().startsWith('/'), values: z.record(z.string(), JsonValue)}).strict()).optional(),
  ruleId: Identifier.optional(),
  ruleRef: z.literal('scenario').optional(),
  sourceIds: z.array(z.string()).default([]),
}).strict().superRefine((check, context) => {
  if((check.kind==='screen_text_present')!==Boolean(check.screenText))context.addIssue({code:'custom',path:['screenText'],message:'Only positive screen text checks require explicit OCR config and query'});
  if(check.kind==='screen_text_present'&&(check.operator!=='equals'||check.expected!==true||check.window))context.addIssue({code:'custom',message:'Screen text checks prove only positive presence with equals true; no absence, count or inferred coverage'});
  if((check.kind==='screenshot')!==Boolean(check.screenshot))context.addIssue({code:'custom',path:['screenshot'],message:'Only screenshot checks require a frozen image reference'});
  if(check.kind==='screenshot'&&check.operator!=='equals')context.addIssue({code:'custom',path:['operator'],message:'Screenshot checks require equals'});
  if (['ui_text', 'foreground'].includes(check.kind)) {
    if (check.expected !== undefined && typeof check.expected !== 'string') context.addIssue({code: 'custom', path: ['expected'], message: 'Text checks require a string expected value'});
    if (!['equals', 'contains', 'absent'].includes(check.operator)) context.addIssue({code: 'custom', path: ['operator'], message: 'Text checks require a text operator'});
    const text=check.operator==='absent'?check.target:check.expected??check.target;
    if(typeof text!=='string'||!text.trim())context.addIssue({code:'custom',path:[check.operator==='absent'?'target':'expected'],message:'Text checks require a nonempty comparison string; absent names it in target'});
    if(check.operator==='absent'&&check.expected!==undefined&&check.expected!==check.target)context.addIssue({code:'custom',path:['expected'],message:'Absent text expected must be omitted or equal target'});
  }
  if(check.kind==='visual'&&(typeof check.expected!=='string'||!check.expected.trim()||check.operator!=='equals'))context.addIssue({code:'custom',path:['expected'],message:'Visual checks require an explicit expected statement and equals'});
  if(check.kind==='ui_element'&&(!['equals','absent'].includes(check.operator)||check.operator==='absent'&&(check.elementState!==undefined||check.expected===true)))context.addIssue({code:'custom',message:'Element checks accept equals or absent; absent requires no state and expected false or omitted'});
  if (check.kind === 'ui_element' && !check.elementSelector) context.addIssue({code: 'custom', path: ['elementSelector'], message: 'UI element checks require a selector'});
  if (check.kind === 'ui_element' && check.expected !== undefined && typeof check.expected !== 'boolean') context.addIssue({code: 'custom', path: ['expected'], message: 'Element checks require a boolean expected value'});
  if (check.kind === 'ui_locator' && (!check.elementSelector || !check.locatorProperty)) context.addIssue({code: 'custom', message: 'Locator checks require a locator and property'});
  if (check.kind !== 'ui_locator' && check.locatorProperty) context.addIssue({code: 'custom', path: ['locatorProperty'], message: 'Only locator checks accept locatorProperty'});
  const networkWait=['mock_hit','network_count','event_count'].includes(check.kind);
  if (!['ui_locator','visual','screen_text_present'].includes(check.kind) && !networkWait && check.timeoutMs !== undefined) context.addIssue({code: 'custom', path: ['timeoutMs'], message: 'Only locator, visual and network count checks accept an assertion timeout'});
  if(networkWait&&check.timeoutMs!==undefined&&(check.operator!=='gte'||!Number.isInteger(check.expected)||Number(check.expected)<1))context.addIssue({code:'custom',path:['timeoutMs'],message:'Timed network checks require an explicit positive integer lower bound with gte; exact, upper and zero counts require a declared observation window'});
  if(check.kind==='event_count'&&check.timeoutMs!==undefined&&(check.direction!=='request'||!check.field||!check.target.trim()))context.addIssue({code:'custom',path:['timeoutMs'],message:'Timed event checks require an explicit request endpoint and event array field'});
  if(check.pollIntervalMs!==undefined&&(!(check.kind==='visual'||check.kind==='screen_text_present'||networkWait)||check.timeoutMs===undefined||check.kind==='screen_text_present'&&check.timeoutMs===0))context.addIssue({code:'custom',path:['pollIntervalMs'],message:'Polling applies only to timed visual, screen text or network count checks; screen text requires a positive timeout'});
  if (check.kind === 'ui_locator' && ['present','visible','enabled','selected','checked','focused','editable'].includes(check.locatorProperty ?? '') && typeof check.expected !== 'boolean') context.addIssue({code:'custom',path:['expected'],message:'Locator presence and state checks require a boolean expected value'});
  if (check.kind === 'ui_locator' && ['present','visible','enabled','selected','checked','focused','editable'].includes(check.locatorProperty ?? '') && check.operator !== 'equals') context.addIssue({code:'custom',path:['operator'],message:'Locator presence and state checks require equals'});
  if (check.kind === 'ui_locator' && ['text','value'].includes(check.locatorProperty ?? '') && typeof check.expected !== 'string'&&!TextPatternSchema.safeParse(check.expected).success) context.addIssue({code:'custom',path:['expected'],message:'Locator text and value checks require text or a stateless text pattern'});
  if (check.kind === 'ui_locator' && ['text','value'].includes(check.locatorProperty ?? '') && !['equals','contains','absent'].includes(check.operator)) context.addIssue({code:'custom',path:['operator'],message:'Locator text and value checks require a text operator'});
  if (check.kind === 'ui_locator' && check.locatorProperty === 'count' && (!Number.isInteger(check.expected) || Number(check.expected) < 0)) context.addIssue({code:'custom',path:['expected'],message:'Locator count checks require a non-negative integer expected value'});
  if (check.kind === 'ui_locator' && check.locatorProperty === 'count' && !['equals','absent','gte','lte'].includes(check.operator)) context.addIssue({code:'custom',path:['operator'],message:'Locator count checks require equals, absent, gte or lte'});
  if (check.kind === 'ui_geometry' && (!check.elementSelector || !check.geometry)) context.addIssue({code: 'custom', message: 'Geometry checks require two selectors'});
  if (check.phase === 'after_step' && !check.afterStepId) context.addIssue({code: 'custom', path: ['afterStepId'], message: 'Step checkpoint requires afterStepId'});
  if (check.phase === 'final' && check.afterStepId) context.addIssue({code: 'custom', path: ['afterStepId'], message: 'Final check cannot bind a step'});
  if (check.ruleId && check.ruleRef) context.addIssue({code: 'custom', path: ['ruleRef'], message: 'Choose a fixed rule or the selected scenario'});
  if (check.fieldRefs?.length && check.kind !== 'event_count') context.addIssue({code: 'custom', path: ['fieldRefs'], message: 'Input field bindings apply only to event checks'});
  if (check.kind === 'profile' && !check.profileCheck) context.addIssue({code: 'custom', path: ['profileCheck'], message: 'Profile checks require an explicit profile check identity'});
  if (check.kind !== 'profile' && (check.profileCheck || check.profileData !== undefined)) context.addIssue({code: 'custom', path: ['profileCheck'], message: 'Only profile checks accept profile-specific data'});
});
export type Check = z.infer<typeof CheckSchema>;

export const DEFAULT_ACTION_TIMEOUT_MS=30000;
/** Native-first locating is opted into with an explicit visual description and
 * native sub-budget. Neither phase can extend the enclosing action deadline. */
export const VisualFallbackSchema=z.object({instruction:z.string().trim().min(1).max(4000),nativeTimeoutMs:z.number().int().min(1).max(30000)}).strict();
export type VisualFallback=z.infer<typeof VisualFallbackSchema>;
const StepTarget = {
  selector: LocatorSchema,
  timeoutMs: z.number().int().min(0).max(30000).default(DEFAULT_ACTION_TIMEOUT_MS),
};
const WaitForActionSchema=z.object({type:z.literal('wait_for'),...StepTarget,state:z.enum(['attached','visible','hidden','detached']).default('visible'),failOn:z.array(z.object({id:Identifier,description:z.string().trim().min(1).max(1000),selector:LocatorSchema}).strict()).max(20).optional()}).strict().superRefine((action,context)=>{if(new Set(action.failOn?.map(condition=>condition.id)).size!==(action.failOn?.length??0))context.addIssue({code:'custom',path:['failOn'],message:'Wait failure condition IDs must be unique'});});
const WebRootPath = z.array(z.discriminatedUnion('kind', [
  z.object({kind: z.literal('shadow'), selector: z.string().min(1).max(1000)}).strict(),
  z.object({kind: z.literal('frame'), selector: z.string().min(1).max(1000), expectedUrl: z.string().url()}).strict(),
])).max(8).optional();
const WebDocumentBinding={expectedDocumentId:z.string().min(1).optional(),expectedContextId:z.string().min(1).optional()};
export const PlannedWebViewAction = z.discriminatedUnion('type', [
  z.object({type: z.literal('list')}).strict(),
  z.object({type: z.literal('inspect'), ...WebDocumentBinding,timeoutMs:z.number().int().min(0).max(30000).optional(),selector:WebViewSelector.optional(), targetUrl: z.string().url(), expectedUrl: z.string().url(), rootPath: WebRootPath}).strict(),
  z.object({type: z.literal('click'), ...WebDocumentBinding,timeoutMs:z.number().int().min(0).max(30000).optional(),targetUrl: z.string().url(), rootPath: WebRootPath, selector: WebViewSelector, expectedUrl: z.string().url()}).strict(),
  z.object({type: z.literal('fill'), ...WebDocumentBinding,timeoutMs:z.number().int().min(0).max(30000).optional(),targetUrl: z.string().url(), rootPath: WebRootPath, selector: WebViewSelector, expectedUrl: z.string().url(), text: z.string().max(4000)}).strict(),
]);
export type PlannedWebViewAction=z.infer<typeof PlannedWebViewAction>;
export const VisualActionSchema=z.object({type:z.literal('tap_visual'),observationId:Identifier,imageHash:z.string().regex(/^[a-f0-9]{64}$/),x:z.number().min(0).max(1),y:z.number().min(0).max(1)}).strict();
export const ImageAnchorActionSchema=z.object({type:z.literal('tap_image'),reference:z.string().min(1),imageHash:z.string().regex(/^[a-f0-9]{64}$/),x:z.number().min(0).max(1),y:z.number().min(0).max(1),region:ImageRegionSchema.optional(),searchRadiusPx:z.number().int().min(0).max(256).default(0)}).strict().superRefine((action,context)=>{if(action.region&&(action.searchRadiusPx!==0||action.x<action.region.x||action.y<action.region.y||action.x>action.region.x+action.region.width||action.y>action.region.y+action.region.height))context.addIssue({code:'custom',message:'Region-bound image targets cannot translate or tap outside their verified region'});});
const ScrollToActionSchema=z.object({type:z.literal('scroll_to'),...StepTarget,timeoutMs:z.number().int().min(0).max(120000).default(10000),container:LocatorSchema.optional(),direction:ScrollDirectionSchema.default('up'),maxSwipes:z.number().int().min(1).max(40).default(10)}).strict();
const ScrollActionSchema=z.object({type:z.literal('scroll'),...StepTarget,direction:ScrollDirectionSchema,distance:z.number().min(.01).max(.8).optional(),durationMs:z.number().int().min(100).max(3000).default(350)}).strict();
const PinchActionSchema=z.object({type:z.literal('pinch'),...StepTarget,scale:z.number().min(.25).max(4).refine(value=>value!==1),durationMs:z.number().int().min(100).max(2000).default(500)}).strict();
const DragActionSchema=z.object({type:z.literal('drag'),...StepTarget,target:LocatorSchema,durationMs:z.number().int().min(100).max(3000).default(700)}).strict();
const PressActionSchema=z.object({type:z.literal('press'),key:KeySchema}).strict();
const CheckedActionSchema=z.object({type:z.literal('set_checked'),...StepTarget,checked:z.boolean()}).strict();
export const StepActionSchema = z.discriminatedUnion('type', [
  VisualActionSchema,ImageAnchorActionSchema,
  z.object({type: z.literal('observe'), screenshot: z.boolean().default(true), tree: z.boolean().default(true),request:ObservationRequestSchema.optional()}).strict().refine(value => value.request ? Boolean(value.request.tree)||value.request.image!=='none' : value.screenshot || value.tree, 'Observe must capture screenshot or tree'),
  z.object({type: z.literal('tap'), ...StepTarget,visualFallback:VisualFallbackSchema.optional(),ocrFallback:ScreenTextFallbackSchema.optional()}).strict(),
  z.object({type: z.literal('fill'), ...StepTarget,visualFallback:VisualFallbackSchema.optional(),ocrFallback:ScreenTextFallbackSchema.optional(), timeoutMs:z.number().int().min(0).max(600000).default(300000),text: z.string().max(10000)}).strict(),
  z.object({type: z.literal('long_press'), ...StepTarget, durationMs: z.number().int().min(300).max(3000).default(1500)}).strict(),
  z.object({type: z.literal('double_tap'), ...StepTarget}).strict(),
  WaitForActionSchema,
  ScrollToActionSchema,ScrollActionSchema,
  PinchActionSchema,DragActionSchema,PressActionSchema,CheckedActionSchema,
  z.object({type: z.literal('agent'), goal: z.string().trim().min(1).max(4000), constraints: z.array(z.string().min(1)).max(40).default([]), maxDecisions: z.number().int().min(1).max(40).default(12), strategy:z.enum(['direct','planned']).default('direct'), allowUnchangedRepeat:z.boolean().default(false), maxModelCalls:z.number().int().min(1).max(80).default(24), cache: z.enum(['strict', 'fallback', 'semantic', 'off']).default('fallback')}).strict(),
  z.object({type: z.literal('fill_secret'), ...StepTarget, secretName: Identifier}).strict(),
  z.object({type: z.literal('open_url'), url: z.string().url().max(4096),androidActivity:AndroidActivitySchema.optional()}).strict(),
  z.object({type: z.literal('swipe'), fromX: z.number().min(0).max(1), fromY: z.number().min(0).max(1), toX: z.number().min(0).max(1), toY: z.number().min(0).max(1), durationMs: z.number().int().min(100).max(3000)}).strict(),
  z.object({type: z.literal('wait'), milliseconds: z.number().int().min(0).max(10000)}).strict(),
  z.object({type: z.literal('background'), milliseconds: z.number().int().min(0).max(30000)}).strict(),
  z.object({type: z.literal('back')}).strict(),
  z.object({type: z.literal('webview'), action: PlannedWebViewAction}).strict(),
]);
export type StepAction = z.infer<typeof StepActionSchema>;

export const ExplorationActionSchema = z.discriminatedUnion('type', [
  VisualActionSchema,
  z.object({type:z.literal('double_tap'),...StepTarget}).strict(),
  z.object({type:z.literal('long_press'),...StepTarget,durationMs:z.number().int().min(300).max(3000).default(1500)}).strict(),
  z.object({type:z.literal('wait'),milliseconds:z.number().int().min(0).max(10000)}).strict(),
  ScrollToActionSchema,ScrollActionSchema,
  PinchActionSchema,DragActionSchema,PressActionSchema,CheckedActionSchema,
  z.object({type: z.literal('tap'), ...StepTarget}).strict(),
  z.object({type: z.literal('fill'), ...StepTarget, text: z.string().max(4000)}).strict(),
  WaitForActionSchema,
  z.object({type: z.literal('swipe'), fromX: z.number().min(0).max(1), fromY: z.number().min(0).max(1), toX: z.number().min(0).max(1), toY: z.number().min(0).max(1), durationMs: z.number().int().min(100).max(3000)}).strict(),
  z.object({type: z.literal('background'),milliseconds:z.number().int().min(0).max(30000)}).strict(),
  z.object({type: z.literal('back')}).strict(),
  z.object({type: z.literal('open_url'), url: z.string().url().max(4096),androidActivity:AndroidActivitySchema.optional()}).strict(),
]);
export type ExplorationAction = z.infer<typeof ExplorationActionSchema>;
const VisualFocusSchema=z.object({status:z.literal('focus'),observationId:Identifier,imageHash:z.string().regex(/^[a-f0-9]{64}$/),region:z.object({x:z.number().min(0).max(1),y:z.number().min(0).max(1),width:z.number().min(.05).max(1),height:z.number().min(.05).max(1)}).strict(),reason:z.string().min(1).max(1000)}).strict().superRefine((value,context)=>{if(value.region.x+value.region.width>1||value.region.y+value.region.height>1)context.addIssue({code:'custom',path:['region'],message:'Visual focus region must stay inside the current image'});if(value.region.width*value.region.height>.64)context.addIssue({code:'custom',path:['region'],message:'Visual focus must reduce the presented image area'});});
export const ExplorationDecisionSchema = z.discriminatedUnion('status', [
  z.object({status:z.literal('replan'),reason:z.string().min(1).max(2000)}).strict(),
  z.object({status:z.literal('tool'),name:z.string().regex(/^[A-Za-z][A-Za-z0-9_.-]{0,79}$/),input:JsonValue,rationale:z.string().min(1).max(2000)}).strict(),
  z.object({status:z.literal('observe'),screenshot:z.boolean().default(true),reason:z.string().min(1).max(1000)}).strict(),
  VisualFocusSchema,
  z.object({status: z.literal('action'), action: ExplorationActionSchema, rationale: z.string().min(1).max(1000)}).strict(),
  z.object({status: z.literal('done'), summary: z.string().min(1).max(2000)}).strict(),
  z.object({status: z.literal('blocked'), reason: z.string().min(1).max(2000)}).strict(),
]);
export type ExplorationDecision = z.infer<typeof ExplorationDecisionSchema>;

export const TestStepSchema = z.object({
  id: Identifier,
  title: z.string().min(1),
  action: StepActionSchema,
}).strict();
export type TestStep = z.infer<typeof TestStepSchema>;

export const CaseSchema = z.object({
  id: Identifier,
  title: z.string().min(1),
  goal: z.string().min(1),
  mode: z.enum(['plan','code']).default('plan'),
  codeHash: z.string().regex(/^[a-f0-9]{64}$/).optional(),
  execution: z.object({timeoutMs:z.number().int().min(1000).max(3600000).optional(),retries:z.number().int().min(0).max(5).optional(),serialGroup:Identifier.optional(),parallel:z.boolean().optional()}).strict().optional(),
  platform: Platform.optional(),
  profileData: JsonValue.optional(),
  tags: z.array(Identifier).max(40).default([]),
  dependsOn: z.array(Identifier).max(40).default([]),
  source: z.object({file: z.string().min(1), line: z.number().int().positive(), column: z.number().int().positive()}).strict().optional(),
  preconditions: z.array(z.string().min(1)).default([]),
  constraints: z.array(z.string().min(1)).default([]),
  steps: z.array(TestStepSchema).max(200),
  checks: z.array(CheckSchema).max(200),
  sourceIds: z.array(z.string()).default([]),
  unresolved: z.array(z.string()).default([]),
}).strict().superRefine((testCase, context) => {
  if(testCase.mode!=='code'&&testCase.execution)context.addIssue({code:'custom',path:['execution'],message:'Execution overrides belong to authored code tests'});
  if(testCase.mode==='plan'&&(!testCase.steps.length||!testCase.checks.length))context.addIssue({code:'custom',message:'A frozen plan case requires steps and checks'});
  if(testCase.mode==='code'&&(!testCase.source||testCase.steps.length||testCase.checks.length))context.addIssue({code:'custom',message:'A code case requires a source and records actions and checks during execution'});
  const stepIds = new Set<string>();
  if (new Set(testCase.tags).size !== testCase.tags.length) context.addIssue({code: 'custom', path: ['tags'], message: 'Duplicate tag'});
  if (new Set(testCase.dependsOn).size !== testCase.dependsOn.length || testCase.dependsOn.includes(testCase.id)) context.addIssue({code: 'custom', path: ['dependsOn'], message: 'Invalid case dependency'});
  for (const [index, step] of testCase.steps.entries()) {
    if (stepIds.has(step.id)) context.addIssue({code: 'custom', path: ['steps', index, 'id'], message: 'Duplicate step ID'});
    stepIds.add(step.id);
  }
  const checkIds = new Set<string>();
  for (const [index, check] of testCase.checks.entries()) {
    if (checkIds.has(check.id)) context.addIssue({code: 'custom', path: ['checks', index, 'id'], message: 'Duplicate check ID'});
    checkIds.add(check.id);
    if (check.afterStepId && !stepIds.has(check.afterStepId)) context.addIssue({code: 'custom', path: ['checks', index, 'afterStepId'], message: 'Unknown checkpoint step'});
    if (check.window?.afterCheckId) {
      const anchor = testCase.checks.findIndex(candidate => candidate.id === check.window!.afterCheckId);
      if (anchor < 0 || anchor >= index) context.addIssue({code: 'custom', path: ['checks', index, 'window', 'afterCheckId'], message: 'Window anchor must be an earlier check'});
    }
  }
});
export type TestCase = z.infer<typeof CaseSchema>;

export const AcceptancePurposeSchema=z.enum(['unspecified','capture','probe','business']);
export const BusinessRequirementSchema=z.object({id:Identifier,description:z.string().min(1),caseId:Identifier,checkIds:z.array(Identifier).min(1)}).strict();
export const TestDefinitionSchema=z.object({hash:z.string().regex(/^[a-f0-9]{64}$/),purpose:AcceptancePurposeSchema,requirements:z.array(BusinessRequirementSchema)}).strict();

export const TestRequestInputSchema = z.object({
  purpose:AcceptancePurposeSchema.default('unspecified'),
  requirements:z.array(BusinessRequirementSchema).default([]),
  projectId: Identifier,
  title: z.string().trim().min(1).max(200),
  goal: z.string().trim().min(1),
  constraints: z.array(z.string().min(1)).default([]),
  sourceIds: z.array(z.string()).default([]),
  cases: z.array(CaseSchema).min(1).optional(),
}).strict().superRefine((request, context) => {
  if (new Set(request.sourceIds).size !== request.sourceIds.length) context.addIssue({code: 'custom', path: ['sourceIds'], message: 'Duplicate source ID'});
});
export const TestRequestSchema = TestRequestInputSchema.safeExtend({
  id: Identifier,
  createdAt: Timestamp,
}).strict();
export type TestRequest = z.infer<typeof TestRequestSchema>;

export const TestPlanSchema = z.object({
  definition:TestDefinitionSchema.optional(),
  projectSnapshot:RunProjectSnapshotSchema.optional(),
  id: Identifier,
  requestId: Identifier,
  projectId: Identifier,
  project: z.object({appId: z.string().regex(/^[A-Za-z0-9_.-]+$/), platform: Platform, profileId: Identifier.optional()}).strict(),
  title: z.string().min(1),
  cases: z.array(CaseSchema).min(1),
  sourceHash: z.string(),
  createdAt: Timestamp,
}).strict().superRefine((plan, context) => {
  if(plan.definition){
    const requirements=plan.definition.requirements;
    if((plan.definition.purpose==='business')!==Boolean(requirements.length))context.addIssue({code:'custom',path:['definition','requirements'],message:'Business acceptance requires explicit coverage; capture/probe plans cannot declare business acceptance'});
    if(new Set(requirements.map(r=>r.id)).size!==requirements.length)context.addIssue({code:'custom',path:['definition','requirements'],message:'Duplicate business requirement'});
    for(const requirement of requirements){const testCase=plan.cases.find(c=>c.id===requirement.caseId);if(!testCase||new Set(requirement.checkIds).size!==requirement.checkIds.length||requirement.checkIds.some(id=>!testCase.checks.some(check=>check.id===id)))context.addIssue({code:'custom',path:['definition','requirements'],message:'Business coverage must bind exact checks of a declared case'});}
  }
  const ids = new Set<string>();
  for (const [index, testCase] of plan.cases.entries()) {
    if (ids.has(testCase.id)) context.addIssue({code: 'custom', path: ['cases', index, 'id'], message: 'Duplicate case ID'});
    ids.add(testCase.id);
  }
  for (const [index, testCase] of plan.cases.entries()) for (const dependency of testCase.dependsOn) if (!ids.has(dependency)) context.addIssue({code: 'custom', path: ['cases', index, 'dependsOn'], message: `Unknown dependency ${dependency}`});
  const visiting=new Set<string>(),visited=new Set<string>(),byId=new Map(plan.cases.map(testCase=>[testCase.id,testCase]));
  const visit=(id:string):boolean=>{if(visiting.has(id))return false;if(visited.has(id))return true;visiting.add(id);for(const dependency of byId.get(id)?.dependsOn??[])if(!visit(dependency))return false;visiting.delete(id);visited.add(id);return true;};
  for(const testCase of plan.cases)if(!visit(testCase.id)){context.addIssue({code:'custom',path:['cases'],message:'Case dependencies contain a cycle'});break;}
});
export type TestPlan = z.infer<typeof TestPlanSchema>;

export const MockAdmissionReferenceSchema=z.object({id:Identifier,hash:z.string().regex(/^[a-f0-9]{64}$/)}).strict();
export type MockAdmissionReference=z.infer<typeof MockAdmissionReferenceSchema>;

export const RunSpecSchema = z.object({
  mockAdmission:MockAdmissionReferenceSchema.optional(),
  runtimeBindingId:Identifier.optional(),
  runtimeBindingHash:z.string().regex(/^[a-f0-9]{64}$/).optional(),
  definitionHash:z.string().regex(/^[a-f0-9]{64}$/).optional(),
  id: Identifier,
  projectId: Identifier,
  planId: Identifier,
  caseIds: z.array(Identifier).min(1),
  deviceId: z.string().min(1),
  appId: z.string().regex(/^[A-Za-z0-9_.-]+$/),
  platform: Platform,
  scenarioId: Identifier.optional(),
  captureNetwork: z.boolean().default(false),
  restartApp: z.boolean().default(false),
  captureVideo: z.boolean().default(false),
  environment:EnvironmentSettingsSchema.optional(),
  diagnostics:z.object({performance:z.boolean().default(false),crashes:z.boolean().default(true)}).strict().optional(),
  suiteTimeoutMs:z.number().int().min(1000).max(86400000).optional(),
  allocationTimeoutMs:z.number().int().min(100).max(600000).default(30000),
  setupTimeoutMs:z.number().int().min(100).max(600000).default(120000),
  cleanupTimeoutMs:z.number().int().min(100).max(600000).default(30000),
  caseTimeoutMs:z.number().int().min(1000).max(3600000).default(600000),
  agentCache:z.enum(['strict','fallback','semantic','off']).optional(),
  projectSnapshot:RunProjectSnapshotSchema.optional(),
  caseMaxActions:z.number().int().min(1).max(200).default(40),
  createdAt: Timestamp,
}).strict();
export type RunSpec = z.infer<typeof RunSpecSchema>;

export const ExplorationInputSchema = z.object({
  projectId: Identifier,
  deviceId: z.string().min(1),
  goal: z.string().trim().min(1).max(4000),
  constraints: z.array(z.string().min(1)).max(40).default([]),
  maxDecisions: z.number().int().min(1).max(40).default(12),
  maxActions: z.number().int().min(1).max(100).default(20),
  timeoutMs: z.number().int().min(10000).max(600000).default(120000),
  allocationTimeoutMs:z.number().int().min(100).max(600000).default(30000),
  setupTimeoutMs:z.number().int().min(100).max(600000).default(120000),
  cleanupTimeoutMs:z.number().int().min(100).max(600000).default(30000),
  restartApp: z.boolean().default(false),
}).strict();
export type ExplorationInput = z.input<typeof ExplorationInputSchema>;
export const ExplorationStepSchema = z.object({
  id: Identifier,
  action: ExplorationActionSchema,
  rationale: z.string().min(1),
  beforeObservationId: Identifier,
  afterObservationId: Identifier,
  startedAt: Timestamp,
  endedAt: Timestamp,
}).strict();
export type ExplorationStep = z.infer<typeof ExplorationStepSchema>;
export const ExplorationGraphNodeSchema = z.object({
  id: Identifier,
  fingerprint: z.string().regex(/^[a-f0-9]{64}$/),
  observationId: Identifier,
  appId: z.string().regex(/^[A-Za-z0-9_.-]+$/),
  treeComplete: z.boolean(),
  screenshotAvailable: z.boolean(),
  visitCount: z.number().int().positive(),
}).strict();
export type ExplorationGraphNode = z.infer<typeof ExplorationGraphNodeSchema>;
export const ExplorationGraphEdgeSchema = z.object({
  id: Identifier,
  fromNodeId: Identifier,
  toNodeId: Identifier,
  stepId: Identifier,
  action: ExplorationActionSchema,
  rationale: z.string().min(1),
  durationMs: z.number().int().nonnegative(),
  outcome: z.literal('completed'),
}).strict();
export type ExplorationGraphEdge = z.infer<typeof ExplorationGraphEdgeSchema>;
export const ExplorationGraphFailureSchema = z.object({
  kind: z.enum(['blocked', 'unknown', 'deadline', 'error']),
  reason: z.string().min(1).max(4000),
  observationId: Identifier.optional(),
  decisionIndex: z.number().int().nonnegative().optional(),
}).strict();
export type ExplorationGraphFailure = z.infer<typeof ExplorationGraphFailureSchema>;
export const ExplorationGraphSchema = z.object({
  nodes: z.array(ExplorationGraphNodeSchema).max(500),
  edges: z.array(ExplorationGraphEdgeSchema).max(500),
  failures: z.array(ExplorationGraphFailureSchema).max(128),
  coverage: z.object({
    uniqueStates: z.number().int().nonnegative(),
    transitions: z.number().int().nonnegative(),
    observations: z.number().int().nonnegative(),
    revisitedStates: z.number().int().nonnegative(),
    selfLoops: z.number().int().nonnegative(),
    maxDepth: z.number().int().nonnegative(),
    blocked: z.number().int().nonnegative(),
    unknown: z.number().int().nonnegative(),
  }).strict(),
}).strict();
export type ExplorationGraph = z.infer<typeof ExplorationGraphSchema>;
export const ExplorationTraceSchema = z.object({
  projectSnapshot:RunProjectSnapshotSchema.optional(),
  id: Identifier,
  projectId: Identifier,
  project: z.object({appId: z.string().regex(/^[A-Za-z0-9_.-]+$/), platform: Platform, profileId: Identifier.optional()}).strict(),
  device: DeviceSchema,
  goal: z.string().min(1),
  constraints: z.array(z.string()),
  status: z.enum(['completed', 'blocked', 'unknown']),
  steps: z.array(ExplorationStepSchema),
  observationIds: z.array(Identifier),
  screenshots:z.record(z.string(),z.object({path:z.string(),sha256:z.string()}).strict()).default({}),
  graph: ExplorationGraphSchema.optional(),
  summary: z.string().optional(),
  reason: z.string().optional(),
  startedAt: Timestamp,
  endedAt: Timestamp,
  cleanup: z.object({status: z.enum(['complete', 'failed']), reason: z.string().optional()}).strict(),
}).strict();
export type ExplorationTrace = z.infer<typeof ExplorationTraceSchema>;
export const FreezeExplorationInputSchema = z.object({
  explorationId: Identifier,
  title: z.string().trim().min(1).max(200),
  checks: z.array(CheckSchema).min(1).max(200),
  sourceIds: z.array(z.string()).default([]),
}).strict().superRefine((input, context) => {
  if (new Set(input.sourceIds).size !== input.sourceIds.length) context.addIssue({code: 'custom', path: ['sourceIds'], message: 'Duplicate source ID'});
});
export type FreezeExplorationInput = z.input<typeof FreezeExplorationInputSchema>;

export const InterceptionFailureSchema = z.object({
  captureGeneration:z.number().int().nonnegative().optional(),
  scopeGeneration:z.number().int().nonnegative().optional(),
  id: z.string().regex(/^[a-f0-9]{24}$/),
  scenarioId: z.string(),
  attribution: z.literal('failure_time_only').optional(),
  host: z.string().max(260),
  kind: z.literal('tls_handshake'),
  reason: z.enum(['certificate_rejected', 'handshake_failed', 'diagnostic_limit']),
  firstAt: Timestamp,
  lastAt: Timestamp,
  count: z.number().int().positive(),
  clientAddress:z.union([z.ipv4(),z.ipv6()]).optional(),
}).strict();
export type InterceptionFailure = z.infer<typeof InterceptionFailureSchema>;

export interface NetworkObservation {
  ruleEndpoints?:Record<string,{host:string;path:string;method:string;enabled:boolean}>;
  captureGeneration?:number;
  scopeGeneration?:number;
  flows: NetworkFlow[];
  scenarioId?:string;
  inflight: number;
  droppedFlows: number;
  observedRequestsComplete?: boolean;
  archiveError?: string;
  interceptionFailures?: InterceptionFailure[];
  droppedInterceptionFailures?: number;
  clientAddress?:string;
  unattributedFlows?:number;
}
export interface NetworkFlow {
  configurationRevision?:number;
  captureGeneration?:number;
  scopeGeneration?:number;
  id: string;
  scenarioId: string;
  ruleId?: string;
  method: string;
  url: string;
  startedAt: string;
  endedAt?: string;
  status: number;
  grpcStatus?: string;
  requestJson?: unknown;
  requestComplete?: boolean;
  requestError?: string;
  responseJson?: unknown;
  error?: string;
  truncated?: boolean;
  complete: boolean;
  streamState?: string;
  droppedFrames?: number;
  webSocketFrames?: {sequence: number; direction: string; at: string; opcode: number; final: boolean; compressed: boolean; length: number; text?: string; payload?: string; truncated: boolean; warning?: string}[];
  schemaHash?: string;
  upstreamSha256?: string;
  upstreamJson?: unknown;
  appliedPatches?: Patch[];
  patchSkipped?: string;
  decodeError?: string;
  contentType?: string;
  protocol?: string;
  requestHeaders?: Record<string, string[]>;
  responseHeaders?: Record<string, string[]>;
  clientAddress?:string;
}

export const VerdictSchema = z.enum(['passed', 'failed', 'blocked', 'inconclusive']);
export type Verdict = z.infer<typeof VerdictSchema>;
export const CheckResultSchema = z.object({
  checkId: Identifier,
  verdict: VerdictSchema,
  description: z.string().min(1),
  expected: z.unknown().optional(),
  actual: z.unknown().optional(),
  evidenceIds: z.array(z.string()),
  reason: z.string().min(1),
  reviewRequired: z.boolean().optional(),
  observedAt: Timestamp.optional(),
}).strict();
export type CheckResult = z.infer<typeof CheckResultSchema>;
export const CaseResultSchema = z.object({
  caseId: Identifier,
  scenarioId: Identifier.nullable(),
  status: z.enum(['completed', 'blocked', 'cancelled']),
  verdict: VerdictSchema,
  checks: z.array(CheckResultSchema),
  error: z.string().optional(),
  outcome: z.literal('action_unknown').optional(),
  codeCleanup:z.enum(['complete','failed','unknown']).optional(),
}).strict();
export type CaseResult = z.infer<typeof CaseResultSchema>;
export interface RunEvent {id: string; at: string; type: string; data: unknown}

export const EvidenceBundleSchema = z.object({
  id: Identifier,
  attemptId: Identifier,
  observationIds: z.array(Identifier),
  screenshots:z.record(z.string(),z.object({path:z.string(),sha256:z.string()}).strict()).default({}),
  actionEventIds: z.array(Identifier),
  networkFlowIds: z.array(z.string()),
  artifacts: z.array(z.string()),
  completeness: z.object({
    device: z.boolean(),
    screenshots: z.boolean(),
    network: z.enum(['complete', 'partial', 'not_requested', 'unsupported']),
    video: z.enum(['complete', 'partial', 'not_requested', 'unsupported']),
  }).strict(),
  warnings: z.array(z.string()),
  createdAt: Timestamp,
}).strict();
export type EvidenceBundle = z.infer<typeof EvidenceBundleSchema>;

export const RunAttemptSchema = z.object({
  mockAdmission:MockAdmissionReferenceSchema.optional(),
  id: Identifier,
  specId: Identifier,
  projectId: Identifier,
  planId: Identifier,
  device: DeviceSchema,
  status: z.enum(['running', 'completed', 'blocked', 'cancelled']),
  verdict: VerdictSchema,
  results: z.array(CaseResultSchema),
  evidenceBundleId: Identifier.optional(),
  startedAt: Timestamp,
  endedAt: Timestamp.optional(),
  error: z.string().optional(),
  cleanup: z.object({status: z.enum(['complete', 'failed']), reason: z.string().optional(), updatedAt: Timestamp}).strict().optional(),
}).strict();
export type RunAttempt = z.infer<typeof RunAttemptSchema>;

export const TestReportSchema = z.object({
  executionReceiptId:Identifier.optional(),
  acceptance:z.object({purpose:AcceptancePurposeSchema,status:z.enum(['not_declared','not_business','complete','partial','failed','blocked']),requirements:z.array(z.object({id:Identifier,caseId:Identifier,checkIds:z.array(Identifier),status:z.enum(['proved','failed','blocked','inconclusive','uncovered']),evidenceIds:z.array(z.string())}).strict())}).strict().optional(),
  id: Identifier,
  attemptId: Identifier,
  projectId: Identifier,
  planId: Identifier,
  verdict: VerdictSchema,
  caseResults: z.array(CaseResultSchema),
  evidenceBundleId: Identifier,
  summary: z.object({total: z.number().int().nonnegative(), passed: z.number().int().nonnegative(), failed: z.number().int().nonnegative(), blocked: z.number().int().nonnegative(), inconclusive: z.number().int().nonnegative()}).strict(),
  baselineReportId: Identifier.optional(),
  regressions: z.array(z.object({caseId: Identifier, previous: VerdictSchema, current: VerdictSchema}).strict()).default([]),
  createdAt: Timestamp,
}).strict();
export type TestReport = z.infer<typeof TestReportSchema>;

export type RunRecord = RunAttempt;

export function aggregate(results: Pick<CheckResult, 'verdict'>[]): Verdict {
  if (results.some(result => result.verdict === 'failed')) return 'failed';
  if (!results.length || results.some(result => result.verdict === 'inconclusive')) return 'inconclusive';
  if (results.some(result => result.verdict === 'blocked')) return 'blocked';
  return 'passed';
}
