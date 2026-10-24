import { NativePointers, UiTestBackend, NativeWindowHandle, NativeComponentHandle, AccessibilityScope } from './UiTestBackend';
import http from '@ohos.net.http';
import util from '@ohos.util';
import { NativeIdentity } from './NativeIdentity';
import { NativeAPIFailure } from './NativeReadError';

interface BridgeReply {
  sourceHash: string; controllerBinding: string; pid: number;
  layout?: Object; screenshot?: string; reply?: ApiReply;
}
interface ApiReply { result?: Object; exception?: Object; }
interface Point { x: number; y: number; }
interface InputMode { addition: boolean; }
interface WindowFilter { focused: boolean; bundleName?: string; }
interface UiTestObjects { driver: string; temporary: Array<string>; }

export class NativeReadAbandoned extends Error {
  constructor() { super('native read connection abandoned'); }
}

// One preparation-owned UiTest process owns every platform handle. The App
// process keeps admission and durable receipts; it never opens a second AAMS
// connection. No call is retried, including a lost response after native input.
export class NativeUiTest implements UiTestBackend {
  private binding: string;
  private objects: UiTestObjects;
  private readCurrent?: () => void;
  constructor(binding: string, objects?: UiTestObjects, readCurrent?: () => void) {
    if (!/^[0-9a-f]{32}$/.test(binding)) { throw new Error('UiTest binding invalid'); }
    this.binding = binding;
    this.objects = objects === undefined ? { driver: '', temporary: [] } : objects;
    this.readCurrent = readCurrent;
  }
  // Observation gets a local facade, not a second native driver or AAMS
  // connection. Input and cleanup always use the preparation-owned instance.
  accessibilityScope(): AccessibilityScope { return AccessibilityScope.App; }
  forObservation(current: () => void): NativeUiTest {
    return new NativeUiTest(this.binding, this.objects, current);
  }
  private async request(route: string, caller: string, args?: Array<Object>): Promise<BridgeReply> {
    if (this.readCurrent) { this.readCurrent(); }
    const request = http.createHttp();
    try {
      const response = await request.request('http://127.0.0.1:37192/' + this.binding + '/' + route, {
        method: args === undefined ? http.RequestMethod.GET : http.RequestMethod.POST,
        header: { 'Content-Type': 'application/json', 'X-Vilox-Object': caller },
        extraData: args === undefined ? '' : JSON.stringify(args),
        expectDataType: http.HttpDataType.STRING, usingCache: false, usingProxy: false,
        connectTimeout: 3000, readTimeout: 20000, maxLimit: 24 * 1024 * 1024
      });
      if (response.responseCode !== 200 || typeof response.result !== 'string') { throw new Error('UiTest response unavailable'); }
      const reply = JSON.parse(response.result) as BridgeReply;
      if (reply.sourceHash !== NativeIdentity.sourceHash || reply.controllerBinding !== this.binding ||
          !Number.isSafeInteger(reply.pid) || reply.pid < 1) { throw new Error('UiTest identity unconfirmed'); }
      return reply;
    } finally { request.destroy(); }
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
    // serialized cleaner response even for an empty ledger.
    if (this.objects.temporary.length === 0 && !drain) { return; }
    await this.call<Object>('BackendObjectsCleaner', '', this.objects.temporary);
    this.objects.temporary = [];
  }
  async layout(): Promise<string> {
    const value = (await this.request('layout', '')).layout;
    if (typeof value !== 'object' || value === null) { throw new Error('UiTest hierarchy unavailable'); }
    const bytes = JSON.stringify(value);
    if (bytes.length > 8 * 1024 * 1024) { throw new Error('UiTest hierarchy budget exceeded'); }
    return bytes;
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
  async findComponents(accessibilityId: string, app: string, current: () => void): Promise<Array<NativeComponent>> {
    // The capture can contain uint64 Web AX IDs, but this official selector
    // consumes int32_t. Reject before any RPC; never truncate or substitute IDs.
    if (!/^(0|[1-9][0-9]{0,9})$/.test(accessibilityId) || Number(accessibilityId) > 2147483647) { throw new Error('UiTest selector cannot represent captured accessibility identity'); }
    current();
    const selector = this.handle(await this.call<string>('On.accessibilityId', 'On#seed', [Number(accessibilityId)]), 'On');
    current();
    const scoped = this.handle(await this.call<string>('On.inWindow', selector, [app]), 'On');
    current();
    const driver = await this.driverRef();
    current();
    const values = await this.call<Array<string>>('Driver.findComponents', driver, [scoped]);
    current();
    if (!Array.isArray(values) || values.length > 10000) { throw new Error('UiTest component handles invalid'); }
    return values.map((value: string) => new NativeComponent(this, this.handle(value, 'Component')));
  }
  async getDisplaySize(): Promise<Point> { return this.call<Point>('Driver.getDisplaySize', await this.driverRef(), []); }
  async getDisplayRotation(): Promise<number> { return this.call<number>('Driver.getDisplayRotation', await this.driverRef(), []); }
  async click(x: number, y: number): Promise<void> { await this.call<Object>('Driver.click', await this.driverRef(), [x, y]); }
  async inputText(point: Point, text: string, mode: InputMode): Promise<void> { await this.call<Object>('Driver.inputText', await this.driverRef(), [point, text, mode]); }
  async pressBack(): Promise<void> { await this.call<Object>('Driver.pressBack', await this.driverRef(), []); }
  async pressHome(): Promise<void> { await this.call<Object>('Driver.pressHome', await this.driverRef(), []); }
  async triggerKey(code: number): Promise<void> { await this.call<Object>('Driver.triggerKey', await this.driverRef(), [code]); }
  async triggerCombineKeys(first: number, second: number): Promise<void> { await this.call<Object>('Driver.triggerCombineKeys', await this.driverRef(), [first, second]); }
  async swipe(x1: number, y1: number, x2: number, y2: number, speed: number): Promise<void> { await this.call<Object>('Driver.swipe', await this.driverRef(), [x1, y1, x2, y2, speed]); }
  async drag(x1: number, y1: number, x2: number, y2: number, speed: number): Promise<void> { await this.call<Object>('Driver.drag', await this.driverRef(), [x1, y1, x2, y2, speed]); }
  async waitForIdle(idle: number, timeout: number): Promise<boolean> { return this.call<boolean>('Driver.waitForIdle', await this.driverRef(), [idle, timeout]); }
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
  async getKey(): Promise<string> { return this.bridge.call<string>('Component.getId', this.ref, []); }
  async getType(): Promise<string> { return this.bridge.call<string>('Component.getType', this.ref, []); }
  async getText(): Promise<string> { return this.bridge.call<string>('Component.getText', this.ref, []); }
  async isEnabled(): Promise<boolean> { return this.bridge.call<boolean>('Component.isEnabled', this.ref, []); }
  async isClickable(): Promise<boolean> { return this.bridge.call<boolean>('Component.isClickable', this.ref, []); }
  async isScrollable(): Promise<boolean> { return this.bridge.call<boolean>('Component.isScrollable', this.ref, []); }
  async isSelected(): Promise<boolean> { return this.bridge.call<boolean>('Component.isSelected', this.ref, []); }
  async isFocused(): Promise<boolean> { return this.bridge.call<boolean>('Component.isFocused', this.ref, []); }
  async click(): Promise<void> { await this.bridge.call<Object>('Component.click', this.ref, []); }
}

class BridgePointers implements NativePointers {
  private driver: NativeUiTest;
  private ref: string;
  constructor(driver: NativeUiTest, ref: string) { this.driver = driver; this.ref = ref; }
  async inject(speed: number): Promise<boolean> { return this.driver.injectMultiPointerAction(this.ref, speed); }
}
