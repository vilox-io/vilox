import { Driver, UiDriver, UiComponent, UiWindow, BY, PointerMatrix, UIEventObserver, UIElementInfo, ComponentEventType } from '@kit.TestKit';
import fs from '@ohos.file.fs';
import util from '@ohos.util';
import { NativeAPIFailure, NativeComponentLookupFailure, ComponentLookupShape } from './NativeReadError';
import { executionStage } from './ExecutionTiming';
import { NativeReadAbandoned } from './NativeUiTest';
import { ComponentChanges, componentSubscriptionTimeout } from './ComponentChanges';
import { UiTestBackend, NativeComponentHandle, NativeWindowHandle, NativeWindowFilter,
  NativePoint, NativePointers, AccessibilityScope, LayoutReadPurpose, LayoutBasis, NativeLayoutRead } from './UiTestBackend';

class DirectSession {
  readonly driver: Driver = Driver.create();
  readonly ax: UiDriver = UiDriver.create();
  sequence: number = 0;
  active: number = 0;
  files: Array<string> = [];
  observer?: UIEventObserver;
  readonly changes: ComponentChanges = new ComponentChanges();
}

// Both public typed facades share the SDK module's official session/controller.
// UiDriver preserves the public numeric AX selector; Driver supplies complete
// API26 capture and modern primitives. The NativeExecutor owns their one lane.
export class DirectUiTest implements UiTestBackend {
  private cache: string;
  private preparationId: string;
  private session: DirectSession;
  private current?: () => void;
  constructor(cache: string, preparationId: string, session?: DirectSession, current?: () => void) {
    if (!cache || !/^prepare_[0-9a-f]{32}$/.test(preparationId)) { throw new Error('direct UiTest storage identity required'); }
    this.cache = cache; this.preparationId = preparationId;
    this.session = session === undefined ? new DirectSession() : session;
    this.current = current;
  }
  accessibilityScope(): AccessibilityScope { return AccessibilityScope.AllWindows; }
  forObservation(current: () => void): DirectUiTest {
    return new DirectUiTest(this.cache, this.preparationId, this.session, current);
  }
  async invoke<T>(api: string, action: () => Promise<T>): Promise<T> {
    if (this.current) { this.current(); }
    if (this.session.active !== 0) { throw new Error('concurrent official UiTest call rejected'); }
    this.session.active++;
    const finished = executionStage(this.preparationId, 'sdk.' + api);
    try {
      const result = await action();
      if (this.current) { this.current(); }
      return result;
    } catch (error) {
      if (error instanceof NativeReadAbandoned) { throw error; }
      throw new NativeAPIFailure(error, api);
    } finally { this.session.active--; finished(); }
  }
  async cleanup(drain: boolean = false): Promise<void> {
    // A direct call is awaited to its actual settlement, including abandoned
    // observations. No HTTP cleaner or timeout can stand in for that drain.
    if (this.session.active !== 0) { throw new Error('official UiTest call still active'); }
    for (const path of this.session.files.slice()) { this.removeFile(path); }
  }
  async changeGeneration(): Promise<string> {
    if (this.session.observer === undefined) {
      this.session.observer = await this.invoke('Driver.createUIEventObserver', async (): Promise<UIEventObserver> => this.session.driver.createUIEventObserver());
    }
    await this.session.changes.arm(async (kind: number): Promise<void> => {
      await this.invoke('UIEventObserver.once', async (): Promise<void> => {
        this.session.observer!.once('componentEventOccur', kind as ComponentEventType,
          { timeout: componentSubscriptionTimeout }, (event: UIElementInfo): void => {
            if (event.componentEventType === kind) { this.session.changes.receive(kind); }
          });
      });
    });
    return this.session.changes.token();
  }
  async waitForChange(generation: string, maximumMs: number): Promise<void> {
    await this.session.changes.wait(generation, maximumMs);
  }
  private removeFile(path: string): void {
    fs.unlinkSync(path);
    this.session.files.splice(this.session.files.indexOf(path), 1);
  }
  private async capture(extension: string, maximum: number, action: (path: string) => Promise<boolean>): Promise<ArrayBuffer> {
    if (this.current) { this.current(); }
    const path = this.cache + '/vilox-' + this.preparationId + '-' + String(++this.session.sequence) + extension;
    // This preparation's unique path is truncated before the SDK opens it;
    // an older, longer capture can never leave a readable trailing suffix.
    const created = fs.openSync(path, fs.OpenMode.CREATE | fs.OpenMode.TRUNC | fs.OpenMode.READ_WRITE);
    this.session.files.push(path);
    try {
      fs.closeSync(created);
      if (!await this.invoke(extension === '.json' ? 'Driver.dumpLayout' : 'Driver.screenCap', () => action(path))) {
        throw new Error('official UiTest capture failed');
      }
      const size = fs.statSync(path).size;
      if (!Number.isSafeInteger(size) || size < (extension === '.json' ? 2 : 24) || size > maximum) {
        throw new Error('official UiTest capture byte budget invalid');
      }
      const bytes = new ArrayBuffer(size);
      const destination = new Uint8Array(bytes);
      const file = fs.openSync(path, fs.OpenMode.READ_ONLY);
      try {
        let offset = 0;
        while (offset < size) {
          const part = new ArrayBuffer(size - offset);
          const count = fs.readSync(file.fd, part, { offset: offset, length: part.byteLength });
          if (!Number.isSafeInteger(count) || count < 1 || count > part.byteLength) { throw new Error('official UiTest capture truncated'); }
          destination.set(new Uint8Array(part, 0, count), offset);
          offset += count;
        }
        if (fs.statSync(path).size !== size) { throw new Error('official UiTest capture changed'); }
      } finally { fs.closeSync(file); }
      if (this.current) { this.current(); }
      return bytes;
    } finally { this.removeFile(path); }
  }
  async layout(purpose: LayoutReadPurpose): Promise<NativeLayoutRead> {
    // The public API26 Driver has no window-local option. Editor reads retain
    // its actual merged coverage; no second controller or fallback is used.
    const bytes = await this.capture('.json', 8 * 1024 * 1024, (path: string) => this.session.driver.dumpLayout(path, 0));
    return { text: util.TextDecoder.create('utf-8', { fatal: true }).decodeWithStream(new Uint8Array(bytes)), basis: LayoutBasis.Merged };
  }
  async screenshot(): Promise<ArrayBuffer> {
    return this.capture('.png', 16 * 1024 * 1024, (path: string) => this.session.driver.screenCap(path, 0));
  }
  async findWindow(filter: NativeWindowFilter): Promise<NativeWindowHandle | null> {
    const window = await this.invoke('Driver.findWindow', () => this.session.driver.findWindow(filter));
    return window === null || window === undefined ? null : new DirectWindow(this, window);
  }
  async findComponents(accessibilityId: string, app: string, current: () => void): Promise<Array<NativeComponentHandle>> {
    if (!/^(0|[1-9][0-9]{0,9})$/.test(accessibilityId) || Number(accessibilityId) > 2147483647) {
      throw new Error('UiTest selector cannot represent captured accessibility identity');
    }
    current();
    // By has no window scope. Do not filter by key/type/App before this global
    // AX-only lookup: doing so could conceal a collision in another window.
    const targets = await this.invoke('UiDriver.findComponents', () => this.session.ax.findComponents(BY.id(Number(accessibilityId))));
    current();
    if (targets === null) { throw new NativeComponentLookupFailure(ComponentLookupShape.Null); }
    if (targets === undefined) { throw new NativeComponentLookupFailure(ComponentLookupShape.Undefined); }
    if (!Array.isArray(targets)) { throw new NativeComponentLookupFailure(ComponentLookupShape.Invalid); }
    if (targets.length > 10000) { throw new NativeComponentLookupFailure(ComponentLookupShape.TooMany); }
    return targets.map((target: UiComponent) => new DirectComponent(this, target));
  }
  async getDisplaySize(): Promise<NativePoint> { return this.invoke('Driver.getDisplaySize', () => this.session.driver.getDisplaySize(0)); }
  async getDisplayRotation(): Promise<number> { return this.invoke('Driver.getDisplayRotation', () => this.session.driver.getDisplayRotation(0)); }
  async click(x: number, y: number): Promise<void> { await this.invoke('Driver.click', () => this.session.driver.click(x, y)); }
  async longClick(x: number, y: number, durationMs: number): Promise<void> { await this.invoke('Driver.longClickAt', () => this.session.driver.longClickAt({ x: x, y: y }, durationMs)); }
  async doubleClick(x: number, y: number): Promise<void> { await this.invoke('Driver.doubleClickAt', () => this.session.driver.doubleClickAt({ x: x, y: y })); }
  async pressBack(): Promise<void> { await this.invoke('Driver.pressBack', () => this.session.driver.pressBack()); }
  async pressHome(): Promise<void> { await this.invoke('Driver.pressHome', () => this.session.driver.pressHome()); }
  async triggerKey(code: number): Promise<void> { await this.invoke('Driver.triggerKey', () => this.session.driver.triggerKey(code)); }
  async triggerCombineKeys(first: number, second: number): Promise<void> { await this.invoke('Driver.triggerCombineKeys', () => this.session.driver.triggerCombineKeys(first, second)); }
  async swipe(x1: number, y1: number, x2: number, y2: number, speed: number): Promise<void> { await this.invoke('Driver.swipe', () => this.session.driver.swipe(x1, y1, x2, y2, speed)); }
  async drag(x1: number, y1: number, x2: number, y2: number, speed: number): Promise<void> { await this.invoke('Driver.drag', () => this.session.driver.drag(x1, y1, x2, y2, speed)); }
  async createPointers(points: Array<Array<NativePoint>>): Promise<NativePointers> {
    if (this.current) { this.current(); }
    const matrix = PointerMatrix.create(points.length, points[0].length);
    for (let finger = 0; finger < points.length; finger++) {
      for (let step = 0; step < points[finger].length; step++) { matrix.setPoint(finger, step, points[finger][step]); }
    }
    return new DirectPointers(this, this.session.driver, matrix);
  }
}
class DirectWindow implements NativeWindowHandle {
  private owner: DirectUiTest;
  private window: UiWindow;
  constructor(owner: DirectUiTest, window: UiWindow) { this.owner = owner; this.window = window; }
  async getBundleName(): Promise<string> { return this.owner.invoke('UiWindow.getBundleName', () => this.window.getBundleName()); }
  async isFocused(): Promise<boolean> { return this.owner.invoke('UiWindow.isFocused', () => this.window.isFocused()); }
}
class DirectComponent implements NativeComponentHandle {
  private owner: DirectUiTest;
  private component: UiComponent;
  constructor(owner: DirectUiTest, component: UiComponent) { this.owner = owner; this.component = component; }
  async getId(): Promise<number> { return this.owner.invoke('UiComponent.getId', () => this.component.getId()); }
  async getText(): Promise<string> { return this.owner.invoke('UiComponent.getText', () => this.component.getText()); }
  async isFocused(): Promise<boolean> { return this.owner.invoke('UiComponent.isFocused', () => this.component.isFocused()); }
  async click(): Promise<void> { await this.owner.invoke('UiComponent.click', () => this.component.click()); }
}
class DirectPointers implements NativePointers {
  private owner: DirectUiTest;
  private driver: Driver;
  private matrix: PointerMatrix;
  constructor(owner: DirectUiTest, driver: Driver, matrix: PointerMatrix) { this.owner = owner; this.driver = driver; this.matrix = matrix; }
  async inject(speed: number): Promise<boolean> { return this.owner.invoke('Driver.injectMultiPointerAction', () => this.driver.injectMultiPointerAction(this.matrix, speed)); }
}
