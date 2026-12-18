import { Driver, UiDriver, UiComponent, Component, UiWindow, BY, ON, PointerMatrix, UIEventObserver, UIElementInfo, ComponentEventType } from '@kit.TestKit';
import fs from '@ohos.file.fs';
import util from '@ohos.util';
import { NativeAPIFailure, NativeComponentLookupFailure, ComponentLookupShape } from './NativeReadError';
import { executionStage } from './ExecutionTiming';
import { NativeReadAbandoned } from './NativeUiTest';
import { ComponentChanges, componentSubscriptionTimeout } from './ComponentChanges';
import { EditorLayoutReader } from './EditorLayout';
import { UiTestLane, UiTestLease } from './UiTestLane';
import { UiTestBackend, NativeComponentHandle, NativeWindowHandle, NativeWindowFilter,
  NativePoint, NativePointers, AccessibilityScope, LayoutReadPurpose, LayoutBasis, NativeLayoutRead,
  NativeComponentSelector, ComponentSelectorKind, NativeComponentBindingFacts, NativeResourceComponentFacts, NativeComponentRect } from './UiTestBackend';

class DirectSession {
  readonly driver: Driver = Driver.create();
  readonly ax: UiDriver = UiDriver.create();
  sequence: number = 0;
  previewSequence: number = 0;
  active: number = 0;
  files: Array<string> = [];
  observer?: UIEventObserver;
  deferredRearms: Map<number, (error?: Object) => void> = new Map();
  readonly changes: ComponentChanges = new ComponentChanges();
  readonly lane: UiTestLane = new UiTestLane();
}

// Both public typed facades share the SDK module's official session/controller.
// UiDriver preserves the public numeric AX selector; Driver supplies complete
// API26 capture and modern primitives. DirectSession owns their shared lane.
export class DirectUiTest implements UiTestBackend {
  private cache: string;
  private preparationId: string;
  private session: DirectSession;
  private current?: () => void;
  private editor: EditorLayoutReader;
  constructor(cache: string, preparationId: string, editor: EditorLayoutReader, session?: DirectSession, current?: () => void) {
    if (!cache || !/^prepare_[0-9a-f]{32}$/.test(preparationId)) { throw new Error('direct UiTest storage identity required'); }
    this.cache = cache; this.preparationId = preparationId;
    this.session = session === undefined ? new DirectSession() : session;
    this.current = current; this.editor = editor;
  }
  accessibilityScope(): AccessibilityScope { return AccessibilityScope.AllWindows; }
  forObservation(current: () => void): DirectUiTest {
    return new DirectUiTest(this.cache, this.preparationId, this.editor, this.session, current);
  }
  acquireOperation(deadline?: number): Promise<UiTestLease> {
    return this.session.lane.acquire(deadline);
  }
  async previewScreenshot(): Promise<ArrayBuffer | undefined> {
    const lease = this.session.lane.tryPreview();
    if (lease === undefined) { return undefined; }
    try {
      return await this.previewCapture();
    } finally {
      lease.release();
    }
  }
  async invoke<T>(api: string, action: () => Promise<T>): Promise<T> {
    if (this.current) { this.current(); }
    if (this.session.active !== 0) { throw new Error('concurrent official UiTest call rejected'); }
    const finished = executionStage(this.preparationId, 'sdk.' + api);
    this.session.active++;
    try {
      const result = await action();
      if (this.current) { this.current(); }
      return result;
    } catch (error) {
      if (error instanceof NativeReadAbandoned) { throw error; }
      throw new NativeAPIFailure(error);
    } finally {
      // A component event can fire while this Driver call is still in flight.
      // Replacement subscription is a synchronous UiTest registration call, so
      // execute it here after the awaited SDK settlement while active still
      // marks this lane busy, so a nested event cannot synchronously reenter
      // registration. Its own ComponentChanges promise carries any failure.
      while (this.session.deferredRearms.size !== 0) {
        const entry = this.session.deferredRearms.entries().next().value as [number, (error?: Object) => void];
        const kind = entry[0];
        const settled = entry[1];
        this.session.deferredRearms.delete(kind);
        let failure: Object | undefined;
        const rearmed = executionStage(this.preparationId, 'sdk.UIEventObserver.deferredRearm');
        try {
          this.subscribe(kind);
        } catch (error) {
          failure = error as Object;
        } finally {
          rearmed();
        }
        settled(failure);
      }
      this.session.active--;
      finished();
    }
  }
  async cleanup(drain: boolean = false): Promise<void> {
    const lease = await this.session.lane.acquire();
    try {
      await this.cleanupOwned(drain);
    } finally {
      lease.release();
    }
  }
  async cleanupOwned(drain: boolean = false): Promise<void> {
    if (!this.session.lane.exclusiveHeld()) { throw new Error('official UiTest cleanup requires exclusive lane ownership'); }
    // A direct call is awaited to its actual settlement, including abandoned
    // observations. No HTTP cleaner or timeout can stand in for that drain.
    if (this.session.active !== 0) { throw new Error('official UiTest call still active'); }
    this.editor.confirmSettled();
    for (const path of this.session.files.slice()) { this.removeFile(path); }
  }
  async changeToken(): Promise<string> {
    if (this.session.observer === undefined) {
      this.session.observer = await this.invoke('Driver.createUIEventObserver', async (): Promise<UIEventObserver> => this.session.driver.createUIEventObserver());
    }
    await this.session.changes.arm(async (kind: number): Promise<void> => {
      await this.invoke('UIEventObserver.once', async (): Promise<void> => {
        this.subscribe(kind);
      });
    }, (kind: number): undefined | Promise<void> => this.rearm(kind));
    return this.session.changes.token();
  }
  private rearm(kind: number): undefined | Promise<void> {
    if (this.session.active === 0) {
      const finished = executionStage(this.preparationId, 'sdk.UIEventObserver.rearm');
      try {
        this.subscribe(kind);
      } finally {
        finished();
      }
      return;
    }
    let settled: (error?: Object) => void = (): void => {};
    const completion = new Promise<void>((resolve: () => void, reject: (error: Error) => void): void => {
      settled = (error?: Object): void => {
        if (error === undefined) { resolve(); return; }
        reject(error instanceof Error ? error : new Error(String(error)));
      };
    });
    this.session.deferredRearms.set(kind, settled);
    return completion;
  }
  private subscribe(kind: number): void {
    this.session.observer!.once('componentEventOccur', kind as ComponentEventType,
      { timeout: componentSubscriptionTimeout }, (event: UIElementInfo): void => {
        if (event.componentEventType === kind) { this.session.changes.receive(kind); }
      });
  }
  async waitForChange(token: string, maximumMs: number): Promise<void> {
    await this.session.changes.wait(token, maximumMs);
  }
  private removeFile(path: string): void {
    fs.unlinkSync(path);
    this.session.files.splice(this.session.files.indexOf(path), 1);
  }
  private async capture(extension: string, maximum: number, action: (path: string) => Promise<boolean>): Promise<ArrayBuffer> {
    const path = this.cache + '/vilox-' + this.preparationId + '-' + String(++this.session.sequence) + extension;
    return this.readCapture(path, extension, maximum, action, true);
  }
  private async previewCapture(): Promise<ArrayBuffer> {
    // Preview files stay outside the operation cleanup ledger so cleanup can
    // never unlink a live MJPEG capture.
    const path = this.cache + '/vilox-preview-' + this.preparationId + '-' + String(++this.session.previewSequence) + '.png';
    return this.readCapture(path, '.png', 16 * 1024 * 1024,
      (path: string): Promise<boolean> => this.session.driver.screenCap(path, 0), false);
  }
  private async readCapture(path: string, extension: string, maximum: number,
    action: (path: string) => Promise<boolean>, tracked: boolean): Promise<ArrayBuffer> {
    if (this.current) { this.current(); }
    // This preparation's unique path is truncated before the SDK opens it;
    // an older, longer capture can never leave a readable trailing suffix.
    const created = fs.openSync(path, fs.OpenMode.CREATE | fs.OpenMode.TRUNC | fs.OpenMode.READ_WRITE);
    if (tracked) { this.session.files.push(path); }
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
    } finally {
      if (tracked) { this.removeFile(path); }
      else { fs.unlinkSync(path); }
    }
  }
  async layout(purpose: LayoutReadPurpose, deadline?: number): Promise<NativeLayoutRead> {
    if (purpose === LayoutReadPurpose.Editor) { return this.editor.read(deadline, this.current); }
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
  async findComponents(selector: NativeComponentSelector, app: string, current: () => void): Promise<Array<NativeComponentHandle>> {
    current();
    // All selectors search the complete SDK window domain. ID/type strings
    // are public SDK properties, never reinterpreted accessibility IDs.
    if (selector.kind !== ComponentSelectorKind.AccessibilityId) {
      let expression = selector.kind === ComponentSelectorKind.ResourceId ? ON.id(selector.value) : ON.type(selector.value);
      if (selector.kind === ComponentSelectorKind.Type && selector.text !== undefined) { expression = expression.text(selector.text); }
      const targets = await this.invoke('Driver.findComponents', () => this.session.driver.findComponents(expression));
      current();
      return this.materialize(targets).map((target: Component) => new DirectResourceComponent(this, target, selector.kind));
    }
    const targets = await this.invoke('UiDriver.findComponents', () => this.session.ax.findComponents(BY.id(Number(selector.value))));
    current();
    return this.materialize(targets).map((target: UiComponent) => new DirectComponent(this, target));
  }
  private materialize<T>(targets: Array<T> | null | undefined): Array<T> {
    if (targets === null) { throw new NativeComponentLookupFailure(ComponentLookupShape.Null); }
    if (targets === undefined) { throw new NativeComponentLookupFailure(ComponentLookupShape.Undefined); }
    if (!Array.isArray(targets)) { throw new NativeComponentLookupFailure(ComponentLookupShape.Invalid); }
    if (targets.length > 10000) { throw new NativeComponentLookupFailure(ComponentLookupShape.TooMany); }
    return targets;
  }
  async getDisplaySize(): Promise<NativePoint> { return this.invoke('Driver.getDisplaySize', () => this.session.driver.getDisplaySize(0)); }
  async getDisplayRotation(): Promise<number> { return this.invoke('Driver.getDisplayRotation', () => this.session.driver.getDisplayRotation(0)); }
  async click(x: number, y: number): Promise<void> { await this.invoke('Driver.click', () => this.session.driver.click(x, y)); }
  async longClick(x: number, y: number, durationMs: number): Promise<void> { await this.invoke('Driver.longClickAt', () => this.session.driver.longClickAt({ x: x, y: y }, durationMs)); }
  async doubleClick(x: number, y: number): Promise<void> { await this.invoke('Driver.doubleClickAt', () => this.session.driver.doubleClickAt({ x: x, y: y })); }
  async inputFocusedText(text: string, deadline: number | undefined): Promise<void> {
    await this.editor.type(text, deadline);
  }
  async pasteFocusedText(text: string, point: NativePoint): Promise<void> {
    await this.invoke('Driver.inputText', () => this.session.driver.inputText(point, text, { paste: true, addition: true }));
  }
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
}
class DirectComponent implements NativeComponentHandle {
  private owner: DirectUiTest;
  private component: UiComponent;
  constructor(owner: DirectUiTest, component: UiComponent) { this.owner = owner; this.component = component; }
  async getBindingFacts(): Promise<NativeComponentBindingFacts> {
    const value = await this.owner.invoke('UiComponent.getId', () => this.component.getId());
    if (!Number.isInteger(value) || value < 0 || value > 2147483647) { throw new NativeComponentLookupFailure(ComponentLookupShape.Invalid); }
    return { value: String(value) };
  }
  async click(): Promise<void> { await this.owner.invoke('UiComponent.click', () => this.component.click()); }
}

class DirectResourceComponent implements NativeComponentHandle {
  private owner: DirectUiTest;
  private component: Component;
  private kind: ComponentSelectorKind;
  constructor(owner: DirectUiTest, component: Component, kind: ComponentSelectorKind) {
    this.owner = owner; this.component = component; this.kind = kind;
  }
  async getBindingFacts(): Promise<NativeComponentBindingFacts> {
    const value = await this.owner.invoke('Component.getId', () => this.component.getId());
    const type = await this.owner.invoke('Component.getType', () => this.component.getType());
    const text = await this.owner.invoke('Component.getText', () => this.component.getText());
    const sdkBounds = await this.owner.invoke('Component.getBounds', () => this.component.getBounds());
    const bounds: NativeComponentRect = { left: sdkBounds.left, top: sdkBounds.top, right: sdkBounds.right, bottom: sdkBounds.bottom };
    const resource: NativeResourceComponentFacts = { id: value, type: type, text: text, bounds: bounds };
    const facts: NativeComponentBindingFacts = { value: this.kind === ComponentSelectorKind.ResourceId ? value : type, resource: resource };
    return facts;
  }
  async click(): Promise<void> { await this.owner.invoke('Component.click', () => this.component.click()); }
}

class DirectPointers implements NativePointers {
  private owner: DirectUiTest;
  private driver: Driver;
  private matrix: PointerMatrix;
  constructor(owner: DirectUiTest, driver: Driver, matrix: PointerMatrix) { this.owner = owner; this.driver = driver; this.matrix = matrix; }
  async inject(speed: number): Promise<boolean> { return this.owner.invoke('Driver.injectMultiPointerAction', () => this.driver.injectMultiPointerAction(this.matrix, speed)); }
}
