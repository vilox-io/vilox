import { Driver, ON, Component } from '@ohos.UiTest';
import keyCode from '@ohos.multimodalInput.keyCode';
import { abilityDelegatorRegistry } from '@kit.TestKit';
import fs from '@ohos.file.fs';
import util from '@ohos.util';
import { NativeCommand, Receipt, UINode } from '../protocol/Generated';
import { Journal } from './Journal';
interface Selector { id?: string; text?: string; nodeId?: string; }
interface Params { app: string; abilityName?: string; selector?: Selector; text?: string; key?: string; x?: number; y?: number; from?: Array<number>; to?: Array<number>; }
interface Viewport { physicalSize: Array<number>; logicalSize: Array<number>; orientation: string; transform: Array<number>; }
interface NodeFrame { sequence: string; app: string; epoch: string; rotation: number; width: number; height: number; nodes: Array<UINode>; }
interface Capture { tree: Array<UINode>; screenshot: string; appContext: string; viewport: Viewport; captureSeq: string; providerInstance: string; epoch: string; }
export class NativeExecutor {
  private driver: Driver = Driver.create();
  private seq: number = 0;
  private width: number = 0;
  private height: number = 0;
  private busy: boolean = false;
  private frames: Array<NodeFrame> = [];
  private journal: Journal;
  private cache: string;
  private allowed: Array<string>;
  constructor(journal: Journal, cache: string, allowed: Array<string>) { this.journal = journal; this.cache = cache; this.allowed = allowed; }
  async observe(): Promise<Capture> {
    if (this.busy) { throw new Error('native read busy; frame is stale'); }
    this.busy = true;
    try {
    const epoch = this.journal.epoch;
    const window = await this.driver.findWindow({ focused: true });
    const app = await window.getBundleName();
    const size = await this.driver.getDisplaySize();
    const rotation = await this.driver.getDisplayRotation();
    if (!Number.isInteger(size.x) || !Number.isInteger(size.y) || size.x < 1 || size.y < 1) { throw new Error('display geometry unavailable'); }
    this.width = size.x; this.height = size.y;
    const nodes = await this.driver.findComponents(ON.inWindow(app));
    if (nodes.length > 10000) { throw new Error('tree exceeds capture budget'); }
    const tree: Array<UINode> = [];
    for (let i = 0; i < nodes.length; i++) {
      const component = nodes[i];
      const id = await component.getId();
      const type = await component.getType();
      const bounds = await component.getBounds();
      const sensitive = type.indexOf('TextInput') >= 0 || type.indexOf('TextArea') >= 0;
      tree.push({ nodeId: String(this.seq + 1) + ':' + String(i), id: id, text: sensitive ? '' : await component.getText(), class: type, package: app, bounds: [Math.max(0, Math.min(this.width, bounds.left)), Math.max(0, Math.min(this.height, bounds.top)), Math.max(0, Math.min(this.width, bounds.right)), Math.max(0, Math.min(this.height, bounds.bottom))], sensitive: sensitive, enabled: await component.isEnabled(), clickable: await component.isClickable(), children: [] });
    }
    const path = this.cache + '/vilox-capture-' + util.generateRandomUUID(true) + '.png';
    let screenshot = '';
    try {
      if (!(await this.driver.screenCap(path))) { throw new Error('screenshot failed'); }
      const size = fs.statSync(path).size;
      if (!Number.isInteger(size) || size < 24 || size > 16 * 1024 * 1024) { throw new Error('screenshot exceeds budget'); }
      const bytes = new ArrayBuffer(size);
      const file = fs.openSync(path, fs.OpenMode.READ_ONLY);
      try { if (fs.readSync(file.fd, bytes) !== size) { throw new Error('screenshot short read'); } } finally { fs.closeSync(file); }
      screenshot = new util.Base64Helper().encodeToStringSync(new Uint8Array(bytes));
    } finally { fs.unlinkSync(path); }
    const after = await this.driver.findWindow({ focused: true });
    const finalSize = await this.driver.getDisplaySize();
    if (await after.getBundleName() !== app || epoch !== this.journal.epoch || rotation !== await this.driver.getDisplayRotation() || finalSize.x !== size.x || finalSize.y !== size.y) { throw new Error('capture application, geometry or epoch changed'); }
    this.seq++;
    this.frames.push({ sequence: String(this.seq), app: app, epoch: epoch, rotation: rotation, width: size.x, height: size.y, nodes: tree });
    if (this.frames.length > 8) { this.frames.shift(); }
    const viewport: Viewport = { physicalSize: [this.width, this.height], logicalSize: [this.width, this.height], orientation: this.width > this.height ? 'landscape' : 'portrait', transform: [1, 0, 0, 1, 0, 0] };
    return { tree: tree, screenshot: screenshot, appContext: app, viewport: viewport, captureSeq: String(this.seq), providerInstance: this.journal.providerInstance, epoch: epoch };
    } finally { this.busy = false; }
  }
  private async find(selector: Selector, command: NativeCommand): Promise<Component> {
    const source = this.frames.find((frame: NodeFrame) => frame.sequence === command.observation?.captureSeq && frame.app === command.observation?.appContext && frame.epoch === command.epoch);
    if (!source || !selector || (!selector.id && !selector.text && !selector.nodeId)) { throw new Error('capture-local selector required'); }
    const matches = source.nodes.filter((node: UINode) => (!selector.id || node.id === selector.id) && (!selector.text || node.text === selector.text) && (!selector.nodeId || node.nodeId === selector.nodeId));
    if (matches.length !== 1 || !matches[0].enabled) { throw new Error('selector must match one enabled node'); }
    const expected = matches[0];
    const candidates = await this.driver.findComponents(ON.inWindow(source.app));
    const live: Array<Component> = [];
    for (const candidate of candidates) {
      const bounds = await candidate.getBounds();
      if (await candidate.getId() === expected.id && await candidate.getType() === expected.class &&
          Math.max(0, Math.min(source.width, bounds.left)) === expected.bounds[0] && Math.max(0, Math.min(source.height, bounds.top)) === expected.bounds[1] && Math.max(0, Math.min(source.width, bounds.right)) === expected.bounds[2] && Math.max(0, Math.min(source.height, bounds.bottom)) === expected.bounds[3] &&
          (expected.sensitive || await candidate.getText() === expected.text) && await candidate.isEnabled()) { live.push(candidate); }
    }
    if (live.length !== 1) { throw new Error('selected element changed since capture'); }
    return live[0];
  }
  async execute(command: NativeCommand, admitted: Receipt): Promise<Receipt> {
    if (this.busy) { return this.journal.finish(admitted, 'rejected_before_effect', 'native_lane_busy'); }
    this.busy = true;
    let started = false;
    try { return await this.executeOwned(command, admitted, () => { started = true; }); }
    catch (error) {
      // Locator, window and geometry reads do not dispatch input. Only those
      // failures can be classified as rejected. A native Promise rejection after
      // dispatch retains in_flight and its last active-contact journal state.
      if (!started) { return this.journal.finish(admitted, 'rejected_before_effect', 'native precondition rejected before dispatch'); }
      throw new Error('native dispatch completion unconfirmed');
    } finally { this.busy = false; }
  }
  private async dispatchCurrent(command: NativeCommand, admitted: Receipt, frame: NodeFrame, started: () => void, action: () => Promise<void>): Promise<void> {
    const window = await this.driver.findWindow({ focused: true });
    const size = await this.driver.getDisplaySize();
    const rotation = await this.driver.getDisplayRotation();
    if (await window.getBundleName() !== frame.app || frame.width !== size.x || frame.height !== size.y || frame.rotation !== rotation) { throw new Error('native context changed before dispatch'); }
    await this.journal.dispatch(admitted, command.epoch, true, () => { started(); return action(); });
  }
  private async executeOwned(command: NativeCommand, admitted: Receipt, started: () => void): Promise<Receipt> {
    const p = command.params as Params;
    if (command.epoch !== this.journal.epoch) { return this.journal.finish(admitted, 'rejected_before_effect', 'epoch changed before execution'); }
    if (this.allowed.indexOf(p.app) < 0) { return this.journal.finish(admitted, 'rejected_before_effect', 'App outside explicit bootstrap scope'); }
    if (command.operation === 'terminate') { return this.journal.finish(admitted, 'rejected_before_effect', 'host tool receipt required'); }
    if (command.operation === 'launch') {
      if (!p.abilityName || !/^[A-Za-z0-9_.$]+$/.test(p.abilityName)) { return this.journal.finish(admitted, 'rejected_before_effect', 'explicit frozen ability name required'); }
      this.busy = true;
      try {
        const delegator = abilityDelegatorRegistry.getAbilityDelegator();
        await this.journal.dispatch(admitted, command.epoch, false, () => { started(); return delegator.startAbility({ bundleName: p.app, abilityName: p.abilityName! }); });
        return this.journal.finish(admitted, 'native_settled_ok', 'ability_delegator_completion');
      } finally { this.busy = false; }
    }
    const frame = this.frames.find((source: NodeFrame) => source.sequence === command.observation?.captureSeq && source.app === p.app && source.epoch === command.epoch);
    if (!frame || command.observation?.providerInstance !== this.journal.providerInstance) { return this.journal.finish(admitted, 'rejected_before_effect', 'capture identity unavailable'); }
    const window = await this.driver.findWindow({ focused: true });
    if (await window.getBundleName() !== p.app || command.observation?.epoch !== this.journal.epoch) { return this.journal.finish(admitted, 'rejected_before_effect', 'stale App context'); }
    const currentSize = await this.driver.getDisplaySize();
    const viewport = command.observation?.viewport as Viewport;
    if (!viewport || currentSize.x !== viewport.physicalSize[0] || currentSize.y !== viewport.physicalSize[1]) { return this.journal.finish(admitted, 'rejected_before_effect', 'geometry changed'); }
    this.busy = true;
    try {
      switch (command.operation) {
        case 'tap':
          if (p.x !== undefined && p.y !== undefined) { if (!Number.isFinite(p.x) || !Number.isFinite(p.y) || p.x < 0 || p.y < 0 || p.x >= frame.width || p.y >= frame.height) { return this.journal.finish(admitted, 'rejected_before_effect', 'coordinates outside capture'); } await this.dispatchCurrent(command, admitted, frame, started, () => this.driver.click(p.x!, p.y!)); }
          else { const component = await this.find(p.selector || {}, command); await this.dispatchCurrent(command, admitted, frame, started, () => component.click()); }
          break;
        case 'type': if (p.text === undefined) { return this.journal.finish(admitted, 'rejected_before_effect', 'text missing'); } const component = await this.find(p.selector || {}, command); await this.dispatchCurrent(command, admitted, frame, started, () => component.inputText(p.text!)); break;
        case 'key': if (p.key === 'Back' || p.key === 'Escape') { await this.dispatchCurrent(command, admitted, frame, started, () => this.driver.pressBack()); } else if (p.key === 'Enter') { await this.dispatchCurrent(command, admitted, frame, started, () => this.driver.triggerKey(keyCode.KeyCode.KEYCODE_ENTER)); } else if (p.key === 'Backspace') { await this.dispatchCurrent(command, admitted, frame, started, () => this.driver.triggerKey(keyCode.KeyCode.KEYCODE_DEL)); } else { return this.journal.finish(admitted, 'rejected_before_effect', 'key unsupported'); } break;
        case 'swipe': case 'gesture': if (!p.from || !p.to || p.from.length !== 2 || p.to.length !== 2 || !p.from.concat(p.to).every((n: number) => Number.isFinite(n)) || p.from[0] < 0 || p.from[0] >= currentSize.x || p.to[0] < 0 || p.to[0] >= currentSize.x || p.from[1] < 0 || p.from[1] >= currentSize.y || p.to[1] < 0 || p.to[1] >= currentSize.y) { return this.journal.finish(admitted, 'rejected_before_effect', 'gesture malformed'); } const from = p.from; const to = p.to; await this.dispatchCurrent(command, admitted, frame, started, () => this.driver.swipe(from[0], from[1], to[0], to[1])); break;
        default: return this.journal.finish(admitted, 'rejected_before_effect', 'tool receipt required or operation unsupported');
      }
      this.journal.progress(admitted, false);
      return this.journal.finish(admitted, 'native_settled_ok', 'uitest_operation_promise_completed');
    } finally { this.busy = false; }
    // A thrown native error leaves the admitted journal entry in_flight. No blind input cancellation.
  }
}
