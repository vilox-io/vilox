import { NativePointers, UiTestBackend, NativeWindowHandle, NativeComponentHandle, AccessibilityScope,
  LayoutReadPurpose, LayoutBasis, NativeLayoutRead, ComponentLookupStage } from './UiTestBackend';
import http from '@ohos.net.http';
import util from '@ohos.util';
import { NativeAPIFailure, NativeComponentLookupFailure, ComponentLookupShape } from './NativeReadError';
import { executionStage } from './ExecutionTiming';
import deviceInfo from '@ohos.deviceInfo';
import { ComponentChanges, componentSubscriptionTimeout } from './ComponentChanges';

interface BridgeReply {
  preparationId: string; pid: number;
  layout?: Object; screenshot?: string; reply?: ApiReply;
  eventGeneration?: string; events?: Array<ComponentCallback>; eventOverflow?: boolean;
}
interface ComponentEventInfo { componentEventType?: number; }
interface ComponentOptions { timeout: number; }
interface ComponentCallback { api: string; this: string; args: Array<ComponentEventInfo | string | boolean>; }
interface ApiReply { result?: Object; exception?: Object; }
interface Point { x: number; y: number; }
interface WindowFilter { focused: boolean; bundleName?: string; }
interface UiTestObjects { driver: string; temporary: Array<string>; observer: string; changes: ComponentChanges; }

export class NativeReadAbandoned extends Error {
  constructor() { super('native read connection abandoned'); }
}

// One preparation-owned UiTest process owns every platform handle. The App
// process owns admission and the current execution task; it never opens a second AAMS
// connection. No call is retried, including a lost response after native input.
export class NativeUiTest implements UiTestBackend {
  private preparationId: string;
  private objects: UiTestObjects;
  private readCurrent?: () => void;
  constructor(preparationId: string, objects?: UiTestObjects, readCurrent?: () => void) {
    if (!/^prepare_[0-9a-f]{32}$/.test(preparationId)) { throw new Error('UiTest preparationId invalid'); }
    this.preparationId = preparationId;
    this.objects = objects === undefined ? { driver: '', temporary: [], observer: '', changes: new ComponentChanges() } : objects;
    this.readCurrent = readCurrent;
  }
  // Observation gets a local facade, not a second native driver or AAMS
  // connection. Input and cleanup always use the preparation-owned instance.
  accessibilityScope(): AccessibilityScope { return AccessibilityScope.App; }
  forObservation(current: () => void): NativeUiTest {
    return new NativeUiTest(this.preparationId, this.objects, current);
  }
  private async request(route: string, caller: string, args?: Array<Object>): Promise<BridgeReply> {
    const finished = executionStage(this.preparationId, 'bridge.' + route);
    if (this.readCurrent) { this.readCurrent(); }
    const request = http.createHttp();
    try {
      const response = await request.request('http://127.0.0.1:37192/' + this.preparationId + '/' + route, {
        method: args === undefined ? http.RequestMethod.GET : http.RequestMethod.POST,
        header: { 'Content-Type': 'application/json', 'X-Vilox-Object': caller },
        extraData: args === undefined ? '' : JSON.stringify(args),
        expectDataType: http.HttpDataType.STRING, usingCache: false, usingProxy: false,
        connectTimeout: 3000, readTimeout: 20000, maxLimit: 24 * 1024 * 1024
      });
      if (response.responseCode !== 200 || typeof response.result !== 'string') { throw new Error('UiTest response unavailable'); }
      const reply = JSON.parse(response.result) as BridgeReply;
      if (reply.preparationId !== this.preparationId ||
          !Number.isSafeInteger(reply.pid) || reply.pid < 1) { throw new Error('UiTest identity unconfirmed'); }
      return reply;
    } finally { request.destroy(); finished(); }
  }
  async call<T>(api: string, caller: string, args: Array<Object>): Promise<T> {
    try {
      const value = (await this.request('call/' + api, caller, args)).reply;
      if (!value || value.exception !== undefined || Object.keys(value).indexOf('result') < 0) {
        throw new NativeAPIFailure(value?.exception);
      }
      return value.result as T;
    } catch (error) {
      if (error instanceof NativeReadAbandoned) { throw error; }
      throw new NativeAPIFailure(error, api);
    }
  }
  private handle(value: string, kind: string): string {
    if (!(new RegExp('^' + kind + '#[0-9]+$')).test(value)) { throw new Error('UiTest handle invalid'); }
    this.objects.temporary.push(value);
    return value;
  }
  private async driverRef(): Promise<string> {
    if (!this.objects.driver) {
      const value = await this.call<string>('Driver.create', '', []);
      if (!/^Driver#[0-9]+$/.test(value)) { throw new Error('UiTest driver invalid'); }
      this.objects.driver = value;
    }
    return this.objects.driver;
  }
  async cleanup(drain: boolean = false): Promise<void> {
    // A missing/failed read reply may leave no returned handles while the
    // synchronous bridge is still executing. Observation requires its real
    // serialized cleaner response even for an empty handle list.
    if (this.objects.temporary.length === 0 && !drain) { return; }
    await this.call<Object>('BackendObjectsCleaner', '', this.objects.temporary);
    this.objects.temporary = [];
  }
  private async componentEvents(generation: string = '0', maximumMs: number = 0): Promise<string> {
    const value = await this.request('events/' + generation + '/' + String(Math.floor(maximumMs)), this.objects.observer);
    if (value.eventOverflow || typeof value.eventGeneration !== 'string' || !/^(0|[1-9][0-9]*)$/.test(value.eventGeneration) || !Array.isArray(value.events)) {
      throw new NativeAPIFailure(undefined, 'UIEventObserver.once');
    }
    for (const event of value.events) {
      if (event.api !== 'UIEventObserver.once' || event.this !== this.objects.observer || event.args.length !== 4) {
        throw new NativeAPIFailure(undefined, 'UIEventObserver.once');
      }
      const info = event.args[0] as ComponentEventInfo;
      const kind = info.componentEventType;
      if (kind === undefined || !Number.isInteger(kind) || kind < 1 || kind > 5 || event.args[1] !== 'vilox_component#' + String(kind)) {
        throw new NativeAPIFailure(undefined, 'UIEventObserver.once');
      }
      this.objects.changes.receive(kind);
    }
    return value.eventGeneration;
  }
  async changeGeneration(): Promise<string | undefined> {
    if (!(deviceInfo.sdkApiVersion >= 22)) { return undefined; }
    if (!this.objects.observer) {
      const value = await this.call<string>('Driver.createUIEventObserver', await this.driverRef(), []);
      if (!/^UIEventObserver#[0-9]+$/.test(value)) { throw new Error('UiTest event observer invalid'); }
      // Pending callbacks keep this session-owned observer alive. It is not a
      // temporary layout handle and must not enter BackendObjectsCleaner.
      this.objects.observer = value;
    }
    const generation = await this.componentEvents();
    await this.objects.changes.arm(async (kind: number): Promise<void> => {
      const options: ComponentOptions = { timeout: componentSubscriptionTimeout };
      await this.call<Object>('UIEventObserver.once', this.objects.observer,
        ['componentEventOccur', kind, options, 'vilox_component#' + String(kind)]);
    });
    return generation;
  }
  async waitForChange(generation: string, maximumMs: number): Promise<void> {
    await this.componentEvents(generation, maximumMs);
  }
  async layout(purpose: LayoutReadPurpose): Promise<NativeLayoutRead> {
    const editor = purpose === LayoutReadPurpose.Editor;
    const value = (await this.request(editor ? 'window-layout' : 'layout', '')).layout;
    if (typeof value !== 'object' || value === null) { throw new Error('UiTest hierarchy unavailable'); }
    const bytes = JSON.stringify(value);
    if (bytes.length > 8 * 1024 * 1024) { throw new Error('UiTest hierarchy budget exceeded'); }
    return { text: bytes, basis: editor ? LayoutBasis.WindowLocal : LayoutBasis.Merged };
  }
  async screenshot(): Promise<ArrayBuffer> {
    const value = (await this.request('screenshot', await this.driverRef())).screenshot;
    if (typeof value !== 'string' || value.length > 22369624) { throw new Error('UiTest screenshot unavailable'); }
    const bytes = new util.Base64Helper().decodeSync(value);
    if (bytes.length < 24 || bytes.length > 16 * 1024 * 1024) { throw new Error('UiTest screenshot budget exceeded'); }
    return bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength);
  }
  async findWindow(filter: WindowFilter): Promise<NativeWindow | null> {
    const ref = await this.call<string | null>('Driver.findWindow', await this.driverRef(), [filter]);
    // The official API returns null when no window matches. Absence is not
    // a corrupt handle or an SDK/transport failure.
    if (ref === null) { return null; }
    return new NativeWindow(this, this.handle(ref, 'UiWindow'));
  }
  async findComponents(accessibilityId: string, app: string, current: () => void,
    stage?: (value: ComponentLookupStage) => void): Promise<Array<NativeComponent>> {
    // The capture can contain uint64 Web AX IDs, but this official selector
    // consumes int32_t. Reject before any RPC; never truncate or substitute IDs.
    stage?.(ComponentLookupStage.Identity);
    if (!/^(0|[1-9][0-9]{0,9})$/.test(accessibilityId) || Number(accessibilityId) > 2147483647) { throw new Error('UiTest selector cannot represent captured accessibility identity'); }
    stage?.(ComponentLookupStage.InitialCurrent); current();
    stage?.(ComponentLookupStage.SelectorCreate);
    const selectorRef = await this.call<string>('On.accessibilityId', 'On#seed', [Number(accessibilityId)]);
    stage?.(ComponentLookupStage.SelectorHandle);
    const selector = this.handle(selectorRef, 'On');
    stage?.(ComponentLookupStage.SelectorCurrent); current();
    stage?.(ComponentLookupStage.WindowScope);
    const scopedRef = await this.call<string>('On.inWindow', selector, [app]);
    stage?.(ComponentLookupStage.WindowScopeHandle);
    const scoped = this.handle(scopedRef, 'On');
    stage?.(ComponentLookupStage.WindowScopeCurrent); current();
    stage?.(ComponentLookupStage.Driver);
    const driver = await this.driverRef();
    stage?.(ComponentLookupStage.DriverCurrent); current();
    stage?.(ComponentLookupStage.Lookup);
    const values = await this.call<Array<string> | null>('Driver.findComponents', driver, [scoped]);
    stage?.(ComponentLookupStage.FinalCurrent); current();
    stage?.(ComponentLookupStage.Response);
    // The successful SDK handler leaves its result null when no widgets match.
    // call() has already rejected SDK exceptions and invalid reply envelopes.
    if (values === null) { return []; }
    if (values === undefined) { throw new NativeComponentLookupFailure(ComponentLookupShape.Undefined); }
    if (!Array.isArray(values)) { throw new NativeComponentLookupFailure(ComponentLookupShape.Invalid); }
    if (values.length > 10000) { throw new NativeComponentLookupFailure(ComponentLookupShape.TooMany); }
    stage?.(ComponentLookupStage.Materialize);
    return values.map((value: string) => new NativeComponent(this, this.handle(value, 'Component')));
  }
  async getDisplaySize(): Promise<Point> { return this.call<Point>('Driver.getDisplaySize', await this.driverRef(), []); }
  async getDisplayRotation(): Promise<number> { return this.call<number>('Driver.getDisplayRotation', await this.driverRef(), []); }
  async click(x: number, y: number): Promise<void> { await this.call<Object>('Driver.click', await this.driverRef(), [x, y]); }
  async longClick(x: number, y: number, durationMs: number): Promise<void> { const point: Point = { x: x, y: y }; await this.call<Object>('Driver.longClickAt', await this.driverRef(), [point, durationMs]); }
  async doubleClick(x: number, y: number): Promise<void> { const point: Point = { x: x, y: y }; await this.call<Object>('Driver.doubleClickAt', await this.driverRef(), [point]); }
  async pressBack(): Promise<void> { await this.call<Object>('Driver.pressBack', await this.driverRef(), []); }
  async pressHome(): Promise<void> { await this.call<Object>('Driver.pressHome', await this.driverRef(), []); }
  async triggerKey(code: number): Promise<void> { await this.call<Object>('Driver.triggerKey', await this.driverRef(), [code]); }
  async triggerCombineKeys(first: number, second: number): Promise<void> { await this.call<Object>('Driver.triggerCombineKeys', await this.driverRef(), [first, second]); }
  async swipe(x1: number, y1: number, x2: number, y2: number, speed: number): Promise<void> { await this.call<Object>('Driver.swipe', await this.driverRef(), [x1, y1, x2, y2, speed]); }
  async drag(x1: number, y1: number, x2: number, y2: number, speed: number): Promise<void> { await this.call<Object>('Driver.drag', await this.driverRef(), [x1, y1, x2, y2, speed]); }
  async createPointers(points: Array<Array<Point>>): Promise<NativePointers> {
    const ref = this.handle(await this.call<string>('PointerMatrix.create', '', [points.length, points[0].length]), 'PointerMatrix');
    for (let finger = 0; finger < points.length; finger++) {
      for (let step = 0; step < points[finger].length; step++) {
        await this.call<Object>('PointerMatrix.setPoint', ref, [finger, step, points[finger][step]]);
      }
    }
    return new BridgePointers(this, ref);
  }
  async injectMultiPointerAction(ref: string, speed: number): Promise<boolean> { return this.call<boolean>('Driver.injectMultiPointerAction', await this.driverRef(), [ref, speed]); }
}
export class NativeWindow implements NativeWindowHandle {
  private bridge: NativeUiTest;
  private ref: string;
  constructor(bridge: NativeUiTest, ref: string) { this.bridge = bridge; this.ref = ref; }
  async getBundleName(): Promise<string> { return this.bridge.call<string>('UiWindow.getBundleName', this.ref, []); }
  async isFocused(): Promise<boolean> { return this.bridge.call<boolean>('UiWindow.isFocused', this.ref, []); }
}
export class NativeComponent implements NativeComponentHandle {
  private bridge: NativeUiTest;
  private ref: string;
  constructor(bridge: NativeUiTest, ref: string) { this.bridge = bridge; this.ref = ref; }
  async getId(): Promise<number> { return this.bridge.call<number>('Component.getAccessibilityId', this.ref, []); }
  async getText(): Promise<string> { return this.bridge.call<string>('Component.getText', this.ref, []); }
  async isFocused(): Promise<boolean> { return this.bridge.call<boolean>('Component.isFocused', this.ref, []); }
  async click(): Promise<void> { await this.bridge.call<Object>('Component.click', this.ref, []); }
}

class BridgePointers implements NativePointers {
  private driver: NativeUiTest;
  private ref: string;
  constructor(driver: NativeUiTest, ref: string) { this.driver = driver; this.ref = ref; }
  async inject(speed: number): Promise<boolean> { return this.driver.injectMultiPointerAction(this.ref, speed); }
}
