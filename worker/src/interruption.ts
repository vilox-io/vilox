import {AsyncLocalStorage} from "node:async_hooks";
import {randomUUID} from "node:crypto";
import {performance} from "node:perf_hooks";
import type {TestContext} from "./context.js";
import type {NativeOperationOutcome,Observation,UINode} from "./generated/protocol.js";
import {op,OpError,ownOperation} from "./operation.js";
import {runtime} from "./runtime.js";
import {appIdFor} from "./app-id.js";
import {immutableSelector,resolveNodes,type Selector,type SelectorCapture} from "./selector.js";

type AppInterruptionSource = { kind: "app"; app: string };
export type InterruptionSource = AppInterruptionSource | { kind: "system"; description: string };
export type InterruptionPolicy =
  | { kind: "wait-until-hidden" }
  | { kind: "tap-once"; target: Selector }
  | { kind: "observe-only" }
  | { kind: "manual"; instructions: string };
type AppInterruptionRequest = { id: string } & (
  | { source: AppInterruptionSource; blocker: Selector; blocking: true; policy: Extract<InterruptionPolicy,{kind:"wait-until-hidden"|"tap-once"}>; timeoutMs?: number }
  | { source: AppInterruptionSource; blocker: Selector; blocking: false; policy: Extract<InterruptionPolicy,{kind:"observe-only"}> }
);
export type InterruptionRequest = AppInterruptionRequest |
  { id: string; source: Extract<InterruptionSource,{kind:"system"}>; blocking: true; policy: Extract<InterruptionPolicy,{kind:"manual"}> };
function appInterruption(request: InterruptionRequest): request is AppInterruptionRequest {
  return request.source.kind === "app";
}
export interface InterruptionCapture {
  observationId: string;
  captureSeq: string;
  appContext: string;
  visibleMatches: number;
  screenshotRef?: string;
  treeRef?: string;
  evidenceRefs: string[];
}
export interface InterruptionResult {
  interruptionId: string;
  declarationId: string;
  source: InterruptionSource;
  blocking: boolean;
  policy: InterruptionPolicy["kind"];
  status: "processing" | "absent" | "not_blocking" | "handled" | "requires_manual" | "unhandled";
  before?: InterruptionCapture;
  after?: InterruptionCapture;
  action?: NativeOperationOutcome;
  evidenceRefs: string[];
  manualInstructions?: string;
}

type DialogSource = "system" | "app";
interface DialogPlan {
  source: DialogSource;
  platform: string;
  package: string;
  button: string;
  selector?: Selector;
  point?: {x:number;y:number;observationId:string};
  ruleIndex?: number;
}
interface DialogOutcome {
  status: "absent" | "handled" | "failed";
  before: InterruptionCapture;
  after?: InterruptionCapture;
  plan?: DialogPlan;
  action?: NativeOperationOutcome | Record<string,unknown>;
  error?: string;
  systemPresent: boolean;
}
interface NodeEntry {
  node: UINode;
  ancestors: UINode[];
}

const dialogRecoveryScope = new AsyncLocalStorage<boolean>();
const RECOVERABLE_OPERATIONS = new Set([
  "tap","type","swipe","longPress","doubleTap","drag","pinch","key",
  "wait","resolve","native.read","native.action","native.scroll","native.collect","observe",
]);
const SYSTEM_PACKAGES: Record<string,readonly string[]> = {
  android: ["com.android.permissioncontroller","com.google.android.permissioncontroller","com.android.packageinstaller","android"],
  ios: ["com.apple.springboard"],
  harmony: ["com.ohos.permissionmanager","com.huawei.hmos.permissionmanager"],
};
const SYSTEM_BUTTONS = ["允许","仅在使用中允许","Allow","While using","OK","好","确定"];
const ANR_BUTTONS = ["等待","Wait"];
const APP_DISMISS_BUTTONS = [
  "同意","同意并继续","我知道了","知道了","以后再说","暂不更新","稍后","跳过","关闭","取消","不再提醒",
  "Not now","Later","Skip","Close","OK",
];
const DANGEROUS_BUTTONS = [
  "拒绝","不允许","删除","卸载","付款","支付","购买","Deny","Don't Allow","Delete","Uninstall",
  "Pay","Buy","Purchase","Remove",
];

const object = (value: unknown): value is Record<string,unknown> =>
  value !== null && typeof value === "object" && !Array.isArray(value);
const normalize = (value: string): string => value.normalize("NFKC").trim().replace(/\s+/g," ").toLowerCase();

function workspacePolicy(): Record<string,unknown> {
  const snapshot = runtime().projectConfig?.workspaceSnapshot;
  return object(snapshot) && object(snapshot.policy) ? snapshot.policy : {};
}

export function systemDialogsPolicy(): "accept" | "manual" {
  return workspacePolicy().systemDialogs === "manual" ? "manual" : "accept";
}

function autoDismissRules(): unknown[] {
  const value = workspacePolicy().autoDismiss;
  return Array.isArray(value) ? value : [];
}

function systemPackages(platform: string): readonly string[] {
  return SYSTEM_PACKAGES[platform] ?? [];
}

function isSystemPackage(platform: string, appContext: string): boolean {
  return systemPackages(platform).includes(appContext);
}

function isSystemObservation(observation: Observation): boolean {
  const platform = runtime().platform;
  return typeof platform === "string" && isSystemPackage(platform, observation.appContext);
}

function isVisible(node: UINode): boolean {
  return node.visible !== false;
}

function nodeText(node: UINode): string {
  return (typeof node.text === "string" ? node.text.trim() : "") ||
    (typeof node.label === "string" ? node.label.trim() : "") ||
    (typeof node.hint === "string" ? node.hint.trim() : "");
}

function nodeEntries(observation: Observation): NodeEntry[] {
  if (!Array.isArray(observation.tree) ||
      observation.treeStructure !== "hierarchical" && observation.treeStructure !== "flat")
    return [];
  const output: NodeEntry[] = [];
  const visit = (nodes: UINode[], ancestors: UINode[], depth: number): void => {
    if (depth > 64 || output.length > 10000 || !Array.isArray(nodes)) throw new Error("DIALOG_TREE_INVALID");
    for (const node of nodes) {
      if (!object(node) || typeof node.nodeId !== "string" || !node.nodeId || output.length >= 10000)
        throw new Error("DIALOG_TREE_INVALID");
      output.push({node,ancestors});
      if (observation.treeStructure === "hierarchical" && node.children !== undefined) {
        if (!Array.isArray(node.children)) throw new Error("DIALOG_TREE_INVALID");
        visit(node.children,[...ancestors,node],depth+1);
      }
    }
  };
  try {
    visit(observation.tree,[],0);
    return output;
  } catch {
    return [];
  }
}

interface Bounds { x1:number; y1:number; x2:number; y2:number }
function bounds(node: UINode): Bounds | undefined {
  const value = node.bounds;
  if (!Array.isArray(value) || value.length !== 4 || value.some(item => typeof item !== "number" || !Number.isFinite(item)) ||
      value[2] <= value[0] || value[3] <= value[1]) return undefined;
  return {x1:value[0],y1:value[1],x2:value[2],y2:value[3]};
}

function contains(outer: Bounds, inner: Bounds): boolean {
  return inner.x1 >= outer.x1-2 && inner.y1 >= outer.y1-2 && inner.x2 <= outer.x2+2 && inner.y2 <= outer.y2+2;
}

function viewport(observation: Observation): {width:number;height:number} | undefined {
  const value = observation.viewport?.logicalSize;
  if (!Array.isArray(value) || value.length !== 2 || value.some(item => typeof item !== "number" || !Number.isFinite(item) || item <= 0))
    return undefined;
  return {width:value[0],height:value[1]};
}

function withinEntry(entry: NodeEntry, ancestor: NodeEntry): boolean {
  if (entry.node === ancestor.node || entry.ancestors.includes(ancestor.node)) return true;
  const inner = bounds(entry.node), outer = bounds(ancestor.node);
  return !!inner && !!outer && contains(outer,inner);
}

function clickTarget(entry: NodeEntry, modal: NodeEntry): NodeEntry | undefined {
  if (entry.node.clickable === true) return entry;
  for (let index = entry.ancestors.length - 1; index >= 0; index--) {
    const ancestor = entry.ancestors[index];
    if (ancestor === modal.node) break;
    if (ancestor.clickable === true && isVisible(ancestor)) return {node:ancestor,ancestors:entry.ancestors.slice(0,index)};
  }
  return undefined;
}

function dangerous(text: string): boolean {
  const value = normalize(text);
  return DANGEROUS_BUTTONS.some(item => normalize(item) === value) ||
    /\b(delete|uninstall|pay|buy|purchase|remove)\b/.test(value) ||
    /\bcancel\s+subscription\b/.test(value) ||
    ["拒绝","不允许","删除","卸载","付款","支付","购买","取消订阅"].some(item => value.includes(item));
}

function systemButtonRank(text: string, anr: boolean): number {
  const value = normalize(text);
  if (dangerous(value)) return -1;
  if (anr) return ANR_BUTTONS.some(item => normalize(item) === value) ? 0 : -1;
  const exact = SYSTEM_BUTTONS.findIndex(item => normalize(item) === value);
  if (exact >= 0) return exact;
  if (value.includes("while using")) return 3;
  if (value.includes("使用") && value.includes("允许")) return 1;
  return -1;
}

function appButtonRank(text: string): number {
  const value = normalize(text);
  if (dangerous(value)) return -1;
  return APP_DISMISS_BUTTONS.findIndex(item => normalize(item) === value);
}

function textSelector(node: UINode, text: string): Selector {
  return typeof node.text === "string" && node.text.trim() === text ? {text} : {label:text};
}

function systemButtonSelector(platform: string, pkg: string, entry: NodeEntry, text: string, alertClass?: string): Selector {
  let ancestor: Selector = {kind:"and",locators:[{package:pkg},{visible:true}]};
  if (platform === "ios" && alertClass) {
    ancestor = {kind:"and",locators:[{package:pkg},{class:alertClass},{visible:true}]};
  }
  const label = textSelector(entry.node,text);
  const direct: Selector = {kind:"and",locators:[{package:pkg},label,{visible:true}]};
  const nested: Selector = {kind:"descendant",ancestor,locator:{kind:"and",locators:[label,{visible:true}]}};
  return {kind:"or",locators:[direct,nested]};
}

export function detectSystemDialog(platform: string, observation: Observation): DialogPlan | null {
  const pkg = observation.appContext;
  if (!isSystemPackage(platform,pkg)) return null;
  const entries = nodeEntries(observation);
  if (entries.length === 0) return null;
  const anr = platform === "android" && pkg === "android";
  let alertClass: string | undefined;
  let alertNodes: NodeEntry[] = [];
  if (platform === "ios") {
    alertNodes = entries.filter(entry => entry.node.package === pkg &&
      /alert/i.test(`${entry.node.class ?? ""} ${entry.node.role ?? ""}`));
    alertClass = alertNodes.find(entry => typeof entry.node.class === "string" && entry.node.class.trim())?.node.class;
  }
  const scoped = entries.filter(entry => entry.node.package === pkg || entry.ancestors.some(node => node.package === pkg));
  const candidates = (scoped.length > 0 ? scoped : entries).filter(entry => {
    if (!isVisible(entry.node) || entry.node.clickable === false) return false;
    if (platform !== "ios") return true;
    return alertNodes.length === 0 || alertNodes.some(alert => withinEntry(entry,alert));
  });
  let selected: NodeEntry | undefined;
  let selectedRank = Number.MAX_SAFE_INTEGER;
  let selectedText = "";
  for (const entry of candidates) {
    const text = nodeText(entry.node);
    if (!text) continue;
    const rank = systemButtonRank(text,anr);
    if (rank >= 0 && rank < selectedRank) {
      selected = entry;
      selectedRank = rank;
      selectedText = text;
    }
  }
  if (!selected) return null;
  return {
    source:"system", platform, package:pkg, button:selectedText,
    selector:immutableSelector(systemButtonSelector(platform,pkg,selected,selectedText,platform === "ios" ? alertClass : undefined)),
  };
}

function modalNode(entry: NodeEntry, observation: Observation): boolean {
  if (!isVisible(entry.node)) return false;
  const kind = normalize(`${entry.node.class ?? ""} ${entry.node.role ?? ""}`);
  if (/(dialog|alert|popup|modal|sheet|overlay|popover)/.test(kind)) return true;
  const box = bounds(entry.node), screen = viewport(observation);
  if (!box || !screen || box.x2-box.x1 < screen.width*0.9 || box.y2-box.y1 < screen.height*0.9) return false;
  if (/(float|window)/.test(kind)) return true;
  return entry.ancestors.length === 1 && entry.node.clickable !== true && !nodeText(entry.node) &&
    entry.node.children?.length === 1;
}

function closeIcon(entry: NodeEntry, modal: NodeEntry): boolean {
  if (nodeText(entry.node) || entry.node.clickable !== true || !isVisible(entry.node)) return false;
  const inner = bounds(entry.node), outer = bounds(modal.node);
  if (!inner || !outer || !contains(outer,inner)) return false;
  const width = outer.x2-outer.x1, height = outer.y2-outer.y1;
  const x = (inner.x1+inner.x2)/2, y = (inner.y1+inner.y2)/2;
  return x >= outer.x1+width*0.7 && y <= outer.y1+height*0.3 &&
    inner.x2-inner.x1 <= width*0.3 && inner.y2-inner.y1 <= height*0.3;
}

export function detectGenericAppDialog(platform: string, observation: Observation): DialogPlan | null {
  if (isSystemPackage(platform,observation.appContext)) return null;
  const entries = nodeEntries(observation);
  if (entries.length === 0) return null;
  let best: {rank:number;plan:DialogPlan} | undefined;
  for (const modal of entries.filter(entry => modalNode(entry,observation))) {
    for (const entry of entries) {
      if (entry.node === modal.node || !withinEntry(entry,modal) || !isVisible(entry.node)) continue;
      const text = nodeText(entry.node);
      if (!text) continue;
      const rank = appButtonRank(text);
      if (rank < 0 || best && best.rank <= rank) continue;
      const target = clickTarget(entry,modal);
      const box = target && bounds(target.node);
      if (!box) continue;
      best = {
        rank,
        plan: {
          source:"app", platform, package:observation.appContext, button:text,
          point:{x:(box.x1+box.x2)/2,y:(box.y1+box.y2)/2,observationId:observation.obsId},
        },
      };
    }
    if (best) continue;
    for (const entry of entries) {
      if (!closeIcon(entry,modal)) continue;
      const box = bounds(entry.node);
      if (!box) continue;
      best = {
        rank:Number.MAX_SAFE_INTEGER,
        plan: {
          source:"app", platform, package:observation.appContext, button:"close",
          point:{x:(box.x1+box.x2)/2,y:(box.y1+box.y2)/2,observationId:observation.obsId},
        },
      };
      break;
    }
  }
  return best?.plan ?? null;
}

async function detectCustomRule(context: TestContext, platform: string, observation: Observation): Promise<DialogPlan | null> {
  const rules = autoDismissRules();
  if (rules.length === 0) return null;
  for (const [index,raw] of rules.entries()) {
    if (!object(raw) || !object(raw.selector) || raw.tap === undefined) continue;
    if (raw.app !== undefined && (typeof raw.app !== "string" || raw.app !== observation.appContext)) continue;
    const tapSource = raw.tap;
    let tapSelector: Selector;
    if (typeof tapSource === "string") {
      tapSelector = {kind:"or",locators:[{text:tapSource},{label:tapSource}]};
    } else if (object(tapSource)) {
      tapSelector = tapSource as Selector;
    } else {
      continue;
    }
    try {
      const [selectors,targets] = await resolveNodes(
        context.ui.resolve,
        observation as Observation & SelectorCapture,
        [raw.selector as Selector,tapSelector],
        context.signal,
      );
      if (selectors.length === 0 || targets.length !== 1) continue;
      const target = targets[0] as unknown as UINode;
      if (dangerous(nodeText(target))) continue;
      const targetBounds = bounds(target);
      const inside = selectors.some(node => {
        const box = bounds(node as unknown as UINode);
        return node.nodeId === target.nodeId || !!box && !!targetBounds && contains(box,targetBounds);
      });
      if (!inside) continue;
      return {
        source:"app", platform, package:observation.appContext,
        button:nodeText(target) || "custom",
        selector:immutableSelector(tapSelector), ruleIndex:index,
      };
    } catch {
      continue;
    }
  }
  return null;
}

function capture(observation: Observation, visibleMatches = 1): InterruptionCapture {
  const evidenceRefs = [observation.treeRef,observation.screenshotRef]
    .filter((ref): ref is string => typeof ref === "string" && ref.length > 0);
  return {
    observationId:observation.obsId,
    captureSeq:observation.captureSeq,
    appContext:observation.appContext,
    visibleMatches,
    ...(observation.screenshotRef ? {screenshotRef:observation.screenshotRef} : {}),
    ...(observation.treeRef ? {treeRef:observation.treeRef} : {}),
    evidenceRefs,
  };
}

async function observeDialog(context: TestContext): Promise<Observation> {
  const value = await context.ui.observe({projection:"combined",signal:context.signal}) as Observation;
  if (!object(value) || typeof value.obsId !== "string" || !value.obsId ||
      typeof value.captureSeq !== "string" || !value.captureSeq ||
      typeof value.appContext !== "string" || !value.appContext ||
      !Array.isArray(value.tree))
    throw new OpError("OBSERVATION_INVALID",value);
  return value;
}

async function clickPlan(context: TestContext, plan: DialogPlan): Promise<NativeOperationOutcome | Record<string,unknown>> {
  if (plan.point) {
    return await context.ui.tapPoint(plan.point) as unknown as Record<string,unknown>;
  }
  if (!plan.selector) throw new OpError("AUTO_DISMISS_TARGET_REQUIRED",plan);
  const app = plan.package && plan.package !== "unknown" ? {app:plan.package} : {};
  return await context.ui.locator(plan.selector).click({...app,timeoutMs:context.timeouts.remainingMs()}) as NativeOperationOutcome;
}

async function dismissObservation(
  context: TestContext,
  observation: Observation,
  options: {systemOnly?: boolean},
): Promise<DialogOutcome> {
  const platform = runtime().platform as string;
  const before = capture(observation);
  const systemPresent = isSystemPackage(platform,observation.appContext);
  let plan: DialogPlan | null = null;
  if (systemPresent) {
    if (systemDialogsPolicy() === "accept") plan = detectSystemDialog(platform,observation);
  } else if (!options.systemOnly) {
    plan = await detectCustomRule(context,platform,observation) ?? detectGenericAppDialog(platform,observation);
  }
  if (!plan) return {status:"absent",before,systemPresent};
  try {
    const action = await clickPlan(context,plan);
    let after: InterruptionCapture | undefined;
    try {
      after = capture(await observeDialog(context));
    } catch {
      after = undefined;
    }
    return {status:"handled",before,after,plan,action,systemPresent};
  } catch (error) {
    return {
      status:"failed",before,plan,systemPresent,
      error:error instanceof Error ? error.message.slice(0,500) : "AUTO_DISMISS_FAILED",
    };
  }
}

function errorCode(error: unknown): string {
  return error instanceof OpError ? error.code : error instanceof Error ? error.name : "UNKNOWN";
}

function missingTarget(error: unknown): boolean {
  if (!(error instanceof OpError)) return false;
  if (["LOCATOR_UNAVAILABLE","OBSERVATION_WAIT_TIMEOUT","TARGET_NOT_FOUND","TARGET_NOT_VISIBLE","TARGET_COVERED"].includes(error.code)) return true;
  const details = error.details;
  if (!object(details)) return false;
  if (["LOCATOR_UNAVAILABLE","TARGET_NOT_FOUND","TARGET_NOT_VISIBLE","TARGET_COVERED"].includes(String(details.code))) return true;
  if (["LOCATOR_UNAVAILABLE","TARGET_NOT_FOUND","TARGET_NOT_VISIBLE","TARGET_COVERED"].includes(String(details.errorCode))) return true;
  return object(details.act) && ["TARGET_NOT_FOUND","TARGET_NOT_VISIBLE","TARGET_COVERED"].includes(String(details.act.failure));
}

function resolveMissing(result: unknown): boolean {
  if (!object(result) || !Array.isArray(result.results)) return false;
  return result.results.some(answer => object(answer) && answer.complete === true &&
    Array.isArray(answer.nodeIds) && answer.nodeIds.length === 0);
}

function readMissing(result: unknown): boolean {
  return object(result) &&
    (result.available === false && result.code === "LOCATOR_UNAVAILABLE" ||
      result.property === "count" && result.available === true && result.value === 0);
}

async function attachAutoDismiss(
  context: TestContext,
  outcome: DialogOutcome,
  trigger: {operation:string;error?:unknown},
): Promise<void> {
  const id = randomUUID();
  const body = {
    kind:"autoDismiss",
    id,
    status:outcome.status,
    source:outcome.plan?.source,
    platform:runtime().platform,
    package:outcome.plan?.package,
    button:outcome.plan?.button,
    ...(outcome.plan?.ruleIndex === undefined ? {} : {ruleIndex:outcome.plan.ruleIndex}),
    trigger:{operation:trigger.operation,...(trigger.error === undefined ? {} : {errorCode:errorCode(trigger.error)})},
    before:outcome.before,
    ...(outcome.after ? {after:outcome.after} : {}),
    ...(outcome.action ? {action:outcome.action} : {}),
    ...(outcome.error ? {error:outcome.error} : {}),
  };
  await context.testInfo.attach(`auto-dismiss-${id}`,{
    contentType:"application/json",
    body:JSON.stringify(body),
  });
}

async function tryAutoDismiss(
  context: TestContext,
  trigger: {operation:string;error?:unknown;observation?:Observation},
): Promise<boolean> {
  return dialogRecoveryScope.run(true,async () => {
    const observation = trigger.observation ?? await observeDialog(context);
    const outcome = await dismissObservation(context,observation,{});
    if (outcome.status === "absent") return false;
    await attachAutoDismiss(context,outcome,trigger);
    return outcome.status === "handled";
  });
}

/**
 * One operation-level hook. It only reacts to a missing target, a system
 * foreground observation, or an explicit observe result showing that system
 * package. A single attempt is made; after dispatch the original operation is
 * retried once, never the dismissal click.
 */
export async function autoDismissOperation(
  context: TestContext,
  operation: string,
  _params: object,
  send: () => Promise<unknown>,
): Promise<unknown> {
  if (dialogRecoveryScope.getStore() || runtime().mode !== "attempt" || !RECOVERABLE_OPERATIONS.has(operation))
    return send();
  let result: unknown;
  try {
    result = await send();
  } catch (error) {
    if (!missingTarget(error)) throw error;
    let handled = false;
    try { handled = await tryAutoDismiss(context,{operation,error}); }
    catch { handled = false; }
    if (!handled) throw error;
    return send();
  }
  if (operation === "resolve" && resolveMissing(result) ||
      operation === "native.read" && readMissing(result)) {
    let handled = false;
    try { handled = await tryAutoDismiss(context,{operation}); }
    catch { handled = false; }
    if (handled) return send();
    return result;
  }
  if (operation === "observe" && object(result) && isSystemObservation(result as unknown as Observation)) {
    let handled = false;
    try { handled = await tryAutoDismiss(context,{operation,observation:result as unknown as Observation}); }
    catch { handled = false; }
    if (handled) return send();
  }
  return result;
}

// This is an explicit authored operation, not a global input interceptor.
// Detection and disappearance use native facts; a failed read is never absence.
export function handleInterruption(context: TestContext, declaration: InterruptionRequest): Promise<InterruptionResult> {
  return dialogRecoveryScope.run(true,() => ownOperation(async () => {
    const request = structuredClone(declaration);
    if (!request || typeof request !== "object" || !request.source || !["app","system"].includes(request.source.kind) ||
        !request.policy || typeof request.blocking !== "boolean")
      throw new OpError("INTERRUPTION_DECLARATION_INVALID",{});
    if (typeof request.id !== "string" || !request.id.trim()) throw new OpError("INTERRUPTION_ID_REQUIRED",{});
    const result: InterruptionResult = {
      interruptionId: randomUUID(), declarationId: request.id, source: request.source,
      blocking: request.blocking, policy: request.policy.kind, status: "processing", evidenceRefs: [],
    };
    const attach = async (phase: string) => {
      await context.testInfo.attach(`interruption-${request.id}-${result.interruptionId}-${phase}`,{
        contentType:"application/json", body:JSON.stringify({phase,declaration:request,result}),
      });
    };
    if (!appInterruption(request)) {
      if (request.policy.kind !== "manual" || typeof request.policy.instructions !== "string" || !request.policy.instructions.trim() ||
          typeof request.source.description !== "string" || !request.source.description.trim())
        throw new OpError("INTERRUPTION_MANUAL_INSTRUCTIONS_REQUIRED",{});
      if (systemDialogsPolicy() === "manual") {
        // Preserve the declaration as a request for human intervention only
        // when the workspace explicitly opts out of automatic handling.
        result.status = "requires_manual";
        result.manualInstructions = request.policy.instructions;
        await attach("requires-manual");
        throw new OpError("INTERRUPTION_REQUIRES_MANUAL",result,request.policy.instructions);
      }
      await attach("declared");
      const observation = await observeDialog(context);
      result.before = capture(observation);
      await attach("detected");
      const outcome = await dismissObservation(context,observation,{systemOnly:true});
      if (outcome.status !== "absent") await attachAutoDismiss(context,outcome,{operation:"handleInterruption"});
      result.evidenceRefs = [...new Set([...result.evidenceRefs,...outcome.before.evidenceRefs])];
      if (outcome.after) {
        result.after = outcome.after;
        result.evidenceRefs = [...new Set([...result.evidenceRefs,...outcome.after.evidenceRefs])];
      }
      result.action = outcome.action as NativeOperationOutcome | undefined;
      if (outcome.action && object(outcome.action) && Array.isArray(outcome.action.evidenceRefs)) {
        result.evidenceRefs = [...new Set([...result.evidenceRefs,...outcome.action.evidenceRefs.filter((ref):ref is string => typeof ref === "string")])];
      }
      if (outcome.status === "absent") {
        result.status = outcome.systemPresent ? "unhandled" : "absent";
        await attach(outcome.systemPresent ? "unhandled" : "completed");
        if (outcome.systemPresent) throw new OpError("INTERRUPTION_SYSTEM_DIALOG_UNHANDLED",result);
        return result;
      }
      if (outcome.status === "failed") {
        result.status = "unhandled";
        await attach("failed");
        throw new OpError("INTERRUPTION_DISMISS_FAILED",result,outcome.error);
      }
      result.status = "handled";
      await attach("completed");
      return result;
    }
    const app = request.source.app;
    const r = runtime();
    const snapshot = r.projectConfig?.workspaceSnapshot as {apps?:Record<string,string>;allowedApps?:Record<string,string[]>} | undefined;
    if (r.mode !== "attempt" || typeof app !== "string" || !app)
      throw new OpError("INTERRUPTION_APP_NOT_AUTHORIZED",{app});
    if (app !== appIdFor(snapshot?.apps, r.platform, r.runtimeKind) && !snapshot?.allowedApps?.[r.platform]?.includes(app))
      throw new OpError("INTERRUPTION_APP_NOT_AUTHORIZED",{app});
    if (!(request.blocking ? ["wait-until-hidden","tap-once"] : ["observe-only"]).includes(request.policy.kind))
      throw new OpError("INTERRUPTION_POLICY_INVALID",{});
    const timeoutMs = "timeoutMs" in request ? request.timeoutMs ?? context.timeouts.remainingMs() : context.timeouts.remainingMs();
    if (!Number.isSafeInteger(timeoutMs) || timeoutMs < 1) throw new OpError("INTERRUPTION_TIMEOUT_INVALID",{});
    const deadline = performance.now() + timeoutMs;
    const remaining = () => {
      const value = Math.floor(deadline-performance.now());
      if (value < 1) throw new OpError("INTERRUPTION_TIMEOUT",result);
      return value;
    };
    // The package constraint prevents an exposed system node from becoming
    // the declared App's blocker or dismissal target.
    const scoped = (selector: Selector): Selector => immutableSelector({kind:"and",locators:[selector,{package:app}]});
    const blocker = scoped({kind:"and",locators:[request.blocker,{visible:true}]});
    const captureApp = async (observation: Observation): Promise<InterruptionCapture> => {
      if (observation.appContext !== app)
        throw new OpError("INTERRUPTION_APP_CHANGED",{expectedApp:app,observedApp:observation.appContext,observationId:observation.obsId});
      const [nodes] = await resolveNodes(context.ui.resolve,observation as Observation & SelectorCapture,[blocker],context.signal);
      const captured = capture(observation,nodes.length);
      result.evidenceRefs = [...new Set([...result.evidenceRefs,...captured.evidenceRefs])];
      return captured;
    };
    await attach("declared");
    result.before = await captureApp(await context.ui.observe({projection:"tree",signal:context.signal}) as Observation);
    await attach("detected");
    if (result.before.visibleMatches > 1) throw new OpError("LOCATOR_AMBIGUOUS",result);
    if (result.before.visibleMatches === 0) {
      result.status = "absent";
    } else if (!request.blocking) {
      result.status = "not_blocking";
    } else {
      if (request.policy.kind === "tap-once") {
        // Locator/action owns fresh target resolution and the single input
        // settlement. Unknown or failed input propagates; it is never replayed.
        result.action = await context.ui.locator(scoped(request.policy.target)).click({app,timeoutMs:remaining()}) as NativeOperationOutcome;
        result.evidenceRefs = [...new Set([...result.evidenceRefs,...result.action.evidenceRefs])];
        await attach("acted-once");
      }
      const observation = await op<Observation>("wait",{selector:blocker,condition:"visible",expected:false,timeoutMs:remaining()});
      result.after = await captureApp(observation);
      if (result.after.visibleMatches !== 0) throw new OpError("INTERRUPTION_STILL_VISIBLE",result);
      result.status = "handled";
    }
    await attach("completed");
    return result;
  }));
}
