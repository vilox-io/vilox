import { NativeReadAbandoned } from './NativeUiTest';
import { EditorLayoutFailure, EditorLayoutReader } from './EditorLayout';
import { UiTestBackend, NativePoint, NativeComponentHandle, NativeWindowHandle, AccessibilityScope,
  LayoutReadPurpose, LayoutBasis, ComponentLookupStage, NativeComponentSelector, ComponentSelectorKind } from './UiTestBackend';
import keyCode from '@ohos.multimodalInput.keyCode';
import common from '@ohos.app.ability.common';
import ConfigurationConstant from '@ohos.app.ability.ConfigurationConstant';
import util from '@ohos.util';
import display from '@ohos.display';
import systemDateTime from '@ohos.systemDateTime';
import { Capability, NativeActRequest, NativeActResult, NativeCaptureRef, NativeCommand, NativeExecutionReply, NativeTargetGuard,
  NativeActTargetIdentity, UINode } from '../protocol/Generated';
import { NativeAct, ActFrame, ActPort, ActFailure, ActStageTimer, NativeTargetChanged, actNow,
  validateNativeTargetIdentity } from './NativeAct';
import { ExecutionSession, ExecutionTask, ExecutionAdmissionFailure, ExecutionStopped } from './ExecutionSession';
import { AbilityLaunch } from './AbilityLaunch';
import { AbilityIdentity, AbilityLifecycle, AbilityLifecycleDiagnostic } from './AbilityLifecycle';
import { LayoutCapture, LayoutSnapshot, LayoutIdentity, analyzeOcclusion, parseNativeLayoutRead, sameLayoutIdentity, editorSelectorTree, layoutReadIsTransient } from './NativeLayout';
import { CaptureStage, NativeObservationFailure, ObservationFailureCode, NativeAPIFailure, nativeSDKCode,
  NativeComponentLookupFailure, ComponentLookupShape } from './NativeReadError';
import { freshConditionIntervalMs } from './ComponentChanges';
interface Selector { nodeId: string; }
interface Params { app: string; abilityName?: string; arguments?: Record<string, string>; selector?: Selector; text?: string; replace?: boolean; verifyValue?: string; key?: string; x?: number; y?: number; from?: Array<number>; to?: Array<number>; center?: Array<number>; scale?: number; durationMs?: number; }
interface Viewport { physicalSize: Array<number>; logicalSize: Array<number>; orientation: string; transform: Array<number>; fontScale?: number; locale?: string; theme?: string; }
function abilityContext(): common.UIAbilityContext | undefined {
  try {
    return getContext() as common.UIAbilityContext;
  } catch (error) {
    return undefined;
  }
}
function renderViewport(width: number, height: number): Viewport {
  const density = display.getDefaultDisplaySync().densityPixels > 0 ? display.getDefaultDisplaySync().densityPixels : 1;
  const logicalWidth = Math.max(1, Math.round(width / density));
  const logicalHeight = Math.max(1, Math.round(height / density));
  let fontScale = 1;
  let locale = 'default';
  const context = abilityContext();
  const config = context === undefined ? undefined : context.config;
  if (config !== undefined && config.fontSizeScale !== undefined && config.fontSizeScale > 0) {
    fontScale = config.fontSizeScale;
  }
  if (config !== undefined && config.language !== undefined && config.language.length > 0) {
    locale = config.language;
  }
  return { physicalSize: [width, height], logicalSize: [logicalWidth, logicalHeight],
    orientation: width > height ? 'landscape' : 'portrait', transform: [width / logicalWidth, 0, 0, height / logicalHeight, 0, 0],
    fontScale: fontScale, locale: locale, theme: currentTheme() };
}
function currentTheme(): string {
  const context = abilityContext();
  if (context !== undefined && context.config.colorMode === ConfigurationConstant.ColorMode.COLOR_MODE_DARK) {
    return 'dark';
  }
  return 'light';
}
interface NodeFrame { sequence: string; app: string; sessionId: string; rotation: number; width: number; height: number; nodes: Array<UINode>; identities: Array<LayoutIdentity>; png: ArrayBuffer; layoutPurpose: LayoutReadPurpose; layoutBasis: LayoutBasis | undefined; }
export interface Capture { projection: string; screenReadMs?: number; treeStructure?: string; treeComplete?: boolean; tree?: Array<UINode>; screenshot?: string; appContext: string; viewport: Viewport; captureSeq: string; sessionId: string; }
interface PendingCapture { frame: NodeFrame; capture: Capture; }
interface CapturedTarget { frame: NodeFrame; node: UINode; identity: LayoutIdentity; }
interface DispatchTargetFact { identity: LayoutIdentity; bounds: Array<number>; captureSeq: string; binding: string; }
interface DispatchGeometryFact { widthPx: number; heightPx: number; rotation: number; }
interface DispatchInput {
  api: string; coordinateSpace: string; points?: Array<Array<number>>; pointerPaths?: Array<Array<Array<number>>>;
  durationMs?: number; speedPxPerSecond?: number;
}
interface OperationCompletion { status: string; code: string; }
interface EditorState { node: UINode; clipboardPoint?: NativePoint; layout: LayoutSnapshot; }
interface PasteTarget { point: NativePoint; target: CapturedTarget; key: string; }
export class NativeExecutor implements ActPort {
  private driver: UiTestBackend;
  private editor: EditorLayoutReader;
  private seq: number = 0;
  private actCaptureSeq: number = 0;
  private frames: Array<NodeFrame> = [];
  private session: ExecutionSession;
  private pendingCapture?: PendingCapture;
  private actFrame?: ActFrame;
  private actTargetIdentity?: NativeActTargetIdentity;
  private output: (message: string) => void;
  constructor(session: ExecutionSession, driver: UiTestBackend, output: (message: string) => void,
    editor: EditorLayoutReader) {
    this.session = session; this.driver = driver; this.editor = editor;
    this.output = output;
  }
  diagnostic(message: string): void { this.output(message); }
  // Foreground identity is a read fact, not an actionable capture. WebView
  // ownership verification must not repeatedly rebuild trees and PNG frames.
  async appContext(expectedSession: string, current?: () => void): Promise<string> {
    this.session.requireSession(expectedSession);
    const started = actNow();
    let readAPI = 'Driver.findWindow';
    let outcome = 'failed';
    let windowFound: boolean | undefined;
    let sdkCode: number | undefined;
    try {
      const driver = current === undefined ? this.driver : this.driver.forObservation(current);
      const window = await driver.findWindow({ focused: true });
      windowFound = window !== null;
      if (windowFound) { readAPI = 'UiWindow.getBundleName'; }
      const app = await this.windowOwner(window, current);
      outcome = 'completed';
      return app;
    } catch (error) {
      outcome = error instanceof NativeReadAbandoned ? 'abandoned' : error instanceof NativeAPIFailure ? 'sdk_exception' : 'failed';
      sdkCode = nativeSDKCode(error as Object);
      if (error instanceof NativeReadAbandoned) { throw error; }
      if (error instanceof NativeObservationFailure) {
        outcome = error.code;
        if (error.diagnostics.length > 0) { sdkCode = error.diagnostics[0].sdkCode; }
        throw error;
      }
      throw new NativeObservationFailure(ObservationFailureCode.CaptureFailed, CaptureStage.Window, error);
    } finally {
      // Window getters can refresh a different SDK inventory from findWindow.
      // Keep the failing API distinct without retaining SDK handles or App data.
      const ended = actNow();
      this.diagnostic('VILOX_APP_CONTEXT_READ ' + JSON.stringify({ sessionId: expectedSession,
        timeMs: ended, elapsedMs: Math.max(0, ended - started), stage: CaptureStage.Window,
        readAPI: readAPI, outcome: outcome, windowFound: windowFound, sdkCode: sdkCode }));
    }
  }
  capabilities(): Record<string, Capability> {
    const result: Record<string, Capability> = {};
    for (const operation of ['observe', 'tap', 'longPress', 'doubleTap', 'type', 'key', 'swipe', 'gesture', 'drag', 'pinch', 'background', 'launch']) {
      const capability: Capability = { operation: operation, status: 'available', protocolVersion: '2.0.0', certaintyMode: 'native_rpc', basis: 'Initialized official UiTest executor; completion is reported by the current SDK call' };
      if (['tap', 'longPress', 'doubleTap', 'swipe', 'gesture', 'drag', 'pinch'].includes(operation)) {
        capability.basis += '; geometry/retained-target guards precede each atomic SDK call; no per-pointer callback, in-flight geometry check or cancellation boundary; completion does not prove business consumption';
      }
      if (operation === 'key') { capability.supportedKeys = ['Enter', 'Backspace', 'Escape', 'Back', 'Home']; }
      result[operation] = capability;
    }
    result['act'] = { operation: 'act', status: 'available', protocolVersion: '2.0.0', certaintyMode: 'native_rpc',
      basis: 'Local portable selectors and UiTest window/hash revalidation; editor identity reads use the official unfiltered window inventory under the owning deadline; pointer visibility comes only from merged screen captures. SDK completion is input evidence, not business consumption or a render-frame/transparent-overlay guarantee. Pointer guards run before each atomic SDK call; UiTest exposes no per-pointer callback or in-flight geometry/cancel boundary within longClick, doubleClick, swipe, drag or multi-pointer injection. Minimum longPress is 1500ms; doubleTap uses the SDK interval; swipe/drag/pinch durations map to integer 200..40000px/s and reject outside that range. Directional swipe requires a selector container. Regex accepts a linear RE2 subset; plaintext valueEquals waits for a public input node to expose the exact value; keys text mode is unavailable.',
      actSupport: {
        actions: ['tap', 'longPress', 'doubleTap', 'type', 'key', 'swipe', 'drag', 'scrollUntil', 'pinch', 'setChecked'],
        selectorFields: ['id', 'class', 'package', 'role', 'text', 'label', 'hint', 'enabled', 'visible', 'clickable', 'checked', 'focused', 'scrollable', 'selected', 'editable'],
        selectorOperators: ['identity', 'and', 'or', 'descendant', 'filter', 'nth'],
        textMatches: ['exact', 'contains', 'regex'], regexDialect: 're2-linear', regexFlags: ['i', 's'],
        typeModes: ['replace', 'append'], keys: ['Enter', 'Backspace', 'Escape', 'Back', 'Home', 'Tab'],
        verifyKinds: ['none', 'valueEquals', 'gone', 'appears'], captureKinds: ['none', 'afterScreenshot', 'afterTreeDiff']
      } };
    return result;
  }
  async act(request: NativeActRequest, task: ExecutionTask): Promise<NativeActResult> {
    const action = new NativeAct(this.session, this);
    return action.execute(request, task);
  }
  async changeToken(current: () => void): Promise<string | undefined> {
    current(); const token = await this.driver.changeToken(); current(); return token;
  }
  async waitForChange(token: string | undefined, current: () => void, task: ExecutionTask): Promise<void> {
    current();
    if (token === undefined) { return; }
    const remaining = task.deadline === undefined ? freshConditionIntervalMs : Math.max(0, task.deadline - actNow());
    await this.driver.waitForChange(token, Math.min(freshConditionIntervalMs, remaining));
    current();
  }
  async readActFrame(app: string, current: () => void, task: ExecutionTask, purpose: LayoutReadPurpose,
    pixels: boolean = false, sampleIndex?: number): Promise<ActFrame> {
    current();
    const sequence = 'act:' + String(++this.actCaptureSeq);
    const started = actNow();
    const timing = new ActStageTimer();
    let outcome = 'failed'; let failedStage: string | undefined;
    let phase = 'initial_window';
    let readAPI = 'Driver.findWindow';
    let initialWindowFound: boolean | undefined;
    let readFailure: Object | undefined;
    const requireFocusedApp = async (): Promise<void> => {
      timing.start('initialWindow');
      const window = await this.driver.findWindow({ bundleName: app, focused: true });
      initialWindowFound = window !== null;
      current();
      if (window !== null) { return; }
      throw new NativeTargetChanged('focused window unavailable');
    };
    const failed = (error: Object, outcome: string): void => {
      this.diagnostic('VILOX_ACT_FRAME_READ ' + JSON.stringify({ requestId: task.requestId, sessionId: this.session.id,
        sequence: task.sequence, captureSeq: sequence, app: app, purpose: purpose, phase: phase, readAPI: readAPI,
        outcome: outcome, initialWindowFound: initialWindowFound,
        elapsedMs: Math.max(0, actNow() - started), sessionState: this.session.status().state,
        completedEffects: task.completedEffects, inputInFlight: task.inFlight, sdkCode: nativeSDKCode(error),
        failure: error instanceof ActFailure ? error.code : error instanceof NativeTargetChanged ? 'CAPTURE_CHANGED' : undefined,
        editorReadStage: error instanceof EditorLayoutFailure ? error.stage : undefined,
        editorReadExitCode: error instanceof EditorLayoutFailure ? error.exitCode : undefined,
        editorReadBytes: error instanceof EditorLayoutFailure ? error.bytes : undefined }));
    };
    try {
      await requireFocusedApp();
      phase = 'geometry'; readAPI = 'Driver.getDisplaySize';
      timing.start('displaySize');
      const size = await this.driver.getDisplaySize(); current();
      readAPI = 'Driver.getDisplayRotation';
      timing.start('rotation');
      const rotation = await this.driver.getDisplayRotation(); current();
      if (!Number.isSafeInteger(size.x) || !Number.isSafeInteger(size.y) || size.x < 1 || size.y < 1 ||
          !Number.isInteger(rotation) || rotation < 0 || rotation > 3) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
      let layout: LayoutSnapshot;
      let screen: LayoutSnapshot | undefined;
      try {
        phase = 'layout'; readAPI = 'UiTestBackend.layout';
        layout = await this.layout(app, sequence, size.x, size.y, purpose, undefined, timing, 'layout', task.deadline); current();
        if (layout.basis === LayoutBasis.WindowLocal) {
          phase = 'screen_layout';
          screen = await this.layout(app, sequence + ':screen', size.x, size.y, LayoutReadPurpose.Screen, undefined, timing, 'screenLayout');
        }
      }
      catch (error) {
        readFailure = error as Object; current();
        // A dump can serialize while the target window is still entering or
        // leaving it. That torn frame is the same screen transition the
        // act loop already digests as NativeTargetChanged — it discards the
        // sample and waits for the next change. Genuinely malformed layout
        // (bad JSON, missing window identity, invalid attributes) is not a
        // transition and stays a final capture failure.
        if (layoutReadIsTransient(error as Object)) { throw new NativeTargetChanged('focused window absent from transitional layout'); }
        throw new ActFailure('CAPTURE_FAILED');
      }
      current();
      if (pixels) { phase = 'screenshot'; readAPI = 'UiTestBackend.screenshot'; timing.start('screenshot'); }
      const png = pixels ? await this.screenshot() : new ArrayBuffer(0); current();
      timing.start('frameAssembly');
      const screenFrame: ActFrame | undefined = screen === undefined ? undefined : {
        app: app, sequence: sequence + ':screen', sessionId: this.session.id, width: size.x, height: size.y,
        rotation: rotation, tree: screen.tree, nodes: screen.nodes, identities: screen.identities, png: png,
        layoutPurpose: LayoutReadPurpose.Screen, layoutBasis: screen.basis,
        editorLayout: purpose === LayoutReadPurpose.Editor ? layout : undefined, selectorTree: screen.tree,
        occlusion: screen.occlusion
      };
      const frame: ActFrame = { app: app, sequence: sequence, sessionId: this.session.id, width: size.x, height: size.y,
        rotation: rotation, tree: layout.tree, nodes: layout.nodes, identities: layout.identities, png: png,
        layoutPurpose: purpose, layoutBasis: layout.basis, editorLayout: purpose === LayoutReadPurpose.Editor ? layout : undefined, screenFrame: screenFrame,
        selectorTree: screen === undefined ? layout.tree : editorSelectorTree(layout, screen), occlusion: layout.occlusion };
      outcome = 'completed'; return frame;
    } catch (error) {
      failedStage = timing.current(); timing.start('failureDiagnostic');
      const cause = readFailure === undefined ? error as Object : readFailure;
      const nullWindow = phase === 'initial_window' && initialWindowFound === false;
      failed(cause, nullWindow ? 'returned_null' : cause instanceof NativeAPIFailure ? 'sdk_exception' : 'guard_failed');
      throw error as Error;
    } finally {
      // A frame contains copied facts, never SDK window handles. Release those
      // handles before another local sample, including a long missing-target wait.
      timing.start('cleanup');
      task.cleanupAttempted = true;
      try { await this.driver.cleanupOwned(true); }
      catch (error) {
        outcome = 'cleanup_failed'; failedStage = timing.current(); timing.start('failureDiagnostic');
        phase = 'cleanup'; readAPI = 'BackendObjectsCleaner'; failed(error as Object, 'cleanup_exception');
        throw new ActFailure('CAPTURE_FAILED');
      } finally {
        timing.stop();
        const ended = actNow();
        this.diagnostic('VILOX_ACT_TIMING ' + JSON.stringify({ event: 'frame_read', actionId: task.requestId,
          sessionId: this.session.id, sequence: task.sequence, captureSeq: sequence, purpose: purpose,
          sampleIndex: sampleIndex, sampleKind: sampleIndex === undefined ? undefined : sampleIndex === 1 ? 'initial' : 'subsequent',
          clock: 'device_uptime_ms', stageRelation: 'exclusive', parentRelation: 'included_in_act_sample_verify_or_capture',
          startMs: started, endMs: ended, elapsedMs: Math.max(0, ended - started), stageMs: timing.stageMs, stageSpans: timing.stageSpans,
          outcome: outcome, failedStage: failedStage, completedEffects: task.completedEffects, inputInFlight: task.inFlight }));
      }
    }
  }
  async performAct(operation: string, params: Record<string, Object>, frame: ActFrame, task: ExecutionTask,
    admit: Array<UINode>, targetIdentity?: NativeActTargetIdentity): Promise<NativeExecutionReply> {
    const started = actNow(); const timing = new ActStageTimer(); timing.start('prepare');
    let replyStatus: string | undefined; let replyReturned = false; let failedStage: string | undefined;
    params['app'] = frame.app;
    const viewport: Viewport = renderViewport(frame.width, frame.height);
    const observation: NativeCaptureRef = { captureSeq: frame.sequence, sessionId: frame.sessionId, appContext: frame.app, viewport: viewport };
    // Text entry intentionally changes focus and value. Admit the editor by
    // stable identity facts while its focused/text fields legitimately change.
    const guard: NativeTargetGuard = operation === 'type'
      ? { kind: 'selector', fields: [] }
      : { kind: 'snapshot' };
    this.session.check(task);
    const remainingMs = Math.ceil(task.deadline! - actNow());
    if (remainingMs <= 0) { throw new ExecutionAdmissionFailure('TIMEOUT'); }
    const command: NativeCommand = { protocolVersion: '2.0.0', requestId: task.requestId!, sessionId: this.session.id,
      sequence: task.sequence!, timeoutMs: remainingMs, operation: operation, params: params, targetGuard: guard, observation: observation };
    this.actFrame = frame;
    this.actTargetIdentity = targetIdentity;
    try {
      // Coordinate inputs consume copied native facts, not a Component handle.
      // Carry those exact captured nodes to the final dispatch guard. Actual
      // Component tap/text keep their binding and post-binding checks in find().
      const coordinateNodes = operation !== 'key' && params['selector'] === undefined ? admit : undefined;
      this.session.check(task);
      timing.start('execute');
      const reply = await this.execute(command, task, coordinateNodes);
      replyStatus = reply.status; replyReturned = true; return reply;
    } finally {
      if (!replyReturned) { failedStage = timing.current(); }
      this.actFrame = undefined;
      this.actTargetIdentity = undefined;
      try {
        timing.start('cleanup');
        task.cleanupAttempted = true;
        try { await this.driver.cleanupOwned(true); }
        catch (error) { replyReturned = false; failedStage = 'cleanup'; throw new ActFailure('CAPTURE_FAILED'); }
      } finally {
        timing.stop();
        const ended = actNow();
        this.diagnostic('VILOX_ACT_TIMING ' + JSON.stringify({ event: 'input', actionId: task.requestId,
          sessionId: this.session.id, sequence: task.sequence, captureSeq: frame.sequence, operation: operation,
          clock: 'device_uptime_ms', stageRelation: 'exclusive', parentRelation: 'included_in_inputTotal',
          executeRelation: 'execute_includes_dispatch_guard_sdk', startMs: started, endMs: ended, elapsedMs: Math.max(0, ended - started),
          stageMs: timing.stageMs, stageSpans: timing.stageSpans, replyReturned: replyReturned, replyStatus: replyStatus,
          failedStage: failedStage, completedEffects: task.completedEffects, inputInFlight: task.inFlight }));
      }
    }
  }
  async observe(projection: string, current?: () => void): Promise<Capture> {
    if (current) { current(); }
    const driver = current === undefined ? this.driver : this.driver.forObservation(current);
    let stage: CaptureStage = CaptureStage.Window;
    let failure: NativeObservationFailure | undefined;
    let pending: PendingCapture;
    try {
    const sessionId = this.session.id;
    const app = await this.readFocusedWindowApp(driver, current);
    stage = CaptureStage.Geometry;
    const size = await driver.getDisplaySize();
    if (current) { current(); }
    const rotation = await driver.getDisplayRotation();
    if (current) { current(); }
    if (!Number.isInteger(size.x) || !Number.isInteger(size.y) || size.x < 1 || size.y < 1) { throw new Error('display geometry unavailable'); }
    const sequence = String(this.seq + 1);
    stage = CaptureStage.Layout;
    const layout: LayoutCapture = projection === 'pixels' ? { tree: [], nodes: [], identities: [], accessibilityCounts: {},
      occlusion: { windows: [] } } : await this.layout(app, sequence, size.x, size.y, LayoutReadPurpose.Screen, driver);
    if (current) { current(); }
    stage = CaptureStage.Screenshot;
    const screenStarted = actNow();
    const png = projection === 'tree' ? new ArrayBuffer(0) : await this.screenshot(driver);
    if (current) { current(); }
    const screenReadMs = actNow() - screenStarted;
    const screenshot = projection === 'tree' ? undefined : new util.Base64Helper().encodeToStringSync(new Uint8Array(png));
    const viewport: Viewport = renderViewport(size.x, size.y);
    pending = {
      frame: { sequence: sequence, app: app, sessionId: sessionId, rotation: rotation, width: size.x, height: size.y, nodes: layout.nodes, identities: layout.identities, png: new ArrayBuffer(0),
        layoutPurpose: LayoutReadPurpose.Screen, layoutBasis: projection === 'pixels' ? undefined : LayoutBasis.Merged },
      capture: { projection: projection, screenshot: screenshot, appContext: app, viewport: viewport, captureSeq: sequence, sessionId: sessionId }
    };
    if (projection !== 'tree') { pending.capture.screenReadMs = screenReadMs; }
    if (projection !== 'pixels') { pending.capture.treeStructure = 'hierarchical'; pending.capture.treeComplete = true; pending.capture.tree = layout.tree; }
    } catch (error) {
      if (error instanceof NativeReadAbandoned) { throw error; }
      // A layout whose target window left the dump mid-read is the same
      // transition evidence as a missing focused window: the frame is torn,
      // not corrupt. Everything else stays a final capture failure.
      failure = error instanceof NativeObservationFailure ? error :
        layoutReadIsTransient(error as Object) ? new NativeObservationFailure(ObservationFailureCode.CaptureChanged, stage, error) :
        new NativeObservationFailure(ObservationFailureCode.CaptureFailed, stage, error);
      if (failure.diagnostics.length === 0) { failure.recordStage(stage); }
      throw failure;
    }
    if (current) { current(); }
    this.pendingCapture = pending;
    return pending.capture;
  }
  commitRead(): void {
    if (this.pendingCapture !== undefined) {
      const frame = this.pendingCapture.frame;
      this.seq++;
      this.frames.push(frame);
      if (this.frames.length > 8) { this.frames.shift(); }
    }
    this.discardRead();
  }
  discardRead(): void { this.pendingCapture = undefined; }
  private async layout(app: string, sequence: string, width: number, height: number, purpose: LayoutReadPurpose,
    driver?: UiTestBackend, timing?: ActStageTimer, prefix: string = 'layout', deadline?: number, clipboardText?: string): Promise<LayoutSnapshot> {
    timing?.start(prefix + 'Read');
    const read = await (driver === undefined ? this.driver : driver).layout(purpose, deadline);
    timing?.start(prefix + 'Parse');
    if (purpose === LayoutReadPurpose.Screen && read.basis !== LayoutBasis.Merged) { throw new Error('screen layout basis unavailable'); }
    return parseNativeLayoutRead(read, app, sequence, width, height, this.driver.accessibilityScope() === AccessibilityScope.AllWindows,
      undefined, clipboardText);
  }
  private async screenshot(driver?: UiTestBackend): Promise<ArrayBuffer> { return (driver === undefined ? this.driver : driver).screenshot(); }
  private async readFocusedWindowApp(driver: UiTestBackend, current: (() => void) | undefined): Promise<string> {
    return this.windowOwner(await driver.findWindow({ focused: true }), current);
  }

  // Full observations and foreground-only queries share the same window
  // lifetime. A handle can expire between finding it and reading its owner.
  private async windowOwner(window: NativeWindowHandle | null, current: (() => void) | undefined): Promise<string> {
    if (current) { current(); }
    // No focused window anywhere means the screen itself is mid-transition —
    // after a force-stop before the launcher regains focus, or while a cold
    // start splash hands focus over. That is direct evidence of change, the
    // same transient the empty-owner branch below already classifies, so it
    // discards as a resampleable capture change rather than a failed read.
    if (window === null) {
      throw new NativeObservationFailure(ObservationFailureCode.CaptureChanged, CaptureStage.Window);
    }
    try {
      const app = await window.getBundleName();
      if (current) { current(); }
      // A focused window can briefly have no App owner during a transition.
      // Discard this sample without granting input authority.
      if (app === '') {
        throw new NativeObservationFailure(ObservationFailureCode.CaptureChanged, CaptureStage.Window);
      }
      return app;
    } catch (error) {
      // UiTest can return a focused handle that becomes invisible or is
      // destroyed before the identity read. Preserve that exact SDK window
      // transition as a resampleable capture change; every other failure
      // remains unconfirmed.
      if (nativeSDKCode(error as Object) === 17000004) {
        throw new NativeObservationFailure(ObservationFailureCode.CaptureChanged, CaptureStage.Window, error);
      }
      throw error as Error;
    }
  }
  private capturedTarget(selector: Selector | undefined, command: NativeCommand): CapturedTarget {
    const active: ActFrame | undefined = this.actFrame !== undefined && this.actFrame.sequence === command.observation?.captureSeq ? this.actFrame : undefined;
    let source: NodeFrame;
    if (active !== undefined) {
      source = { sequence: active.sequence, app: active.app, sessionId: active.sessionId, rotation: active.rotation,
        width: active.width, height: active.height, nodes: active.nodes, identities: active.identities,
        png: active.png, layoutPurpose: active.layoutPurpose, layoutBasis: active.layoutBasis };
    } else {
      const stored = this.frames.find((frame: NodeFrame) => frame.sequence === command.observation?.captureSeq &&
        frame.app === command.observation?.appContext && frame.sessionId === command.sessionId);
      if (stored === undefined) { throw new Error('capture-local selector required'); }
      source = stored;
    }
    let screenSource: NodeFrame | undefined;
    if (active?.screenFrame !== undefined) {
      const screen = active.screenFrame;
      screenSource = { sequence: screen.sequence, app: screen.app, sessionId: screen.sessionId, rotation: screen.rotation,
        width: screen.width, height: screen.height, nodes: screen.nodes, identities: screen.identities,
        png: screen.png, layoutPurpose: screen.layoutPurpose, layoutBasis: screen.layoutBasis };
    }
    if (!selector || !selector.nodeId || Object.keys(selector).length !== 1) { throw new Error('capture-local selector required'); }
    const local = source.nodes.filter((node: UINode) => node.nodeId === selector.nodeId);
    if (local.length !== 1) { throw new Error('selector must match one local native node'); }
    let identity = source.identities[source.nodes.indexOf(local[0])];
    // Typing targets the focused editor.
    // A software keyboard can temporarily omit that editor from a simultaneous
    // merged screen inventory; pointer visibility is not an input precondition.
    const directText = command.operation === 'type';
    if (source.layoutBasis !== LayoutBasis.Merged && !directText) {
      const screen = screenSource;
      if (screen === undefined) { throw new Error('pointer requires merged screen facts'); }
      const merged = screen.nodes.filter((_: UINode, index: number): boolean =>
        sameLayoutIdentity(identity, screen.identities[index]));
      if (merged.length !== 1) { throw new Error('local target does not bind one merged screen node'); }
      source = screen;
      identity = screen.identities[screen.nodes.indexOf(merged[0])];
    }
    const matches = source.nodes.filter((_: UINode, index: number): boolean =>
      sameLayoutIdentity(identity, source!.identities[index]));
    if (matches.length !== 1 || !matches[0].enabled || (!directText && !matches[0].visible)) {
      throw new Error(directText ? 'selector must match one enabled text node' : 'selector must match one visible enabled node');
    }
    const expected = matches[0];
    if (source.identities.filter((value: LayoutIdentity) => sameLayoutIdentity(identity, value)).length !== 1) {
      if (this.actFrame !== undefined) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
      throw new Error('captured native target identity ambiguous');
    }
    return { frame: source, node: expected, identity: identity };
  }
  private async admitCoordinates(targets: Array<CapturedTarget>, command: NativeCommand, task: ExecutionTask,
    paste?: PasteTarget): Promise<void> {
    const source = targets[0].frame;
    const started = actNow(); let layoutCompleted = false; let layoutMs: number | undefined; let admitted = false;
    const timing = new ActStageTimer();
    try {
      let layout: LayoutSnapshot;
      try {
        layout = await this.layout(source.app, source.sequence, source.width, source.height, LayoutReadPurpose.Screen,
          undefined, timing, 'layout', task.deadline);
      } catch (error) {
        // The target window leaving the dump before input dispatch is the
        // same pre-input transition the binding guards already report as
        // NativeTargetChanged; the act loop resamples instead of misreading
        // an injection failure.
        if (layoutReadIsTransient(error as Object)) { throw new NativeTargetChanged('focused window absent from transitional layout before dispatch'); }
        throw error as Error;
      }
      layoutCompleted = true; layoutMs = Math.max(0, actNow() - started);
      timing.start('targetGuard');
      this.session.check(task);
      for (const target of targets) {
        if (paste !== undefined) {
          this.currentPasteTarget(layout, target, paste.point);
        } else {
          this.currentTarget(layout, target.identity, target.node, command.targetGuard);
        }
        if ((command.params as Params).x !== undefined && (command.params as Params).y !== undefined) {
          const point = [Math.floor((command.params as Params).x!), Math.floor((command.params as Params).y!)];
          const occlusion = analyzeOcclusion(layout, target.identity, point);
          this.diagnostic('VILOX_TAP_GUARD_GEOMETRY ' + JSON.stringify({ requestId: command.requestId,
            sessionId: command.sessionId, sequence: command.sequence, captureSeq: source.sequence,
            operation: command.operation, decision: occlusion.kind === 'clear' ? 'clear' : occlusion.kind,
            occlusionBasis: occlusion.basis, blockerWindowId: occlusion.blockerWindowId,
            blockerOwner: occlusion.blockerOwner, blockerType: occlusion.blockerType }));
          if (occlusion.kind !== 'clear') { throw new NativeTargetChanged('coordinate hit geometry changed'); }
        }
      }
      admitted = true;
    } finally {
      const lastStage = timing.current(); timing.stop();
      this.diagnostic('VILOX_COORDINATE_ADMISSION ' + JSON.stringify({ requestId: command.requestId,
        actionId: command.requestId, sessionId: command.sessionId, sequence: command.sequence,
        captureSeq: source.sequence, operation: command.operation,
        timeMs: actNow(), targetCount: targets.length, layoutReadsStarted: 1,
        startMs: started,
        layoutReadsCompleted: layoutCompleted ? 1 : 0, layoutMs: layoutMs,
        clock: 'device_uptime_ms', stageRelation: 'exclusive', parentRelation: 'included_in_dispatch_coordinateGuard',
        stageMs: timing.stageMs, stageSpans: timing.stageSpans, failedStage: admitted ? undefined : lastStage,
        elapsedMs: Math.max(0, actNow() - started), admitted: admitted }));
    }
  }
  private async find(capturedSelector: Selector | undefined, command: NativeCommand,
    task: ExecutionTask, editorBeforeLayout?: LayoutSnapshot): Promise<NativeComponentHandle> {
    const started = actNow(); const timing = new ActStageTimer(); timing.start('capturedTarget');
    let outcome = 'failed'; let failedStage: string | undefined; let failure: string | undefined;
    let sdkCode: number | undefined; let lookupShape: ComponentLookupShape | undefined; let targetCount: number | undefined;
    let selectorKind: ComponentSelectorKind | undefined; let failureBasis: string | undefined;
    let selectorAccessibilityCount: number | undefined;
    let bindingIdentity: LayoutIdentity | undefined; let bindingSelector: NativeComponentSelector | undefined;
    let guardLayout: LayoutCapture | undefined; let guardPhase: string | undefined;
    let guardSelectorCount: number | undefined; let guardIdentityCount: number | undefined; let guardFailure: string | undefined;
    try {
      const captured = this.capturedTarget(capturedSelector, command);
      const source = captured.frame; const expected = captured.node; const identity = captured.identity;
      bindingIdentity = identity;
      timing.start('beforeLayout');
      const guardPurpose = command.operation === 'type' ? LayoutReadPurpose.Editor : LayoutReadPurpose.Screen;
      let before: LayoutSnapshot;
      if (editorBeforeLayout !== undefined) {
        if (guardPurpose !== LayoutReadPurpose.Editor) { throw new Error('editor layout reuse requires editor purpose'); }
        before = editorBeforeLayout;
      } else {
        try {
          before = await this.layout(source.app, source.sequence, source.width, source.height, guardPurpose,
            undefined, undefined, 'layout', task.deadline);
        } catch (error) {
          // Same pre-binding transition as the focused-window guard below: the
          // window left the dump before the component lookup, so the act loop
          // resamples rather than reporting a binding or injection failure.
          if (layoutReadIsTransient(error as Object)) { throw new NativeTargetChanged('focused window absent from transitional layout before binding'); }
          throw error as Error;
        }
      }
      timing.start('selectorExpression');
      // Choose once from the fresh guard snapshot, before any SDK lookup.
      // An int32 AX value may alias a different window's node; its numeric
      // representability alone cannot admit that global selector domain.
      selectorAccessibilityCount = this.accessibilityCount(before, identity.accessibilityId);
      let selector: NativeComponentSelector;
      // The legacy accessibility facade stops returning a text editor once
      // the software keyboard owns the focused input window. Prefer the
      // editor's public resource ID for text effects; the editor-layout guard
      // still binds that handle back to the original window/hash/AX identity.
      if (command.operation !== 'type' && identity.accessibilityId.length <= 10 &&
          Number(identity.accessibilityId) <= 2147483647 && selectorAccessibilityCount === 1) {
        selector = { kind: ComponentSelectorKind.AccessibilityId, value: identity.accessibilityId };
      } else {
        if (expected.unavailableFields?.includes('id')) {
          failureBasis = 'selector_fact_unavailable'; throw new ActFailure('TARGET_FACT_UNAVAILABLE');
        }
        if (typeof expected.id !== 'string') {
          failureBasis = 'selector_unrepresentable'; throw new ActFailure('TARGET_FACT_UNAVAILABLE');
        }
        if (expected.id.length > 0) {
          selector = { kind: ComponentSelectorKind.ResourceId, value: expected.id };
        } else {
          // Wide AX IDs cannot enter the SDK's int32 selector. Use type plus
          // exact nonempty public text, or type alone for known empty text.
          // The expression never replaces the retained native identity:
          // require one SDK handle across all windows, matching public handle
          // facts and the original window/hash/AX tuple in both guard frames.
          if (expected.unavailableFields?.includes('class') || typeof expected.class !== 'string' || expected.class.length === 0) {
            failureBasis = 'selector_unrepresentable'; throw new ActFailure('TARGET_FACT_UNAVAILABLE');
          }
          if (expected.unavailableFields?.includes('text') || typeof expected.text !== 'string') {
            failureBasis = 'selector_fact_unavailable'; throw new ActFailure('TARGET_FACT_UNAVAILABLE');
          }
          selector = { kind: ComponentSelectorKind.Type, value: expected.class };
          if (expected.text.length > 0) { selector.text = expected.text; }
        }
      }
      selectorKind = selector.kind;
      bindingSelector = selector;
      timing.start('beforeTargetGuard');
      guardLayout = before; guardPhase = 'before';
      this.currentBindingTarget(before, identity, expected, command.targetGuard, selector);
      // The SDK query must have one candidate in its complete selector domain.
      // Its returned handle retains native window/hash identity through click.
      // An ID/type expression is a public string selector, never the uint64 AX
      // value narrowed to int32 or an unguarded coordinate substitute.
      timing.start('selectorLookup');
      const targets = await this.driver.findComponents(selector, source.app, () => {
        if (command.sessionId !== this.session.id || this.session.status().state !== 'running') { throw new Error('native sessionId changed during lookup'); }
      }, (value: ComponentLookupStage): void => { timing.start('selectorLookup.' + value); });
      targetCount = targets.length;
      timing.start('lookupTargetGuard');
      if (targets.length > 1 && (this.actFrame !== undefined || selector.kind !== ComponentSelectorKind.AccessibilityId)) {
        failureBasis = 'selector_ambiguous'; throw new ActFailure('TARGET_FACT_UNAVAILABLE');
      }
      if (targets.length !== 1) { throw new NativeTargetChanged('native component binding is absent or ambiguous'); }
      const target = targets[0];
      timing.start('boundIdentity');
      const binding = await target.getBindingFacts();
      if (typeof binding.value !== 'string') {
        failureBasis = 'bound_selector_fact_unavailable'; throw new ActFailure('TARGET_FACT_UNAVAILABLE');
      }
      if (binding.value !== selector.value) { throw new NativeTargetChanged('bound native selector changed'); }
      if (selector.kind !== ComponentSelectorKind.AccessibilityId) {
        timing.start('boundResourceFacts');
        const facts = binding.resource;
        if (facts === undefined || typeof facts.id !== 'string' || typeof facts.type !== 'string' || typeof facts.text !== 'string' || facts.bounds === undefined || facts.bounds === null) {
          failureBasis = 'bound_resource_facts_unavailable'; throw new ActFailure('TARGET_FACT_UNAVAILABLE');
        }
        const bounds = [facts.bounds.left, facts.bounds.top, facts.bounds.right, facts.bounds.bottom];
        if (!bounds.every((value: number): boolean => Number.isSafeInteger(value)) || bounds[2] < bounds[0] || bounds[3] < bounds[1]) {
          failureBasis = 'bound_resource_bounds_invalid'; throw new ActFailure('TARGET_FACT_UNAVAILABLE');
        }
        // Apply the same display clipping as the merged layout parser. These
        // bounds prove correspondence; input still belongs to Component.click.
        const clipped = [Math.max(0, Math.min(source.width, bounds[0])), Math.max(0, Math.min(source.height, bounds[1])),
          Math.max(0, Math.min(source.width, bounds[2])), Math.max(0, Math.min(source.height, bounds[3]))];
        if (facts.id !== expected.id || facts.type !== expected.class || facts.text !== expected.text || JSON.stringify(clipped) !== JSON.stringify(expected.bounds)) {
          throw new NativeTargetChanged('bound native resource facts changed');
        }
      }
      // Both captures keep the complete original window/hash/AX tuple and all
      // targetGuard facts. SDK handle getters cannot replace that identity.
      timing.start('afterLayout');
      let after: LayoutSnapshot;
      try {
        after = await this.layout(source.app, source.sequence, source.width, source.height, guardPurpose,
          undefined, undefined, 'layout', task.deadline);
      } catch (error) {
        if (layoutReadIsTransient(error as Object)) { throw new NativeTargetChanged('focused window absent from transitional layout before binding'); }
        throw error as Error;
      }
      timing.start('afterTargetGuard');
      guardLayout = after; guardPhase = 'after';
      this.currentBindingTarget(after, identity, expected, command.targetGuard, selector);
      outcome = 'completed'; return target;
    } catch (error) {
      failedStage = timing.current(); sdkCode = nativeSDKCode(error as Object);
      if ((failedStage === 'beforeTargetGuard' || failedStage === 'afterTargetGuard') &&
          guardLayout !== undefined && bindingIdentity !== undefined && bindingSelector !== undefined) {
        // Diagnose only the snapshot already consumed by the failed guard.
        // Counts and the native tuple distinguish selector-domain aliases from
        // duplicate exact identities without exposing resource IDs or text.
        const identity = bindingIdentity; const selector = bindingSelector;
        guardSelectorCount = this.bindingSelectorCount(guardLayout, identity, selector);
        guardIdentityCount = guardLayout.identities.filter((value: LayoutIdentity): boolean => sameLayoutIdentity(identity, value)).length;
        guardFailure = error instanceof ActFailure ? error.code : error instanceof NativeTargetChanged ? 'CAPTURE_CHANGED' : 'TARGET_GUARD_FAILED';
        failureBasis = guardSelectorCount > 1 ? 'selector_domain_ambiguous' : guardSelectorCount !== 1 ? 'selector_cardinality_changed' :
          guardIdentityCount > 1 ? 'identity_ambiguous' : guardIdentityCount !== 1 ? 'identity_cardinality_changed' :
          error instanceof NativeTargetChanged ? 'target_facts_changed' : 'target_guard_failed';
      }
      failure = error instanceof NativeTargetChanged ? 'target_changed' : error instanceof ActFailure ? 'act_rejected' :
        error instanceof NativeAPIFailure ? 'sdk_exception' : error instanceof NativeComponentLookupFailure ? 'lookup_response_invalid' : 'failed';
      if (error instanceof NativeComponentLookupFailure) { lookupShape = error.shape; }
      throw error as Error;
    } finally {
      timing.stop(); const ended = actNow();
      // Fixed stage/outcome tags and numeric codes identify a failed read or
      // binding without logging SDK descriptions, selectors or App contents.
      this.diagnostic('VILOX_ACT_BINDING ' + JSON.stringify({ actionId: command.requestId, sessionId: command.sessionId,
        sequence: command.sequence, captureSeq: command.observation?.captureSeq, operation: command.operation,
        clock: 'device_uptime_ms', stageRelation: 'exclusive', parentRelation: 'included_in_input_execute',
        startMs: started, endMs: ended, elapsedMs: Math.max(0, ended - started), stageMs: timing.stageMs,
        stageSpans: timing.stageSpans, outcome: outcome, failedStage: failedStage, failure: failure,
        sdkCode: sdkCode, lookupShape: lookupShape, targetCount: targetCount, selectorKind: selectorKind,
        selectorAccessibilityCount: selectorAccessibilityCount, selectorHasText: bindingSelector?.text !== undefined, failureBasis: failureBasis,
        editorBeforeLayoutReused: editorBeforeLayout !== undefined,
        guardPhase: guardSelectorCount === undefined ? undefined : guardPhase,
        guardIdentity: guardSelectorCount === undefined ? undefined : bindingIdentity,
        guardSelectorCount: guardSelectorCount, guardIdentityCount: guardIdentityCount, guardFailure: guardFailure }));
    }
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
    if (this.actFrame !== undefined && indices.length > 1) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
    if (indices.length !== 1) { throw new NativeTargetChanged('captured native identity disappeared or became ambiguous'); }
    this.currentTargetFacts(layout.nodes[indices[0]], expected, plan);
  }
  private bindingSelectorCount(layout: LayoutCapture, identity: LayoutIdentity, selector: NativeComponentSelector): number {
    if (selector.kind === ComponentSelectorKind.AccessibilityId) { return this.accessibilityCount(layout, identity.accessibilityId); }
    return layout.nodes.filter((node: UINode): boolean =>
      (selector.kind === ComponentSelectorKind.ResourceId ? node.id : node.class) === selector.value &&
      (selector.text === undefined || node.text === selector.text)).length;
  }
  private currentBindingTarget(layout: LayoutCapture, identity: LayoutIdentity, expected: UINode, plan: NativeTargetGuard | undefined, selector: NativeComponentSelector): void {
    // The snapshot must associate this expressible selector with the original
    // exact tuple. ID/type lookup additionally proves uniqueness across all
    // SDK windows; the scoped capture cannot conceal a global SDK collision.
    const count = this.bindingSelectorCount(layout, identity, selector);
    if (count > 1 && (this.actFrame !== undefined || selector.kind !== ComponentSelectorKind.AccessibilityId)) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
    if (count !== 1) { throw new NativeTargetChanged('native selector became absent or ambiguous'); }
    this.currentTarget(layout, identity, expected, plan);
  }
  private currentTargetFacts(actual: UINode, expected: UINode, plan: NativeTargetGuard | undefined): void {
    if (!plan || (plan.kind !== 'snapshot' && plan.kind !== 'selector')) { throw new Error('target guard required'); }
    const fields: Array<string> = plan.kind === 'snapshot' ? ['id', 'text', 'class', 'package', 'bounds', 'inputProtection', 'enabled', 'clickable', 'visible', 'checked', 'focused', 'label', 'placeholder', 'hint', 'role', 'selected', 'editable', 'scrollable'] : ['id', 'class', 'package', 'enabled', 'visible', 'editable'];
    if (plan.kind === 'selector') {
      if (!plan.fields) { throw new Error('selector field plan required'); }
      for (const field of plan.fields) { if (fields.indexOf(field) < 0) { fields.push(field); } }
    }
    for (const field of fields) {
      if (expected.unavailableFields?.includes(field) === true || actual.unavailableFields?.includes(field) === true ||
        this.targetFact(actual, field) !== this.targetFact(expected, field)) { throw new NativeTargetChanged('captured native target facts changed'); }
    }
  }
  // A paste point was computed from an earlier merged screen sample. Re-check
  // the admitted node in the fresh pre-dispatch screen layout: its identity
  // must be unique, every admitted fact including geometry and visibility
  // must remain equal, and the point must still fall inside it.
  private currentPasteTarget(layout: LayoutSnapshot, target: CapturedTarget, point: NativePoint): void {
    const indices: Array<number> = [];
    for (let index = 0; index < layout.identities.length; index++) {
      if (sameLayoutIdentity(target.identity, layout.identities[index])) { indices.push(index); }
    }
    if (indices.length !== 1) { throw new NativeTargetChanged('paste target identity changed before dispatch'); }
    const actual = layout.nodes[indices[0]];
    this.currentTargetFacts(actual, target.node, { kind: 'snapshot' });
    if (actual.focused !== true || actual.editable !== true || actual.enabled !== true || actual.visible !== true) {
      throw new NativeTargetChanged('paste target state changed before dispatch');
    }
    const bounds = actual.bounds;
    if (bounds.length !== 4 || point.x < bounds[0] || point.x >= bounds[2] ||
        point.y < bounds[1] || point.y >= bounds[3]) {
      throw new NativeTargetChanged('paste dispatch point outside target bounds');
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
  async execute(command: NativeCommand, task: ExecutionTask, coordinateNodes?: Array<UINode>): Promise<NativeExecutionReply> {
    const result = await this.executeOwned(command, task, coordinateNodes);
    this.session.check(task);
    return this.session.reply(command, result.status, result.code, task.completedEffects > 0 && result.status !== 'completed');
  }
  async close(): Promise<void> {
    await this.driver.cleanupOwned(true);
    this.frames = []; this.discardRead();
  }
  private completion(status: string, code: string): OperationCompletion {
    return { status: status, code: code.substring(0, 300) };
  }
  private lifecycleDiagnostic(command: NativeCommand, phase: string): void {
    this.diagnostic('VILOX_LIFECYCLE ' + JSON.stringify({ requestId: command.requestId, sessionId: command.sessionId,
      sequence: command.sequence, operation: command.operation, timeMs: actNow(), phase: phase }));
  }
  private abilityLifecycle(command: NativeCommand, task: ExecutionTask): AbilityLifecycle {
    return new AbilityLifecycle(task.deadline!, (): void => this.session.check(task),
      (sample: AbilityLifecycleDiagnostic): void => {
        this.diagnostic('VILOX_ABILITY_LIFECYCLE ' + JSON.stringify({ requestId: command.requestId, sessionId: command.sessionId,
          sequence: command.sequence, operation: command.operation, timeMs: actNow(), sample: sample }));
      }, this.editor);
  }
  private async focusedKeyState(command: NativeCommand, task: ExecutionTask, frame: NodeFrame, readback: boolean): Promise<void> {
    const selector = (command.params as Params).selector;
    const selected = frame.nodes.filter((node: UINode): boolean => node.nodeId === selector?.nodeId);
    if (selected.length !== 1) { throw new NativeTargetChanged('focused key capture target unavailable'); }
    const expected = selected[0];
    const identity = frame.identities[frame.nodes.indexOf(expected)];
    const purpose = readback ? LayoutReadPurpose.Editor : frame.layoutPurpose;
    let layout: LayoutSnapshot;
    try {
      layout = await this.layout(frame.app, frame.sequence, frame.width, frame.height, purpose, undefined, undefined, 'layout', task.deadline);
    } catch (error) {
      if (layoutReadIsTransient(error as Object)) { throw new NativeTargetChanged('focused window absent from transitional layout during key guard'); }
      throw error as Error;
    }
    this.session.check(task);
    const nodes = layout.nodes.filter((_: UINode, index: number): boolean => sameLayoutIdentity(identity, layout.identities[index]));
    this.diagnostic('VILOX_EDITOR_READ session=' + command.sessionId + ' sequence=' + command.sequence +
      ' sourceCaptureSeq=' + frame.sequence + ' phase=' + (readback ? 'key_readback' : 'key_admission') +
      ' purpose=' + purpose + ' basis=' + layout.basis + ' identity=' + JSON.stringify(identity) + ' matchCount=' + String(nodes.length));
    if (nodes.length !== 1) { throw new NativeTargetChanged('focused key target identity changed'); }
    const actual = nodes[0];
    if (actual.id !== expected.id || actual.class !== expected.class || typeof actual.text !== 'string') {
      throw new NativeTargetChanged('focused key target facts changed');
    }
    if (!readback) {
      if (layout.basis !== frame.layoutBasis) { throw new NativeTargetChanged('focused key snapshot basis changed'); }
      this.currentTargetFacts(actual, expected, command.targetGuard);
      if (!actual.focused || !actual.enabled) { throw new NativeTargetChanged('focused key target changed'); }
    }
    // Readback admits no further key. Enter/Tab may legitimately blur, disable
    // or move this same target; its identity and value representation remain.
  }
  private async validateActTargetIdentity(command: NativeCommand, task: ExecutionTask, frame: NodeFrame,
    timing: ActStageTimer): Promise<void> {
    const identity = this.actTargetIdentity;
    if (identity === undefined) { return; }
    const selector = (command.params as Params).selector;
    if (selector === undefined) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
    let retainedIndex = -1;
    for (let index = 0; index < frame.nodes.length; index++) {
      if (frame.nodes[index].nodeId === selector.nodeId) {
        if (retainedIndex !== -1) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
        retainedIndex = index;
      }
    }
    if (retainedIndex < 0 || retainedIndex >= frame.identities.length) {
      throw new ActFailure('TARGET_FACT_UNAVAILABLE');
    }
    const retained = frame.identities[retainedIndex];
    let layout: LayoutSnapshot;
    try {
      layout = await this.layout(frame.app, frame.sequence, frame.width, frame.height,
        LayoutReadPurpose.Screen, undefined, timing, 'targetIdentity', task.deadline);
    } catch (error) {
      if (error instanceof ExecutionStopped || error instanceof ExecutionAdmissionFailure ||
          error instanceof NativeReadAbandoned) {
        throw error as Error;
      }
      throw new ActFailure('TARGET_FACT_UNAVAILABLE');
    }
    this.session.check(task);
    let match: UINode | undefined = undefined;
    let matches = 0;
    for (let index = 0; index < layout.nodes.length; index++) {
      if (sameLayoutIdentity(retained, layout.identities[index])) {
        matches++;
        if (match === undefined) { match = layout.nodes[index]; }
      }
    }
    if (matches !== 1 || match === undefined) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
    validateNativeTargetIdentity(match, identity);
  }
  private async dispatchCurrent(command: NativeCommand, task: ExecutionTask, frame: NodeFrame, action: () => Promise<void>,
    coordinateTargets?: Array<CapturedTarget>, input?: DispatchInput, paste?: PasteTarget): Promise<void> {
    const started = actNow(); const timing = new ActStageTimer();
    let sdkStarted = false; let sdkCompleted = false; let completed = false; let failedStage: string | undefined;
    let sizeReadStartMs: number | undefined; let sizeReadEndMs: number | undefined;
    let rotationReadStartMs: number | undefined; let rotationReadEndMs: number | undefined;
    let focusedWindowReadStartMs: number | undefined; let focusedWindowReadEndMs: number | undefined;
    let sampledSize: Array<number> | undefined; let sampledRotation: number | undefined;
    let focusedWindowFound: boolean | undefined; let contextAdmitted = false; let coordinateTargetsAdmitted = false;
    let sdkStartMs: number | undefined; let sdkEndMs: number | undefined; let sdkCode: number | undefined;
    // Identities/rectangles describe the retained admission target. They never
    // claim which component consumed an SDK-generated DOWN or UP.
    const params = command.params as Params;
    const retained = coordinateTargets !== undefined ? coordinateTargets :
      params.selector !== undefined && command.operation === 'tap' ? [this.capturedTarget(params.selector, command)] : [];
    const targetFacts = retained.map((target: CapturedTarget): DispatchTargetFact => ({ identity: target.identity, bounds: target.node.bounds,
      captureSeq: target.frame.sequence, binding: coordinateTargets === undefined ? 'sdk_component' : 'coordinate_snapshot' }));
    const captureGeometry: DispatchGeometryFact = { widthPx: frame.width, heightPx: frame.height, rotation: frame.rotation };
    const diagnostic = (phase: string): void => {
      this.diagnostic('VILOX_INPUT_DISPATCH ' + JSON.stringify({ phase: phase, actionId: command.requestId,
        sessionId: command.sessionId, sequence: command.sequence, captureSeq: frame.sequence, operation: command.operation,
        clock: 'harmony.STARTUP.ms', timeMs: actNow(), clockAPI: 'systemDateTime.getUptime(STARTUP,false)',
        captureGeometry: captureGeometry,
        sizeReadStartMs: sizeReadStartMs, sizeReadEndMs: sizeReadEndMs, sampledSizePx: sampledSize,
        rotationReadStartMs: rotationReadStartMs, rotationReadEndMs: rotationReadEndMs, sampledRotation: sampledRotation,
        focusedWindowReadStartMs: focusedWindowReadStartMs, focusedWindowReadEndMs: focusedWindowReadEndMs,
        focusedWindowFound: focusedWindowFound, contextAdmitted: contextAdmitted,
        coordinateAdmissionRequired: coordinateTargets !== undefined && coordinateTargets.length > 0,
        coordinateTargetsAdmitted: coordinateTargetsAdmitted, retainedTargets: targetFacts, input: input,
        sdkStartMs: sdkStartMs, sdkEndMs: sdkEndMs, sdkCompleted: sdkCompleted, sdkCode: sdkCode,
        guardScope: 'before_sdk_call', sdkBoundary: 'executor_backend_call', geometryReadsAtomic: false, inFlightGeometryRead: false,
        perPointerEvidence: false, inFlightCancellation: false, sdkCompletionProvesBusinessConsumption: false,
        completedEffects: task.completedEffects, inputInFlight: task.inFlight }));
    };
    try {
      if (command.operation === 'key' && (command.params as Params).selector !== undefined) {
        timing.start('focusedKeyGuard');
        await this.focusedKeyState(command, task, frame, false);
      }
      if (coordinateTargets !== undefined && coordinateTargets.length > 0) {
        timing.start('coordinateGuard'); await this.admitCoordinates(coordinateTargets, command, task, paste);
        coordinateTargetsAdmitted = true;
      }
      timing.start('displaySize'); sizeReadStartMs = actNow();
      const size = await this.driver.getDisplaySize();
      sizeReadEndMs = actNow(); sampledSize = [size.x, size.y];
      timing.start('rotation'); rotationReadStartMs = actNow();
      const rotation = await this.driver.getDisplayRotation();
      rotationReadEndMs = actNow(); sampledRotation = rotation;
      // Match focus and bundle in one current SDK window inventory, after
      // geometry reads and immediately before dispatch. A getter on an older
      // window handle would refresh the same inventory again.
      timing.start('focusedWindow'); focusedWindowReadStartMs = actNow();
      const window = await this.driver.findWindow({ bundleName: frame.app, focused: true });
      focusedWindowReadEndMs = actNow(); focusedWindowFound = window !== null;
      timing.start('contextGuard');
      if (!window) { throw new NativeTargetChanged('focused native window unavailable before dispatch'); }
      if (frame.width !== size.x || frame.height !== size.y || frame.rotation !== rotation) { throw new NativeTargetChanged('native context changed before dispatch'); }
      contextAdmitted = true;
      if (this.actTargetIdentity !== undefined) {
        timing.start('targetIdentity');
        await this.validateActTargetIdentity(command, task, frame, timing);
      }
      timing.start('stepAdmission');
      await this.session.step(task, (): Promise<void> => {
        const callStarted = actNow();
        let pending: Promise<void>;
        try {
          pending = action();
        } catch (error) {
          sdkCode = nativeSDKCode(error as Object); failedStage = 'sdk';
          throw error as Error;
        }
        sdkStarted = true; sdkStartMs = callStarted; timing.start('sdk'); diagnostic('sdk_call_admitted');
        return pending.then((): void => {
          sdkCompleted = true; sdkEndMs = actNow(); timing.start('stepSettlement');
        }).catch((error: Object): void => {
          sdkCode = nativeSDKCode(error); failedStage = 'sdk'; sdkEndMs = actNow(); timing.start('stepSettlement');
          throw error as Error;
        });
      });
      completed = true;
    } finally {
      if (!completed && failedStage === undefined) { failedStage = timing.current(); }
      timing.stop();
      const ended = actNow();
      // A resolved atomic SDK call remains resolved when layout changes during
      // it. No post-call size read can reconstruct its internal pointer events.
      diagnostic(sdkCompleted ? 'sdk_call_completed' : sdkStarted ? 'sdk_call_unconfirmed' : 'not_dispatched');
      this.diagnostic('VILOX_ACT_TIMING ' + JSON.stringify({ event: 'dispatch', actionId: command.requestId,
        sessionId: command.sessionId, sequence: command.sequence, captureSeq: frame.sequence, operation: command.operation,
        clock: 'device_uptime_ms', stageRelation: 'exclusive', parentRelation: 'included_in_input_execute',
        startMs: started, endMs: ended, elapsedMs: Math.max(0, ended - started), stageMs: timing.stageMs, stageSpans: timing.stageSpans,
        completed: completed, sdkStarted: sdkStarted, sdkCompleted: sdkCompleted, failedStage: failedStage,
        completedEffects: task.completedEffects, inputInFlight: task.inFlight }));
    }
  }
  private async keyOwned(command: NativeCommand, task: ExecutionTask, frame: NodeFrame): Promise<OperationCompletion> {
    const p = command.params as Params;
    let action: () => Promise<void>;
    switch (p.key) {
      case 'Back': action = () => this.driver.pressBack(); break;
      case 'Escape': action = () => this.driver.triggerKey(keyCode.KeyCode.KEYCODE_ESCAPE); break;
      case 'Enter': action = () => this.driver.triggerKey(keyCode.KeyCode.KEYCODE_ENTER); break;
      case 'Backspace': action = () => this.driver.triggerKey(keyCode.KeyCode.KEYCODE_DEL); break;
      case 'Home': action = () => this.driver.triggerKey(keyCode.KeyCode.KEYCODE_HOME); break;
      case 'Tab': action = () => this.driver.triggerKey(keyCode.KeyCode.KEYCODE_TAB); break;
      default: return this.completion('rejected', 'key unsupported');
    }
    await this.dispatchCurrent(command, task, frame, action);
    if (p.selector !== undefined) {
      try { await this.focusedKeyState(command, task, frame, true); }
      catch (error) {
        const code = nativeSDKCode(error as Object);
        const basis = 'focused_key_completed_readback_failed' + (code === undefined ? '' : ' sdkCode=' + String(code));
        this.diagnostic('VILOX_EDITOR_READ session=' + command.sessionId + ' sequence=' + command.sequence +
          ' sourceCaptureSeq=' + frame.sequence + ' phase=key_readback_failed ' + basis);
        // The key already completed. A failed read is a failed outcome,
        // never permission to repeat that key or call it unconfirmed.
        return this.completion('failed', basis);
      }
    }
    return this.completion('completed', 'key_completed');
  }
  private async inputText(command: NativeCommand, task: ExecutionTask, frame: NodeFrame): Promise<OperationCompletion> {
    const params = command.params as Params;
    const selected = frame.nodes.filter((node: UINode) => node.nodeId === params.selector?.nodeId);
    if (selected.length !== 1 || selected[0].editable !== true) { return this.completion('rejected', 'native_editable_target_unverified'); }
    const captured = this.capturedTarget(params.selector, command);
    const text = params.text!;
    if (text.includes('\u0000')) { return this.completion('rejected', 'text_input_unrepresentable'); }
    // Reuse the verified editor only until the next input. Each focus or key
    // change gets its own readback, and notifications are armed at dispatch.
    // The initial type frame is already this input sample's complete editor
    // inventory. Reuse that inventory for identity and text state even when
    // pointer facts were rebound to its screen frame; coordinate spaces stay
    // separate and every post-input state is read back from the device.
    let state = await this.initialEditorState(captured, command, task);
    if (!state.node.focused && (text.length > 0 || params.replace && state.node.text.length > 0)) {
      // The entry state is this sample's complete editor inventory. No input
      // intervenes before the focus binding, so it is the beforeLayout
      // snapshot for exactly this selector. The click below is the first
      // input event and every later state is read again.
      const component = await this.find(params.selector, command, task, state.layout);
      const focusToken = await this.driver.changeToken();
      await this.dispatchCurrent(command, task, frame, () => component.click(), undefined,
        { api: 'Component.click', coordinateSpace: 'sdk_component_hit_point' });
      await this.waitForChange(focusToken, () => this.session.check(task), task);
      state = await this.editorState(captured, command, task);
    }
    const prefix = params.replace ? '' : state.node.text;
    const exactValue = prefix + text;
    const verifyInput = params.verifyValue === exactValue;
    if (params.replace && state.node.text.length > 0) {
      const cleared = await this.clearFocusedEditor(captured, command, task, state);
      if (cleared === undefined) { return this.completion('failed', 'text_input_editor_not_cleared'); }
      state = cleared;
    }
    if (text.length > 0) {
      const editor = this.requireFocusedEditor(state);
      const usePaste = verifyInput && params.replace === true;
      if (!params.replace) {
        await this.dispatchCurrent(command, task, frame,
          () => this.driver.triggerCombineKeys(keyCode.KeyCode.KEYCODE_CTRL_LEFT, keyCode.KeyCode.KEYCODE_MOVE_END),
          undefined, { api: 'Driver.triggerCombineKeys', coordinateSpace: 'focused_editor' });
        state = await this.editorState(captured, command, task);
        this.requireFocusedEditor(state);
      }
      const insertToken = await this.driver.changeToken();
      if (usePaste) {
        const paste = await this.pasteTarget(captured, command, task, editor);
        const point = paste.point;
        await this.dispatchCurrent(command, task, frame, () => this.driver.pasteFocusedText(text, point),
          [paste.target], { api: 'Driver.inputText', coordinateSpace: 'display_px', points: [[point.x, point.y]] }, paste);
      } else {
        await this.dispatchCurrent(command, task, frame, () => this.driver.inputFocusedText(text, task.deadline),
          undefined, { api: 'uitest.uiInput.text', coordinateSpace: 'focused_editor' });
      }
      await this.waitForChange(insertToken, () => this.session.check(task), task);
      if (verifyInput) {
        await this.commitClipboardCandidate(captured, command, task, prefix, text, exactValue);
      } else if (params.replace && (await this.editorState(captured, command, task)).node.text.length === 0) {
        return this.completion('failed', 'text_input_editor_remained_empty');
      }
    }
    return this.completion('completed', 'text_input_completed');
  }
  private requireFocusedEditor(state: EditorState): UINode {
    if (!state.node.focused || !state.node.enabled) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
    return state.node;
  }
  private async initialEditorState(captured: CapturedTarget, command: NativeCommand,
    task: ExecutionTask): Promise<EditorState> {
    const started = actNow();
    const active: ActFrame | undefined = this.actFrame !== undefined && this.actFrame.sequence === command.observation?.captureSeq ? this.actFrame : undefined;
    const layout = active?.editorLayout;
    if (layout === undefined) { return this.editorState(captured, command, task); }
    return this.editorStateFromLayout(layout, captured, command, 'act_frame', started);
  }
  private editorStateFromLayout(layout: LayoutSnapshot, captured: CapturedTarget, command: NativeCommand,
    source: string, started: number): EditorState {
    const matches = layout.nodes.filter((_: UINode, index: number): boolean =>
      sameLayoutIdentity(captured.identity, layout.identities[index]));
    const elapsedMs = Math.max(0, actNow() - started);
    this.diagnostic('VILOX_EDITOR_READ session=' + command.sessionId + ' sequence=' + command.sequence +
      ' sourceCaptureSeq=' + captured.frame.sequence + ' phase=text_readback purpose=' + LayoutReadPurpose.Editor +
      ' basis=' + layout.basis + ' source=' + source + ' identity=' + JSON.stringify(captured.identity) +
      ' matchCount=' + String(matches.length) + ' elapsedMs=' + String(elapsedMs));
    if (matches.length !== 1) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
    const actual = matches[0];
    if (actual.id !== captured.node.id || actual.class !== captured.node.class || actual.editable !== true ||
        typeof actual.text !== 'string') { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
    return { node: actual, clipboardPoint: layout.clipboardPoint, layout: layout };
  }
  private async clearFocusedEditor(captured: CapturedTarget, command: NativeCommand, task: ExecutionTask,
    prior: EditorState, clipboardText?: string): Promise<EditorState | undefined> {
    this.requireFocusedEditor(prior);
    const clearToken = await this.driver.changeToken();
    await this.dispatchCurrent(command, task, captured.frame, async () => {
      await this.driver.triggerCombineKeys(keyCode.KeyCode.KEYCODE_CTRL_LEFT, keyCode.KeyCode.KEYCODE_A);
      await this.driver.triggerKey(keyCode.KeyCode.KEYCODE_DEL);
    }, undefined, { api: 'Driver.triggerKey', coordinateSpace: 'focused_editor' });
    await this.waitForChange(clearToken, () => this.session.check(task), task);
    const state = await this.editorState(captured, command, task, clipboardText);
    return state.node.text.length === 0 ? state : undefined;
  }
  private async commitClipboardCandidate(captured: CapturedTarget, command: NativeCommand, task: ExecutionTask,
    prefix: string, inserted: string, expected: string): Promise<void> {
    const replaces = (command.params as Params).replace === true;
    let state = await this.editorState(captured, command, task, inserted);
    if (state.node.text === expected || state.clipboardPoint === undefined || !state.node.focused || !state.node.enabled) { return; }
    if (replaces && state.node.text.length > 0) {
      const cleared = await this.clearFocusedEditor(captured, command, task, state, inserted);
      if (cleared === undefined) { throw new ActFailure('VERIFY_FAILED'); }
      state = cleared;
    }
    const point = state.clipboardPoint;
    if (point === undefined || !state.node.focused || !state.node.enabled || state.node.text !== prefix) { return; }
    const token = await this.driver.changeToken();
    await this.dispatchCurrent(command, task, captured.frame, () => this.driver.click(point.x, point.y),
      undefined, { api: 'Driver.click', coordinateSpace: 'clipboard_candidate', points: [[point.x, point.y]] });
    await this.waitForChange(token, () => this.session.check(task), task);
  }
  private async editorState(captured: CapturedTarget, command: NativeCommand, task: ExecutionTask,
    clipboardText?: string): Promise<EditorState> {
    const current = (): void => this.session.check(task);
    const started = actNow();
    let layout: LayoutSnapshot;
    for (;;) {
      current();
      const token = await this.driver.changeToken();
      try {
        layout = await this.layout(captured.frame.app, captured.frame.sequence, captured.frame.width,
          captured.frame.height, LayoutReadPurpose.Editor, undefined, undefined, 'layout', task.deadline, clipboardText);
        current();
        break;
      } catch (error) {
        // A transiently missing app window invalidates the sample. Await its
        // return before checking the same editor identity.
        if (!layoutReadIsTransient(error as Object)) { throw error as Error; }
        await this.waitForChange(token, current, task);
      }
    }
    return this.editorStateFromLayout(layout, captured, command, 'device_read', started);
  }
  // Driver.inputText(point, text, paste) consumes display pixels. The focused
  // editor inventory is window-local, so it can prove identity but never the
  // paste point. Read the merged screen twice and require the same target
  // facts and rectangle before admitting one display point to the normal
  // pre-dispatch guard. A changed or temporarily omitted target does not
  // receive the paste; the act loop resamples it like any other transition.
  private async pasteTarget(captured: CapturedTarget, command: NativeCommand, task: ExecutionTask,
    editor: UINode): Promise<PasteTarget> {
    const current = (): void => this.session.check(task);
    let admitted: PasteTarget | undefined;
    for (;;) {
      current();
      const token = await this.driver.changeToken();
      let layout: LayoutSnapshot | undefined;
      try {
        layout = await this.layout(captured.frame.app, captured.frame.sequence + ':paste', captured.frame.width,
          captured.frame.height, LayoutReadPurpose.Screen, undefined, undefined, 'pasteTargetLayout', task.deadline);
        current();
      } catch (error) {
        if (!layoutReadIsTransient(error as Object)) { throw error as Error; }
      }
      const target = layout === undefined ? undefined : this.pasteTargetInLayout(captured, command, editor, layout);
      if (target !== undefined && admitted !== undefined && admitted.key === target.key) { return target; }
      admitted = target;
      await this.waitForChange(token, current, task);
    }
  }
  private pasteTargetInLayout(captured: CapturedTarget, command: NativeCommand, editor: UINode,
    layout: LayoutSnapshot): PasteTarget | undefined {
    const matches: Array<number> = [];
    for (let index = 0; index < layout.identities.length; index++) {
      if (sameLayoutIdentity(captured.identity, layout.identities[index])) { matches.push(index); }
    }
    if (matches.length !== 1) {
      this.diagnostic('VILOX_EDITOR_READ session=' + command.sessionId + ' sequence=' + command.sequence +
        ' sourceCaptureSeq=' + captured.frame.sequence + ' phase=paste_target' +
        ' basis=' + layout.basis + ' matchCount=' + String(matches.length));
      return undefined;
    }
    const actual = layout.nodes[matches[0]];
    const facts = (node: UINode): string => JSON.stringify([node.id, node.text, node.class, node.package,
      node.inputProtection, node.enabled, node.clickable, node.checked, node.focused, node.label,
      node.placeholder, node.hint, node.role, node.selected, node.editable, node.scrollable]);
    const ready = actual.visible === true && actual.focused === true && actual.enabled === true && actual.editable === true &&
      facts(actual) === facts(editor) && actual.bounds.length === 4 && actual.bounds[0] < actual.bounds[2] && actual.bounds[1] < actual.bounds[3];
    if (!ready) {
      this.diagnostic('VILOX_EDITOR_READ session=' + command.sessionId + ' sequence=' + command.sequence +
        ' sourceCaptureSeq=' + captured.frame.sequence + ' phase=paste_target_state_changed' +
        ' basis=' + layout.basis + ' visible=' + String(actual.visible) + ' focused=' + String(actual.focused));
      return undefined;
    }
    const point: NativePoint = {
      x: Math.floor((actual.bounds[0] + actual.bounds[2]) / 2),
      y: Math.floor((actual.bounds[1] + actual.bounds[3]) / 2)
    };
    if (point.x < 0 || point.x >= captured.frame.width || point.y < 0 || point.y >= captured.frame.height) { return undefined; }
    const frame: NodeFrame = {
      sequence: captured.frame.sequence + ':paste-target', app: captured.frame.app, sessionId: captured.frame.sessionId,
      rotation: captured.frame.rotation, width: captured.frame.width, height: captured.frame.height,
      nodes: layout.nodes, identities: layout.identities, png: new ArrayBuffer(0),
      layoutPurpose: LayoutReadPurpose.Screen, layoutBasis: layout.basis
    };
    return {
      point: point,
      target: { frame: frame, node: actual, identity: captured.identity },
      key: JSON.stringify([actual.bounds, facts(actual), actual.visible])
    };
  }
  private speed(distance: number, durationMs?: number, defaultDurationMs?: number): number {
    if (durationMs === undefined) {
      // Swipe/drag defaults describe the same physical duration at every density.
      // Only this unspecified duration may reach the SDK's speed boundaries.
      return defaultDurationMs === undefined ? 600 : Math.max(200, Math.min(40000, Math.round(distance * 1000 / defaultDurationMs)));
    }
    const speed = Math.round(distance * 1000 / durationMs);
    // UiTest silently substitutes 600 outside this range. Reject before input
    // instead of accepting a caller duration the platform cannot represent.
    if (!Number.isInteger(durationMs) || durationMs < 10 || durationMs > 10000 || speed < 200 || speed > 40000) {
      if (this.actFrame !== undefined) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
      throw new Error('requested gesture duration unsupported by UiTest');
    }
    return speed;
  }
  private async launchAbility(command: NativeCommand, task: ExecutionTask, expected?: AbilityIdentity): Promise<OperationCompletion> {
    const p = command.params as Params;
    const launch: AbilityLaunch = { app: p.app, abilityName: expected?.abilityName ?? p.abilityName, arguments: p.arguments };
    try {
      await this.session.step(task, (): Promise<void> => {
        this.lifecycleDiagnostic(command, 'aa_start_dispatch');
        return this.editor.launch(launch, task.deadline!, (): void => this.session.check(task)).then((): void => {
          this.lifecycleDiagnostic(command, 'aa_start_api_completed');
        });
      });
    } catch (error) {
      if (!task.effectUncertain) { throw error as Error; }
      this.diagnostic('VILOX_ABILITY_START_FAILURE ' + JSON.stringify({ requestId: command.requestId,
        stage: error instanceof EditorLayoutFailure ? error.stage : 'launch', sdkCode: nativeSDKCode(error as Object) }));
      this.editor.confirmSettled();
      task.effectUncertain = false;
      this.session.check(task);
      return this.completion('failed', 'aa_start_completed_error');
    }
    const lifecycle = await this.abilityLifecycle(command, task).awaitState({ bundleName: p.app, abilityName: launch.abilityName,
      state: 'FOREGROUND', expected: expected });
    if (lifecycle.status === 'confirmed') {
      // A mission scheduled FOREGROUND is not proof the target window exists or
      // holds focus: the batch capture setup drives the system settings UI into
      // the foreground, and the home-action launch that follows can leave the
      // mission FOREGROUND while the window is never created. The act path —
      // scrolling, reading trees, key input — settles on the focused window, so
      // launch must confirm that same layer instead of trusting the scheduler.
      const focused = await this.awaitFocusedWindow(command, task, p.app);
      if (!focused) {
        return this.completion('failed', 'launch_completed_target_window_not_focused');
      }
    }
    const basis = lifecycle.status === 'confirmed' ? 'launch_completed_target_foreground' :
      lifecycle.status === 'stopped' ? 'launch_completed_session_stopping' :
      lifecycle.status === 'identity_changed' ? 'launch_completed_target_identity_changed' :
      lifecycle.status === 'read_failed' ? 'launch_completed_foreground_read_failed' : 'launch_completed_target_not_foreground';
    return this.completion(lifecycle.status === 'confirmed' ? 'completed' : 'failed', basis);
  }
  private async awaitFocusedWindow(command: NativeCommand, task: ExecutionTask, app: string): Promise<boolean> {
    while (true) {
      this.session.check(task);
      const window = await this.driver.findWindow({ bundleName: app, focused: true });
      if (window) { return true; }
      if (task.deadline === undefined || actNow() >= task.deadline) { return false; }
      const budget = task.deadline - actNow();
      await new Promise<void>((resolve: () => void): void => { setTimeout(resolve, Math.min(50, Math.max(1, budget))); });
    }
  }
  private async executeOwned(command: NativeCommand, task: ExecutionTask, coordinateNodes?: Array<UINode>): Promise<OperationCompletion> {
    const p = command.params as Params;
    if (command.sessionId !== this.session.id || this.session.status().state !== 'running') { return this.completion( 'rejected', 'sessionId changed before execution'); }
    if (p.app === undefined || p.app === '') { return this.completion( 'rejected', 'invalid_App_identity'); }
    if (command.operation === 'launch') {
      if (p.abilityName !== undefined && !/^[A-Za-z0-9_.$]+$/.test(p.abilityName)) { return this.completion( 'rejected', 'explicit ability name invalid'); }
      return this.launchAbility(command, task);
    }
    if (command.operation === 'key' && p.selector === undefined && this.actFrame === undefined) {
      // Key input without a captured editor targets the live focused receiver,
      // so a capture frame is neither required nor meaningful. Geometry and
      // focus are resampled at dispatch; this matches the Android executor's
      // explicit exemption of keys from capture-frame authority.
      const focusedWindow = await this.driver.findWindow({ bundleName: p.app, focused: true });
      if (!focusedWindow) { return this.completion( 'rejected', 'stale App context'); }
      const displaySize = await this.driver.getDisplaySize();
      const displayRotation = await this.driver.getDisplayRotation();
      this.session.check(task);
      const liveFrame: NodeFrame = { sequence: '', app: p.app, sessionId: command.sessionId,
        rotation: displayRotation, width: displaySize.x, height: displaySize.y, nodes: [], identities: [],
        png: new ArrayBuffer(0), layoutPurpose: LayoutReadPurpose.Screen, layoutBasis: undefined };
      return this.keyOwned(command, task, liveFrame);
    }
    const frame = this.actFrame !== undefined && this.actFrame.sequence === command.observation?.captureSeq ? this.actFrame :
      this.frames.find((source: NodeFrame) => source.sequence === command.observation?.captureSeq && source.app === p.app && source.sessionId === command.sessionId);
    if (!frame || command.observation?.appContext !== frame.app) { return this.completion( 'rejected', 'capture identity unavailable'); }
    const coordinateTargets = coordinateNodes?.map((node: UINode): CapturedTarget => this.capturedTarget({ nodeId: node.nodeId }, command));
    if (command.observation?.sessionId !== this.session.id) { return this.completion( 'rejected', 'stale App context'); }
    const window = await this.driver.findWindow({ bundleName: p.app, focused: true });
    if (!window) {
      // A local Act has not dispatched input yet. Its sampled window can
      // change here just as in find() or dispatchCurrent(); resample under
      // the same deadline instead of misreporting an injection failure.
      if (this.actFrame !== undefined) { throw new NativeTargetChanged('focused native window unavailable before binding'); }
      return this.completion( 'rejected', 'stale App context');
    }
    const currentSize = await this.driver.getDisplaySize();
    const viewport = command.observation?.viewport as Viewport;
    if (currentSize.x !== viewport.physicalSize[0] || currentSize.y !== viewport.physicalSize[1]) {
      if (this.actFrame !== undefined) { throw new NativeTargetChanged('native display changed before binding'); }
      return this.completion( 'rejected', 'geometry changed');
    }
      switch (command.operation) {
        case 'tap':
          if (p.x !== undefined && p.y !== undefined) {
            if (!Number.isFinite(p.x) || !Number.isFinite(p.y) || p.x < 0 || p.y < 0 || p.x >= frame.width || p.y >= frame.height) {
              return this.completion('rejected', 'coordinates outside capture');
            }
            const point = [Math.floor(p.x), Math.floor(p.y)];
            await this.dispatchCurrent(command, task, frame, () => this.driver.click(point[0], point[1]), coordinateTargets,
              { api: 'Driver.click', coordinateSpace: 'display_px', points: [point] });
          } else {
            const component = await this.find(p.selector, command, task);
            await this.dispatchCurrent(command, task, frame, () => component.click(), undefined,
              { api: 'Component.click', coordinateSpace: 'sdk_component_hit_point' });
          }
          break;
        case 'longPress': case 'doubleTap': {
          // UiTest documents 1500ms as the minimum longClickAt duration.
          // Reject unrepresentable caller timing; never silently stretch it.
          if (command.operation === 'longPress' && (p.durationMs === undefined || !Number.isSafeInteger(p.durationMs) || p.durationMs < 1500)) {
            return this.completion('rejected', 'LONG_PRESS_DURATION_UNSUPPORTED');
          }
          let x = p.x; let y = p.y;
          let targets = coordinateTargets;
          if (p.selector !== undefined) {
            const captured = this.capturedTarget(p.selector, command);
            targets = [captured];
            const target = captured.node;
            x = (target.bounds[0] + target.bounds[2]) / 2;
            y = (target.bounds[1] + target.bounds[3]) / 2;
          }
          if (x === undefined || y === undefined || !Number.isFinite(x) || !Number.isFinite(y) || x < 0 || y < 0 || x >= frame.width || y >= frame.height) {
            return this.completion('rejected', 'coordinates outside capture');
          }
          const px = Math.floor(x); const py = Math.floor(y);
          await this.dispatchCurrent(command, task, frame, () => command.operation === 'longPress'
            ? this.driver.longClick(px, py, p.durationMs!) : this.driver.doubleClick(px, py), targets,
            { api: command.operation === 'longPress' ? 'Driver.longClickAt' : 'Driver.doubleClickAt',
              coordinateSpace: 'display_px', points: [[px, py]], durationMs: command.operation === 'longPress' ? p.durationMs : undefined });
          break;
        }
        case 'type': {
          if (p.text === undefined) { return this.completion( 'rejected', 'text missing'); }
          return this.inputText(command, task, frame);
        }
        case 'key': {
          return this.keyOwned(command, task, frame);
        }
        case 'swipe': case 'gesture': case 'drag': {
          if (!p.from || !p.to || p.from.length !== 2 || p.to.length !== 2 || !p.from.concat(p.to).every((n: number) => Number.isFinite(n)) || p.from[0] < 0 || p.from[0] >= currentSize.x || p.to[0] < 0 || p.to[0] >= currentSize.x || p.from[1] < 0 || p.from[1] >= currentSize.y || p.to[1] < 0 || p.to[1] >= currentSize.y) { return this.completion( 'rejected', 'gesture malformed'); }
          // UiTest's message API requires nonnegative integer pixels. Use the
          // containing pixel after validating the original capture coordinates;
          // rounding could move a valid point onto the excluded display edge.
          const from = p.from.map((n: number) => Math.floor(n));
          const to = p.to.map((n: number) => Math.floor(n));
          const speed = this.speed(Math.hypot(to[0] - from[0], to[1] - from[1]), p.durationMs, 300);
          await this.dispatchCurrent(command, task, frame, () => command.operation === 'drag' ? this.driver.drag(from[0], from[1], to[0], to[1], speed) : this.driver.swipe(from[0], from[1], to[0], to[1], speed), coordinateTargets,
            { api: command.operation === 'drag' ? 'Driver.drag' : 'Driver.swipe', coordinateSpace: 'display_px',
              points: [from, to], speedPxPerSecond: speed });
          break;
        }
        case 'pinch': {
          if (p.scale === undefined || !Number.isFinite(p.scale) || p.scale < 0.2 || p.scale > 5) { return this.completion( 'rejected', 'pinch malformed'); }
          let box: Array<number> = [0, 0, frame.width, frame.height];
          let center = p.center;
          let targets = coordinateTargets;
          if (p.selector) {
            const captured = this.capturedTarget(p.selector, command);
            targets = [captured];
            box = captured.node.bounds;
            center = [(box[0] + box[2]) / 2, (box[1] + box[3]) / 2];
          }
          if (!center || center.length !== 2 || !center.every((n: number) => Number.isFinite(n))) { return this.completion( 'rejected', 'pinch target or center required'); }
          const cx = center[0]; const cy = center[1]; const scale = p.scale;
          if (cx < 0 || cy < 0 || cx >= frame.width || cy >= frame.height) { return this.completion( 'rejected', 'pinch center outside capture'); }
          const radius = Math.floor(Math.min(cx - box[0] - 1, box[2] - cx - 1) / Math.max(1, scale));
          if (radius < 2) { return this.completion( 'rejected', 'pinch span outside capture'); }
          const endRadius = Math.max(1, Math.round(radius * scale));
          const speed = this.speed(Math.abs(endRadius - radius), p.durationMs);
          const paths = [
            [[Math.round(cx - radius), Math.round(cy)], [Math.round(cx - endRadius), Math.round(cy)]],
            [[Math.round(cx + radius), Math.round(cy)], [Math.round(cx + endRadius), Math.round(cy)]]
          ];
          const pointers = await this.driver.createPointers(paths.map((path: Array<Array<number>>) =>
            path.map((point: Array<number>): NativePoint => ({ x: point[0], y: point[1] }))));
          await this.dispatchCurrent(command, task, frame, async () => {
            if (!(await pointers.inject(speed))) { throw new Error('multi-pointer completion unconfirmed'); }
          }, targets, { api: 'Driver.injectMultiPointerAction', coordinateSpace: 'display_px', pointerPaths: paths,
            speedPxPerSecond: speed });
          break;
        }
        case 'background': {
          if (p.durationMs !== undefined && (!Number.isInteger(p.durationMs) || p.durationMs < 0 || p.durationMs > 10000)) { return this.completion( 'rejected', 'bounded duration required'); }
          if (p.abilityName !== undefined && !/^[A-Za-z0-9_.$]+$/.test(p.abilityName)) { return this.completion( 'rejected', 'explicit ability name invalid'); }
          const lifecycle = this.abilityLifecycle(command, task);
          const before = await lifecycle.read({ bundleName: p.app, abilityName: p.abilityName, state: 'FOREGROUND' });
          if (before.status !== 'confirmed') { return this.completion('rejected', 'background_foreground_' + before.status); }
          const identity = before.record!;
          // Use the official return-to-home operation. Its SDK mapping owns
          // platform-specific key sequences; completion needs the same PAGE's
          // actual foreground-to-background lifecycle transition.
          await this.dispatchCurrent(command, task, frame, async (): Promise<void> => {
            this.lifecycleDiagnostic(command, 'home_dispatch');
            await this.driver.pressHome();
            this.lifecycleDiagnostic(command, 'home_api_completed');
          });
          const background = await lifecycle.awaitState({ bundleName: p.app, abilityName: identity.abilityName,
            state: 'BACKGROUND', expected: identity });
          if (background.status !== 'confirmed') {
            return this.completion('failed', 'home_completed_background_' + background.status);
          }
          if (p.durationMs !== undefined) {
            const now = (): number => systemDateTime.getUptime(systemDateTime.TimeType.STARTUP, false);
            const deadline = now() + p.durationMs;
            while (now() < deadline) {
              this.session.check(task);
              await new Promise<void>((resolve: () => void) => setTimeout(resolve, Math.min(50, Math.max(0, deadline - now()))));
              this.session.check(task);
            }
            // The held device and authored duration authorize this return.
            // Preserve the target instance, not an arbitrary launcher's window.
            const resumable = await lifecycle.read({ bundleName: p.app, abilityName: identity.abilityName,
              state: 'BACKGROUND', expected: identity });
            if (resumable.status !== 'confirmed') { return this.completion('failed', 'background_completed_resume_' + resumable.status); }
            this.session.check(task);
            return this.launchAbility(command, task, identity);
          }
          return this.completion('completed', 'home_completed_target_background');
        }
        default: return this.completion( 'rejected', 'operation unsupported');
      }
        return this.completion( 'completed', 'uitest_operation_promise_completed');
  }
}
