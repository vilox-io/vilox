import window from '@ohos.window';
import systemDateTime from '@ohos.systemDateTime';
import { BusinessError } from '@ohos.base';

class RotationReceipt {
  processId: string = '';
  episode: number = 0;
  event: string = '';
  phase: string = 'inactive';
  uptimeMs: number = 0;
  requested: string = 'portrait';
  actual: string = 'unknown';
  widthPx: number = 0;
  heightPx: number = 0;
  layoutEpoch: number = 0;
  autoUntilUptimeMs: number = 0;
  target: number = 0;
  neighbor: number = 0;
  error: string = '';
  windowWidthPx: number = 0;
  windowHeightPx: number = 0;
  windowEventEpoch: number = 0;
  layoutWidthVp: number = 0;
  layoutHeightVp: number = 0;
  targetXVp: number = 0;
  neighborXVp: number = 0;
  clock: string = 'harmony.STARTUP.ms';
  touchMode: boolean = false;
  touchArmed: boolean = false;
  touchSequence: number = 0;
  touchTarget: boolean = false;
  // Last native touch sample only. Non-touch rows are timed by uptimeMs.
  lastNativeEventTimestamp: number = 0;
  lastNativeEventClock: string = 'ArkUI.TouchEvent.timestamp.raw';
  lastNativePointerId: number = -1;
  lastNativeX: number = 0;
  lastNativeY: number = 0;
  lastNativeCoordinateSpace: string = 'ArkUI.window.raw';
}

class LabRotationState {
  private owner: window.Window | undefined = undefined;
  private receipt: RotationReceipt = new RotationReceipt();
  private events: RotationReceipt[] = [];
  private next: number = -1;
  private end: number = -1;
  private requestEpoch: number = 0;
  private closeWhenReady: boolean = false;
  private touchSerial: number = 0;
  private activeNativePointerId: number = -1;
  private sizeChanged = (size: window.Size): void => { this.windowSize(size.width, size.height, 'window_size_changed'); };

  constructor() {
    AppStorage.setOrCreate<boolean>('labRotationPresented', false);
    AppStorage.setOrCreate<number>('labRotationWindowVersion', 0);
    AppStorage.setOrCreate<number>('labRotationRequestEpoch', 0);
    AppStorage.setOrCreate<number>('labRotationTargetCount', 0);
    AppStorage.setOrCreate<number>('labRotationNeighborCount', 0);
    AppStorage.setOrCreate<string>('labRotationStatus', '{}');
    AppStorage.setOrCreate<string>('labRotationJournal', '[]');
    AppStorage.setOrCreate<boolean>('labRotationTouchMode', false);
  }
  private now(): number { return systemDateTime.getUptime(systemDateTime.TimeType.STARTUP); }
  private record(event: string, error: string = ''): void {
    this.receipt.processId = AppStorage.get<string>('labProcessId') ?? '';
    this.receipt.event = event; this.receipt.uptimeMs = this.now(); this.receipt.error = error;
    const encoded = JSON.stringify(this.receipt);
    this.events.push(JSON.parse(encoded) as RotationReceipt);
    if (this.events.length > 32) { this.events.shift(); }
    AppStorage.setOrCreate<string>('labRotationStatus', encoded);
    AppStorage.setOrCreate<string>('labRotationJournal', JSON.stringify(this.events));
  }
  bind(owner: window.Window): void {
    this.owner = owner;
    owner.on('windowSizeChange', this.sizeChanged);
    const rect = owner.getWindowProperties().windowRect;
    this.windowSize(rect.width, rect.height, 'window_bound');
  }
  unbind(): void {
    // onWindowStageDestroy runs after the native window and its listeners are gone.
    // Calling Window.off here can throw 1300002 when SceneBoard has restarted.
    this.owner = undefined;
    this.stopAuto();
    if (AppStorage.get<boolean>('labRotationPresented') === true) {
      this.receipt.phase = 'invalid'; this.record('window_destroyed');
    }
  }
  private stopAuto(): void {
    if (this.next !== -1) { clearTimeout(this.next); }
    if (this.end !== -1) { clearTimeout(this.end); }
    this.next = -1; this.end = -1; this.receipt.autoUntilUptimeMs = 0;
  }
  open(): void {
    AppStorage.setOrCreate<boolean>('labRotationPresented', true);
    this.receipt.phase = 'observing'; this.record('opened');
  }
  arm(direction: string, alternating: boolean = false): void {
    this.stopAuto(); this.receipt.touchArmed = false; this.receipt.touchMode = false;
    AppStorage.setOrCreate<boolean>('labRotationTouchMode', false);
    this.receipt.episode++; this.closeWhenReady = false;
    if (alternating) {
      this.receipt.autoUntilUptimeMs = this.now() + 8000;
      const token = this.receipt.episode;
      this.end = setTimeout(() => {
        if (token !== this.receipt.episode) { return; }
        this.stopAuto();
        if (this.receipt.phase === 'ready' || this.receipt.phase === 'alternating') { this.receipt.phase = 'complete'; }
        this.record('alternate_finished');
      }, 8000);
    }
    this.request(direction);
  }
  armTouch(): void {
    const r = this.receipt;
    if (r.touchSequence !== 0 || r.phase !== 'ready' || r.actual !== r.requested) {
      this.record('touch_arm_rejected', 'No stable layout or previous touch unresolved'); return;
    }
    this.stopAuto(); r.episode++; this.closeWhenReady = false; r.touchMode = true; r.touchArmed = true;
    AppStorage.setOrCreate<boolean>('labRotationTouchMode', true);
    this.record('touch_armed');
  }
  touch(target: boolean, event: TouchEvent): void {
    const r = this.receipt;
    if (!r.touchMode || event.type === TouchType.Move) { return; }
    if (event.changedTouches.length !== 1) {
      r.touchArmed = false; this.record('touch_identity_unavailable'); return;
    }
    const point = event.changedTouches[0];
    r.lastNativeEventTimestamp = event.timestamp; r.lastNativePointerId = point.id;
    r.lastNativeX = point.windowX; r.lastNativeY = point.windowY;
    if (event.type === TouchType.Down) {
      if (r.touchSequence !== 0) { this.record('touch_overlap_unresolved'); return; }
      r.touchSequence = ++this.touchSerial; r.touchTarget = target; this.activeNativePointerId = point.id;
      this.record(target ? 'target_touch_down' : 'neighbor_touch_down');
      if (target && r.touchArmed && event.touches.length === 1) {
        r.touchArmed = false;
        this.request(r.actual === 'portrait' ? 'landscape' : 'portrait');
      }
    } else if (event.type === TouchType.Up || event.type === TouchType.Cancel) {
      if (r.touchSequence === 0 || r.touchTarget !== target || this.activeNativePointerId !== point.id) { this.record('touch_terminal_unmatched'); return; }
      this.record(event.type === TouchType.Up ? 'touch_up' : 'touch_cancel');
      r.touchSequence = 0;
    }
  }
  touchObserverDetached(): void {
    if (this.receipt.touchMode && this.receipt.touchSequence !== 0) { this.record('touch_observer_detached_unknown'); }
  }
  private fail(event: string, error: BusinessError): void {
    this.stopAuto(); this.receipt.phase = 'invalid'; this.record(event, error.code.toString() + ':' + error.message);
  }
  private request(direction: string): void {
    this.receipt.requested = direction; this.receipt.phase = 'rotating'; this.requestEpoch++;
    const token = this.requestEpoch;
    this.record('orientation_requested');
    if (this.owner === undefined) { this.stopAuto(); this.receipt.phase = 'invalid'; this.record('request_failed', 'No owning Window'); return; }
    if (this.receipt.touchMode) { AppStorage.setOrCreate<number>('labRotationRequestEpoch', token); }
    try {
      this.owner.setPreferredOrientation(direction === 'landscape' ? window.Orientation.LANDSCAPE : window.Orientation.PORTRAIT)
        .then(() => {
          if (token !== this.requestEpoch) { return; }
          this.record('request_returned');
          // The touch experiment retains nodes until real orientation/layout
          // changes; requesting geometry must not itself cancel the touch.
          if (!this.receipt.touchMode) { AppStorage.setOrCreate<number>('labRotationRequestEpoch', token); }
        }).catch((error: BusinessError) => { if (token === this.requestEpoch) { this.fail('request_failed', error); } });
    } catch (error) { this.fail('request_failed', error as BusinessError); }
  }
  private windowSize(width: number, height: number, event: string): void {
    if (width <= 0 || height <= 0) {
      this.stopAuto(); this.receipt.phase = 'invalid'; this.record('window_size_invalid'); return;
    }
    this.receipt.windowWidthPx = width; this.receipt.windowHeightPx = height;
    this.receipt.windowEventEpoch++;
    this.record(event);
    AppStorage.setOrCreate<number>('labRotationWindowVersion', this.receipt.windowEventEpoch);
  }
  layout(landscape: boolean, token: number, widthVp: number, heightVp: number, targetX: number, neighborX: number): void {
    if (this.owner === undefined || token !== this.requestEpoch) { return; }
    try {
      const rect = this.owner.getWindowProperties().windowRect;
      const r = this.receipt;
      if (widthVp <= 0 || heightVp <= 0 || (widthVp > heightVp) !== landscape ||
        rect.width <= 0 || rect.height <= 0 || (rect.width > rect.height) !== landscape ||
        targetX !== (landscape ? 160 : 0) || neighborX !== (landscape ? 0 : 160)) { return; }
      r.layoutWidthVp = widthVp; r.layoutHeightVp = heightVp; r.targetXVp = targetX; r.neighborXVp = neighborX;
      const observed = landscape ? 'landscape' : 'portrait';
      if (r.phase !== 'rotating' && r.phase !== 'observing' && r.actual === observed && r.widthPx === rect.width && r.heightPx === rect.height) { return; }
      const orientationChanged = r.actual !== observed;
      r.actual = observed; r.widthPx = rect.width; r.heightPx = rect.height; r.layoutEpoch++;
      if (orientationChanged) { this.record('orientation_observed'); }
      if (r.phase === 'invalid') { this.record('layout_after_invalid'); return; }
      if (r.phase === 'rotating' && r.actual !== r.requested) { this.record('layout_pending'); return; }
      const wasRotating = r.phase === 'rotating';
      r.phase = r.autoUntilUptimeMs > 0 ? 'alternating' : 'ready'; this.record('layout_confirmed');
      if (this.closeWhenReady && r.actual === 'portrait') {
        AppStorage.setOrCreate<boolean>('labRotationPresented', false); this.closeWhenReady = false;
        r.phase = 'inactive'; this.record('closed'); return;
      }
      if (wasRotating && r.autoUntilUptimeMs > this.now()) {
        const token = r.episode;
        this.next = setTimeout(() => {
          if (token === r.episode && r.autoUntilUptimeMs > this.now()) { this.request(r.actual === 'portrait' ? 'landscape' : 'portrait'); }
        }, 250);
      }
    } catch (error) { this.fail('layout_read_failed', error as BusinessError); }
  }
  tap(target: boolean): void {
    this.stopAuto();
    if (target) { this.receipt.target++; AppStorage.setOrCreate<number>('labRotationTargetCount', this.receipt.target); }
    else { this.receipt.neighbor++; AppStorage.setOrCreate<number>('labRotationNeighborCount', this.receipt.neighbor); }
    if (this.receipt.phase === 'alternating') { this.receipt.phase = 'complete'; }
    this.record(target ? 'target_tapped' : 'neighbor_tapped');
  }
  reset(close: boolean = false): void {
    this.receipt.touchArmed = false; this.receipt.touchMode = false; this.receipt.touchSequence = 0;
    AppStorage.setOrCreate<boolean>('labRotationTouchMode', false);
    this.stopAuto(); this.receipt.episode++; this.closeWhenReady = close;
    if (!close) {
      this.receipt.target = 0; this.receipt.neighbor = 0;
      AppStorage.setOrCreate<number>('labRotationTargetCount', 0); AppStorage.setOrCreate<number>('labRotationNeighborCount', 0);
    }
    this.record(close ? 'close_requested' : 'reset'); this.request('portrait');
  }
  leave(): void {
    if (AppStorage.get<boolean>('labRotationPresented') !== true) { return; }
    this.stopAuto(); this.closeWhenReady = false; this.request('portrait');
    AppStorage.setOrCreate<boolean>('labRotationPresented', false); this.receipt.phase = 'inactive'; this.record('route_left');
  }
}

export const labRotation = new LabRotationState();

@Component
export struct RotationFixture {
  @State landscape: boolean = false;
  @StorageLink('labRotationWindowVersion') @Watch('windowChanged') windowVersion: number = 0;
  @StorageLink('labRotationRequestEpoch') @Watch('requestChanged') requestEpoch: number = 0;
  @StorageLink('labRotationTargetCount') target: number = 0;
  @StorageLink('labRotationNeighborCount') neighbor: number = 0;
  @StorageLink('labRotationStatus') status: string = '{}';
  @StorageLink('labRotationJournal') journal: string = '[]';
  @StorageLink('labRotationTouchMode') touchMode: boolean = false;
  private rootWidth: number = 0;
  private rootHeight: number = 0;
  private targetX: number | undefined = undefined;
  private neighborX: number | undefined = undefined;
  private layoutToken: number = -1;

  aboutToDisappear(): void { labRotation.touchObserverDetached(); }

  requestChanged(): void { this.targetX = undefined; this.neighborX = undefined; this.layoutToken = this.requestEpoch; }
  windowChanged(): void { this.confirmLayout(); }
  private rootArea(area: Area): void {
    if (typeof area.width !== 'number' || typeof area.height !== 'number' || area.width <= 0 || area.height <= 0) { return; }
    this.rootWidth = area.width; this.rootHeight = area.height;
    const landscape = area.width > area.height;
    if (landscape !== this.landscape) {
      this.targetX = undefined; this.neighborX = undefined;
      this.landscape = landscape;
    }
    this.confirmLayout();
  }
  private buttonArea(target: boolean, area: Area): void {
    if (typeof area.position.x !== 'number') { return; }
    if (this.layoutToken !== this.requestEpoch) { this.requestChanged(); }
    if (target) { this.targetX = area.position.x; } else { this.neighborX = area.position.x; }
    this.confirmLayout();
  }
  private confirmLayout(): void {
    if (this.targetX === undefined || this.neighborX === undefined || this.layoutToken !== this.requestEpoch) { return; }
    labRotation.layout(this.landscape, this.layoutToken, this.rootWidth, this.rootHeight, this.targetX, this.neighborX);
  }
  @Builder zone() {
    Stack({ alignContent: Alignment.TopStart }) {
      Button('Target').width(140).height(144).position({ x: this.landscape ? 160 : 0, y: 0 })
        .id('lab-rotation-target').onClick(() => { labRotation.tap(true); })
        .onTouch((event: TouchEvent) => { labRotation.touch(true, event); })
        .onAreaChange((_old: Area, area: Area) => { this.buttonArea(true, area); })
      Button('Neighbor').width(140).height(144).position({ x: this.landscape ? 0 : 160, y: 0 })
        .id('lab-rotation-neighbor').onClick(() => { labRotation.tap(false); })
        .onTouch((event: TouchEvent) => { labRotation.touch(false, event); })
        .onAreaChange((_old: Area, area: Area) => { this.buttonArea(false, area); })
    }.width(300).height(160).id('lab-rotation-zone')
  }
  @Builder targetPanel() {
    Column({ space: 4 }) {
      if (this.touchMode || this.requestEpoch % 2 === 0) { this.zone() } else { this.zone() }
      Row({ space: 8 }) {
        Text('Target taps: ' + this.target).fontSize(12).maxLines(1).id('lab-rotation-target-count')
        Text('Neighbor taps: ' + this.neighbor).fontSize(12).maxLines(1).id('lab-rotation-neighbor-count')
      }.width('100%')
      // The native text/accessibility value remains the full JSON; only painting is ellipsized.
      Text(this.status).fontSize(10).maxLines(1).textOverflow({ overflow: TextOverflow.Ellipsis })
        .accessibilityText(this.status).width('100%').id('lab-rotation-status')
      Text(this.journal).fontSize(10).maxLines(1).textOverflow({ overflow: TextOverflow.Ellipsis })
        .accessibilityText(this.journal).width('100%').id('lab-rotation-journal')
    }.width(300).alignItems(HorizontalAlign.Start)
  }
  @Builder controls() {
    Column({ space: 4 }) {
      Row({ space: 4 }) {
        Button('Rotate landscape').fontSize(12).height(48).layoutWeight(1).id('lab-rotation-arm-landscape').onClick(() => { labRotation.arm('landscape'); })
        Button('Rotate portrait').fontSize(12).height(48).layoutWeight(1).id('lab-rotation-arm-portrait').onClick(() => { labRotation.arm('portrait'); })
      }.width('100%')
      Button('Alternate for 8s').fontSize(12).height(48).width('100%').id('lab-rotation-alternate').onClick(() => { labRotation.arm(this.landscape ? 'portrait' : 'landscape', true); })
      Button('Rotate on target DOWN').fontSize(12).height(48).width('100%').id('lab-rotation-touch-arm').onClick(() => { labRotation.armTouch(); })
      Row({ space: 4 }) {
        Button('Reset portrait').fontSize(12).height(48).layoutWeight(1).id('lab-rotation-reset').onClick(() => { labRotation.reset(); })
        Button('Close rotation fixture').fontSize(12).height(48).layoutWeight(1).id('lab-rotation-close').onClick(() => { labRotation.reset(true); })
      }.width('100%')
    }.width('100%').alignItems(HorizontalAlign.Start)
  }
  build() {
    Stack({ alignContent: Alignment.TopStart }) {
      if (this.landscape) {
        Row({ space: 8 }) {
          this.targetPanel()
          Column() { this.controls() }.layoutWeight(1)
        }.width('100%').alignItems(VerticalAlign.Top)
      } else {
        Column({ space: 8 }) { this.targetPanel(); this.controls() }.width('100%').alignItems(HorizontalAlign.Start)
      }
    }.padding(8).width('100%').height('100%').backgroundColor('#FFFFFF')
      .onAreaChange((_old: Area, area: Area) => { this.rootArea(area); })
  }
}
