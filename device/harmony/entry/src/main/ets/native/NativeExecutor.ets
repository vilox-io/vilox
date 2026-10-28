import { NativeReadAbandoned } from './NativeUiTest';
import { UiTestBackend, NativeComponentHandle, AccessibilityScope } from './UiTestBackend';
import keyCode from '@ohos.multimodalInput.keyCode';
import { abilityDelegatorRegistry } from '@kit.TestKit';
import util from '@ohos.util';
import systemDateTime from '@ohos.systemDateTime';
import image from '@ohos.multimedia.image';
import { Capability, NativeCandidate, NativeCaptureEvidence, NativeCommand, NativeExecutionReply, NativeTargetGuard, UINode } from '../protocol/Generated';
import { ExecutionSession, ExecutionTask } from './ExecutionSession';
import { abilityLaunchCommand, abilityCommandCompletion } from './AbilityLaunch';
import { awaitAbilityForeground, awaitAbilityBackground } from './AbilityFocus';
import { VisualGuardValue, visualGuardBounds } from './VisualGuard';
import { LayoutCapture, LayoutIdentity, parseNativeLayout, sameLayoutIdentity } from './NativeLayout';
import { CaptureStage, NativeAPIFailure, NativeObservationFailure, ObservationFailureCode } from './NativeReadError';
import { TextInputGuard, TextInputStep, TextInputCheck, TextInputReadAPI, TextInputFailureBasis } from './TextInputGuard';
interface Selector { nodeId: string; }
interface Params { app: string; abilityName?: string; launchType?: string; arguments?: Record<string, string>; selector?: Selector; text?: string; replace?: boolean; key?: string; x?: number; y?: number; from?: Array<number>; to?: Array<number>; center?: Array<number>; scale?: number; durationMs?: number; visualGuard?: VisualGuardValue; }
interface Viewport { physicalSize: Array<number>; logicalSize: Array<number>; orientation: string; transform: Array<number>; }
interface NodeFrame { sequence: string; app: string; sessionId: string; rotation: number; width: number; height: number; nodes: Array<UINode>; identities: Array<LayoutIdentity>; png: ArrayBuffer; }
export interface Capture { projection: string; treeStructure?: string; treeComplete?: boolean; tree?: Array<UINode>; screenshot?: string; appContext: string; viewport: Viewport; captureSeq: string; sessionId: string; capture: NativeCaptureEvidence; }
interface PendingCapture { frame: NodeFrame; capture: Capture; }
interface TextInputState { component: NativeComponentHandle; text: string; bounds: Array<number>; }
interface OperationCompletion { status: string; code: string; }
interface TextInputProgress { completed: boolean; lastCompletedStep: TextInputStep; }
export class NativeExecutor {
  private driver: UiTestBackend;
  private seq: number = 0;
  private frames: Array<NodeFrame> = [];
  private frameBytes: number = 0;
  private session: ExecutionSession;
  private allowed: Array<string>;
  private pendingCapture?: PendingCapture;
  private pendingCandidate?: NativeCandidate;
  constructor(session: ExecutionSession, allowed: Array<string>, driver: UiTestBackend) {
    this.session = session; this.allowed = allowed; this.driver = driver;
  }
  // Foreground identity is a read fact, not an actionable capture. WebView
  // ownership verification must not repeatedly rebuild trees and PNG frames.
  async appContext(expectedSession: string, current?: () => void): Promise<string> {
    this.session.requireSession(expectedSession);
    const driver = current === undefined ? this.driver : this.driver.forObservation(current);
    const window = await driver.findWindow({ focused: true });
    if (window === null) { return 'unknown'; }
    const app = await window.getBundleName();
    return this.allowed.includes(app) ? app : 'unknown';
  }
  capabilities(): Record<string, Capability> {
    const result: Record<string, Capability> = {};
    for (const operation of ['observe', 'tap', 'type', 'key', 'swipe', 'gesture', 'drag', 'pinch', 'background', 'launch', 'terminate']) {
      const capability: Capability = { operation: operation, status: 'available', protocolVersion: '2.0.0', certaintyMode: 'native_rpc', basis: 'Initialized official UiTest executor; completion is reported by the current SDK call' };
      if (operation === 'key') { capability.supportedKeys = ['Enter', 'Backspace', 'Escape', 'Back']; }
      result[operation] = capability;
    }
    return result;
  }
  // Candidate facts guide a later full observation. They grant no input
  // authority and never enter the retained capture frames.
  async candidate(current?: () => void): Promise<NativeCandidate> {
    if (current) { current(); }
    const driver = current === undefined ? this.driver : this.driver.forObservation(current);
    let stage: CaptureStage = CaptureStage.Window;
    let failure: NativeObservationFailure | undefined;
    let candidate: NativeCandidate | undefined;
    try {
      const sessionId = this.session.id;
      const window = await driver.findWindow({ focused: true });
      if (current) { current(); }
      if (!window) { throw new Error('focused native window unavailable'); }
      const app = await window.getBundleName();
      if (current) { current(); }
      if (typeof app !== 'string' || app.length === 0) { throw new Error('foreground application unavailable'); }
      stage = CaptureStage.Geometry;
      const size = await driver.getDisplaySize();
      if (current) { current(); }
      const rotation = await driver.getDisplayRotation();
      if (current) { current(); }
      if (!Number.isSafeInteger(size.x) || !Number.isSafeInteger(size.y) || size.x < 1 || size.y < 1 ||
          !Number.isInteger(rotation) || rotation < 0 || rotation > 3) { throw new Error('display geometry unavailable'); }
      const sequence = String(this.seq + 1);
      stage = CaptureStage.Layout;
      const layout = await this.layout(app, sequence, size.x, size.y, driver);
      if (current) { current(); }
      stage = CaptureStage.FinalRead;
      const finalSize = await driver.getDisplaySize();
      if (current) { current(); }
      const finalRotation = await driver.getDisplayRotation();
      if (current) { current(); }
      const after = await driver.findWindow({ bundleName: app, focused: true });
      if (current) { current(); }
      if (!after) { throw new NativeObservationFailure(ObservationFailureCode.CaptureChanged, CaptureStage.FinalRead); }
      if (!Number.isSafeInteger(finalSize.x) || !Number.isSafeInteger(finalSize.y) || finalSize.x < 1 || finalSize.y < 1 ||
          !Number.isInteger(finalRotation) || finalRotation < 0 || finalRotation > 3) { throw new Error('display context unavailable'); }
      if (sessionId !== this.session.id || rotation !== finalRotation || finalSize.x !== size.x || finalSize.y !== size.y) {
        throw new NativeObservationFailure(ObservationFailureCode.CaptureChanged, CaptureStage.FinalRead);
      }
      const viewport: Viewport = { physicalSize: [size.x, size.y], logicalSize: [size.x, size.y], orientation: size.x > size.y ? 'landscape' : 'portrait', transform: [1, 0, 0, 1, 0, 0] };
      candidate = { captureSeq: sequence, sessionId: sessionId,
        appContext: app, viewport: viewport, tree: layout.tree, treeStructure: 'hierarchical', treeComplete: true };
    } catch (error) {
      if (error instanceof NativeReadAbandoned) { throw error; }
      failure = error instanceof NativeObservationFailure ? error : new NativeObservationFailure(ObservationFailureCode.CaptureFailed, stage, error);
      if (failure.diagnostics.length === 0) { failure.recordStage(stage); }
      throw failure;
    }
    if (current) { current(); }
    if (candidate === undefined) { throw new NativeObservationFailure(ObservationFailureCode.CaptureFailed, CaptureStage.FinalRead); }
    try {
      if (candidate.sessionId !== this.session.id) { throw new NativeObservationFailure(ObservationFailureCode.CaptureChanged, CaptureStage.FinalRead); }
    } catch (error) {
      if (error instanceof NativeObservationFailure) { throw error; }
      throw new NativeObservationFailure(ObservationFailureCode.CaptureFailed, CaptureStage.FinalRead, error);
    }
    this.pendingCandidate = candidate;
    return candidate;
  }
  async observe(projection: string, current?: () => void): Promise<Capture> {
    if (current) { current(); }
    const driver = current === undefined ? this.driver : this.driver.forObservation(current);
    let stage: CaptureStage = CaptureStage.Window;
    let failure: NativeObservationFailure | undefined;
    let pending: PendingCapture | undefined;
    try {
    const sessionId = this.session.id;
    const window = await driver.findWindow({ focused: true });
    if (current) { current(); }
    if (!window) { throw new Error('focused native window unavailable'); }
    const app = await window.getBundleName();
    if (current) { current(); }
    stage = CaptureStage.Geometry;
    const size = await driver.getDisplaySize();
    if (current) { current(); }
    const rotation = await driver.getDisplayRotation();
    if (current) { current(); }
    if (!Number.isInteger(size.x) || !Number.isInteger(size.y) || size.x < 1 || size.y < 1) { throw new Error('display geometry unavailable'); }
    const sequence = String(this.seq + 1);
    stage = CaptureStage.Layout;
    const layout: LayoutCapture = projection === 'pixels' ? { tree: [], nodes: [], identities: [], accessibilityCounts: {} } : await this.layout(app, sequence, size.x, size.y, driver);
    if (current) { current(); }
    stage = CaptureStage.Screenshot;
    const png = projection === 'tree' ? new ArrayBuffer(0) : await this.screenshot(driver);
    if (current) { current(); }
    stage = CaptureStage.FinalRead;
    const finalLayout = projection === 'combined' ? await this.layout(app, sequence, size.x, size.y, driver) : undefined;
    if (current) { current(); }
    stage = CaptureStage.Screenshot;
    const screenshot = projection === 'tree' ? undefined : new util.Base64Helper().encodeToStringSync(new Uint8Array(png));
    stage = CaptureStage.FinalRead;
    const finalSize = await driver.getDisplaySize();
    if (current) { current(); }
    const finalRotation = await driver.getDisplayRotation();
    if (current) { current(); }
    const after = await driver.findWindow({ bundleName: app, focused: true });
    if (current) { current(); }
    if (!after) { throw new NativeObservationFailure(ObservationFailureCode.CaptureChanged, CaptureStage.FinalRead); }
    if (sessionId !== this.session.id || rotation !== finalRotation || finalSize.x !== size.x || finalSize.y !== size.y) { throw new Error('capture application, geometry or sessionId changed'); }
    if (current) { current(); }
    // Serialize the tree once. Serializing both its flat index and recursive
    // children would expand every descendant again for each ancestor.
    if (finalLayout !== undefined && (JSON.stringify(layout.tree) !== JSON.stringify(finalLayout.tree) || JSON.stringify(layout.identities) !== JSON.stringify(finalLayout.identities))) { throw new NativeObservationFailure(ObservationFailureCode.CaptureChanged); }
    const viewport: Viewport = { physicalSize: [size.x, size.y], logicalSize: [size.x, size.y], orientation: size.x > size.y ? 'landscape' : 'portrait', transform: [1, 0, 0, 1, 0, 0] };
    const capture: NativeCaptureEvidence = { method: projection === 'tree' ? 'tree-only-v1' : projection === 'pixels' ? 'pixels-only-v1' : 'harmony-uitest-bookends-v1', source: { sessionId: this.session.id } };
    if (finalLayout !== undefined) { capture.peerTree = finalLayout.tree; }
    pending = {
      frame: { sequence: sequence, app: app, sessionId: sessionId, rotation: rotation, width: size.x, height: size.y, nodes: layout.nodes, identities: layout.identities, png: png },
      capture: { projection: projection, screenshot: screenshot, appContext: app, viewport: viewport, captureSeq: sequence, sessionId: sessionId, capture: capture }
    };
    if (projection !== 'pixels') { pending.capture.treeStructure = 'hierarchical'; pending.capture.treeComplete = true; pending.capture.tree = layout.tree; }
    } catch (error) {
      if (error instanceof NativeReadAbandoned) { throw error; }
      failure = error instanceof NativeObservationFailure ? error : new NativeObservationFailure(ObservationFailureCode.CaptureFailed, stage, error);
      if (failure.diagnostics.length === 0) { failure.recordStage(stage); }
      throw failure;
    }
    if (current) { current(); }
    if (pending === undefined) { throw new Error('native capture unavailable'); }
    this.pendingCapture = pending;
    return pending.capture;
  }
  commitRead(): void {
    if (this.pendingCandidate !== undefined) {
      this.seq++;
    }
    if (this.pendingCapture !== undefined) {
      const frame = this.pendingCapture.frame;
      this.seq++;
      this.frames.push(frame); this.frameBytes += frame.png.byteLength;
      while (this.frames.length > 8 || this.frameBytes > 64 * 1024 * 1024) { this.frameBytes -= this.frames.shift()!.png.byteLength; }
    }
    this.discardRead();
  }
  discardRead(): void { this.pendingCandidate = undefined; this.pendingCapture = undefined; }
  private async layout(app: string, sequence: string, width: number, height: number, driver?: UiTestBackend): Promise<LayoutCapture> {
    return parseNativeLayout(await (driver === undefined ? this.driver : driver).layout(), app, sequence, width, height, this.driver.accessibilityScope() === AccessibilityScope.AllWindows);
  }
  private async screenshot(driver?: UiTestBackend): Promise<ArrayBuffer> { return (driver === undefined ? this.driver : driver).screenshot(); }
  private async guardPixels(png: ArrayBuffer, frame: NodeFrame, bounds: Array<number>): Promise<Uint8Array> {
    const source = image.createImageSource(png);
    let pixels: image.PixelMap | undefined;
    try {
      const original = await source.getImageInfo();
      if (original.size.width !== frame.width || original.size.height !== frame.height || frame.width > 40000000 / frame.height) { throw new Error('visual guard image geometry invalid'); }
      const width = bounds[2] - bounds[0]; const height = bounds[3] - bounds[1];
      pixels = await source.createPixelMap({ desiredRegion: { x: bounds[0], y: bounds[1], size: { width: width, height: height } }, desiredPixelFormat: image.PixelMapFormat.RGBA_8888 });
      const info = await pixels.getImageInfo();
      if (info.size.width !== width || info.size.height !== height || info.pixelFormat !== image.PixelMapFormat.RGBA_8888) { throw new Error('visual guard pixel region unsupported'); }
      const bytes = new ArrayBuffer(width * height * 4);
      await pixels.readPixels({ pixels: bytes, offset: 0, stride: width * 4, region: { x: 0, y: 0, size: { width: width, height: height } } });
      return new Uint8Array(bytes);
    } finally {
      try { if (pixels) { await pixels.release(); } }
      finally { await source.release(); }
    }
  }
  private async validateVisualGuard(command: NativeCommand, frame: NodeFrame): Promise<void> {
    const params = command.params as Params;
    const bounds = visualGuardBounds(command.operation, params.selector !== undefined, params.visualGuard, params.x, params.y, frame.width, frame.height);
    if (!bounds) { return; }
    const live = await this.screenshot();
    // Only immutable committed capture bytes are retained. Both temporary
    // RGBA regions together use at most 32 MiB and are released before input.
    const before = await this.guardPixels(frame.png, frame, bounds);
    const after = await this.guardPixels(live, frame, bounds);
    if (before.length !== after.length || !before.every((value: number, index: number) => value === after[index])) { throw new Error('visual guard pixels changed'); }
  }
  private async find(selector: Selector | undefined, command: NativeCommand): Promise<NativeComponentHandle> {
    const source = this.frames.find((frame: NodeFrame) => frame.sequence === command.observation?.captureSeq && frame.app === command.observation?.appContext && frame.sessionId === command.sessionId);
    if (!source || !selector || !selector.nodeId || Object.keys(selector).length !== 1) { throw new Error('capture-local selector required'); }
    const matches = source.nodes.filter((node: UINode) => node.nodeId === selector.nodeId);
    if (matches.length !== 1 || !matches[0].enabled || !matches[0].visible) { throw new Error('selector must match one visible enabled node'); }
    const expected = matches[0];
    const identity = source.identities[source.nodes.indexOf(expected)];
    if (source.identities.filter((value: LayoutIdentity) => sameLayoutIdentity(identity, value)).length !== 1) { throw new Error('captured native target identity ambiguous'); }
    const before = await this.layout(source.app, source.sequence, source.width, source.height);
    this.currentTarget(before, identity, expected, command.targetGuard);
    // This selector is the captured numeric accessibility ID. UiTest
    // retains the returned widget's native hash and
    // window identity through its eventual click/inputText dispatch.
    const targets = await this.driver.findComponents(identity.accessibilityId, source.app, () => {
      if (command.sessionId !== this.session.id || this.session.status().state !== 'running') { throw new Error('native sessionId changed during lookup'); }
    });
    if (targets.length !== 1) { throw new Error('native accessibility binding is absent or ambiguous'); }
    const target = targets[0];
    if (String(await target.getId()) !== identity.accessibilityId) { throw new Error('bound native target changed'); }
    // The SDK handle is bound to this numeric ID and its native window/hash.
    // The complete layout pair below verifies all captured target facts;
    // per-field getters would refresh that inventory repeatedly.
    const after = await this.layout(source.app, source.sequence, source.width, source.height);
    this.currentTarget(after, identity, expected, command.targetGuard);
    return target;
  }
  private accessibilityCount(layout: LayoutCapture, id: string): number {
    return this.driver.accessibilityScope() === AccessibilityScope.AllWindows ? layout.accessibilityCounts[id] :
      layout.identities.filter((value: LayoutIdentity) => value.accessibilityId === id).length;
  }
  private currentTarget(layout: LayoutCapture, identity: LayoutIdentity, expected: UINode, plan: NativeTargetGuard | undefined): void {
    const indices: Array<number> = [];
    for (let index = 0; index < layout.identities.length; index++) {
      if (sameLayoutIdentity(identity, layout.identities[index])) { indices.push(index); }
    }
    if (indices.length !== 1 || this.accessibilityCount(layout, identity.accessibilityId) !== 1) { throw new Error('captured native identity disappeared or became ambiguous'); }
    const actual = layout.nodes[indices[0]];
    if (!plan || (plan.kind !== 'snapshot' && plan.kind !== 'selector')) { throw new Error('target guard required'); }
    const fields: Array<string> = plan.kind === 'snapshot' ? ['id', 'text', 'class', 'package', 'bounds', 'inputProtection', 'enabled', 'clickable', 'visible', 'checked', 'focused', 'label', 'placeholder', 'hint', 'role', 'selected', 'editable', 'scrollable'] : ['id', 'class', 'package', 'bounds', 'inputProtection', 'enabled', 'clickable', 'visible', 'editable'];
    if (plan.kind === 'selector') {
      if (!plan.fields) { throw new Error('selector field plan required'); }
      for (const field of plan.fields) { if (fields.indexOf(field) < 0) { fields.push(field); } }
    }
    for (const field of fields) {
      if (expected.unavailableFields?.includes(field) === true || actual.unavailableFields?.includes(field) === true ||
        this.targetFact(actual, field) !== this.targetFact(expected, field)) { throw new Error('captured native target facts changed'); }
    }
  }
  private targetFact(node: UINode, field: string): string | undefined {
    switch (field) {
      case 'id': return JSON.stringify(node.id);
      case 'text': return JSON.stringify(node.text);
      case 'class': return JSON.stringify(node.class);
      case 'package': return JSON.stringify(node.package);
      case 'bounds': return JSON.stringify(node.bounds);
      case 'inputProtection': return JSON.stringify(node.inputProtection);
      case 'enabled': return JSON.stringify(node.enabled);
      case 'clickable': return JSON.stringify(node.clickable);
      case 'visible': return JSON.stringify(node.visible);
      case 'checked': return JSON.stringify(node.checked);
      case 'focused': return JSON.stringify(node.focused);
      case 'label': return JSON.stringify(node.label);
      case 'placeholder': return JSON.stringify(node.placeholder);
      case 'hint': return JSON.stringify(node.hint);
      case 'role': return JSON.stringify(node.role);
      case 'selected': return JSON.stringify(node.selected);
      case 'editable': return JSON.stringify(node.editable);
      case 'scrollable': return JSON.stringify(node.scrollable);
      default: throw new Error('target field unsupported');
    }
  }
  async execute(command: NativeCommand, task: ExecutionTask): Promise<NativeExecutionReply> {
    const result = await this.executeOwned(command, task);
    return this.session.reply(command, result.status, result.code, task.completedEffects > 0 && result.status !== 'completed');
  }
  async close(): Promise<void> {
    await this.driver.cleanup(true);
    this.frames = []; this.frameBytes = 0; this.discardRead();
  }
  private completion(status: string, code: string): OperationCompletion {
    return { status: status, code: code.substring(0, 300) };
  }
  private async dispatchCurrent(command: NativeCommand, task: ExecutionTask, frame: NodeFrame, action: () => Promise<void>): Promise<void> {
    await this.validateVisualGuard(command, frame);
    const size = await this.driver.getDisplaySize();
    const rotation = await this.driver.getDisplayRotation();
    // Match focus and bundle in one current SDK window inventory, after
    // geometry reads and immediately before dispatch. A getter on an older
    // window handle would refresh the same inventory again.
    const window = await this.driver.findWindow({ bundleName: frame.app, focused: true });
    if (!window) { throw new Error('focused native window unavailable before dispatch'); }
    if (frame.width !== size.x || frame.height !== size.y || frame.rotation !== rotation) { throw new Error('native context changed before dispatch'); }
    await this.session.step(task, action);
  }
  private async textInputRead<T>(read: Promise<T>, sessionId: string, guard: TextInputGuard): Promise<T> {
    const value = await read;
    if (sessionId !== this.session.id || this.session.status().state !== 'running') { guard.expect(false, TextInputCheck.Session); }
    return value;
  }
  private async textInputState(command: NativeCommand, frame: NodeFrame, focused: boolean, requiresStableBounds: boolean, initial: boolean,
    guard: TextInputGuard): Promise<TextInputState> {
    const driver = this.driver;
    const params = command.params as Params;
    const index = frame.nodes.findIndex((node: UINode) => node.nodeId === params.selector?.nodeId);
    guard.expect(index >= 0, TextInputCheck.CaptureTarget);
    guard.reading(TextInputCheck.Session, TextInputReadAPI.Session);
    guard.expect(this.session.status().state === 'running', TextInputCheck.Session);
    const expected = frame.nodes[index];
    const identity = frame.identities[index];
    // Official findComponents waits for UI steady before fetching its handle.
    // Read the first tree after that lookup, so its unavoidable wait cannot
    // invalidate a tree sampled before focus/keyboard layout has settled.
    // Both tree bookends still require the original captured identity; the
    // freshly acquired handle grants no input authority on its own.
    guard.reading(TextInputCheck.ComponentLookup, TextInputReadAPI.ComponentLookup);
    const targets = await this.textInputRead(driver.findComponents(identity.accessibilityId, frame.app, () => {
      if (command.sessionId !== this.session.id || this.session.status().state !== 'running') { guard.expect(false, TextInputCheck.Session); }
    }), command.sessionId, guard);
    guard.expect(targets.length === 1, TextInputCheck.ComponentUnique);
    const component = targets[0];
    guard.reading(TextInputCheck.Layout, TextInputReadAPI.Layout);
    const layout = parseNativeLayout(await this.textInputRead(driver.layout(), command.sessionId, guard), frame.app, frame.sequence, frame.width, frame.height, driver.accessibilityScope() === AccessibilityScope.AllWindows);
    const indices: Array<number> = [];
    for (let offset = 0; offset < layout.identities.length; offset++) {
      if (sameLayoutIdentity(identity, layout.identities[offset])) { indices.push(offset); }
    }
    guard.expect(indices.length === 1, TextInputCheck.Identity);
    guard.expect(this.accessibilityCount(layout, identity.accessibilityId) === 1, TextInputCheck.AccessibilityUnique);
    const current = layout.nodes[indices[0]];
    if (initial) { this.currentTarget(layout, identity, expected, command.targetGuard); }
    // Only the captured tuple identifies the target. Each stage gets a fresh
    // SDK handle instead of reusing one after a completed UI mutation.
    guard.expect(current.id === expected.id, TextInputCheck.TreeID);
    guard.expect(current.class === expected.class, TextInputCheck.TreeType);
    guard.expect(current.editable === true, TextInputCheck.Editable);
    guard.expect(current.enabled, TextInputCheck.TreeEnabled);
    guard.expect(!!current.visible, TextInputCheck.Visible);
    guard.reading(TextInputCheck.ComponentID, TextInputReadAPI.ComponentID);
    guard.expect(String(await this.textInputRead(component.getId(), command.sessionId, guard)) === identity.accessibilityId, TextInputCheck.ComponentID);
    // The layout pair verifies key/type/enabled on the original native tuple.
    // Reading each again through a Component getter refreshes the SDK window
    // inventory without strengthening that binding. Text and focus still use
    // their native getters because the next input consumes those values.
    guard.reading(TextInputCheck.ValueType, TextInputReadAPI.ComponentText);
    const text = await this.textInputRead(component.getText(), command.sessionId, guard);
    guard.expect(typeof text === 'string', TextInputCheck.ValueType);
    guard.expect(text === current.text, TextInputCheck.TreeValue);
    guard.expect(current.bounds[2] > current.bounds[0], TextInputCheck.BoundsWidth);
    guard.expect(current.bounds[3] > current.bounds[1], TextInputCheck.BoundsHeight);
    // Rebind neither the expected tuple nor its source frame. Bookend the
    // lookup and handle reads to reject ID reuse, reparenting or concurrent
    // edits visible across those reads.
    guard.reading(TextInputCheck.BindingLayout, TextInputReadAPI.Layout);
    const after = parseNativeLayout(await this.textInputRead(driver.layout(), command.sessionId, guard), frame.app, frame.sequence, frame.width, frame.height, driver.accessibilityScope() === AccessibilityScope.AllWindows);
    const bound: Array<number> = [];
    for (let offset = 0; offset < after.identities.length; offset++) {
      if (sameLayoutIdentity(identity, after.identities[offset])) { bound.push(offset); }
    }
    guard.expect(bound.length === 1, TextInputCheck.BindingIdentity);
    guard.expect(this.accessibilityCount(after, identity.accessibilityId) === 1, TextInputCheck.BindingAccessibilityUnique);
    const verified = after.nodes[bound[0]];
    guard.expect(verified.id === expected.id, TextInputCheck.TreeID);
    guard.expect(verified.class === expected.class, TextInputCheck.TreeType);
    guard.expect(verified.editable === true, TextInputCheck.Editable);
    guard.expect(verified.enabled, TextInputCheck.TreeEnabled);
    guard.expect(!!verified.visible, TextInputCheck.Visible);
    guard.expect(verified.text === text, TextInputCheck.BindingValue);
    guard.expect(verified.focused === current.focused, TextInputCheck.BindingFocus);
    guard.expect(verified.bounds[2] > verified.bounds[0], TextInputCheck.BoundsWidth);
    guard.expect(verified.bounds[3] > verified.bounds[1], TextInputCheck.BoundsHeight);
    guard.reading(TextInputCheck.Window, TextInputReadAPI.Window);
    const window = await this.textInputRead(driver.findWindow({ focused: true }), command.sessionId, guard);
    if (!window) { throw new NativeAPIFailure(undefined, 'Driver.findWindow'); }
    guard.reading(TextInputCheck.DisplaySize, TextInputReadAPI.DisplaySize);
    const size = await this.textInputRead(driver.getDisplaySize(), command.sessionId, guard);
    guard.reading(TextInputCheck.Rotation, TextInputReadAPI.Rotation);
    const rotation = await this.textInputRead(driver.getDisplayRotation(), command.sessionId, guard);
    guard.reading(TextInputCheck.Foreground, TextInputReadAPI.Foreground);
    guard.expect(await this.textInputRead(window.getBundleName(), command.sessionId, guard) === frame.app, TextInputCheck.Foreground);
    guard.expect(size.x === frame.width, TextInputCheck.Width);
    guard.expect(size.y === frame.height, TextInputCheck.Height);
    guard.expect(rotation === frame.rotation, TextInputCheck.Rotation);
    if (focused) {
      guard.expect(!!current.focused, TextInputCheck.TreeFocus);
      guard.reading(TextInputCheck.ComponentFocus, TextInputReadAPI.ComponentFocus);
      guard.expect(!!(await this.textInputRead(component.isFocused(), command.sessionId, guard)), TextInputCheck.ComponentFocus);
    }
    guard.reading(TextInputCheck.Session, TextInputReadAPI.Session);
    guard.expect(this.session.status().state === 'running', TextInputCheck.Session);
    // Coordinate effects need one stable point. Key events and pure readback
    // require the same focused target and value, but do not consume its position.
    if (requiresStableBounds) {
      guard.expect(verified.bounds.every((value: number, index: number) => value === current.bounds[index]), TextInputCheck.BindingBounds);
    }
    return { component: component, text: text, bounds: verified.bounds };
  }
  private textInputFailure(progress: TextInputProgress, basis: string): OperationCompletion {
    return this.completion( progress.completed ? 'failed' : 'rejected', basis);
  }
  private async textInputStep(command: NativeCommand, task: ExecutionTask, frame: NodeFrame,
    progress: TextInputProgress, step: TextInputStep, focused: boolean, requiresStableBounds: boolean, requiredText: string | undefined,
    action: (state: TextInputState) => Promise<void>): Promise<OperationCompletion | undefined> {
    const guard = new TextInputGuard(step, progress.lastCompletedStep);
    let state: TextInputState;
    try {
      state = await this.textInputState(command, frame, focused, requiresStableBounds, !progress.completed, guard);
      if (requiredText !== undefined) { guard.expect(state.text === requiredText, TextInputCheck.RequiredValue); }
    } catch (error) { return this.textInputFailure(progress, guard.terminalBasis(TextInputFailureBasis.Precondition, error)); }
    let dispatched = false;
    guard.reading(TextInputCheck.DispatchCurrent, TextInputReadAPI.DispatchCurrent);
    try {
      await this.session.step(task, () => {
        dispatched = true;
        return action(state);
      });
    } catch (error) {
      if (dispatched) { throw new Error('text input dispatch completion unconfirmed'); }
      return this.textInputFailure(progress, guard.terminalBasis(TextInputFailureBasis.Stopped, error));
    }
    progress.completed = true;
    progress.lastCompletedStep = step;
    return undefined;
  }
  private async textInputReadback(command: NativeCommand, task: ExecutionTask, frame: NodeFrame,
    progress: TextInputProgress, step: TextInputStep, expected: string | undefined): Promise<OperationCompletion | undefined> {
    const guard = new TextInputGuard(step, progress.lastCompletedStep);
    let state: TextInputState;
    try { state = await this.textInputState(command, frame, true, false, false, guard); }
    catch (error) { return this.textInputFailure(progress, guard.terminalBasis(TextInputFailureBasis.Readback, error)); }
    try { if (expected !== undefined) { guard.expect(state.text === expected, TextInputCheck.ReadbackValue); } }
    catch (error) { return this.textInputFailure(progress, guard.terminalBasis(TextInputFailureBasis.Mismatch)); }
    progress.lastCompletedStep = step;
    return undefined;
  }
  private async inputText(command: NativeCommand, task: ExecutionTask, frame: NodeFrame): Promise<OperationCompletion> {
    const params = command.params as Params;
    const text = params.text!;
    const progress: TextInputProgress = { completed: false, lastCompletedStep: TextInputStep.None };
    let failure = await this.textInputStep(command, task, frame, progress, TextInputStep.Focus, false, true, undefined, (state: TextInputState) => state.component.click());
    if (failure) { return failure; }
    if (params.replace) {
      // UiTest Component.clearText/inputText delete once per old UTF-8 byte.
      // Use a constant number of official key actions, with verified focus and
      // an actual empty-value read at insertion admission. Unsupported selection
      // fails this input; it never falls back to a destructive deletion loop.
      failure = await this.textInputStep(command, task, frame, progress, TextInputStep.SelectAll, true, false, undefined,
        () => this.driver.triggerCombineKeys(keyCode.KeyCode.KEYCODE_CTRL_LEFT, keyCode.KeyCode.KEYCODE_A));
      if (failure) { return failure; }
      failure = await this.textInputStep(command, task, frame, progress, TextInputStep.Delete, true, false, undefined,
        () => this.driver.triggerKey(keyCode.KeyCode.KEYCODE_DEL));
      if (failure) { return failure; }
    }
    if (text.length > 0 || !params.replace) {
      failure = await this.textInputStep(command, task, frame, progress, TextInputStep.Insert, true, true, params.replace ? '' : undefined,
        (state: TextInputState) => {
          // This admission just proved an empty editor. Asking UiTest to append
          // would move to its end and add another SDK focus delay; only an
          // actual append needs that cursor movement.
          return this.driver.inputText({ x: Math.round((state.bounds[0] + state.bounds[2]) / 2),
            y: Math.round((state.bounds[1] + state.bounds[3]) / 2) }, text, { addition: !params.replace });
        });
      if (failure) { return failure; }
    }
    // UiTest does not expose whether TextInput.getText is the entered value or
    // a system password mask. A completed input therefore proves native API
    // completion and the unchanged target, not plaintext equality. Actual
    // values and business effects belong to the author's explicit assertions.
    // Insertion admission already reads the empty value after deletion. A
    // clear-only operation consumes no insertion, so its final read proves it.
    failure = await this.textInputReadback(command, task, frame, progress, TextInputStep.VerifyFinal,
      params.replace && text.length === 0 ? '' : undefined);
    if (failure) { return failure; }
    return this.completion('completed', 'text_input_completed_target_verified');
  }
  private speed(distance: number, durationMs?: number): number {
    if (durationMs === undefined) { return 600; }
    const speed = Math.round(distance * 1000 / durationMs);
    // UiTest silently substitutes 600 outside this range. Reject before input
    // instead of accepting a caller duration the platform cannot represent.
    if (!Number.isInteger(durationMs) || durationMs < 10 || durationMs > 10000 || speed < 200 || speed > 40000) { throw new Error('requested gesture duration unsupported by UiTest'); }
    return speed;
  }
  private async launchAbility(command: NativeCommand, task: ExecutionTask, app: string, shell: string, backgroundCompleted: boolean = false): Promise<OperationCompletion> {
    let result: abilityDelegatorRegistry.ShellCmdResult | undefined;
    let dispatched = false;
    try {
      const delegator = abilityDelegatorRegistry.getAbilityDelegator();
      await this.session.step(task, async () => {
        dispatched = true;
        result = await delegator.executeShellCommand(shell, 10);
      });
    } catch (error) {
      if (!dispatched && backgroundCompleted) { return this.completion( 'failed', 'aa_start_not_dispatched_after_completed_background'); }
      throw new Error('aa_start_completion_unconfirmed');
    }
    const completion = abilityCommandCompletion(result, 'launch');
    if (completion !== 'completed') {
      console.error('VILOX_ABILITY_COMMAND_FAILURE ' + JSON.stringify({ requestId: command.requestId,
        operation: 'launch', exitCode: result?.exitCode, stdResult: result?.stdResult }));
    }
    if (completion === 'unconfirmed') { task.inFlight = true; throw new Error('aa_start_completion_unconfirmed'); }
    // Only a confirmed tool completion permits errors from subsequent pure
    // reads to report an SDK failure. Unconfirmed shell completion requires
    // replacement of the owned executor.
    if (completion === 'failed') { return this.completion( 'failed', 'aa_start_completed_error'); }
    let basis = 'aa_start_completed_foreground_read_failed';
    try { basis = await awaitAbilityForeground(this.driver, app, () => this.session.check(task)); }
    catch (error) { /* A failed pure read cannot erase confirmed aa completion. */ }
    return this.completion( basis === 'aa_start_completed_target_foreground' ? 'completed' : 'failed', basis);
  }
  private async executeOwned(command: NativeCommand, task: ExecutionTask): Promise<OperationCompletion> {
    const p = command.params as Params;
    if (p.visualGuard !== undefined && (command.operation !== 'tap' || p.selector !== undefined)) { return this.completion( 'rejected', 'visual_guard_invalid'); }
    if (command.sessionId !== this.session.id || this.session.status().state !== 'running') { return this.completion( 'rejected', 'sessionId changed before execution'); }
    if (this.allowed.indexOf(p.app) < 0) { return this.completion( 'rejected', 'App outside explicit bootstrap scope'); }
    if (command.operation === 'terminate') {
      if (!/^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z0-9_]+)+$/.test(p.app)) { return this.completion( 'rejected', 'invalid_App_identity'); }
      let result: abilityDelegatorRegistry.ShellCmdResult | undefined;
      const delegator = abilityDelegatorRegistry.getAbilityDelegator();
      await this.session.step(task, async () => {
        result = await delegator.executeShellCommand('aa force-stop ' + p.app, 10);
      });
      const completion = abilityCommandCompletion(result, 'terminate');
      if (completion !== 'completed') {
        console.error('VILOX_ABILITY_COMMAND_FAILURE ' + JSON.stringify({ requestId: command.requestId,
          operation: 'terminate', exitCode: result?.exitCode, stdResult: result?.stdResult }));
      }
      if (completion === 'unconfirmed') { task.inFlight = true; throw new Error('aa_force_stop_completion_unconfirmed'); }
      return this.completion( completion === 'completed' ? 'completed' : 'failed', 'aa_force_stop_completed');
    }
    if (command.operation === 'launch') {
      if (!p.abilityName || !/^[A-Za-z0-9_.$]+$/.test(p.abilityName)) { return this.completion( 'rejected', 'explicit ability name required'); }
      const shell = abilityLaunchCommand(p.app, p.abilityName, p.arguments);
      return this.launchAbility(command, task, p.app, shell);
    }
    const frame = this.frames.find((source: NodeFrame) => source.sequence === command.observation?.captureSeq && source.app === p.app && source.sessionId === command.sessionId);
    if (!frame || command.observation?.appContext !== frame.app) { return this.completion( 'rejected', 'capture identity unavailable'); }
    const window = await this.driver.findWindow({ bundleName: p.app, focused: true });
    if (!window || command.observation?.sessionId !== this.session.id) { return this.completion( 'rejected', 'stale App context'); }
    const currentSize = await this.driver.getDisplaySize();
    const viewport = command.observation?.viewport as Viewport;
    if (!viewport || currentSize.x !== viewport.physicalSize[0] || currentSize.y !== viewport.physicalSize[1]) { return this.completion( 'rejected', 'geometry changed'); }
      switch (command.operation) {
        case 'tap':
          if (p.x !== undefined && p.y !== undefined) { if (!Number.isFinite(p.x) || !Number.isFinite(p.y) || p.x < 0 || p.y < 0 || p.x >= frame.width || p.y >= frame.height) { return this.completion( 'rejected', 'coordinates outside capture'); } await this.dispatchCurrent(command, task, frame, () => this.driver.click(Math.floor(p.x!), Math.floor(p.y!))); }
          else { const component = await this.find(p.selector, command); await this.dispatchCurrent(command, task, frame, () => component.click()); }
          break;
        case 'type': {
          if (p.text === undefined) { return this.completion( 'rejected', 'text missing'); }
          const selected = frame.nodes.filter((node: UINode) => node.nodeId === p.selector?.nodeId);
          if (selected.length !== 1 || selected[0].editable !== true) { return this.completion( 'rejected', 'native_editable_target_unverified'); }
          return this.inputText(command, task, frame);
        }
        case 'key': if (p.key === 'Back') { await this.dispatchCurrent(command, task, frame, () => this.driver.pressBack()); } else if (p.key === 'Escape') { await this.dispatchCurrent(command, task, frame, () => this.driver.triggerKey(keyCode.KeyCode.KEYCODE_ESCAPE)); } else if (p.key === 'Enter') { await this.dispatchCurrent(command, task, frame, () => this.driver.triggerKey(keyCode.KeyCode.KEYCODE_ENTER)); } else if (p.key === 'Backspace') { await this.dispatchCurrent(command, task, frame, () => this.driver.triggerKey(keyCode.KeyCode.KEYCODE_DEL)); } else { return this.completion( 'rejected', 'key unsupported'); } break;
        case 'swipe': case 'gesture': case 'drag': {
          if (!p.from || !p.to || p.from.length !== 2 || p.to.length !== 2 || !p.from.concat(p.to).every((n: number) => Number.isFinite(n)) || p.from[0] < 0 || p.from[0] >= currentSize.x || p.to[0] < 0 || p.to[0] >= currentSize.x || p.from[1] < 0 || p.from[1] >= currentSize.y || p.to[1] < 0 || p.to[1] >= currentSize.y) { return this.completion( 'rejected', 'gesture malformed'); }
          // UiTest's message API requires nonnegative integer pixels. Use the
          // containing pixel after validating the original capture coordinates;
          // rounding could move a valid point onto the excluded display edge.
          const from = p.from.map((n: number) => Math.floor(n));
          const to = p.to.map((n: number) => Math.floor(n));
          const speed = this.speed(Math.hypot(to[0] - from[0], to[1] - from[1]), p.durationMs);
          await this.dispatchCurrent(command, task, frame, () => command.operation === 'drag' ? this.driver.drag(from[0], from[1], to[0], to[1], speed) : this.driver.swipe(from[0], from[1], to[0], to[1], speed));
          break;
        }
        case 'pinch': {
          if (p.scale === undefined || !Number.isFinite(p.scale) || p.scale < 0.2 || p.scale > 5) { return this.completion( 'rejected', 'pinch malformed'); }
          let box: Array<number> = [0, 0, frame.width, frame.height];
          let center = p.center;
          if (p.selector) {
            await this.find(p.selector, command);
            const matches = frame.nodes.filter((node: UINode) => node.nodeId === p.selector!.nodeId);
            if (matches.length !== 1) { return this.completion( 'rejected', 'pinch capture target unavailable'); }
            box = matches[0].bounds;
            center = [(box[0] + box[2]) / 2, (box[1] + box[3]) / 2];
          }
          if (!center || center.length !== 2 || !center.every((n: number) => Number.isFinite(n))) { return this.completion( 'rejected', 'pinch target or center required'); }
          const cx = center[0]; const cy = center[1]; const scale = p.scale;
          if (cx < 0 || cy < 0 || cx >= frame.width || cy >= frame.height) { return this.completion( 'rejected', 'pinch center outside capture'); }
          const radius = Math.floor(Math.min(cx - box[0] - 1, box[2] - cx - 1) / Math.max(1, scale));
          if (radius < 2) { return this.completion( 'rejected', 'pinch span outside capture'); }
          const endRadius = Math.max(1, Math.round(radius * scale));
          const speed = this.speed(Math.abs(endRadius - radius), p.durationMs);
          const pointers = await this.driver.createPointers([
            [{ x: Math.round(cx - radius), y: Math.round(cy) }, { x: Math.round(cx - endRadius), y: Math.round(cy) }],
            [{ x: Math.round(cx + radius), y: Math.round(cy) }, { x: Math.round(cx + endRadius), y: Math.round(cy) }]
          ]);
          await this.dispatchCurrent(command, task, frame, async () => {
            if (!(await pointers.inject(speed))) { throw new Error('multi-pointer completion unconfirmed'); }
          });
          break;
        }
        case 'background': {
          if (p.durationMs !== undefined && (!Number.isInteger(p.durationMs) || p.durationMs < 0 || p.durationMs > 10000 || p.launchType !== 'singleton' || !p.abilityName || !/^[A-Za-z0-9_.$]+$/.test(p.abilityName))) { return this.completion( 'rejected', 'declared singleton foreground ability and bounded duration required'); }
          const shell = p.durationMs === undefined ? '' : abilityLaunchCommand(p.app, p.abilityName!, p.arguments);
          await this.dispatchCurrent(command, task, frame, () => this.driver.pressHome());
          const focus = await awaitAbilityBackground(this.driver, p.app, () => this.session.check(task));
          if (focus.status !== 'confirmed') {
            console.error('VILOX_BACKGROUND_FAILURE ' + JSON.stringify({ requestId: command.requestId, status: focus.status }));
            return this.completion('failed', 'home_completed_background_' + focus.status);
          }
          const background = focus.bundleName!;
          if (p.durationMs !== undefined) {
            const now = (): number => systemDateTime.getUptime(systemDateTime.TimeType.STARTUP, false);
            const deadline = now() + p.durationMs;
            while (now() < deadline && this.session.status().state === 'running') { await new Promise<void>((resolve: () => void) => setTimeout(resolve, Math.min(50, Math.max(0, deadline - now())))); }
            if (command.sessionId !== this.session.id || this.session.status().state !== 'running') { return this.completion( 'failed', 'sessionId changed after confirmed background; foreground not dispatched'); }
            let unchanged = false;
            try {
              const current = await this.driver.findWindow({ focused: true });
              if (!current) { throw new Error('background native window unavailable'); }
              unchanged = await current.getBundleName() === background;
            } catch (error) { return this.completion( 'failed', 'background_completed_context_read_failed'); }
            if (!unchanged) { return this.completion( 'failed', 'background_completed_context_changed'); }
            if (command.sessionId !== this.session.id || this.session.status().state !== 'running') { return this.completion( 'failed', 'sessionId changed after confirmed background; foreground not dispatched'); }
            return this.launchAbility(command, task, p.app, shell, true);
          }
          break;
        }
        default: return this.completion( 'rejected', 'tool receipt required or operation unsupported');
      }
        return this.completion( 'completed', 'uitest_operation_promise_completed');
  }
}
