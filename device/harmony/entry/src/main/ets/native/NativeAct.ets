import util from '@ohos.util';
import systemDateTime from '@ohos.systemDateTime';
import { NativeActRequest, NativeActResult, NativeActTarget, NativeActTargetInfo, NativeActCandidate,
  NativeActDiffEntry, NativeActTargetIdentity, NativeExecutionReply, Selector, SelectorDescendant, SelectorIdentity,
  UINode } from '../protocol/Generated';
import { ExecutionSession, ExecutionTask } from './ExecutionSession';
import { LayoutIdentity, LayoutSnapshot, OcclusionAnalysis, OcclusionCapture, analyzeOcclusion, sameLayoutIdentity } from './NativeLayout';
import { resolveNativeSelector, NativeSelectorUnavailable } from './NativeSelector';
import { NativeAPIFailure } from './NativeReadError';
import { EditorLayoutFailure } from './EditorLayout';
import { LayoutReadPurpose, LayoutBasis } from './UiTestBackend';

export interface ActFrame {
  sequence: string; app: string; sessionId: string; rotation: number; width: number; height: number;
  tree: Array<UINode>; nodes: Array<UINode>; identities: Array<LayoutIdentity>; png: ArrayBuffer;
  layoutPurpose: LayoutReadPurpose; layoutBasis: LayoutBasis; editorLayout?: LayoutSnapshot; selectorTree: Array<UINode>; screenFrame?: ActFrame;
  occlusion: OcclusionCapture;
}
export interface ActPort {
  diagnostic(message: string): void;
  changeToken(current: () => void): Promise<string | undefined>;
  waitForChange(token: string | undefined, current: () => void, task: ExecutionTask): Promise<void>;
  readActFrame(app: string, current: () => void, task: ExecutionTask, purpose: LayoutReadPurpose, pixels?: boolean, sampleIndex?: number): Promise<ActFrame>;
  performAct(operation: string, params: Record<string, Object>, frame: ActFrame, task: ExecutionTask,
    admit: Array<UINode>, targetIdentity?: NativeActTargetIdentity): Promise<NativeExecutionReply>;
}
export class ActFailure extends Error {
  readonly code: string;
  constructor(code: string) { super(code); this.code = code; }
}
export class NativeTargetChanged extends Error {}
interface ResolvedTarget { node?: UINode; bounds: Array<number>; info: NativeActTargetInfo; }
interface ActionableTarget extends ResolvedTarget { point: Array<number>; }
interface LocalSelector { nodeId: string; }
interface ScrollFrameDiagnostic {
  event: string; phase: string; actionId: string; sessionId: string; sequence: string; captureSeq: string;
  timeMs: number; viewport: Array<number>; decision: string; regionMatchCount?: number; untilMatchCount?: number;
  nativeVisible?: boolean; ancestorClip?: Array<number>; effectiveRect?: Array<number>; clipEvaluated: boolean;
  keyboardKnown: boolean; inputCount: number; inputCountBasis: string; inputInFlight: boolean;
  regionIdentity?: string; regionBounds?: Array<number>; regionScrollable?: boolean; regionClip?: Array<number>; geometryInputCount?: number;
  plannedFrom?: Array<number>; plannedTo?: Array<number>; previousCaptureSeq?: string; completedInputDelta?: number;
  sameRegion?: boolean; localGeometryChanged?: boolean; movedNodeCount?: number; stationaryNodeCount?: number;
  appearedNodeCount?: number; disappearedNodeCount?: number;
  observedFactCount?: number; newObservedFactCount?: number; noNewFactRounds?: number;
  completedScrollRounds?: number; comparableProgressScope?: boolean;
  effect?: string; failure?: string;
}
interface ScrollObservation {
  scope: string; captureSeq: string; completedRounds: number; facts: Set<string>;
}
interface ScrollGeometry {
  captureSeq: string; inputCount: number; regionIdentity: string; rectangles: Map<string, Array<number>>;
}
function localSelector(node: UINode): LocalSelector { return { nodeId: node.nodeId }; }
const nativeTargetIdentityFields: Array<string> = ['id', 'class', 'enabled', 'editable'];
export function validateNativeTargetIdentity(node: UINode, identity: NativeActTargetIdentity): void {
  const unavailable: Array<string> = node.unavailableFields === undefined ? [] : node.unavailableFields;
  for (const field of nativeTargetIdentityFields) {
    if (unavailable.includes(field)) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
  }
  if (typeof node.id !== 'string' || typeof node.class !== 'string' ||
      typeof node.enabled !== 'boolean' || typeof node.editable !== 'boolean' ||
      typeof identity.id !== 'string' || typeof identity.class !== 'string' ||
      typeof identity.enabled !== 'boolean' || typeof identity.editable !== 'boolean') {
    throw new ActFailure('TARGET_FACT_UNAVAILABLE');
  }
  if (node.id !== identity.id || node.class !== identity.class ||
      node.enabled !== identity.enabled || node.editable !== identity.editable) {
    throw new ActFailure('NATIVE_ACT_TARGET_MISMATCH');
  }
}
export function actNow(): number { return systemDateTime.getUptime(systemDateTime.TimeType.STARTUP, false); }
// A pointer click commits the moment it lands: there is no in-flight cancel
// boundary inside the SDK call. Admitting a target whose screen position is
// still changing therefore clicks the position the target occupied when the
// snapshot was taken, not the one it occupies when the DOWN event is
// delivered. The quiet interval below is the same policy Android's readiness
// admission applies: the target must keep one identity across two adjacent
// samples and that pairing must persist at least this long before the input
// is dispatched. 100ms is short enough not to slow an already-steady screen
// and long enough to absorb the frame pacing of a target that is still
// moving under the user's finger.
const targetStabilityWindowMs = 100;
// Only reached spans appear in these maps. Durations include failed spans;
// entering a span is not evidence that an SDK call or input completed.
export class ActStageTimer {
  readonly stageMs: Record<string, number> = {};
  readonly stageSpans: Record<string, number> = {};
  private stage?: string;
  private started: number = 0;
  current(): string | undefined { return this.stage; }
  start(stage: string): void {
    this.stop(); this.stage = stage; this.started = actNow();
    const count = this.stageSpans[stage]; this.stageSpans[stage] = count === undefined ? 1 : count + 1;
  }
  stop(): void {
    if (this.stage === undefined) { return; }
    const elapsed = Math.max(0, actNow() - this.started);
    const prior = this.stageMs[this.stage]; this.stageMs[this.stage] = prior === undefined ? elapsed : prior + elapsed;
    this.stage = undefined;
  }
}
function reference(identity: LayoutIdentity): string { return identity.windowId + ':' + identity.hashcode + ':' + identity.accessibilityId; }
function candidate(frame: ActFrame, node: UINode): NativeActCandidate {
  return { bounds: node.bounds, id: node.id, text: node.text, label: node.label, class: node.class,
    nodeRef: reference(frame.identities[frame.nodes.indexOf(node)]) };
}
function uniqueTarget(frame: ActFrame, matches: Array<UINode>, result: NativeActResult): ResolvedTarget {
  if (matches.length === 0) {
    result.target = { bounds: [0, 0, 0, 0], matchCount: 0 };
    throw new ActFailure('TARGET_NOT_FOUND');
  }
  if (matches.length > 1) {
    result.target = { bounds: [0, 0, 0, 0], matchCount: matches.length };
    result.candidates = matches.slice(0, 16).map((node: UINode): NativeActCandidate => candidate(frame, node));
    throw new ActFailure('AMBIGUOUS');
  }
  const node = matches[0];
  const info: NativeActTargetInfo = { bounds: node.bounds, matchCount: 1,
    nodeRef: reference(frame.identities[frame.nodes.indexOf(node)]) };
  result.target = info;
  return { node: node, bounds: node.bounds, info: info };
}
function nodePath(frame: ActFrame, node: UINode): Array<UINode> {
  let path: Array<UINode> = [];
  const visit = (children: Array<UINode>, parents: Array<UINode>): boolean => {
    for (const child of children) {
      const current = parents.concat([child]);
      if (child === node) { path = current; return true; }
      if (visit(child.children || [], current)) { return true; }
    }
    return false;
  };
  visit(frame.tree, []);
  return path;
}
function clipped(frame: ActFrame, node: UINode, requireEnabled: boolean = true,
  diagnostic?: (box: Array<number>) => void): Array<number> {
  let box = [0, 0, frame.width, frame.height];
  for (const parent of nodePath(frame, node)) {
    if (requireEnabled && !parent.enabled) { throw new ActFailure('TARGET_NOT_ENABLED'); }
    box = [Math.max(box[0], parent.bounds[0]), Math.max(box[1], parent.bounds[1]),
      Math.min(box[2], parent.bounds[2]), Math.min(box[3], parent.bounds[3])];
  }
  if (diagnostic !== undefined) { diagnostic(box); }
  if (box[2] <= box[0] || box[3] <= box[1]) { throw new ActFailure('TARGET_NOT_VISIBLE'); }
  return box;
}
// A nested text area can consume the entire gesture, including at its own
// scroll boundary. Start on the parent side of the gesture, outside editors.
function verticalScrollStart(region: UINode, x: number, start: number, low: number, high: number): number {
  const editors: Array<Array<number>> = [];
  const visit = (child: UINode): void => {
    const rect = child.bounds;
    if (child.visible && child.editable && rect[0] <= x && x < rect[2] && rect[1] < high && rect[3] > low) {
      editors.push(rect);
    }
    child.children?.forEach(visit);
  };
  region.children?.forEach(visit);
  if (!editors.some((rect: Array<number>) => rect[1] <= start && start < rect[3])) { return start; }
  editors.sort((a: Array<number>, b: Array<number>) => a[1] - b[1]);
  let cursor = low;
  let widest = 0;
  let origin = start;
  const consider = (limit: number): void => {
    if (limit - cursor > widest) {
      widest = limit - cursor;
      origin = cursor + Math.floor(widest / 2);
    }
  };
  for (const rect of editors) {
    consider(rect[1]);
    cursor = Math.max(cursor, rect[3]);
  }
  consider(high);
  return origin;
}
function swipeParams(region: UINode, box: Array<number>, direction: string, durationMs?: number): Record<string, Object> {
  const x = Math.floor((box[0] + box[2]) / 2); const y = Math.floor((box[1] + box[3]) / 2);
  const left = Math.floor(box[0] + (box[2] - box[0]) / 5); const right = Math.floor(box[2] - (box[2] - box[0]) / 5);
  const top = Math.floor(box[1] + (box[3] - box[1]) / 5); const bottom = Math.floor(box[3] - (box[3] - box[1]) / 5);
  let from: Array<number>; let to: Array<number>;
  switch (direction) {
    case 'down': from = [x, verticalScrollStart(region, x, top, box[1], y)]; to = [x, bottom]; break;
    case 'left': from = [right, y]; to = [left, y]; break;
    case 'right': from = [left, y]; to = [right, y]; break;
    case 'up': from = [x, verticalScrollStart(region, x, bottom, y, box[3])]; to = [x, top]; break;
    default: throw new ActFailure('INVALID_REQUEST');
  }
  const result: Record<string, Object> = {}; result['from'] = from; result['to'] = to;
  if (durationMs !== undefined) { result['durationMs'] = durationMs; }
  return result;
}

// Compare only this container's SDK identities and visible rectangles. A change
// is a geometry fact, not proof that the requested scroll reached its target.
function scrollGeometry(frame: ActFrame, region: UINode, diagnostic: ScrollFrameDiagnostic,
  previous: ScrollGeometry | undefined): ScrollGeometry {
  const identities: Map<UINode, string> = new Map();
  frame.nodes.forEach((node: UINode, index: number): void => { identities.set(node, reference(frame.identities[index])); });
  const rectangles: Map<string, Array<number>> = new Map();
  const visit = (node: UINode): void => {
    rectangles.set(identities.get(node)!, node.bounds);
    (node.children || []).forEach(visit);
  };
  visit(region);
  const identity = identities.get(region)!;
  diagnostic.regionIdentity = identity;
  diagnostic.regionBounds = region.bounds;
  diagnostic.regionScrollable = region.scrollable;
  // Terminal input settlement can advance inputCount without another frame.
  diagnostic.geometryInputCount = diagnostic.inputCount;
  if (previous !== undefined) {
    diagnostic.previousCaptureSeq = previous.captureSeq;
    diagnostic.completedInputDelta = diagnostic.inputCount - previous.inputCount;
    diagnostic.sameRegion = previous.regionIdentity === identity;
    if (diagnostic.sameRegion) {
      let moved = 0; let stationary = 0; let appeared = 0; let disappeared = 0;
      rectangles.forEach((box: Array<number>, key: string): void => {
        const before = previous.rectangles.get(key);
        if (before === undefined) { appeared++; }
        else if (box.every((value: number, index: number): boolean => value === before[index])) { stationary++; }
        else { moved++; }
      });
      previous.rectangles.forEach((_box: Array<number>, key: string): void => { if (!rectangles.has(key)) { disappeared++; } });
      diagnostic.movedNodeCount = moved; diagnostic.stationaryNodeCount = stationary;
      diagnostic.appearedNodeCount = appeared; diagnostic.disappearedNodeCount = disappeared;
      diagnostic.localGeometryChanged = moved + appeared + disappeared > 0;
    }
  }
  return { captureSeq: frame.sequence, inputCount: diagnostic.inputCount, regionIdentity: identity, rectangles: rectangles };
}

// Capture-local IDs and child order are not progress facts. Retain only the
// selected region's visible, clipped native identities and public node facts.
function scrollObservation(frame: ActFrame, region: UINode, box: Array<number>, completedRounds: number): ScrollObservation {
  const identities: Map<UINode, LayoutIdentity> = new Map();
  frame.nodes.forEach((node: UINode, index: number): void => { identities.set(node, frame.identities[index]); });
  const identity = identities.get(region)!;
  const scope = JSON.stringify([frame.app, frame.sessionId, frame.rotation, frame.width, frame.height,
    frame.layoutBasis, identity.windowId, identity.hashcode, identity.accessibilityId, region.bounds, box]);
  const facts: Set<string> = new Set();
  const visit = (node: UINode, clip: Array<number>): void => {
    const visible = [Math.max(clip[0], node.bounds[0]), Math.max(clip[1], node.bounds[1]),
      Math.min(clip[2], node.bounds[2]), Math.min(clip[3], node.bounds[3])];
    if (node.visible !== true || visible[2] <= visible[0] || visible[3] <= visible[1]) { return; }
    const nodeIdentity = identities.get(node)!;
    facts.add(JSON.stringify([nodeIdentity.windowId, nodeIdentity.hashcode, nodeIdentity.accessibilityId, visible,
      node.id, node.class, node.package, node.text, node.label, node.placeholder, node.hint, node.role,
      node.enabled, node.visible, node.clickable, node.checked, node.focused, node.selected, node.editable,
      node.scrollable, node.inputProtection, node.unavailableFields]));
    (node.children || []).forEach((child: UINode): void => { visit(child, visible); });
  };
  visit(region, box);
  return { scope: scope, captureSeq: frame.sequence, completedRounds: completedRounds, facts: facts };
}

// Local orchestration only. The port dispatches through NativeExecutor's
// existing SDK primitives and ExecutionSession.step; this owns no input lane.
export class NativeAct {
  private session: ExecutionSession;
  private port: ActPort;
  constructor(session: ExecutionSession, port: ActPort) {
    this.session = session; this.port = port;
  }
  private resolve(frame: ActFrame, target: NativeActTarget | undefined, result: NativeActResult,
    current: () => void, matched?: (count: number) => void): ResolvedTarget {
    if (target === undefined) { throw new ActFailure('TARGET_REQUIRED'); }
    if (target.point !== undefined) {
      const point = target.point.map((value: number): number => Math.floor(value));
      if (point[0] >= frame.width || point[1] >= frame.height) { throw new ActFailure('INVALID_REQUEST'); }
      const bounds = [Math.floor(point[0]), Math.floor(point[1]), Math.floor(point[0]) + 1, Math.floor(point[1]) + 1];
      return { bounds: bounds, info: { bounds: bounds, matchCount: 0, point: point } };
    }
    const selected = resolveNativeSelector(frame.selectorTree, target.selector!, current);
    const byId: Map<string, UINode> = new Map();
    frame.nodes.forEach((node: UINode): void => { byId.set(node.nodeId, node); });
    const matches = selected.map((node: UINode): UINode => byId.get(node.nodeId)!);
    if (matched !== undefined) { matched(matches.length); }
    return uniqueTarget(frame, matches, result);
  }
  private implicitScrollRegion(frame: ActFrame, until: Selector, matches: Array<UINode>, result: NativeActResult,
    current: () => void, matched: (count: number) => void): ResolvedTarget {
    const outermost = (containers: Array<UINode>): Array<UINode> => {
      const selected = new Set<UINode>(containers); const roots: Array<UINode> = [];
      const visit = (nodes: Array<UINode>, inside: boolean): void => {
        for (const node of nodes) {
          current(); const container = selected.has(node);
          if (container && !inside) { roots.push(node); }
          visit(node.children || [], inside || container);
        }
      };
      visit(frame.tree, false); return roots;
    };
    const region = (nodes: Array<UINode>): ResolvedTarget => {
      matched(nodes.length);
      return uniqueTarget(frame, nodes, result);
    };
    let anchor = matches.length === 1 ? matches[0] : undefined;
    const expression = until as SelectorDescendant;
    if (expression.kind === 'descendant') {
      // An explicit ancestor owns the scroll scope even after its target
      // materializes. Never switch to a nested region on a later frame.
      const scope: NativeActTarget = { selector: expression.ancestor };
      anchor = this.resolve(frame, scope, result, current).node!;
      if (anchor.scrollable === undefined || anchor.unavailableFields?.includes('scrollable')) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
      if (anchor.scrollable) { return region([anchor]); }
      const scrollable: SelectorIdentity = { scrollable: true };
      const containers = resolveNativeSelector(anchor.children || [], scrollable, current);
      if (containers.length > 0) { return region(outermost(containers)); }
    }
    if (anchor !== undefined) {
      // Only real parent edges establish containment. An unrelated editor can
      // also report scrollable=true; it cannot scroll this target into view.
      const path = nodePath(frame, anchor);
      for (let index = path.length - 2; index >= 0; index--) {
        current(); const parent = path[index];
        if (parent.scrollable === undefined || parent.unavailableFields?.includes('scrollable')) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
        if (parent.scrollable) { return region([parent]); }
      }
      throw new ActFailure('TARGET_FACT_UNAVAILABLE');
    }
    // An unmaterialized, unscoped target starts at one proven outer region.
    // Nested editors/containers cannot make that enclosing region ambiguous;
    // independent scroll roots still require an explicit container or scope.
    const scrollable: SelectorIdentity = { scrollable: true };
    return region(outermost(resolveNativeSelector(frame.tree, scrollable, current)));
  }
  private actionable(frame: ActFrame, target: ResolvedTarget, pointer: boolean = true): ActionableTarget {
    const node = target.node;
    if (node === undefined) { return { bounds: target.bounds, point: target.info.point!, info: target.info }; }
    if (!node.enabled) { throw new ActFailure('TARGET_NOT_ENABLED'); }
    if (pointer) {
      if (frame.layoutBasis !== LayoutBasis.Merged) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
      if (node.visible === undefined) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
      if (!node.visible) { throw new ActFailure('TARGET_NOT_VISIBLE'); }
    }
    // A focused editor/key target needs its exact live identity and focus,
    // not an exposed touch point. The keyboard may cover its entire rectangle.
    const box = pointer ? clipped(frame, node) : node.bounds;
    const point = [Math.floor((box[0] + box[2]) / 2), Math.floor((box[1] + box[3]) / 2)];
    // Component.click chooses its own freshly retrieved native hit point.
    // Expose a point only for coordinate primitives whose point we actually own.
    target.info.bounds = box;
    return { node: node, bounds: box, point: point, info: target.info };
  }
  private sameNode(frame: ActFrame, original: ActFrame, node: UINode): UINode | undefined {
    const identity = original.identities[original.nodes.indexOf(node)];
    const matches = frame.nodes.filter((_: UINode, index: number): boolean => sameLayoutIdentity(identity, frame.identities[index]));
    if (matches.length > 1) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
    return matches[0];
  }
  private async verify(request: NativeActRequest, task: ExecutionTask, original: ActFrame, target: UINode | undefined): Promise<void> {
    const verify = request.verify; const checked = request.action.kind === 'setChecked';
    if (!checked && (verify === undefined || verify.kind === 'none')) { return; }
    const current = (): void => this.session.check(task);
    const purpose = verify?.kind === 'valueEquals' ? LayoutReadPurpose.Editor : LayoutReadPurpose.Screen;
    for (;;) {
      current(); const token = await this.port.changeToken(current);
      // A system dialog can interrupt the frame after input has settled.
      // Read the next stable frame within the existing verification deadline.
      let frame: ActFrame;
      try {
        frame = await this.port.readActFrame(request.app, current, task, purpose); current();
      } catch (error) {
        if (!(error instanceof NativeTargetChanged)) { throw error as Error; }
        await this.port.waitForChange(token, current, task);
        continue;
      }
      const node = target === undefined ? undefined : this.sameNode(frame, original, target);
      let matched = true;
      if (checked) {
        if (node === undefined || node.checked === undefined || node.unavailableFields?.includes('checked')) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
        matched = node.checked === request.action.checked;
      }
      if (verify?.kind === 'valueEquals') {
        if (node === undefined || node.inputProtection === 'protected' ||
          node.unavailableFields?.includes('text')) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
        // UiTest can expose the current plaintext while its protection flag is
        // unknown. An exact in-memory comparison is positive evidence without
        // assuming that an arbitrary protected field contains plaintext.
        matched = matched && node.text === verify.value;
      } else if (verify?.kind === 'gone') {
        if (request.target?.selector === undefined) { throw new ActFailure('TARGET_REQUIRED'); }
        const matches = resolveNativeSelector(frame.tree, request.target.selector, current);
        if (matches.some((value: UINode): boolean => value.visible === undefined)) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
        // A remount with the same portable identity is still present. Native
        // identity disappearance alone must not satisfy a semantic gone check.
        matched = matched && matches.every((value: UINode): boolean => value.visible === false);
      } else if (verify?.kind === 'appears') {
        const nodes = resolveNativeSelector(frame.tree, verify.selector!, current);
        if (nodes.length > 1) { throw new ActFailure('AMBIGUOUS'); }
        if (nodes.length === 1 && (nodes[0].visible === undefined || nodes[0].unavailableFields?.includes('visible'))) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
        matched = matched && nodes.length === 1 && nodes[0].visible === true;
      }
      if (matched) { return; }
      await this.port.waitForChange(token, current, task);
    }
  }
  private async capture(request: NativeActRequest, task: ExecutionTask, original: ActFrame, result: NativeActResult): Promise<void> {
    try { await this.captureOwned(request, task, original, result); }
    catch (error) { if (error instanceof ActFailure) { throw error; } throw new ActFailure('CAPTURE_FAILED'); }
  }
  private async captureOwned(request: NativeActRequest, task: ExecutionTask, original: ActFrame, result: NativeActResult): Promise<void> {
    if (request.capture === undefined || request.capture === 'none') { return; }
    const current = (): void => this.session.check(task); current();
    // Await a stable after-frame under the same deadline. The before-frame
    // stays the baseline for a requested tree diff.
    const readFrame = async (pixels: boolean = false): Promise<ActFrame> => {
      for (;;) {
        current(); const token = await this.port.changeToken(current);
        try {
          const frame = await this.port.readActFrame(request.app, current, task, LayoutReadPurpose.Screen, pixels); current();
          return frame;
        } catch (error) {
          if (!(error instanceof NativeTargetChanged)) { throw error as Error; }
          await this.port.waitForChange(token, current, task);
        }
      }
    };
    if (request.capture === 'afterScreenshot') {
      const frame = await readFrame(true);
      result.after = { captureSeq: frame.sequence, appContext: frame.app,
        screenshot: new util.Base64Helper().encodeToStringSync(new Uint8Array(frame.png)) }; return;
    }
    const frame = await readFrame();
    const baseline = original.layoutBasis === LayoutBasis.Merged ? original : original.screenFrame;
    if (baseline === undefined) { throw new ActFailure('CAPTURE_FAILED'); }
    const before: Map<string, UINode> = new Map(); const after: Map<string, UINode> = new Map();
    baseline.nodes.forEach((node: UINode, index: number): void => { before.set(reference(baseline.identities[index]), node); });
    frame.nodes.forEach((node: UINode, index: number): void => { after.set(reference(frame.identities[index]), node); });
    const entries: Array<NativeActDiffEntry> = [];
    for (const ref of before.keys()) { if (!after.has(ref)) { entries.push({ change: 'removed', nodeRef: ref }); } }
    for (const ref of after.keys()) {
      const node = after.get(ref)!; const prior = before.get(ref);
      // Capture-local IDs and child serialization are not node facts.
      const facts = (value: UINode): string => JSON.stringify([value.id, value.class, value.text, value.label, value.hint,
        value.bounds, value.enabled, value.visible, value.checked, value.focused, value.selected, value.scrollable]);
      if (prior === undefined || facts(prior) !== facts(node)) {
        entries.push({ change: prior === undefined ? 'added' : 'changed', nodeRef: ref, id: node.id, class: node.class, text: node.text, bounds: node.bounds });
      }
    }
    result.after = { captureSeq: frame.sequence, appContext: frame.app,
      treeDiff: entries.slice(0, 500), treeDiffTruncated: entries.length > 500 };
  }
  async execute(request: NativeActRequest, task: ExecutionTask): Promise<NativeActResult> {
    const result: NativeActResult = { actionId: request.actionId, sessionId: request.sessionId, effect: 'not_applied',
      timing: { resolve: 0, wait: 0, act: 0, verify: 0 } };
    const current = (): void => this.session.check(task);
    let stage = 'resolve'; let started = actNow();
    const timing = request.action.kind === 'scrollUntil' ? new ActStageTimer() : undefined;
    const timingStarted = started;
    let samplesStarted = 0; let samplesCompleted = 0; let inputsStarted = 0; let inputsCompleted = 0;
    let firstCaptureSeq: string | undefined; let lastCaptureSeq: string | undefined;
    let lastWorkStage: string | undefined; let failedStage: string | undefined;
    timing?.start('setup');
    let lastScrollFrame: ScrollFrameDiagnostic | undefined;
    let previousScrollGeometry: ScrollGeometry | undefined;
    let previousScrollObservation: ScrollObservation | undefined;
    let noNewFactRounds = 0;
    const finishStage = (): void => {
      const elapsed = Math.max(0, Math.floor(actNow() - started));
      if (stage === 'resolve') { result.timing.resolve += elapsed; }
      else if (stage === 'wait') { result.timing.wait += elapsed; }
      else if (stage === 'act') { result.timing.act += elapsed; }
      else { result.timing.verify += elapsed; }
      started = actNow();
    };
    try {
      current(); if (request.app === '') { throw new ActFailure('INVALID_REQUEST'); }
      const action = request.action;
      if (action.kind === 'type' && action.mode === 'keys') { throw new ActFailure('TEXT_ACTION_UNSUPPORTED'); }
      if (action.kind === 'longPress' && action.durationMs !== undefined && action.durationMs < 1500) { throw new ActFailure('INVALID_REQUEST'); }
      if (request.targetIdentity !== undefined && request.target === undefined) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
      let swipes = 0; let initialFrame: ActFrame | undefined;
      // Pointer stability admission state. Tracks the most recent pointer
      // target that was resolved+actionable on a sample, keyed by the native
      // identity+bounds pair. The first sample that produces a new pair
      // becomes the baseline; subsequent samples that reproduce the same
      // pair extend the quiet interval. Any change — identity, bounds,
      // resolved node, target loss — resets the baseline. Dispatch is
      // admitted only after the pair has persisted unchanged for at least
      // targetStabilityWindowMs, so a target still gliding across the screen
      // never receives a click meant for its rest position.
      interface StabilityBaseline {
        identityKey: string;
        boundsKey: string;
        sinceMs: number;
      }
      let stabilityBaseline: StabilityBaseline | undefined;
      const resetStability = (): void => { stabilityBaseline = undefined; };
      const stabilityApplies = (): boolean =>
        (action.kind === 'tap' || action.kind === 'doubleTap' || action.kind === 'longPress' ||
          action.kind === 'pinch' || action.kind === 'setChecked' || action.kind === 'swipe' ||
          action.kind === 'drag') && request.target?.selector !== undefined;
      for (;;) {
        timing?.start('eventToken');
        current(); const token = await this.port.changeToken(current); let frame: ActFrame;
        const purpose = action.kind === 'type' || action.kind === 'key' && request.target !== undefined ? LayoutReadPurpose.Editor : LayoutReadPurpose.Screen;
        timing?.start(samplesStarted === 0 ? 'initialSample' : 'subsequentSample'); samplesStarted++;
        try { frame = await this.port.readActFrame(request.app, current, task, purpose, false, samplesStarted); }
        catch (error) {
          if (error instanceof NativeTargetChanged) {
            previousScrollObservation = undefined; noNewFactRounds = 0;
            resetStability();
            finishStage(); stage = 'wait'; timing?.start('conditionWait');
            await this.port.waitForChange(token, current, task); continue;
          }
          throw error as Error;
        }
        samplesCompleted++; lastCaptureSeq = frame.sequence;
        if (firstCaptureSeq === undefined) { firstCaptureSeq = frame.sequence; }
        timing?.start('sampleSettlement');
        current();
        timing?.start('predicate');
        if (initialFrame === undefined) { initialFrame = frame; }
        let target: ActionableTarget | undefined; let destination: ActionableTarget | undefined;
        try {
          let resolvedScroll: ResolvedTarget | undefined;
          if (action.kind === 'scrollUntil') {
            const summary: ScrollFrameDiagnostic = { event: 'scroll_until_frame', phase: 'predicate',
              actionId: request.actionId, sessionId: request.sessionId, sequence: request.sequence,
              captureSeq: frame.sequence, timeMs: actNow(), viewport: [frame.width, frame.height], decision: 'error',
              clipEvaluated: false, keyboardKnown: false, inputCount: task.completedEffects,
              inputCountBasis: 'completed_sdk_steps', inputInFlight: task.inFlight };
            lastScrollFrame = summary;
            try {
              if (request.target !== undefined) {
                resolvedScroll = this.resolve(frame, request.target, result, current,
                  (count: number): void => { summary.regionMatchCount = count; });
                if (resolvedScroll.node === undefined) { throw new ActFailure('TARGET_REQUIRED'); }
              }
              let until: Selector = action.until!;
              if (request.target?.selector !== undefined) {
                const scopedUntil: SelectorDescendant = { kind: 'descendant', ancestor: request.target.selector, locator: action.until! };
                until = scopedUntil;
              }
              const matches = resolveNativeSelector(frame.tree, until, current);
              summary.untilMatchCount = matches.length;
              if (matches.length > 1) {
                result.candidates = matches.slice(0, 16).map((node: UINode): NativeActCandidate => candidate(frame, node));
                throw new ActFailure('AMBIGUOUS');
              }
              if (matches.length === 1) {
                if (matches[0].visible === undefined || matches[0].unavailableFields?.includes('visible')) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
                summary.nativeVisible = matches[0].visible;
                let box: Array<number> | undefined;
                if (matches[0].visible) {
                  summary.clipEvaluated = true;
                  try { box = clipped(frame, matches[0], false, (value: Array<number>): void => { summary.ancestorClip = value; }); }
                  catch (error) { if (!(error instanceof ActFailure)) { throw error as Error; } }
                }
                if (box !== undefined) {
                  summary.effectiveRect = box; summary.decision = 'satisfied';
                  result.target = { bounds: box, matchCount: 1, nodeRef: reference(frame.identities[frame.nodes.indexOf(matches[0])]) };
                  finishStage(); stage = 'verify';
                  if (request.verify !== undefined && request.verify.kind !== 'none') { timing?.start('verify'); }
                  else { timing?.stop(); }
                  await this.verify(request, task, frame, matches[0]);
                  if (request.capture !== undefined && request.capture !== 'none') { timing?.start('capture'); }
                  else { timing?.stop(); }
                  await this.capture(request, task, initialFrame, result); return result;
                }
              }
              summary.decision = 'continue';
              if (action.maxSwipes !== undefined && swipes >= action.maxSwipes) { throw new ActFailure('SCROLL_EXHAUSTED'); }
              if (resolvedScroll === undefined) {
                resolvedScroll = this.implicitScrollRegion(frame, action.until!, matches, result, current,
                  (count: number): void => { summary.regionMatchCount = count; });
              }
            } finally {
              lastWorkStage = timing?.current(); timing?.start('frameDiagnostic');
              if (resolvedScroll?.node !== undefined) {
                previousScrollGeometry = scrollGeometry(frame, resolvedScroll.node, summary, previousScrollGeometry);
                try {
                  const box = clipped(frame, resolvedScroll.node, false);
                  summary.regionClip = box;
                  if (summary.decision === 'continue' && (action.maxSwipes === undefined || swipes < action.maxSwipes)) {
                    const planned = swipeParams(resolvedScroll.node, box, action.direction!, action.durationMs);
                    summary.plannedFrom = planned['from'] as Array<number>;
                    summary.plannedTo = planned['to'] as Array<number>;
                  }
                } catch (error) { if (!(error instanceof ActFailure)) { throw error as Error; } }
              }
              this.port.diagnostic('VILOX_SCROLL_FRAME ' + JSON.stringify(summary));
              timing?.stop();
            }
          }
          timing?.start('guard');
          if (request.target !== undefined || action.kind !== 'key') {
            let resolved = resolvedScroll === undefined ? this.resolve(frame, request.target, result, current) : resolvedScroll;
            result.target = resolved.info;
            if (request.targetIdentity !== undefined) {
              if (resolved.node === undefined) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
              let identityNode: UINode | undefined = resolved.node;
              if (frame.layoutBasis === LayoutBasis.WindowLocal) {
                const screen = frame.screenFrame;
                if (screen === undefined) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
                identityNode = this.sameNode(screen, frame, resolved.node);
              }
              if (identityNode === undefined) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
              validateNativeTargetIdentity(identityNode, request.targetIdentity);
            }
            if (action.kind === 'setChecked') {
              if (resolved.node?.checked === undefined || resolved.node.unavailableFields?.includes('checked')) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
              // An already satisfied state needs only a unique readable target.
              // Touch identity, visibility and hit geometry apply only to input.
              if (resolved.node.checked === action.checked) {
                finishStage(); stage = 'verify';
                await this.verify(request, task, frame, resolved.node);
                await this.capture(request, task, frame, result); return result;
              }
            }
            const focusedInput = (action.kind === 'type' || action.kind === 'key') && resolved.node?.focused === true;
            if (!focusedInput && resolved.node !== undefined && frame.layoutBasis === LayoutBasis.WindowLocal) {
              const screen = frame.screenFrame;
              if (screen === undefined) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
              const node = this.sameNode(screen, frame, resolved.node);
              if (node === undefined) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
              // Window-local and merged rectangles/visibility have different
              // meanings. All other captured facts must agree before rebinding
              // an unfocused editor to the pointer-safe screen snapshot.
              const facts = (value: UINode): string => JSON.stringify([value.id, value.text, value.class, value.package,
                value.inputProtection, value.enabled, value.clickable, value.checked, value.focused, value.label,
                value.placeholder, value.hint, value.role, value.selected, value.editable, value.scrollable, value.unavailableFields]);
              if (facts(node) !== facts(resolved.node)) { throw new NativeTargetChanged('editor changed before screen binding'); }
              frame = screen;
              resolved = { node: node, bounds: node.bounds, info: { bounds: node.bounds, matchCount: 1,
                nodeRef: reference(frame.identities[frame.nodes.indexOf(node)]) } };
              result.target = resolved.info;
            }
            target = this.actionable(frame, resolved, !focusedInput);
          }
          if (action.kind === 'drag' || (action.kind === 'swipe' && action.to !== undefined)) {
            destination = this.actionable(frame, this.resolve(frame, action.to, result, current)); result.target = target!.info;
          }
        } catch (error) {
          if (error instanceof NativeTargetChanged) {
            previousScrollObservation = undefined; noNewFactRounds = 0;
            resetStability();
            finishStage(); stage = 'wait'; timing?.start('conditionWait');
            await this.port.waitForChange(token, current, task); continue;
          }
          if (error instanceof ActFailure && ['TARGET_NOT_FOUND', 'TARGET_NOT_VISIBLE', 'TARGET_NOT_ENABLED'].includes(error.code)) {
            previousScrollObservation = undefined; noNewFactRounds = 0;
            resetStability();
            finishStage(); stage = 'wait'; timing?.start('conditionWait');
            await this.port.waitForChange(token, current, task); continue;
          }
          throw error as Error;
        }
        if (action.kind === 'scrollUntil' && request.target === undefined) {
          if (target?.node?.scrollable !== true) { throw new ActFailure(target?.node?.scrollable === undefined ? 'TARGET_FACT_UNAVAILABLE' : 'INVALID_REQUEST'); }
        }
        if (action.kind === 'scrollUntil' && target !== undefined && target.node !== undefined) {
          // performAct has settled the preceding SDK call and its cleanup;
          // readActFrame then awaited a new layout and final window/geometry
          // checks. This is observed progress, not a render or physical-end proof.
          const observation = scrollObservation(frame, target.node, target.bounds, inputsCompleted);
          const previous = previousScrollObservation;
          const comparable = previous !== undefined && previous.scope === observation.scope &&
            previous.captureSeq !== observation.captureSeq && previous.completedRounds + 1 === inputsCompleted;
          let newFacts = observation.facts.size;
          if (comparable) {
            newFacts = 0;
            observation.facts.forEach((fact: string): void => { if (!previous!.facts.has(fact)) { newFacts++; } });
          }
          noNewFactRounds = comparable && newFacts === 0 ? noNewFactRounds + 1 : 0;
          previousScrollObservation = observation;
          const summary = lastScrollFrame!;
          summary.phase = 'progress'; summary.observedFactCount = observation.facts.size;
          summary.newObservedFactCount = newFacts; summary.noNewFactRounds = noNewFactRounds;
          summary.completedScrollRounds = inputsCompleted; summary.comparableProgressScope = comparable;
          if (noNewFactRounds >= 2) { summary.decision = 'search_incomplete_no_new_facts'; }
          this.port.diagnostic('VILOX_SCROLL_FRAME ' + JSON.stringify(summary));
          if (noNewFactRounds >= 2) { throw new ActFailure('SCROLL_NO_PROGRESS'); }
        } else if (action.kind === 'scrollUntil') {
          // A point carries no native region identity for scoped comparison.
          previousScrollObservation = undefined; noNewFactRounds = 0;
        }
        const params: Record<string, Object> = {};
        let operation = action.kind; const admit: Array<UINode> = [];
        if (target?.node !== undefined) { admit.push(target.node); }
        if (destination?.node !== undefined) { admit.push(destination.node); }
        switch (action.kind) {
          case 'tap': case 'doubleTap': case 'longPress': case 'setChecked':
            if (action.kind === 'setChecked') {
              operation = 'tap';
            }
            if (target?.node !== undefined && operation === 'tap') {
              const targetIndex = frame.nodes.indexOf(target.node);
              const identity = targetIndex >= 0 ? frame.identities[targetIndex] : undefined;
              let occlusion: OcclusionAnalysis;
              if (identity === undefined) {
                occlusion = { kind: 'unknown', basis: 'target_identity_unavailable' };
              } else {
                occlusion = analyzeOcclusion({ tree: frame.tree, nodes: frame.nodes, identities: frame.identities,
                  accessibilityCounts: {}, occlusion: frame.occlusion }, identity, target.point);
              }
              this.port.diagnostic('VILOX_TAP_GEOMETRY ' + JSON.stringify({ actionId: request.actionId,
                sessionId: request.sessionId, sequence: request.sequence, captureSeq: frame.sequence,
                decision: occlusion.kind === 'clear' ? 'coordinate' : occlusion.kind === 'occluded' ? 'component_occluded' : 'component_unknown',
                occlusion: occlusion.kind, occlusionBasis: occlusion.basis, blockerWindowId: occlusion.blockerWindowId,
                blockerOwner: occlusion.blockerOwner, blockerType: occlusion.blockerType }));
              if (occlusion.kind === 'clear') {
                params['x'] = target.point[0]; params['y'] = target.point[1]; target.info.point = target.point;
              } else {
                params['selector'] = localSelector(target.node);
              }
            } else { params['x'] = target!.point[0]; params['y'] = target!.point[1]; target!.info.point = target!.point; }
            if (action.kind === 'longPress') { params['durationMs'] = action.durationMs === undefined ? 1500 : action.durationMs; }
            break;
          case 'type':
            if (target?.node?.editable === undefined || target.node.unavailableFields?.includes('editable')) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
            if (target?.node?.editable !== true) { throw new ActFailure('TARGET_NOT_EDITABLE'); }
            params['selector'] = localSelector(target.node); params['text'] = action.text!; params['replace'] = action.mode === 'replace';
            if (request.verify?.kind === 'valueEquals' && request.verify.value !== undefined) {
              params['verifyValue'] = request.verify.value;
            }
            break;
          case 'key':
            if (!['Enter', 'Backspace', 'Escape', 'Back', 'Home', 'Tab'].includes(action.key!)) { throw new ActFailure('INVALID_REQUEST'); }
            if (target !== undefined && target.node?.focused !== true) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
            params['key'] = action.key!;
            if (target?.node !== undefined) { params['selector'] = localSelector(target.node); }
            break;
          case 'swipe': case 'scrollUntil': {
            operation = 'swipe';
            if (destination !== undefined) {
              params['from'] = target!.point; params['to'] = destination.point;
              if (action.durationMs !== undefined) { params['durationMs'] = action.durationMs; }
            } else {
              if (target?.node === undefined) { throw new ActFailure('TARGET_REQUIRED'); }
              const swipe = swipeParams(target.node, target.bounds, action.direction!, action.durationMs);
              for (const key of Object.keys(swipe)) { params[key] = swipe[key]; }
            }
            break;
          }
          case 'drag': params['from'] = target!.point; params['to'] = destination!.point;
            if (action.durationMs !== undefined) { params['durationMs'] = action.durationMs; } break;
          case 'pinch':
            if (target?.node !== undefined) { params['selector'] = localSelector(target.node); } else { params['center'] = target!.point; }
            params['scale'] = action.scale!; if (action.durationMs !== undefined) { params['durationMs'] = action.durationMs; } break;
          default: throw new ActFailure('INVALID_REQUEST');
        }
        // Pointer stability admission. Tap/longPress/doubleTap/pinch/swipe/
        // drag/setChecked on a selector target are the operations whose
        // effect cannot be undone: once the DOWN event lands, the target hit
        // at that instant consumes it. If the target is still moving, the
        // snapshot coordinates are already wrong by the time the SDK
        // delivers the press. Require the target's native identity and
        // bounds to reproduce unchanged across adjacent samples for at least
        // targetStabilityWindowMs before the input is dispatched. Non-pointer
        // operations (type/key) and scrollUntil — whose container is the
        // swipe carrier, never the click target — have their own admission
        // semantics and stay outside this gate; coordinate taps (point-only
        // targets) carry no native identity and stay outside as well.
        if (stabilityApplies() && target?.node !== undefined) {
          const targetIndex = frame.nodes.indexOf(target.node);
          const targetIdentity = targetIndex >= 0 ? frame.identities[targetIndex] : undefined;
          if (targetIdentity === undefined) {
            resetStability();
            finishStage(); stage = 'wait'; timing?.start('conditionWait');
            await this.port.waitForChange(token, current, task); continue;
          }
          const identityKey = JSON.stringify([targetIdentity.windowId, targetIdentity.hashcode, targetIdentity.accessibilityId]);
          const boundsKey = JSON.stringify(target.bounds);
          const nowMs = actNow();
          if (stabilityBaseline === undefined ||
              stabilityBaseline.identityKey !== identityKey ||
              stabilityBaseline.boundsKey !== boundsKey) {
            stabilityBaseline = { identityKey: identityKey, boundsKey: boundsKey, sinceMs: nowMs };
            finishStage(); stage = 'wait'; timing?.start('conditionWait');
            await this.port.waitForChange(token, current, task); continue;
          }
          const stableForMs = nowMs - stabilityBaseline.sinceMs;
          if (stableForMs < targetStabilityWindowMs) {
            // waitForChange returns as soon as any change is observed, which
            // is what we want for re-resolution — but the quiet interval is
            // a wall-clock guarantee, not an event count. Sleep the
            // remainder so the next sample is taken no earlier than the
            // window's end. A change in the meantime is exactly what the
            // next sample re-resolves against.
            const remainingMs = targetStabilityWindowMs - stableForMs;
            if (remainingMs > 0) {
              await new Promise<void>((resolve: () => void): void => {
                const timer = setTimeout((): void => {
                  clearTimeout(timer);
                  resolve();
                }, remainingMs);
              });
              current();
            }
            finishStage(); stage = 'wait'; timing?.start('conditionWait');
            await this.port.waitForChange(token, current, task); continue;
          }
        }
        finishStage(); stage = 'act';
        timing?.start('inputTotal'); inputsStarted++;
        const effectsBeforeInput = task.completedEffects;
        let reply: NativeExecutionReply;
        try { reply = await this.port.performAct(operation, params, frame, task, admit, request.targetIdentity); }
        catch (error) {
          if (error instanceof NativeTargetChanged && !task.inFlight && !task.effectUncertain) {
            if (task.completedEffects !== effectsBeforeInput) { throw new ActFailure('VERIFY_FAILED'); }
            previousScrollObservation = undefined; noNewFactRounds = 0;
            resetStability();
            finishStage(); stage = 'wait'; continue;
          }
          throw error as Error;
        }
        if (reply.status === 'completed') { inputsCompleted++; }
        timing?.start('inputSettlement');
        finishStage(); stage = 'verify'; current();
        if (reply.status !== 'completed') {
          if (reply.code === 'APP_NOT_FOREGROUND') { throw new ActFailure(reply.code); }
          throw new ActFailure(task.completedEffects > 0 ? 'VERIFY_FAILED' : 'INJECTION_FAILED');
        }
        if (action.kind === 'scrollUntil') { swipes++; stage = 'wait'; continue; }
        await this.verify(request, task, frame, target?.node);
        await this.capture(request, task, frame, result);
        break;
      }
    } catch (error) {
      const activeStage = timing?.current(); failedStage = activeStage === undefined ? lastWorkStage : activeStage;
      result.failure = error instanceof ActFailure ? error.code : error instanceof NativeSelectorUnavailable ? 'TARGET_FACT_UNAVAILABLE' :
        error instanceof NativeAPIFailure ? 'CAPTURE_FAILED' : stage === 'verify' ? 'VERIFY_FAILED' : stage === 'act' ? 'INJECTION_FAILED' : 'INVALID_REQUEST';
      if (task.effectUncertain) { result.failure = 'INJECTION_UNCONFIRMED'; }
      else if (this.session.status().state === 'stopping') { result.failure = 'CANCELLED'; }
      else if (task.deadline !== undefined && actNow() >= task.deadline) { result.failure = 'TIMEOUT'; }
      // A failed action must remain diagnosable even when the device log is truncated.
      // SDK messages may include the text being entered. Only report known types.
      let exceptionType: string | undefined;
      if (error instanceof EditorLayoutFailure) { exceptionType = 'EditorLayoutFailure'; }
      else if (error instanceof NativeAPIFailure) { exceptionType = 'NativeAPIFailure'; }
      else if (error instanceof NativeSelectorUnavailable) { exceptionType = 'NativeSelectorUnavailable'; }
      const scrolling = request.action.kind === 'scrollUntil';
      result.diagnostics = {
        phase: stage, failureOrigin: stage === 'act' ? 'input' : 'native_act', exceptionType: exceptionType,
        scrollInputAttempts: scrolling ? inputsStarted : 0, scrollInputsCompleted: scrolling ? inputsCompleted : 0
      };
    } finally {
      timing?.stop();
      finishStage(); result.effect = task.effectUncertain ? 'unknown' : task.completedEffects > 0 ? 'applied' : 'not_applied';
      if (lastScrollFrame !== undefined) {
        // Preserve the actual last predicate frame and decision, including on unknown input.
        lastScrollFrame.phase = 'terminal'; lastScrollFrame.inputCount = task.completedEffects;
        lastScrollFrame.inputInFlight = task.inFlight; lastScrollFrame.effect = result.effect;
        lastScrollFrame.failure = result.failure;
        this.port.diagnostic('VILOX_SCROLL_FRAME ' + JSON.stringify(lastScrollFrame));
      }
      if (timing !== undefined) {
        const ended = actNow();
        this.port.diagnostic('VILOX_ACT_TIMING ' + JSON.stringify({ event: 'scroll_until', actionId: request.actionId,
          sessionId: request.sessionId, sequence: request.sequence, captureSeq: lastCaptureSeq, firstCaptureSeq: firstCaptureSeq,
          clock: 'device_uptime_ms', stageRelation: 'exclusive', inputRelation: 'inputTotal_includes_executor_guard_sdk_cleanup',
          startMs: timingStarted, endMs: ended, elapsedMs: Math.max(0, ended - timingStarted), stageMs: timing.stageMs, stageSpans: timing.stageSpans,
          samplesStarted: samplesStarted, samplesCompleted: samplesCompleted, inputsStarted: inputsStarted, inputsCompleted: inputsCompleted,
          completedEffects: task.completedEffects, inputInFlight: task.inFlight, effect: result.effect,
          failure: result.failure, failedStage: failedStage }));
      }
    }
    return result;
  }
}
