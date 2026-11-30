import { NativeReadAbandoned } from './NativeUiTest';
import { EditorLayoutFailure } from './EditorLayout';
import { UiTestBackend, NativePoint, NativeComponentHandle, NativeWindowHandle, AccessibilityScope,
  LayoutReadPurpose, LayoutBasis, ComponentLookupStage, NativeComponentSelector, ComponentSelectorKind } from './UiTestBackend';
import keyCode from '@ohos.multimodalInput.keyCode';
import { abilityDelegatorRegistry } from '@kit.TestKit';
import util from '@ohos.util';
import systemDateTime from '@ohos.systemDateTime';
import image from '@ohos.multimedia.image';
import { Capability, NativeActRequest, NativeActResult, NativeCandidate, NativeCaptureEvidence, NativeCaptureRef, NativeCommand, NativeExecutionReply, NativeTargetGuard, UINode } from '../protocol/Generated';
import { NativeAct, ActFrame, ActPort, ActFailure, ActStageTimer, NativeTargetChanged, actNow } from './NativeAct';
import { ExecutionSession, ExecutionTask, ExecutionAdmissionFailure, ExecutionStopped } from './ExecutionSession';
import { abilityLaunchCommand, abilityCommandCompletion } from './AbilityLaunch';
import { AbilityIdentity, AbilityLifecycle, AbilityLifecycleDiagnostic } from './AbilityLifecycle';
import { VisualGuardValue, visualGuardBounds } from './VisualGuard';
import { LayoutCapture, LayoutSnapshot, LayoutIdentity, parseNativeLayoutRead, sameLayoutIdentity, editorSelectorTree } from './NativeLayout';
import { CaptureStage, NativeObservationFailure, ObservationFailureCode, NativeAPIFailure, nativeSDKCode,
  NativeComponentLookupFailure, ComponentLookupShape } from './NativeReadError';
import { TextInputGuard, TextInputStep, TextInputCheck, TextInputReadAPI, TextInputFailureBasis } from './TextInputGuard';
import { freshConditionIntervalMs } from './ComponentChanges';
interface Selector { nodeId: string; }
interface Params { app: string; abilityName?: string; launchType?: string; arguments?: Record<string, string>; selector?: Selector; text?: string; replace?: boolean; key?: string; x?: number; y?: number; from?: Array<number>; to?: Array<number>; center?: Array<number>; scale?: number; durationMs?: number; visualGuard?: VisualGuardValue; }
interface Viewport { physicalSize: Array<number>; logicalSize: Array<number>; orientation: string; transform: Array<number>; }
interface NodeFrame { sequence: string; app: string; sessionId: string; rotation: number; width: number; height: number; nodes: Array<UINode>; identities: Array<LayoutIdentity>; png: ArrayBuffer; layoutPurpose: LayoutReadPurpose; layoutBasis: LayoutBasis | undefined; }
export interface Capture { projection: string; treeStructure?: string; treeComplete?: boolean; tree?: Array<UINode>; screenshot?: string; appContext: string; viewport: Viewport; captureSeq: string; sessionId: string; capture: NativeCaptureEvidence; }
interface PendingCapture { frame: NodeFrame; capture: Capture; }
interface CapturedTarget { frame: NodeFrame; node: UINode; identity: LayoutIdentity; }
interface DispatchTargetFact { identity: LayoutIdentity; bounds: Array<number>; captureSeq: string; binding: string; }
interface DispatchGeometryFact { widthPx: number; heightPx: number; rotation: number; }
interface DispatchInput {
  api: string; coordinateSpace: string; points?: Array<Array<number>>; pointerPaths?: Array<Array<Array<number>>>;
  durationMs?: number; speedPxPerSecond?: number;
}
enum TextInputReadPurpose { Focus = 'focus', Edit = 'edit', Readback = 'readback' }
interface TextInputState { text: string; bounds: Array<number>; focused: boolean; protected: boolean; }
interface OperationCompletion { status: string; code: string; }
interface TextInputProgress { sessionId: string; sequence: string; completed: boolean; lastCompletedStep: TextInputStep; }
interface TextInputFocusResult { failure?: OperationCompletion; target?: NativeComponentHandle; }
enum TextInputPhase {
  Start = 'start', Admitted = 'admitted', Dispatch = 'dispatch', Completed = 'completed',
  Unconfirmed = 'unconfirmed', NotDispatched = 'not_dispatched', NotNeeded = 'not_needed',
  Readback = 'readback', Failed = 'failed', Rejected = 'rejected', Finished = 'finished'
}
export class NativeExecutor implements ActPort {
  private driver: UiTestBackend;
  private seq: number = 0;
  private actCaptureSeq: number = 0;
  private frames: Array<NodeFrame> = [];
  private frameBytes: number = 0;
  private session: ExecutionSession;
  private allowed: Array<string>;
  private pendingCapture?: PendingCapture;
  private pendingCandidate?: NativeCandidate;
  private actFrame?: ActFrame;
  private output: (message: string) => void;
  constructor(session: ExecutionSession, allowed: Array<string>, driver: UiTestBackend,
    output: (message: string) => void) {
    this.session = session; this.allowed = allowed; this.driver = driver;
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
      if (window === null) { outcome = 'returned_null'; return 'unknown'; }
      readAPI = 'UiWindow.getBundleName';
      const app = await window.getBundleName();
      outcome = 'completed';
      return this.allowed.includes(app) ? app : 'unknown';
    } catch (error) {
      outcome = error instanceof NativeReadAbandoned ? 'abandoned' : error instanceof NativeAPIFailure ? 'sdk_exception' : 'failed';
      sdkCode = nativeSDKCode(error as Object);
      if (error instanceof NativeReadAbandoned) { throw error; }
      if (error instanceof NativeObservationFailure) { throw error; }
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
    for (const operation of ['observe', 'tap', 'longPress', 'doubleTap', 'type', 'key', 'swipe', 'gesture', 'drag', 'pinch', 'background', 'launch', 'terminate']) {
      const capability: Capability = { operation: operation, status: 'available', protocolVersion: '2.0.0', certaintyMode: 'native_rpc', basis: 'Initialized official UiTest executor; completion is reported by the current SDK call' };
      if (['tap', 'longPress', 'doubleTap', 'swipe', 'gesture', 'drag', 'pinch'].includes(operation)) {
        capability.basis += '; geometry/retained-target guards precede each atomic SDK call; no per-pointer callback, in-flight geometry check or cancellation boundary; completion does not prove business consumption';
      }
      if (operation === 'key') { capability.supportedKeys = ['Enter', 'Backspace', 'Escape', 'Back', 'Home', 'Tab']; }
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
    const action = new NativeAct(this.session, this.allowed, this);
    return action.execute(request, task);
  }
  async changeGeneration(current: () => void): Promise<string | undefined> {
    current(); const generation = await this.driver.changeGeneration(); current(); return generation;
  }
  async waitForChange(generation: string | undefined, current: () => void, task: ExecutionTask): Promise<void> {
    current();
    if (generation === undefined) { return; }
    const remaining = task.deadline === undefined ? freshConditionIntervalMs : Math.max(0, task.deadline - actNow());
    await this.driver.waitForChange(generation, Math.min(freshConditionIntervalMs, remaining));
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
    let finalWindowFound: boolean | undefined;
    let globalWindowFound: boolean | undefined;
    let globalFocusedApp: string | undefined;
    let readFailure: Object | undefined;
    const requireFocusedApp = async (initial: boolean): Promise<void> => {
      timing.start(initial ? 'initialWindow' : 'finalWindow');
      const window = await this.driver.findWindow({ bundleName: app, focused: true });
      if (initial) { initialWindowFound = window !== null; }
      else { finalWindowFound = window !== null; }
      current();
      if (window !== null) { return; }
      // A filtered miss does not establish that another App owns focus. During
      // window transitions there may be no focused window at all. Only a fresh
      // global focused owner can prove foreign focus; neither global outcome
      // may turn the failed frame into an actionable snapshot.
      readAPI = 'Driver.findWindow(global focused)';
      timing.start('globalWindow');
      const globalWindow = await this.driver.findWindow({ focused: true });
      globalWindowFound = globalWindow !== null; current();
      if (globalWindow === null) { throw new NativeTargetChanged('focused window unavailable'); }
      readAPI = 'UiWindow.getBundleName(global focused)';
      timing.start('globalBundle');
      globalFocusedApp = await globalWindow.getBundleName(); current();
      // Before any input, a focused window without an owner is an unready
      // sample. The original action waits for change without admitting it.
      if (initial && globalFocusedApp === '' && task.completedEffects === 0 && !task.inFlight) {
        throw new NativeTargetChanged('focused window owner unavailable');
      }
      if (typeof globalFocusedApp !== 'string' || globalFocusedApp.length === 0) { throw new ActFailure('TARGET_FACT_UNAVAILABLE'); }
      if (globalFocusedApp !== app) { throw new ActFailure('APP_NOT_FOREGROUND'); }
      throw new NativeTargetChanged('focused window changed between samples');
    };
    const failed = (error: Object, outcome: string): void => {
      this.diagnostic('VILOX_ACT_FRAME_READ ' + JSON.stringify({ requestId: task.requestId, sessionId: this.session.id,
        sequence: task.sequence, captureSeq: sequence, app: app, purpose: purpose, phase: phase, readAPI: readAPI,
        outcome: outcome, initialWindowFound: initialWindowFound, finalWindowFound: finalWindowFound,
        globalWindowFound: globalWindowFound, globalFocusedApp: globalFocusedApp,
        elapsedMs: Math.max(0, actNow() - started), sessionState: this.session.status().state,
        completedEffects: task.completedEffects, inputInFlight: task.inFlight, sdkCode: nativeSDKCode(error),
        failure: error instanceof ActFailure ? error.code : error instanceof NativeTargetChanged ? 'CAPTURE_CHANGED' : undefined,
        editorReadStage: error instanceof EditorLayoutFailure ? error.stage : undefined,
        editorReadExitCode: error instanceof EditorLayoutFailure ? error.exitCode : undefined,
        editorReadBytes: error instanceof EditorLayoutFailure ? error.bytes : undefined }));
    };
    try {
      await requireFocusedApp(true);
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
      catch (error) { readFailure = error as Object; current(); throw new ActFailure('CAPTURE_FAILED'); }
      current();
      if (pixels) { phase = 'screenshot'; readAPI = 'UiTestBackend.screenshot'; timing.start('screenshot'); }
      const png = pixels ? await this.screenshot() : new ArrayBuffer(0); current();
      phase = 'final_geometry'; readAPI = 'Driver.getDisplaySize';
      timing.start('finalDisplaySize');
      const finalSize = await this.driver.getDisplaySize(); current();
      readAPI = 'Driver.getDisplayRotation';
      timing.start('finalRotation');
      const finalRotation = await this.driver.getDisplayRotation(); current();
      phase = 'final_window'; readAPI = 'Driver.findWindow';
      await requireFocusedApp(false);
      timing.start('frameAssembly');
      if (finalSize.x !== size.x || finalSize.y !== size.y || finalRotation !== rotation) { throw new NativeTargetChanged('local display changed'); }
      const screenFrame: ActFrame | undefined = screen === undefined ? undefined : {
        app: app, sequence: sequence + ':screen', sessionId: this.session.id, width: size.x, height: size.y,
        rotation: rotation, tree: screen.tree, nodes: screen.nodes, identities: screen.identities, png: png,
        layoutPurpose: LayoutReadPurpose.Screen, layoutBasis: screen.basis, selectorTree: screen.tree
      };
      const frame: ActFrame = { app: app, sequence: sequence, sessionId: this.session.id, width: size.x, height: size.y,
        rotation: rotation, tree: layout.tree, nodes: layout.nodes, identities: layout.identities, png: png,
        layoutPurpose: purpose, layoutBasis: layout.basis, screenFrame: screenFrame,
        selectorTree: screen === undefined ? layout.tree : editorSelectorTree(layout, screen) };
      outcome = 'completed'; return frame;
    } catch (error) {
      failedStage = timing.current(); timing.start('failureDiagnostic');
      const cause = readFailure === undefined ? error as Object : readFailure;
      const nullWindow = error instanceof ActFailure && error.code === 'APP_NOT_FOREGROUND' &&
        (phase === 'initial_window' && initialWindowFound === false || phase === 'final_window' && finalWindowFound === false);
      failed(cause, nullWindow ? 'returned_null' : cause instanceof NativeAPIFailure ? 'sdk_exception' : 'guard_failed');
      throw error as Error;
    } finally {
      // A frame contains copied facts, never SDK window handles. Release those
      // handles before another local sample, including a long missing-target wait.
      timing.start('cleanup');
      try { await this.driver.cleanup(true); }
      catch (error) {
        outcome = 'cleanup_failed'; failedStage = timing.current(); timing.start('failureDiagnostic');
        task.resourceUncertain = true;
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
    admit: Array<UINode>): Promise<NativeExecutionReply> {
    const started = actNow(); const timing = new ActStageTimer(); timing.start('prepare');
    let replyStatus: string | undefined; let replyReturned = false; let failedStage: string | undefined;
    params['app'] = frame.app;
    const viewport: Viewport = { physicalSize: [frame.width, frame.height], logicalSize: [frame.width, frame.height],
      orientation: frame.width > frame.height ? 'landscape' : 'portrait', transform: [1, 0, 0, 1, 0, 0] };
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
      try {
        if (!task.inFlight) {
          timing.start('cleanup');
          try { await this.driver.cleanup(true); }
          catch (error) { replyReturned = false; failedStage = 'cleanup'; task.resourceUncertain = true; throw new ActFailure('CAPTURE_FAILED'); }
        }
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
  // Candidate facts guide a later full observation. They grant no input
  // authority and never enter the retained capture frames.
  async candidate(fields: Array<string>, current?: () => void): Promise<NativeCandidate> {
    if (current) { current(); }
    const driver = current === undefined ? this.driver : this.driver.forObservation(current);
    const started = actNow();
    let stage: CaptureStage = CaptureStage.Window;
    let readAPI = 'Driver.findWindow';
    let validation: string | undefined;
    let failure: NativeObservationFailure | undefined;
    let candidate: NativeCandidate | undefined;
    try {
      const sessionId = this.session.id;
      readAPI = 'UiWindow.getBundleName';
      const app = await this.readFocusedWindowApp(driver, current, 'focused_window_missing');
      if (typeof app !== 'string') { validation = 'foreground_app_invalid'; throw new Error('foreground application unavailable'); }
      stage = CaptureStage.Geometry;
      readAPI = 'Driver.getDisplaySize';
      const size = await driver.getDisplaySize();
      if (current) { current(); }
      readAPI = 'Driver.getDisplayRotation';
      const rotation = await driver.getDisplayRotation();
      if (current) { current(); }
      if (!Number.isSafeInteger(size.x) || !Number.isSafeInteger(size.y) || size.x < 1 || size.y < 1 ||
          !Number.isInteger(rotation) || rotation < 0 || rotation > 3) { validation = 'display_geometry_invalid'; throw new Error('display geometry unavailable'); }
      const sequence = String(this.seq + 1);
      stage = CaptureStage.Layout;
      // Candidate is read-only and retains no input handle. Its App tree needs
      // neither foreign-window AX collision inventory nor unrequested fields.
      // UiTest still supplies one complete dump; no extra per-field SDK reads.
      readAPI = 'UiTestBackend.layout';
      const read = await driver.layout(LayoutReadPurpose.Screen);
      readAPI = 'parseNativeLayoutRead';
      const layout = parseNativeLayoutRead(read, app, sequence, size.x, size.y, false, fields);
      if (current) { current(); }
      stage = CaptureStage.FinalRead;
      readAPI = 'Driver.getDisplaySize';
      const finalSize = await driver.getDisplaySize();
      if (current) { current(); }
      readAPI = 'Driver.getDisplayRotation';
      const finalRotation = await driver.getDisplayRotation();
      if (current) { current(); }
      readAPI = 'Driver.findWindow';
      const after = await driver.findWindow({ bundleName: app, focused: true });
      if (current) { current(); }
      if (!after) { validation = 'final_window_missing'; throw new NativeObservationFailure(ObservationFailureCode.CaptureChanged, CaptureStage.FinalRead); }
      if (!Number.isSafeInteger(finalSize.x) || !Number.isSafeInteger(finalSize.y) || finalSize.x < 1 || finalSize.y < 1 ||
          !Number.isInteger(finalRotation) || finalRotation < 0 || finalRotation > 3) { validation = 'final_geometry_invalid'; throw new Error('display context unavailable'); }
      if (sessionId !== this.session.id || rotation !== finalRotation || finalSize.x !== size.x || finalSize.y !== size.y) {
        validation = 'capture_context_changed';
        throw new NativeObservationFailure(ObservationFailureCode.CaptureChanged, CaptureStage.FinalRead);
      }
      const viewport: Viewport = { physicalSize: [size.x, size.y], logicalSize: [size.x, size.y], orientation: size.x > size.y ? 'landscape' : 'portrait', transform: [1, 0, 0, 1, 0, 0] };
      candidate = { captureSeq: sequence, sessionId: sessionId,
        appContext: app, viewport: viewport, tree: layout.tree, treeStructure: 'hierarchical', treeComplete: true };
    } catch (error) {
      if (error instanceof NativeReadAbandoned) { throw error; }
      failure = error instanceof NativeObservationFailure ? error : new NativeObservationFailure(ObservationFailureCode.CaptureFailed, stage, error);
      if (failure.diagnostics.length === 0) { failure.recordStage(stage); }
      this.diagnostic('VILOX_CANDIDATE_READ_FAILED ' + JSON.stringify({ sessionId: this.session.id,
        timeMs: actNow(), elapsedMs: Math.max(0, actNow() - started), stage: stage, readAPI: readAPI,
        code: failure.code, validation: validation, sdkCode: nativeSDKCode(error as Object) }));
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
    const app = await this.readFocusedWindowApp(driver, current, 'focused native window unavailable');
    stage = CaptureStage.Geometry;
    const size = await driver.getDisplaySize();
    if (current) { current(); }
    const rotation = await driver.getDisplayRotation();
    if (current) { current(); }
    if (!Number.isInteger(size.x) || !Number.isInteger(size.y) || size.x < 1 || size.y < 1) { throw new Error('display geometry unavailable'); }
    const sequence = String(this.seq + 1);
    stage = CaptureStage.Layout;
    const layout: LayoutCapture = projection === 'pixels' ? { tree: [], nodes: [], identities: [], accessibilityCounts: {} } : await this.layout(app, sequence, size.x, size.y, LayoutReadPurpose.Screen, driver);
    if (current) { current(); }
    stage = CaptureStage.Screenshot;
    const png = projection === 'tree' ? new ArrayBuffer(0) : await this.screenshot(driver);
    if (current) { current(); }
    stage = CaptureStage.FinalRead;
    const finalLayout = projection === 'combined' ? await this.layout(app, sequence, size.x, size.y, LayoutReadPurpose.Screen, driver) : undefined;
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
      frame: { sequence: sequence, app: app, sessionId: sessionId, rotation: rotation, width: size.x, height: size.y, nodes: layout.nodes, identities: layout.identities, png: png,
        layoutPurpose: LayoutReadPurpose.Screen, layoutBasis: projection === 'pixels' ? undefined : LayoutBasis.Merged },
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
  private async layout(app: string, sequence: string, width: number, height: number, purpose: LayoutReadPurpose,
    driver?: UiTestBackend, timing?: ActStageTimer, prefix: string = 'layout', deadline?: number): Promise<LayoutSnapshot> {
    timing?.start(prefix + 'Read');
    const read = await (driver === undefined ? this.driver : driver).layout(purpose, deadline);
    timing?.start(prefix + 'Parse');
    if (purpose === LayoutReadPurpose.Screen && read.basis !== LayoutBasis.Merged) { throw new Error('screen layout basis unavailable'); }
    return parseNativeLayoutRead(read, app, sequence, width, height, this.driver.accessibilityScope() === AccessibilityScope.AllWindows);
  }
  private async screenshot(driver?: UiTestBackend): Promise<ArrayBuffer> { return (driver === undefined ? this.driver : driver).screenshot(); }
  private async readFocusedWindowApp(driver: UiTestBackend, current: (() => void) | undefined, missing: string): Promise<string> {
    const window: NativeWindowHandle | null = await driver.findWindow({ focused: true });
    if (current) { current(); }
    if (window === null) { throw new Error(missing); }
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
    // Component.inputText addresses the retained window-local editor directly.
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
  private async admitCoordinates(targets: Array<CapturedTarget>, command: NativeCommand): Promise<void> {
    const source = targets[0].frame;
    const started = actNow(); let layoutCompleted = false; let layoutMs: number | undefined; let admitted = false;
    const timing = new ActStageTimer();
    try {
      const layout = await this.layout(source.app, source.sequence, source.width, source.height, LayoutReadPurpose.Screen, undefined, timing);
      layoutCompleted = true; layoutMs = Math.max(0, actNow() - started);
      timing.start('targetGuard');
      for (const target of targets) { this.currentTarget(layout, target.identity, target.node, command.targetGuard); }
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
    task: ExecutionTask): Promise<NativeComponentHandle> {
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
      const before = await this.layout(source.app, source.sequence, source.width, source.height, guardPurpose,
        undefined, undefined, 'layout', task.deadline);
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
      const after = await this.layout(source.app, source.sequence, source.width, source.height, guardPurpose,
        undefined, undefined, 'layout', task.deadline);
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
    await this.driver.cleanup(true);
    this.frames = []; this.frameBytes = 0; this.discardRead();
  }
  private completion(status: string, code: string): OperationCompletion {
    return { status: status, code: code.substring(0, 300) };
  }
  private lifecycleDiagnostic(command: NativeCommand, phase: string): void {
    this.diagnostic('VILOX_LIFECYCLE ' + JSON.stringify({ requestId: command.requestId, sessionId: command.sessionId,
      sequence: command.sequence, operation: command.operation, timeMs: actNow(), phase: phase }));
  }
  private abilityLifecycle(command: NativeCommand, task: ExecutionTask): AbilityLifecycle {
    return new AbilityLifecycle(task.deadline!, (): void => this.session.check(task), (): void => { task.resourceUncertain = true; },
      (sample: AbilityLifecycleDiagnostic): void => {
        this.diagnostic('VILOX_ABILITY_LIFECYCLE ' + JSON.stringify({ requestId: command.requestId, sessionId: command.sessionId,
          sequence: command.sequence, operation: command.operation, timeMs: actNow(), sample: sample }));
      });
  }
  private async focusedKeyState(command: NativeCommand, task: ExecutionTask, frame: NodeFrame, readback: boolean): Promise<void> {
    const selector = (command.params as Params).selector;
    const selected = frame.nodes.filter((node: UINode): boolean => node.nodeId === selector?.nodeId);
    if (selected.length !== 1) { throw new NativeTargetChanged('focused key capture target unavailable'); }
    const expected = selected[0];
    const identity = frame.identities[frame.nodes.indexOf(expected)];
    const purpose = readback ? LayoutReadPurpose.Editor : frame.layoutPurpose;
    const layout = await this.layout(frame.app, frame.sequence, frame.width, frame.height, purpose, undefined, undefined, 'layout', task.deadline);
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
  private async dispatchCurrent(command: NativeCommand, task: ExecutionTask, frame: NodeFrame, action: () => Promise<void>,
    coordinateTargets?: Array<CapturedTarget>, input?: DispatchInput): Promise<void> {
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
      if ((command.params as Params).visualGuard !== undefined) { timing.start('visualGuard'); }
      await this.validateVisualGuard(command, frame);
      if (command.operation === 'key' && (command.params as Params).selector !== undefined) {
        timing.start('focusedKeyGuard');
        await this.focusedKeyState(command, task, frame, false);
      }
      if (coordinateTargets !== undefined && coordinateTargets.length > 0) {
        timing.start('coordinateGuard'); await this.admitCoordinates(coordinateTargets, command);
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
      timing.start('stepAdmission');
      await this.session.step(task, async (): Promise<void> => {
        diagnostic('sdk_call_admitted');
        sdkStarted = true; sdkStartMs = actNow(); timing.start('sdk');
        try { await action(); sdkCompleted = true; }
        catch (error) { sdkCode = nativeSDKCode(error as Object); failedStage = 'sdk'; throw error as Error; }
        finally { sdkEndMs = actNow(); timing.start('stepSettlement'); }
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
  private async textInputRead<T>(read: Promise<T>, sessionId: string, guard: TextInputGuard): Promise<T> {
    const value = await read;
    if (sessionId !== this.session.id || this.session.status().state !== 'running') { guard.expect(false, TextInputCheck.Session); }
    return value;
  }
  private async textInputContext(command: NativeCommand, frame: NodeFrame, guard: TextInputGuard): Promise<void> {
    guard.reading(TextInputCheck.DisplaySize, TextInputReadAPI.DisplaySize);
    const size = await this.textInputRead(this.driver.getDisplaySize(), command.sessionId, guard);
    guard.expect(size.x === frame.width, TextInputCheck.Width);
    guard.expect(size.y === frame.height, TextInputCheck.Height);
    guard.reading(TextInputCheck.Rotation, TextInputReadAPI.Rotation);
    const rotation = await this.textInputRead(this.driver.getDisplayRotation(), command.sessionId, guard);
    guard.expect(rotation === frame.rotation, TextInputCheck.Rotation);
    // Query the current focused window last. Reading a property on an older
    // window handle would refresh the same SDK inventory a second time.
    await this.textInputForeground(command, frame, guard);
  }
  private async textInputForeground(command: NativeCommand, frame: NodeFrame, guard: TextInputGuard): Promise<void> {
    guard.reading(TextInputCheck.Window, TextInputReadAPI.Window);
    const window = await this.textInputRead(this.driver.findWindow({ bundleName: frame.app, focused: true }), command.sessionId, guard);
    if (window === null) {
      // A missing target window alone can be a transition. Only a positive
      // global owner proves that a different App took focus from the editor.
      const focused = await this.textInputRead(this.driver.findWindow({ focused: true }), command.sessionId, guard);
      if (focused !== null) {
        const owner = await this.textInputRead(focused.getBundleName(), command.sessionId, guard);
        if (typeof owner === 'string' && owner.length > 0 && owner !== frame.app) {
          throw new ActFailure('APP_NOT_FOREGROUND');
        }
      }
    }
    guard.expect(window !== null, TextInputCheck.Foreground);
  }
  private async textInputState(command: NativeCommand, task: ExecutionTask, frame: NodeFrame, purpose: TextInputReadPurpose,
    guard: TextInputGuard): Promise<TextInputState> {
    const params = command.params as Params;
    const index = frame.nodes.findIndex((node: UINode) => node.nodeId === params.selector?.nodeId);
    guard.expect(index >= 0, TextInputCheck.CaptureTarget);
    guard.reading(TextInputCheck.Session, TextInputReadAPI.Session);
    guard.expect(this.session.status().state === 'running', TextInputCheck.Session);
    const expected = frame.nodes[index];
    const identity = frame.identities[index];
    // Each editing step consumes one fresh native snapshot. Identity, text,
    // focus and bounds come from that same snapshot rather than independent
    // getters which each refresh the SDK window inventory. Never reselect by
    // logical ID after an earlier step changed the UI.
    guard.reading(TextInputCheck.Layout, TextInputReadAPI.Layout);
    const readPurpose = purpose === TextInputReadPurpose.Focus ? frame.layoutPurpose : LayoutReadPurpose.Editor;
    const layout = parseNativeLayoutRead(await this.textInputRead(this.driver.layout(readPurpose, task.deadline), command.sessionId, guard),
      frame.app, frame.sequence, frame.width, frame.height, this.driver.accessibilityScope() === AccessibilityScope.AllWindows);
    const indices: Array<number> = [];
    for (let offset = 0; offset < layout.identities.length; offset++) {
      if (sameLayoutIdentity(identity, layout.identities[offset])) { indices.push(offset); }
    }
    guard.expect(indices.length === 1, TextInputCheck.Identity);
    // Editing and readback consume this exact window/hash tuple. They do not
    // select an SDK component by numeric AX ID. Only find() needs global AX
    // uniqueness; an unrelated window's alias cannot change this editor.
    const current = layout.nodes[indices[0]];
    this.diagnostic('VILOX_EDITOR_READ session=' + command.sessionId + ' sequence=' + command.sequence +
      ' sourceCaptureSeq=' + frame.sequence + ' phase=' + purpose + ' purpose=' + readPurpose +
      ' basis=' + layout.basis + ' identity=' + JSON.stringify(identity));
    if (purpose === TextInputReadPurpose.Focus) {
      guard.expect(layout.basis === frame.layoutBasis, TextInputCheck.TargetFacts);
      try { this.currentTargetFacts(current, expected, command.targetGuard); }
      catch (error) {
        guard.failed(TextInputCheck.TargetFacts);
        if (error instanceof Error) { throw error; }
        throw new Error('native target fact validation failed');
      }
    }
    guard.expect(current.id === expected.id, TextInputCheck.TreeID);
    guard.expect(current.class === expected.class, TextInputCheck.TreeType);
    guard.expect(current.editable === true, TextInputCheck.Editable);
    guard.expect(typeof current.text === 'string', TextInputCheck.ValueType);
    if (purpose !== TextInputReadPurpose.Readback) {
      guard.expect(current.enabled, TextInputCheck.TreeEnabled);
      if (purpose === TextInputReadPurpose.Edit) {
        if (!current.focused) {
          // A system page can take focus while the dump still includes the
          // original editor. Inspect focus before classifying this failure.
          await this.textInputForeground(command, frame, guard);
        }
        guard.expect(!!current.focused, TextInputCheck.TreeFocus);
      }
      // Visibility and a nonempty hit rectangle admit a focus click only.
      // Once this exact editor is focused, keyboard input remains valid while
      // it is covered or outside the visible scroll viewport.
      if (!current.focused) {
        guard.expect(!!current.visible, TextInputCheck.Visible);
        guard.expect(current.bounds[2] > current.bounds[0], TextInputCheck.BoundsWidth);
        guard.expect(current.bounds[3] > current.bounds[1], TextInputCheck.BoundsHeight);
      }
      await this.textInputContext(command, frame, guard);
    }
    // A completed edit may blur, disable or move its editor. Final readback
    // proves the original native target and its value; it admits no next input.
    return { text: current.text!, bounds: current.bounds, focused: !!current.focused,
      protected: current.inputProtection !== 'public' };
  }
  private textInputPhase(progress: TextInputProgress, step: TextInputStep, phase: TextInputPhase,
    state?: TextInputState): void {
    // Correlate the original input with platform paste/IME logs. SDK settlement
    // and App value changes are distinct; never log text, selectors or errors.
    let message = 'VILOX_TEXT_INPUT_PHASE session=' + progress.sessionId + ' sequence=' + progress.sequence +
      ' time_ms=' + String(systemDateTime.getUptime(systemDateTime.TimeType.STARTUP, false)) +
      ' step=' + step + ' phase=' + phase;
    if (state !== undefined) { message += ' valueEmpty=' + String(state.text.length === 0) + ' focused=' + String(state.focused); }
    this.diagnostic(message);
  }
  private textInputFailure(progress: TextInputProgress, basis: string): OperationCompletion {
    this.textInputPhase(progress, progress.lastCompletedStep, progress.completed ? TextInputPhase.Failed : TextInputPhase.Rejected);
    return this.completion(progress.completed ? 'failed' : 'rejected', basis);
  }
  private textInputPreconditionFailure(progress: TextInputProgress, guard: TextInputGuard, error: Object): OperationCompletion {
    const code = error instanceof ActFailure && error.code === 'APP_NOT_FOREGROUND' ? error.code :
      guard.terminalBasis(TextInputFailureBasis.Precondition, error);
    return this.textInputFailure(progress, code);
  }
  private async textInputEffect(task: ExecutionTask, progress: TextInputProgress, step: TextInputStep,
    guard: TextInputGuard, action: () => Promise<void>): Promise<OperationCompletion | undefined> {
    let dispatched = false;
    guard.reading(TextInputCheck.DispatchCurrent, TextInputReadAPI.DispatchCurrent);
    try {
      await this.session.step(task, () => {
        dispatched = true;
        this.textInputPhase(progress, step, TextInputPhase.Dispatch);
        return action();
      });
    } catch (error) {
      if (dispatched) {
        this.textInputPhase(progress, step, TextInputPhase.Unconfirmed);
        console.error('VILOX_TEXT_INPUT_UNCONFIRMED ' + guard.terminalBasis(TextInputFailureBasis.Dispatch, error));
        throw new Error('text input dispatch completion unconfirmed');
      }
      this.textInputPhase(progress, step, TextInputPhase.NotDispatched);
      return this.textInputFailure(progress, guard.terminalBasis(TextInputFailureBasis.Stopped, error));
    }
    progress.completed = true;
    progress.lastCompletedStep = step;
    this.textInputPhase(progress, step, TextInputPhase.Completed);
    return undefined;
  }
  private async focusTextInput(command: NativeCommand, task: ExecutionTask, frame: NodeFrame,
    progress: TextInputProgress): Promise<TextInputFocusResult> {
    const guard = new TextInputGuard(TextInputStep.Focus, progress.lastCompletedStep);
    let target: NativeComponentHandle;
    try {
      // A captured focused editor may already accept input. Revalidate the
      // original target and current context before avoiding a redundant tap.
      // Later editing steps still take their own fresh admission reads.
      const selector = (command.params as Params).selector;
      const captured = frame.nodes.find((node: UINode) => node.nodeId === selector?.nodeId);
      if (captured?.focused) {
        const state = await this.textInputState(command, task, frame, TextInputReadPurpose.Focus, guard);
        if (state.focused) { this.textInputPhase(progress, TextInputStep.Focus, TextInputPhase.Admitted, state); return {}; }
      }
      // Ordinary selector admission already checks the captured tuple and
      // uniqueness around one SDK handle lookup. Its click resolves that same
      // native window/hash; later key steps need current layout facts, not a
      // newly selected handle for every attribute read.
      guard.reading(TextInputCheck.NativeBinding, TextInputReadAPI.NativeBinding);
      target = await this.find((command.params as Params).selector, command, task);
      await this.textInputContext(command, frame, guard);
    } catch (error) {
      if (this.actFrame !== undefined && error instanceof NativeTargetChanged) { throw error; }
      return { failure: this.textInputPreconditionFailure(progress, guard, error) };
    }
    const focusGeneration = await this.driver.changeGeneration();
    const failure = await this.textInputEffect(task, progress, TextInputStep.Focus, guard, () => target.click());
    if (failure) { return { failure: failure }; }
    // Focus click completes before the software keyboard and focus settle.
    // Wait for the actual component change so the next edit-state read observes
    // the focused editor rather than the pre-click unfocused one.
    await this.waitForChange(focusGeneration, () => this.session.check(task), task);
    return { target: target };
  }
  private async textInputStep(command: NativeCommand, task: ExecutionTask, frame: NodeFrame,
    progress: TextInputProgress, step: TextInputStep, requiredText: string | undefined,
    prepare: (state: TextInputState) => Promise<() => Promise<void>>): Promise<OperationCompletion | undefined> {
    const guard = new TextInputGuard(step, progress.lastCompletedStep);
    let action: () => Promise<void>;
    try {
      const state = await this.textInputState(command, task, frame, TextInputReadPurpose.Edit, guard);
      if (requiredText !== undefined) { guard.expect(state.text === requiredText, TextInputCheck.RequiredValue); }
      // The returned action contains only the SDK effect. Binding and target
      // checks stay outside session.step(), so a preflight rejection cannot be
      // misclassified as an in-flight input with unknown application effect.
      action = await prepare(state);
      this.textInputPhase(progress, step, TextInputPhase.Admitted, state);
    } catch (error) {
      if (this.actFrame !== undefined && error instanceof NativeTargetChanged) { throw error; }
      return this.textInputPreconditionFailure(progress, guard, error);
    }
    const generation = await this.driver.changeGeneration();
    const failure = await this.textInputEffect(task, progress, step, guard, action);
    if (failure) { return failure; }
    // Paste and key effects complete before the layout reflects the new text.
    // Wait for the actual component change so the next readback observes the
    // post-effect value rather than the pre-effect one.
    await this.waitForChange(generation, () => this.session.check(task), task);
    return undefined;
  }
  private async clearTextInput(command: NativeCommand, task: ExecutionTask, frame: NodeFrame,
    progress: TextInputProgress): Promise<OperationCompletion | undefined> {
    const guard = new TextInputGuard(TextInputStep.SelectAll, progress.lastCompletedStep);
    let state: TextInputState;
    try { state = await this.textInputState(command, task, frame, TextInputReadPurpose.Edit, guard); }
    catch (error) { return this.textInputPreconditionFailure(progress, guard, error); }
    this.textInputPhase(progress, TextInputStep.SelectAll, TextInputPhase.Admitted, state);
    // This fresh bound-target read proves there is nothing to delete. An
    // insertion still admits itself with another current empty-value read;
    // skipped key actions never become completed native effects.
    if (state.text.length === 0) { this.textInputPhase(progress, TextInputStep.SelectAll, TextInputPhase.NotNeeded); return undefined; }
    // Component.clearText deletes once per old UTF-8 byte. Use a constant
    // number of official key actions; never fall back to that deletion loop.
    const failure = await this.textInputEffect(task, progress, TextInputStep.SelectAll, guard,
      () => this.driver.triggerCombineKeys(keyCode.KeyCode.KEYCODE_CTRL_LEFT, keyCode.KeyCode.KEYCODE_A));
    if (failure) { return failure; }
    return this.textInputStep(command, task, frame, progress, TextInputStep.Delete, undefined,
      async (): Promise<() => Promise<void>> => {
        return (): Promise<void> => this.driver.triggerKey(keyCode.KeyCode.KEYCODE_DEL);
      });
  }
  private async textInputReadback(command: NativeCommand, task: ExecutionTask, frame: NodeFrame,
    progress: TextInputProgress, expected: string | undefined, pasteValue: string | undefined): Promise<OperationCompletion | undefined> {
    const guard = new TextInputGuard(TextInputStep.VerifyFinal, progress.lastCompletedStep);
    let state: TextInputState;
    try { state = await this.textInputState(command, task, frame, TextInputReadPurpose.Readback, guard); }
    catch (error) { return this.textInputFailure(progress, guard.terminalBasis(TextInputFailureBasis.Readback, error)); }
    this.textInputPhase(progress, TextInputStep.VerifyFinal, TextInputPhase.Readback, state);
    if (pasteValue !== undefined && state.focused && state.text === ' ' + pasteValue) {
      // UiTest's literal composition can prepend one separator to a replace
      // operation. The readback proved the complete expected value follows
      // that one character, so remove exactly that separator and require the
      // same editor to read back the exact value.
      const trimGuard = new TextInputGuard(TextInputStep.TrimLeadingSeparator, progress.lastCompletedStep);
      const moveGeneration = await this.driver.changeGeneration();
      let failure = await this.textInputEffect(task, progress, TextInputStep.TrimLeadingSeparator, trimGuard,
        () => this.driver.triggerCombineKeys(keyCode.KeyCode.KEYCODE_CTRL_LEFT, keyCode.KeyCode.KEYCODE_MOVE_HOME));
      if (failure) { return failure; }
      await this.waitForChange(moveGeneration, () => this.session.check(task), task);
      try {
        state = await this.textInputState(command, task, frame, TextInputReadPurpose.Edit, trimGuard);
        trimGuard.expect(state.text === ' ' + pasteValue, TextInputCheck.ReadbackValue);
      } catch (error) {
        return this.textInputFailure(progress, trimGuard.terminalBasis(TextInputFailureBasis.Mismatch, error));
      }
      const deleteGeneration = await this.driver.changeGeneration();
      failure = await this.textInputEffect(task, progress, TextInputStep.TrimLeadingSeparator, trimGuard,
        () => this.driver.triggerKey(keyCode.KeyCode.KEYCODE_FORWARD_DEL));
      if (failure) { return failure; }
      await this.waitForChange(deleteGeneration, () => this.session.check(task), task);
      try { state = await this.textInputState(command, task, frame, TextInputReadPurpose.Readback, trimGuard); }
      catch (error) { return this.textInputFailure(progress, trimGuard.terminalBasis(TextInputFailureBasis.Readback, error)); }
      this.textInputPhase(progress, TextInputStep.VerifyFinal, TextInputPhase.Readback, state);
      expected = pasteValue;
    }
    try { if (expected !== undefined) { guard.expect(state.text === expected, TextInputCheck.ReadbackValue); } }
    catch (error) { return this.textInputFailure(progress, guard.terminalBasis(TextInputFailureBasis.Mismatch)); }
    progress.lastCompletedStep = TextInputStep.VerifyFinal;
    return undefined;
  }
  private async inputText(command: NativeCommand, task: ExecutionTask, frame: NodeFrame): Promise<OperationCompletion> {
    const params = command.params as Params;
    const text = params.text!;
    const selector = params.selector;
    const captured = frame.nodes.find((node: UINode) => node.nodeId === selector?.nodeId);
    // NUL cannot be represented by the current native text path; reject before
    // focus or a destructive replace.
    if (text.indexOf('\u0000') >= 0) { return this.completion('rejected', 'text_input_argument_unrepresentable'); }
    const progress: TextInputProgress = { sessionId: command.sessionId, sequence: command.sequence,
      completed: false, lastCompletedStep: TextInputStep.None };
    this.textInputPhase(progress, TextInputStep.None, TextInputPhase.Start);
    let appendBase = '';
    const focus = await this.focusTextInput(command, task, frame, progress);
    if (focus.failure) { return focus.failure; }
    let failure: OperationCompletion | undefined;
    if (params.replace) {
      failure = await this.clearTextInput(command, task, frame, progress);
      if (failure) { return failure; }
    }
    if (text.length > 0) {
      if (!params.replace) {
        failure = await this.textInputStep(command, task, frame, progress, TextInputStep.MoveToEnd, undefined,
          async (state): Promise<() => Promise<void>> => {
            appendBase = state.text;
            return (): Promise<void> =>
              this.driver.triggerCombineKeys(keyCode.KeyCode.KEYCODE_CTRL_LEFT, keyCode.KeyCode.KEYCODE_MOVE_END);
          });
        if (failure) { return failure; }
      }
      failure = await this.textInputStep(command, task, frame, progress, TextInputStep.Insert,
        params.replace ? '' : undefined,
        async (state): Promise<() => Promise<void>> => {
          // Driver.inputText rebuilds the string through a character map that
          // omits ASCII '-'. Component.inputText targets the retained editor
          // directly and preserves the complete literal. The executor has
          // already cleared it for replace or moved the caret to the end for
          // append, so the component operation receives the exact value once.
          const target = focus.target;
          if (target !== undefined) {
            return (): Promise<void> => target.inputText(text, { addition: !params.replace, paste: true });
          }
          const point: NativePoint = {
            x: Math.round((state.bounds[0] + state.bounds[2]) / 2),
            y: Math.round((state.bounds[1] + state.bounds[3]) / 2)
          };
          return (): Promise<void> => this.driver.inputText(point, text, { addition: !params.replace, paste: true });
        });
      if (failure) { return failure; }
    }
    // UiTest does not expose whether TextInput.getText is the entered value or
    // a system password mask. A completed input therefore proves native API
    // completion and the unchanged target, not plaintext equality. Actual
    // values and business effects belong to the author's explicit assertions.
    const expected = captured?.inputProtection === 'public'
      ? (params.replace ? text : appendBase + text) : undefined;
    failure = await this.textInputReadback(command, task, frame, progress,
      params.replace && text.length === 0 ? '' : expected,
      params.replace && text.length > 0 && captured?.inputProtection !== 'protected' ? text : undefined);
    if (failure) { return failure; }
    this.textInputPhase(progress, TextInputStep.VerifyFinal, TextInputPhase.Finished);
    return this.completion('completed', 'text_input_completed_target_verified');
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
  private async launchAbility(command: NativeCommand, task: ExecutionTask, shell: string, expected?: AbilityIdentity): Promise<OperationCompletion> {
    let result: abilityDelegatorRegistry.ShellCmdResult | undefined;
    let dispatched = false;
    let returned = false;
    let admissionFailure: Object | undefined;
    try {
      const delegator = abilityDelegatorRegistry.getAbilityDelegator();
      await this.session.step(task, async () => {
        dispatched = true;
        this.lifecycleDiagnostic(command, 'aa_start_dispatch');
        result = await delegator.executeShellCommand(shell, 10);
        returned = true;
        this.lifecycleDiagnostic(command, 'aa_start_api_completed');
      });
    } catch (error) {
      if (error instanceof ExecutionStopped || error instanceof ExecutionAdmissionFailure) {
        if (!dispatched) { throw error as Error; }
        if (returned && !task.inFlight) { admissionFailure = error as Object; }
        else { throw new Error('aa_start_completion_unconfirmed'); }
      } else { throw new Error('aa_start_completion_unconfirmed'); }
    }
    const completion = abilityCommandCompletion(result, 'launch');
    if (completion !== 'completed') {
      this.diagnostic('VILOX_ABILITY_COMMAND_FAILURE ' + JSON.stringify({ requestId: command.requestId,
        operation: 'launch', exitCode: result?.exitCode, stdResult: result?.stdResult }));
    }
    if (completion === 'unconfirmed') { task.inFlight = true; throw new Error('aa_start_completion_unconfirmed'); }
    if (admissionFailure !== undefined) { throw admissionFailure as Error; }
    // Only a confirmed tool completion permits errors from subsequent pure
    // reads to report an SDK failure. Unconfirmed shell completion requires
    // replacement of the owned executor.
    if (completion === 'failed') { return this.completion( 'failed', 'aa_start_completed_error'); }
    const p = command.params as Params;
    const lifecycle = await this.abilityLifecycle(command, task).awaitState({ bundleName: p.app, abilityName: p.abilityName,
      state: 'FOREGROUND', expected: expected });
    const basis = lifecycle.status === 'confirmed' ? 'aa_start_completed_target_foreground' :
      lifecycle.status === 'stopped' ? 'aa_start_completed_session_stopping' :
      lifecycle.status === 'identity_changed' ? 'aa_start_completed_target_identity_changed' :
      lifecycle.status === 'read_failed' ? 'aa_start_completed_foreground_read_failed' : 'aa_start_completed_target_not_foreground';
    return this.completion(lifecycle.status === 'confirmed' ? 'completed' : 'failed', basis);
  }
  private async executeOwned(command: NativeCommand, task: ExecutionTask, coordinateNodes?: Array<UINode>): Promise<OperationCompletion> {
    const p = command.params as Params;
    if (p.visualGuard !== undefined && (!['tap', 'longPress', 'doubleTap'].includes(command.operation) || p.selector !== undefined)) { return this.completion( 'rejected', 'visual_guard_invalid'); }
    if (command.sessionId !== this.session.id || this.session.status().state !== 'running') { return this.completion( 'rejected', 'sessionId changed before execution'); }
    if (this.allowed.indexOf(p.app) < 0) { return this.completion( 'rejected', 'App outside explicit bootstrap scope'); }
    if (command.operation === 'terminate') {
      if (!/^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z0-9_]+)+$/.test(p.app)) { return this.completion( 'rejected', 'invalid_App_identity'); }
      let result: abilityDelegatorRegistry.ShellCmdResult | undefined;
      const delegator = abilityDelegatorRegistry.getAbilityDelegator();
      let returned = false;
      let admissionFailure: Object | undefined;
      try {
        await this.session.step(task, async () => {
          result = await delegator.executeShellCommand('aa force-stop ' + p.app, 10);
          returned = true;
        });
      } catch (error) {
        if (returned && !task.inFlight && (error instanceof ExecutionStopped || error instanceof ExecutionAdmissionFailure)) {
          admissionFailure = error as Object;
        } else { throw error as Error; }
      }
      const completion = abilityCommandCompletion(result, 'terminate');
      if (completion !== 'completed') {
        this.diagnostic('VILOX_ABILITY_COMMAND_FAILURE ' + JSON.stringify({ requestId: command.requestId,
          operation: 'terminate', exitCode: result?.exitCode, stdResult: result?.stdResult }));
      }
      if (completion === 'unconfirmed') { task.inFlight = true; throw new Error('aa_force_stop_completion_unconfirmed'); }
      if (admissionFailure !== undefined) { throw admissionFailure as Error; }
      return this.completion( completion === 'completed' ? 'completed' : 'failed', 'aa_force_stop_completed');
    }
    if (command.operation === 'launch') {
      if (!p.abilityName || !/^[A-Za-z0-9_.$]+$/.test(p.abilityName)) { return this.completion( 'rejected', 'explicit ability name required'); }
      const shell = abilityLaunchCommand(p.app, p.abilityName, p.arguments);
      return this.launchAbility(command, task, shell);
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
    if (!viewport) { return this.completion( 'rejected', 'geometry changed'); }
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
          const selected = frame.nodes.filter((node: UINode) => node.nodeId === p.selector?.nodeId);
          if (selected.length !== 1 || selected[0].editable !== true) { return this.completion( 'rejected', 'native_editable_target_unverified'); }
          return this.inputText(command, task, frame);
        }
        case 'key': {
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
          break;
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
          if (p.durationMs !== undefined && (!Number.isInteger(p.durationMs) || p.durationMs < 0 || p.durationMs > 10000 || p.launchType !== 'singleton' || !p.abilityName || !/^[A-Za-z0-9_.$]+$/.test(p.abilityName))) { return this.completion( 'rejected', 'declared singleton foreground ability and bounded duration required'); }
          const shell = p.durationMs === undefined ? '' : abilityLaunchCommand(p.app, p.abilityName!, p.arguments);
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
            return this.launchAbility(command, task, shell, identity);
          }
          return this.completion('completed', 'home_completed_target_background');
        }
        default: return this.completion( 'rejected', 'tool receipt required or operation unsupported');
      }
        return this.completion( 'completed', 'uitest_operation_promise_completed');
  }
}
