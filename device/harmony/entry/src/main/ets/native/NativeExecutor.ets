import { NativeReadAbandoned } from './NativeUiTest';
import { UiTestBackend, NativeComponentHandle, AccessibilityScope } from './UiTestBackend';
import keyCode from '@ohos.multimodalInput.keyCode';
import { abilityDelegatorRegistry } from '@kit.TestKit';
import util from '@ohos.util';
import image from '@ohos.multimedia.image';
import { Capability, NativeCandidate, NativeCaptureEvidence, NativeCommand, Receipt, UINode } from '../protocol/Generated';
import { Journal } from './Journal';
import { abilityLaunchCommand, abilityLaunchCompletion } from './AbilityLaunch';
import { awaitAbilityForeground } from './AbilityForeground';
import { VisualGuardValue, visualGuardBounds } from './VisualGuard';
import { LayoutCapture, LayoutIdentity, parseNativeLayout, sameLayoutIdentity } from './NativeLayout';
import { CaptureStage, NativeAPIFailure, NativeObservationFailure, ObservationFailureCode } from './NativeReadError';
import { TextInputGuard, TextInputStep, TextInputCheck, TextInputReadAPI, TextInputFailureBasis } from './TextInputGuard';
import { ProtectedKeyStroke, protectedKeyPlan } from './ProtectedInputPlan';
interface Selector { nodeId: string; }
interface Params { app: string; abilityName?: string; launchType?: string; arguments?: Record<string, string>; selector?: Selector; text?: string; replace?: boolean; key?: string; x?: number; y?: number; from?: Array<number>; to?: Array<number>; center?: Array<number>; scale?: number; durationMs?: number; visualGuard?: VisualGuardValue; }
interface Viewport { physicalSize: Array<number>; logicalSize: Array<number>; orientation: string; transform: Array<number>; }
interface NodeFrame { sequence: string; app: string; epoch: string; rotation: number; width: number; height: number; nodes: Array<UINode>; identities: Array<LayoutIdentity>; png: ArrayBuffer; }
interface Capture { treeStructure: string; treeComplete: boolean; tree: Array<UINode>; screenshot: string; appContext: string; viewport: Viewport; captureSeq: string; providerInstance: string; epoch: string; capture: NativeCaptureEvidence; }
interface PendingCapture { frame: NodeFrame; capture: Capture; }
interface TextInputState { component: NativeComponentHandle; text: string; bounds: Array<number>; }
interface TextInputProgress { completed: boolean; lastCompletedStep: TextInputStep; }
export class NativeExecutor {
  private driver: UiTestBackend;
  private seq: number = 0;
  private width: number = 0;
  private height: number = 0;
  private busy: boolean = false;
  private frames: Array<NodeFrame> = [];
  private frameBytes: number = 0;
  private journal: Journal;
  private allowed: Array<string>;
  private observedApp?: string;
  constructor(journal: Journal, allowed: Array<string>, driver: UiTestBackend) {
    this.journal = journal; this.allowed = allowed; this.driver = driver;
  }
  // Foreground identity is a read fact, not an actionable capture. WebView
  // ownership verification must not repeatedly rebuild trees and PNG frames.
  async appContext(expectedEpoch: string): Promise<string> {
    if (this.busy) { throw new Error('native lane busy'); }
    this.busy = true;
    try {
      if (expectedEpoch !== this.journal.epoch) { throw new Error('native epoch changed'); }
      const app = this.observedApp;
      if (app === undefined || !this.allowed.includes(app)) { throw new Error('observed App context required'); }
      // Both constraints are matched against one fresh platform window
      // inventory. The last published App is only the query subject: a stale
      // observation cannot become a positive foreground fact by itself.
      const window = await this.driver.findWindow({ focused: true, bundleName: app });
      if (expectedEpoch !== this.journal.epoch) { throw new Error('native App context changed'); }
      return window === null ? 'unknown' : app;
    } finally {
      // Lower-version HTTP reads still need the real cleaner barrier; direct
      // public reads have already awaited their issued SDK call to completion.
      await this.driver.cleanup(true);
      this.busy = false;
    }
  }
  capabilities(): Record<string, Capability> {
    const result: Record<string, Capability> = {};
    for (const operation of ['tap', 'type', 'key', 'swipe', 'gesture', 'drag', 'pinch', 'background', 'launch']) {
      const capability: Capability = { operation: operation, status: 'available', protocolVersion: '1.0.0', certaintyMode: 'device_journal', basis: 'Initialized UiTest executor exposes this operation; each input requires its own durable terminal receipt' };
      if (operation === 'key') { capability.supportedKeys = ['Enter', 'Backspace', 'Escape', 'Back']; }
      result[operation] = capability;
    }
    return result;
  }
  // Candidate facts guide a later full observation. They grant no input
  // authority and never enter the retained capture/frame ledger.
  async candidate(current?: () => void): Promise<NativeCandidate> {
    if (current) { current(); }
    if (this.busy) { throw new NativeObservationFailure(ObservationFailureCode.Busy); }
    this.busy = true;
    const driver = current === undefined ? this.driver : this.driver.forObservation(current);
    let stage: CaptureStage = CaptureStage.Window;
    let failure: NativeObservationFailure | undefined;
    let candidate: NativeCandidate | undefined;
    try {
      const epoch = this.journal.epoch;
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
      const after = await driver.findWindow({ focused: true });
      if (current) { current(); }
      if (!after) { throw new NativeObservationFailure(ObservationFailureCode.CaptureChanged, CaptureStage.FinalRead); }
      const finalSize = await driver.getDisplaySize();
      if (current) { current(); }
      const finalApp = await after.getBundleName();
      if (current) { current(); }
      const finalRotation = await driver.getDisplayRotation();
      if (current) { current(); }
      if (!Number.isSafeInteger(finalSize.x) || !Number.isSafeInteger(finalSize.y) || finalSize.x < 1 || finalSize.y < 1 ||
          typeof finalApp !== 'string' || finalApp.length === 0 || !Number.isInteger(finalRotation) || finalRotation < 0 || finalRotation > 3) { throw new Error('display context unavailable'); }
      if (finalApp !== app || epoch !== this.journal.epoch || rotation !== finalRotation || finalSize.x !== size.x || finalSize.y !== size.y) {
        throw new NativeObservationFailure(ObservationFailureCode.CaptureChanged, CaptureStage.FinalRead);
      }
      const viewport: Viewport = { physicalSize: [size.x, size.y], logicalSize: [size.x, size.y], orientation: size.x > size.y ? 'landscape' : 'portrait', transform: [1, 0, 0, 1, 0, 0] };
      candidate = { captureSeq: sequence, epoch: epoch, providerInstance: this.journal.providerInstance,
        appContext: app, viewport: viewport, tree: layout.tree, treeStructure: 'hierarchical', treeComplete: true,
        source: { journalInstanceId: this.journal.journalInstance, controllerBinding: this.journal.controller } };
    } catch (error) {
      if (error instanceof NativeReadAbandoned) { throw error; }
      failure = error instanceof NativeObservationFailure ? error : new NativeObservationFailure(ObservationFailureCode.CaptureFailed, stage, error);
      if (failure.diagnostics.length === 0) { failure.recordStage(stage); }
      throw failure;
    } finally {
      try { await this.driver.cleanup(true); }
      catch (error) {
        if (failure) { failure.recordStage(CaptureStage.Cleanup, error); throw failure; }
        else { throw new NativeObservationFailure(ObservationFailureCode.CaptureFailed, CaptureStage.Cleanup, error); }
      }
      // A cleaner rejection cannot prove that the shared native lane drained.
      this.busy = false;
    }
    if (current) { current(); }
    if (candidate === undefined) { throw new NativeObservationFailure(ObservationFailureCode.CaptureFailed, CaptureStage.FinalRead); }
    try {
      if (candidate.epoch !== this.journal.epoch) { throw new NativeObservationFailure(ObservationFailureCode.CaptureChanged, CaptureStage.FinalRead); }
    } catch (error) {
      if (error instanceof NativeObservationFailure) { throw error; }
      throw new NativeObservationFailure(ObservationFailureCode.CaptureFailed, CaptureStage.FinalRead, error);
    }
    this.seq++;
    this.observedApp = candidate.appContext;
    return candidate;
  }
  async observe(current?: () => void): Promise<Capture> {
    if (current) { current(); }
    if (this.busy) { throw new NativeObservationFailure(ObservationFailureCode.Busy); }
    this.busy = true;
    const driver = current === undefined ? this.driver : this.driver.forObservation(current);
    let stage: CaptureStage = CaptureStage.Window;
    let failure: NativeObservationFailure | undefined;
    let pending: PendingCapture | undefined;
    try {
    const epoch = this.journal.epoch;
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
    const layout = await this.layout(app, sequence, size.x, size.y, driver);
    if (current) { current(); }
    stage = CaptureStage.Screenshot;
    const png = await this.screenshot(driver);
    if (current) { current(); }
    stage = CaptureStage.FinalRead;
    const finalLayout = await this.layout(app, sequence, size.x, size.y, driver);
    if (current) { current(); }
    stage = CaptureStage.Screenshot;
    const screenshot = new util.Base64Helper().encodeToStringSync(new Uint8Array(png));
    stage = CaptureStage.FinalRead;
    const after = await driver.findWindow({ focused: true });
    if (current) { current(); }
    if (!after) { throw new NativeObservationFailure(ObservationFailureCode.CaptureChanged, CaptureStage.FinalRead); }
    const finalSize = await driver.getDisplaySize();
    if (current) { current(); }
    if (await after.getBundleName() !== app || epoch !== this.journal.epoch || rotation !== await driver.getDisplayRotation() || finalSize.x !== size.x || finalSize.y !== size.y) { throw new Error('capture application, geometry or epoch changed'); }
    if (current) { current(); }
    // Serialize the tree once. Serializing both its flat index and recursive
    // children would expand every descendant again for each ancestor.
    if (JSON.stringify(layout.tree) !== JSON.stringify(finalLayout.tree) || JSON.stringify(layout.identities) !== JSON.stringify(finalLayout.identities)) { throw new NativeObservationFailure(ObservationFailureCode.CaptureChanged); }
    const viewport: Viewport = { physicalSize: [size.x, size.y], logicalSize: [size.x, size.y], orientation: size.x > size.y ? 'landscape' : 'portrait', transform: [1, 0, 0, 1, 0, 0] };
    const capture: NativeCaptureEvidence = { method: 'harmony-uitest-bookends-v1', source: { journalInstanceId: this.journal.journalInstance, controllerBinding: this.journal.controller }, peerTree: finalLayout.tree };
    pending = {
      frame: { sequence: sequence, app: app, epoch: epoch, rotation: rotation, width: size.x, height: size.y, nodes: layout.nodes, identities: layout.identities, png: png },
      capture: { treeStructure: 'hierarchical', treeComplete: true, tree: layout.tree, screenshot: screenshot, appContext: app, viewport: viewport, captureSeq: sequence, providerInstance: this.journal.providerInstance, epoch: epoch, capture: capture }
    };
    } catch (error) {
      if (error instanceof NativeReadAbandoned) { throw error; }
      failure = error instanceof NativeObservationFailure ? error : new NativeObservationFailure(ObservationFailureCode.CaptureFailed, stage, error);
      if (failure.diagnostics.length === 0) { failure.recordStage(stage); }
      throw failure;
    } finally {
      try { await this.driver.cleanup(true); }
      catch (error) {
        if (failure) { failure.recordStage(CaptureStage.Cleanup, error); throw failure; }
        else { throw new NativeObservationFailure(ObservationFailureCode.CaptureFailed, CaptureStage.Cleanup, error); }
      }
      // A rejected cleaner is not proof that the serialized native lane has
      // drained. Keep admission closed until preparation recovery owns it.
      this.busy = false;
    }
    // Cleanup can itself outlive the client. Do not retain a capture or advance
    // its sequence until every actual read and its cleanup has completed.
    if (current) { current(); }
    if (pending === undefined) { throw new Error('native capture unavailable'); }
    this.seq++;
    this.observedApp = pending.frame.app;
    this.width = pending.frame.width; this.height = pending.frame.height;
    this.frames.push(pending.frame);
    this.frameBytes += pending.frame.png.byteLength;
    while (this.frames.length > 8 || this.frameBytes > 64 * 1024 * 1024) { this.frameBytes -= this.frames.shift()!.png.byteLength; }
    return pending.capture;
  }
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
    const source = this.frames.find((frame: NodeFrame) => frame.sequence === command.observation?.captureSeq && frame.app === command.observation?.appContext && frame.epoch === command.epoch);
    if (!source || !selector || !selector.nodeId || Object.keys(selector).length !== 1) { throw new Error('capture-local selector required'); }
    const matches = source.nodes.filter((node: UINode) => node.nodeId === selector.nodeId);
    if (matches.length !== 1 || !matches[0].enabled || !matches[0].visible) { throw new Error('selector must match one visible enabled node'); }
    const expected = matches[0];
    const identity = source.identities[source.nodes.indexOf(expected)];
    if (source.identities.filter((value: LayoutIdentity) => sameLayoutIdentity(identity, value)).length !== 1) { throw new Error('captured native target identity ambiguous'); }
    const before = await this.layout(source.app, source.sequence, source.width, source.height);
    this.currentTarget(before, identity, expected);
    // This selector is the captured numeric accessibility ID. UiTest
    // retains the returned widget's native hash and
    // window identity through its eventual click/inputText dispatch.
    const targets = await this.driver.findComponents(identity.accessibilityId, source.app, () => {
      if (command.epoch !== this.journal.epoch) { throw new Error('native epoch changed during lookup'); }
    });
    if (targets.length !== 1) { throw new Error('native accessibility binding is absent or ambiguous'); }
    const target = targets[0];
    if (String(await target.getId()) !== identity.accessibilityId || await target.getKey() !== expected.id ||
        await target.getType() !== expected.class || await target.getText() !== expected.text ||
        !(await target.isEnabled()) || await target.isClickable() !== expected.clickable ||
        await target.isScrollable() !== expected.scrollable || await target.isSelected() !== expected.selected ||
        await target.isFocused() !== expected.focused) { throw new Error('bound native target changed'); }
    const after = await this.layout(source.app, source.sequence, source.width, source.height);
    this.currentTarget(after, identity, expected);
    return target;
  }
  private accessibilityCount(layout: LayoutCapture, id: string): number {
    return this.driver.accessibilityScope() === AccessibilityScope.AllWindows ? layout.accessibilityCounts[id] :
      layout.identities.filter((value: LayoutIdentity) => value.accessibilityId === id).length;
  }
  private currentTarget(layout: LayoutCapture, identity: LayoutIdentity, expected: UINode): void {
    const indices: Array<number> = [];
    for (let index = 0; index < layout.identities.length; index++) {
      if (sameLayoutIdentity(identity, layout.identities[index])) { indices.push(index); }
    }
    if (indices.length !== 1 || this.accessibilityCount(layout, identity.accessibilityId) !== 1) { throw new Error('captured native identity disappeared or became ambiguous'); }
    const actual = layout.nodes[indices[0]];
    // The public node ID is a capture position and can change when siblings
    // appear. Only this comparison copy gets the old position; identity is
    // already established independently by the platform tuple above.
    actual.nodeId = expected.nodeId;
    if (JSON.stringify(actual) !== JSON.stringify(expected)) { throw new Error('captured native target facts changed'); }
  }
  async execute(command: NativeCommand, admitted: Receipt): Promise<Receipt> {
    if (this.busy) { return this.journal.finish(admitted, 'rejected_before_effect', 'native_lane_busy'); }
    this.busy = true;
    let started = false;
    let unresolved = false;
    try { return await this.executeOwned(command, admitted, () => { started = true; }); }
    catch (error) {
      // Locator, window and geometry reads do not dispatch input. Only those
      // failures can be classified as rejected. A native Promise rejection after
      // dispatch retains in_flight and its last active-contact journal state.
      if (!started) { return this.journal.finish(admitted, 'rejected_before_effect', 'native precondition rejected before dispatch'); }
      unresolved = true;
      throw new Error('native dispatch completion unconfirmed');
    } finally { if (!unresolved) { try { await this.driver.cleanup(); } finally { this.busy = false; } } }
  }
  private async dispatchCurrent(command: NativeCommand, admitted: Receipt, frame: NodeFrame, started: () => void, action: () => Promise<void>): Promise<void> {
    await this.validateVisualGuard(command, frame);
    const window = await this.driver.findWindow({ focused: true });
    if (!window) { throw new Error('focused native window unavailable before dispatch'); }
    const size = await this.driver.getDisplaySize();
    const rotation = await this.driver.getDisplayRotation();
    if (await window.getBundleName() !== frame.app || frame.width !== size.x || frame.height !== size.y || frame.rotation !== rotation) { throw new Error('native context changed before dispatch'); }
    await this.journal.dispatch(admitted, command.epoch, true, () => { started(); return action(); });
  }
  private async textInputRead<T>(read: Promise<T>, epoch: string, guard: TextInputGuard): Promise<T> {
    const value = await read;
    if (epoch !== this.journal.epoch) { guard.expect(false, TextInputCheck.Epoch); }
    return value;
  }
  private async textInputState(command: NativeCommand, frame: NodeFrame, focused: boolean, requiresStableBounds: boolean,
    guard: TextInputGuard): Promise<TextInputState> {
    const driver = this.driver;
    const params = command.params as Params;
    const index = frame.nodes.findIndex((node: UINode) => node.nodeId === params.selector?.nodeId);
    guard.expect(index >= 0, TextInputCheck.CaptureTarget);
    guard.reading(TextInputCheck.Epoch, TextInputReadAPI.Epoch);
    guard.expect(command.epoch === this.journal.epoch, TextInputCheck.Epoch);
    const expected = frame.nodes[index];
    const identity = frame.identities[index];
    // Official findComponents waits for UI steady before fetching its handle.
    // Read the first tree after that lookup, so its unavoidable wait cannot
    // invalidate a tree sampled before focus/keyboard layout has settled.
    // Both tree bookends still require the original captured identity; the
    // freshly acquired handle grants no input authority on its own.
    guard.reading(TextInputCheck.ComponentLookup, TextInputReadAPI.ComponentLookup);
    const targets = await this.textInputRead(driver.findComponents(identity.accessibilityId, frame.app, () => {
      if (command.epoch !== this.journal.epoch) { guard.expect(false, TextInputCheck.Epoch); }
    }), command.epoch, guard);
    guard.expect(targets.length === 1, TextInputCheck.ComponentUnique);
    const component = targets[0];
    guard.reading(TextInputCheck.Layout, TextInputReadAPI.Layout);
    const layout = parseNativeLayout(await this.textInputRead(driver.layout(), command.epoch, guard), frame.app, frame.sequence, frame.width, frame.height, driver.accessibilityScope() === AccessibilityScope.AllWindows);
    const indices: Array<number> = [];
    for (let offset = 0; offset < layout.identities.length; offset++) {
      if (sameLayoutIdentity(identity, layout.identities[offset])) { indices.push(offset); }
    }
    guard.expect(indices.length === 1, TextInputCheck.Identity);
    guard.expect(this.accessibilityCount(layout, identity.accessibilityId) === 1, TextInputCheck.AccessibilityUnique);
    const current = layout.nodes[indices[0]];
    // Only the captured tuple identifies the target. Each stage gets a fresh
    // SDK handle instead of reusing one after a completed UI mutation.
    guard.expect(current.id === expected.id, TextInputCheck.TreeID);
    guard.expect(current.class === expected.class, TextInputCheck.TreeType);
    guard.expect(current.editable === true, TextInputCheck.Editable);
    guard.expect(current.enabled, TextInputCheck.TreeEnabled);
    guard.expect(!!current.visible, TextInputCheck.Visible);
    guard.reading(TextInputCheck.ComponentID, TextInputReadAPI.ComponentID);
    guard.expect(String(await this.textInputRead(component.getId(), command.epoch, guard)) === identity.accessibilityId, TextInputCheck.ComponentID);
    guard.reading(TextInputCheck.ComponentKey, TextInputReadAPI.ComponentKey);
    guard.expect(await this.textInputRead(component.getKey(), command.epoch, guard) === expected.id, TextInputCheck.ComponentKey);
    guard.reading(TextInputCheck.ComponentType, TextInputReadAPI.ComponentType);
    guard.expect(await this.textInputRead(component.getType(), command.epoch, guard) === expected.class, TextInputCheck.ComponentType);
    guard.reading(TextInputCheck.ComponentEnabled, TextInputReadAPI.ComponentEnabled);
    guard.expect(!!(await this.textInputRead(component.isEnabled(), command.epoch, guard)), TextInputCheck.ComponentEnabled);
    guard.reading(TextInputCheck.ValueType, TextInputReadAPI.ComponentText);
    const text = await this.textInputRead(component.getText(), command.epoch, guard);
    guard.expect(typeof text === 'string', TextInputCheck.ValueType);
    guard.expect(text === current.text, TextInputCheck.TreeValue);
    guard.expect(current.bounds[2] > current.bounds[0], TextInputCheck.BoundsWidth);
    guard.expect(current.bounds[3] > current.bounds[1], TextInputCheck.BoundsHeight);
    // Rebind neither the expected tuple nor its source frame. Bookend the
    // lookup and handle reads to reject ID reuse, reparenting or concurrent
    // edits visible across those reads.
    guard.reading(TextInputCheck.BindingLayout, TextInputReadAPI.Layout);
    const after = parseNativeLayout(await this.textInputRead(driver.layout(), command.epoch, guard), frame.app, frame.sequence, frame.width, frame.height, driver.accessibilityScope() === AccessibilityScope.AllWindows);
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
    const window = await this.textInputRead(driver.findWindow({ focused: true }), command.epoch, guard);
    if (!window) { throw new NativeAPIFailure(undefined, 'Driver.findWindow'); }
    guard.reading(TextInputCheck.DisplaySize, TextInputReadAPI.DisplaySize);
    const size = await this.textInputRead(driver.getDisplaySize(), command.epoch, guard);
    guard.reading(TextInputCheck.Rotation, TextInputReadAPI.Rotation);
    const rotation = await this.textInputRead(driver.getDisplayRotation(), command.epoch, guard);
    guard.reading(TextInputCheck.Foreground, TextInputReadAPI.Foreground);
    guard.expect(await this.textInputRead(window.getBundleName(), command.epoch, guard) === frame.app, TextInputCheck.Foreground);
    guard.expect(size.x === frame.width, TextInputCheck.Width);
    guard.expect(size.y === frame.height, TextInputCheck.Height);
    guard.expect(rotation === frame.rotation, TextInputCheck.Rotation);
    if (focused) {
      guard.expect(!!current.focused, TextInputCheck.TreeFocus);
      guard.reading(TextInputCheck.ComponentFocus, TextInputReadAPI.ComponentFocus);
      guard.expect(!!(await this.textInputRead(component.isFocused(), command.epoch, guard)), TextInputCheck.ComponentFocus);
    }
    guard.reading(TextInputCheck.Epoch, TextInputReadAPI.Epoch);
    guard.expect(command.epoch === this.journal.epoch, TextInputCheck.Epoch);
    // Coordinate effects need one stable point. Key events and pure readback
    // require the same focused target and value, but do not consume its position.
    if (requiresStableBounds) {
      guard.expect(verified.bounds.every((value: number, index: number) => value === current.bounds[index]), TextInputCheck.BindingBounds);
    }
    return { component: component, text: text, bounds: verified.bounds };
  }
  private textInputFailure(admitted: Receipt, progress: TextInputProgress, basis: string): Receipt {
    return this.journal.finish(admitted, progress.completed ? 'native_settled_error' : 'rejected_before_effect', basis);
  }
  private async textInputStep(command: NativeCommand, admitted: Receipt, frame: NodeFrame,
    progress: TextInputProgress, started: () => void, step: TextInputStep, focused: boolean, requiresStableBounds: boolean, requiredText: string | undefined,
    action: (state: TextInputState) => Promise<void>): Promise<Receipt | undefined> {
    const guard = new TextInputGuard(step, progress.lastCompletedStep);
    let state: TextInputState;
    try {
      state = await this.textInputState(command, frame, focused, requiresStableBounds, guard);
      if (requiredText !== undefined) { guard.expect(state.text === requiredText, TextInputCheck.RequiredValue); }
    } catch (error) { return this.textInputFailure(admitted, progress, guard.terminalBasis(TextInputFailureBasis.Precondition, error)); }
    let dispatched = false;
    guard.reading(TextInputCheck.DispatchFence, TextInputReadAPI.DispatchFence);
    try {
      await this.journal.dispatch(admitted, command.epoch, true, () => {
        dispatched = true;
        started();
        return action(state);
      });
    } catch (error) {
      if (dispatched) { throw new Error('text input dispatch completion unconfirmed'); }
      return this.textInputFailure(admitted, progress, guard.terminalBasis(TextInputFailureBasis.Fenced, error));
    }
    // A pure read failure after this point cannot erase confirmed completion.
    // Failure to persist this progress still propagates as an unknown input.
    this.journal.progress(admitted, false);
    progress.completed = true;
    progress.lastCompletedStep = step;
    return undefined;
  }
  private async textInputReadback(command: NativeCommand, admitted: Receipt, frame: NodeFrame,
    progress: TextInputProgress, step: TextInputStep, expected: string | undefined): Promise<Receipt | undefined> {
    const guard = new TextInputGuard(step, progress.lastCompletedStep);
    let state: TextInputState;
    try { state = await this.textInputState(command, frame, true, false, guard); }
    catch (error) { return this.textInputFailure(admitted, progress, guard.terminalBasis(TextInputFailureBasis.Readback, error)); }
    try { if (expected !== undefined) { guard.expect(state.text === expected, TextInputCheck.ReadbackValue); } }
    catch (error) { return this.textInputFailure(admitted, progress, guard.terminalBasis(TextInputFailureBasis.Mismatch)); }
    progress.lastCompletedStep = step;
    return undefined;
  }
  private async inputText(command: NativeCommand, admitted: Receipt, frame: NodeFrame, started: () => void,
    protectedPlan?: Array<ProtectedKeyStroke>): Promise<Receipt> {
    const params = command.params as Params;
    const text = params.text!;
    const progress: TextInputProgress = { completed: false, lastCompletedStep: TextInputStep.None };
    let failure = await this.textInputStep(command, admitted, frame, progress, started, TextInputStep.Focus, false, true, undefined, (state: TextInputState) => state.component.click());
    if (failure) { return failure; }
    if (params.replace) {
      // UiTest Component.clearText/inputText delete once per old UTF-8 byte.
      // Use a constant number of official key actions, with verified focus and
      // an actual empty-value read before any insertion. Unsupported selection
      // fails this input; it never falls back to a destructive deletion loop.
      failure = await this.textInputStep(command, admitted, frame, progress, started, TextInputStep.SelectAll, true, false, undefined,
        () => this.driver.triggerCombineKeys(keyCode.KeyCode.KEYCODE_CTRL_LEFT, keyCode.KeyCode.KEYCODE_A));
      if (failure) { return failure; }
      failure = await this.textInputStep(command, admitted, frame, progress, started, TextInputStep.Delete, true, false, undefined,
        () => this.driver.triggerKey(keyCode.KeyCode.KEYCODE_DEL));
      if (failure) { return failure; }
      failure = await this.textInputReadback(command, admitted, frame, progress, TextInputStep.VerifyEmpty, '');
      if (failure) { return failure; }
    }
    if (protectedPlan !== undefined) {
      if (!params.replace && protectedPlan.length > 0) {
        // The ordinary Driver.inputText(addition) path moves to the end too.
        // Keep this key independently fenced rather than inserting at a click's
        // potentially arbitrary cursor position or bypassing the append mode.
        failure = await this.textInputStep(command, admitted, frame, progress, started, TextInputStep.Insert, true, false, undefined,
          () => this.driver.triggerKey(keyCode.KeyCode.KEYCODE_MOVE_END));
        if (failure) { return failure; }
      }
      for (let index = 0; index < protectedPlan.length; index++) {
        const key = protectedPlan[index];
        failure = await this.textInputStep(command, admitted, frame, progress, started, TextInputStep.Insert, true, false,
          params.replace && index === 0 ? '' : undefined,
          () => key.shift ? this.driver.triggerCombineKeys(keyCode.KeyCode.KEYCODE_SHIFT_LEFT, key.code) : this.driver.triggerKey(key.code));
        if (failure) { return failure; }
      }
    } else if (text.length > 0 || !params.replace) {
      failure = await this.textInputStep(command, admitted, frame, progress, started, TextInputStep.Insert, true, true, params.replace ? '' : undefined,
        (state: TextInputState) => {
          return this.driver.inputText({ x: Math.round((state.bounds[0] + state.bounds[2]) / 2),
            y: Math.round((state.bounds[1] + state.bounds[3]) / 2) }, text, { addition: true });
        });
      if (failure) { return failure; }
    }
    // UiTest does not expose whether TextInput.getText is the entered value or
    // a system password mask. A completed input therefore proves native API
    // completion and the unchanged target, not plaintext equality. Actual
    // values and business effects belong to the author's explicit assertions.
    failure = await this.textInputReadback(command, admitted, frame, progress, TextInputStep.VerifyFinal, undefined);
    if (failure) { return failure; }
    return this.journal.finish(admitted, 'native_settled_ok', protectedPlan === undefined ?
      'text_input_completed_target_verified' : 'protected_key_input_completed_target_verified');
  }
  private speed(distance: number, durationMs?: number): number {
    if (durationMs === undefined) { return 600; }
    const speed = Math.round(distance * 1000 / durationMs);
    // UiTest silently substitutes 600 outside this range. Reject before input
    // instead of accepting a caller duration the platform cannot represent.
    if (!Number.isInteger(durationMs) || durationMs < 10 || durationMs > 10000 || speed < 200 || speed > 40000) { throw new Error('requested gesture duration unsupported by UiTest'); }
    return speed;
  }
  private async launchAbility(command: NativeCommand, admitted: Receipt, app: string, shell: string, started: () => void, backgroundCompleted: boolean = false): Promise<Receipt> {
    let result: abilityDelegatorRegistry.ShellCmdResult | undefined;
    let dispatched = false;
    try {
      const delegator = abilityDelegatorRegistry.getAbilityDelegator();
      await this.journal.dispatch(admitted, command.epoch, false, async () => {
        dispatched = true;
        started();
        result = await delegator.executeShellCommand(shell, 10);
      });
    } catch (error) {
      if (!dispatched && backgroundCompleted) { return this.journal.finish(admitted, 'native_settled_error', 'aa_start_not_dispatched_after_completed_background'); }
      throw new Error('aa_start_completion_unconfirmed');
    }
    const completion = abilityLaunchCompletion(result);
    if (completion === 'unconfirmed') { throw new Error('aa_start_completion_unconfirmed'); }
    // Only a confirmed tool completion permits errors from subsequent pure
    // reads to settle this input. Timeout/throw must retain its unknown row.
    this.journal.progress(admitted, false);
    if (completion === 'failed') { return this.journal.finish(admitted, 'native_settled_error', 'aa_start_completed_error'); }
    let basis = 'aa_start_completed_foreground_read_failed';
    try { basis = await awaitAbilityForeground(this.driver, app, command.epoch, () => this.journal.epoch); }
    catch (error) { /* A failed pure read cannot erase confirmed aa completion. */ }
    return this.journal.finish(admitted, basis === 'aa_start_completed_target_foreground' ? 'native_settled_ok' : 'native_settled_error', basis);
  }
  private async executeOwned(command: NativeCommand, admitted: Receipt, started: () => void): Promise<Receipt> {
    const p = command.params as Params;
    if (p.visualGuard !== undefined && (command.operation !== 'tap' || p.selector !== undefined)) { return this.journal.finish(admitted, 'rejected_before_effect', 'visual_guard_invalid'); }
    if (command.epoch !== this.journal.epoch) { return this.journal.finish(admitted, 'rejected_before_effect', 'epoch changed before execution'); }
    if (this.allowed.indexOf(p.app) < 0) { return this.journal.finish(admitted, 'rejected_before_effect', 'App outside explicit bootstrap scope'); }
    // This Engine-owned marker never comes from public type params. Preflight
    // the complete bounded key plan before any native request. A protected
    // native field uses key dispatch because UiTest inputText may use the clipboard.
    let protectedPlan: Array<ProtectedKeyStroke> | undefined;
    if (command.operation === 'type' && command.protectedInput === true) {
      if (p.text === undefined) { return this.journal.finish(admitted, 'rejected_before_effect', 'text missing'); }
      protectedPlan = protectedKeyPlan(p.text);
      if (protectedPlan === undefined) { return this.journal.finish(admitted, 'rejected_before_effect', 'protected_input_native_key_plan_unsupported'); }
    }
    if (command.operation === 'terminate') { return this.journal.finish(admitted, 'rejected_before_effect', 'host tool receipt required'); }
    if (command.operation === 'launch') {
      if (!p.abilityName || !/^[A-Za-z0-9_.$]+$/.test(p.abilityName)) { return this.journal.finish(admitted, 'rejected_before_effect', 'explicit frozen ability name required'); }
      const shell = abilityLaunchCommand(p.app, p.abilityName, p.arguments);
      return this.launchAbility(command, admitted, p.app, shell, started);
    }
    const frame = this.frames.find((source: NodeFrame) => source.sequence === command.observation?.captureSeq && source.app === p.app && source.epoch === command.epoch);
    if (!frame || command.observation?.providerInstance !== this.journal.providerInstance || command.observation?.appContext !== frame.app) { return this.journal.finish(admitted, 'rejected_before_effect', 'capture identity unavailable'); }
    const window = await this.driver.findWindow({ focused: true });
    if (!window || await window.getBundleName() !== p.app || command.observation?.epoch !== this.journal.epoch) { return this.journal.finish(admitted, 'rejected_before_effect', 'stale App context'); }
    const currentSize = await this.driver.getDisplaySize();
    const viewport = command.observation?.viewport as Viewport;
    if (!viewport || currentSize.x !== viewport.physicalSize[0] || currentSize.y !== viewport.physicalSize[1]) { return this.journal.finish(admitted, 'rejected_before_effect', 'geometry changed'); }
      switch (command.operation) {
        case 'tap':
          if (p.x !== undefined && p.y !== undefined) { if (!Number.isFinite(p.x) || !Number.isFinite(p.y) || p.x < 0 || p.y < 0 || p.x >= frame.width || p.y >= frame.height) { return this.journal.finish(admitted, 'rejected_before_effect', 'coordinates outside capture'); } await this.dispatchCurrent(command, admitted, frame, started, () => this.driver.click(Math.floor(p.x!), Math.floor(p.y!))); }
          else { const component = await this.find(p.selector, command); await this.dispatchCurrent(command, admitted, frame, started, () => component.click()); }
          break;
        case 'type': {
          if (p.text === undefined) { return this.journal.finish(admitted, 'rejected_before_effect', 'text missing'); }
          const selected = frame.nodes.filter((node: UINode) => node.nodeId === p.selector?.nodeId);
          if (selected.length !== 1 || selected[0].editable !== true) { return this.journal.finish(admitted, 'rejected_before_effect', 'native_editable_target_unverified'); }
          await this.find(p.selector, command);
          return this.inputText(command, admitted, frame, started, protectedPlan);
        }
        case 'key': if (p.key === 'Back') { await this.dispatchCurrent(command, admitted, frame, started, () => this.driver.pressBack()); } else if (p.key === 'Escape') { await this.dispatchCurrent(command, admitted, frame, started, () => this.driver.triggerKey(keyCode.KeyCode.KEYCODE_ESCAPE)); } else if (p.key === 'Enter') { await this.dispatchCurrent(command, admitted, frame, started, () => this.driver.triggerKey(keyCode.KeyCode.KEYCODE_ENTER)); } else if (p.key === 'Backspace') { await this.dispatchCurrent(command, admitted, frame, started, () => this.driver.triggerKey(keyCode.KeyCode.KEYCODE_DEL)); } else { return this.journal.finish(admitted, 'rejected_before_effect', 'key unsupported'); } break;
        case 'swipe': case 'gesture': case 'drag': {
          if (!p.from || !p.to || p.from.length !== 2 || p.to.length !== 2 || !p.from.concat(p.to).every((n: number) => Number.isFinite(n)) || p.from[0] < 0 || p.from[0] >= currentSize.x || p.to[0] < 0 || p.to[0] >= currentSize.x || p.from[1] < 0 || p.from[1] >= currentSize.y || p.to[1] < 0 || p.to[1] >= currentSize.y) { return this.journal.finish(admitted, 'rejected_before_effect', 'gesture malformed'); }
          // UiTest's message API requires nonnegative integer pixels. Use the
          // containing pixel after validating the original capture coordinates;
          // rounding could move a valid point onto the excluded display edge.
          // Keep the admitted command unchanged for payload/journal identity.
          const from = p.from.map((n: number) => Math.floor(n));
          const to = p.to.map((n: number) => Math.floor(n));
          const speed = this.speed(Math.hypot(to[0] - from[0], to[1] - from[1]), p.durationMs);
          await this.dispatchCurrent(command, admitted, frame, started, () => command.operation === 'drag' ? this.driver.drag(from[0], from[1], to[0], to[1], speed) : this.driver.swipe(from[0], from[1], to[0], to[1], speed));
          break;
        }
        case 'pinch': {
          if (p.scale === undefined || !Number.isFinite(p.scale) || p.scale < 0.2 || p.scale > 5) { return this.journal.finish(admitted, 'rejected_before_effect', 'pinch malformed'); }
          let box: Array<number> = [0, 0, frame.width, frame.height];
          let center = p.center;
          if (p.selector) {
            await this.find(p.selector, command);
            const matches = frame.nodes.filter((node: UINode) => node.nodeId === p.selector!.nodeId);
            if (matches.length !== 1) { return this.journal.finish(admitted, 'rejected_before_effect', 'pinch capture target unavailable'); }
            box = matches[0].bounds;
            center = [(box[0] + box[2]) / 2, (box[1] + box[3]) / 2];
          }
          if (!center || center.length !== 2 || !center.every((n: number) => Number.isFinite(n))) { return this.journal.finish(admitted, 'rejected_before_effect', 'pinch target or center required'); }
          const cx = center[0]; const cy = center[1]; const scale = p.scale;
          if (cx < 0 || cy < 0 || cx >= frame.width || cy >= frame.height) { return this.journal.finish(admitted, 'rejected_before_effect', 'pinch center outside capture'); }
          const radius = Math.floor(Math.min(cx - box[0] - 1, box[2] - cx - 1) / Math.max(1, scale));
          if (radius < 2) { return this.journal.finish(admitted, 'rejected_before_effect', 'pinch span outside capture'); }
          const endRadius = Math.max(1, Math.round(radius * scale));
          const speed = this.speed(Math.abs(endRadius - radius), p.durationMs);
          const pointers = await this.driver.createPointers([
            [{ x: Math.round(cx - radius), y: Math.round(cy) }, { x: Math.round(cx - endRadius), y: Math.round(cy) }],
            [{ x: Math.round(cx + radius), y: Math.round(cy) }, { x: Math.round(cx + endRadius), y: Math.round(cy) }]
          ]);
          await this.dispatchCurrent(command, admitted, frame, started, async () => {
            if (!(await pointers.inject(speed))) { throw new Error('multi-pointer completion unconfirmed'); }
          });
          break;
        }
        case 'background': {
          if (p.durationMs !== undefined && (!Number.isInteger(p.durationMs) || p.durationMs < 0 || p.durationMs > 10000 || p.launchType !== 'singleton' || !p.abilityName || !/^[A-Za-z0-9_.$]+$/.test(p.abilityName))) { return this.journal.finish(admitted, 'rejected_before_effect', 'declared frozen singleton foreground ability and bounded duration required'); }
          const shell = p.durationMs === undefined ? '' : abilityLaunchCommand(p.app, p.abilityName!, p.arguments);
          await this.dispatchCurrent(command, admitted, frame, started, () => this.driver.pressHome());
          this.journal.progress(admitted, false);
          let background = '';
          try {
            if (!(await this.driver.waitForIdle(100, 3000))) { throw new Error('background idle unconfirmed'); }
            const home = await this.driver.findWindow({ focused: true });
            if (!home) { throw new Error('background native window unavailable'); }
            background = await home.getBundleName();
            if (background === p.app) { throw new Error('App did not enter background'); }
          } catch (error) { return this.journal.finish(admitted, 'native_settled_error', 'home_completed_background_unconfirmed'); }
          if (p.durationMs !== undefined) {
            const deadline = Date.now() + p.durationMs;
            while (Date.now() < deadline && command.epoch === this.journal.epoch) { await new Promise<void>((resolve: () => void) => setTimeout(resolve, Math.min(50, deadline - Date.now()))); }
            if (command.epoch !== this.journal.epoch) { return this.journal.finish(admitted, 'native_settled_error', 'epoch changed after confirmed background; foreground not dispatched'); }
            let unchanged = false;
            try {
              const current = await this.driver.findWindow({ focused: true });
              if (!current) { throw new Error('background native window unavailable'); }
              unchanged = await current.getBundleName() === background;
            } catch (error) { return this.journal.finish(admitted, 'native_settled_error', 'background_completed_context_read_failed'); }
            if (!unchanged) { return this.journal.finish(admitted, 'native_settled_error', 'background_completed_context_changed'); }
            if (command.epoch !== this.journal.epoch) { return this.journal.finish(admitted, 'native_settled_error', 'epoch changed after confirmed background; foreground not dispatched'); }
            return this.launchAbility(command, admitted, p.app, shell, started, true);
          }
          break;
        }
        default: return this.journal.finish(admitted, 'rejected_before_effect', 'tool receipt required or operation unsupported');
      }
      this.journal.progress(admitted, false);
      return this.journal.finish(admitted, 'native_settled_ok', 'uitest_operation_promise_completed');
    // A thrown native error leaves the admitted journal entry in_flight. No blind input cancellation.
  }
}
