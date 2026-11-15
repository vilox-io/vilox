import notificationManager from '@ohos.notificationManager';
import common from '@ohos.app.ability.common';
import { BusinessError } from '@ohos.base';
import connection from '@ohos.net.connection';
import { KeyboardAvoidMode } from '@ohos.arkui.UIContext';
import { labGet, labPost, labServer, labWsEcho, labSse, labGrpcEcho, labGrpcFacts, NetResult, LabRequestCancellation, LabBodyFixture, labBodyFixture, labBodyLabel } from './LabNet';
import {
  AnimScreen, DupScreen, GestureScreen, KeyboardScreen, HybridScreen, LifecycleScreen, DelayScreen,
  ShopScreen, DetailScreen, CartScreen, OrdersScreen,
} from './Screens2';
import { RenderScreen, ComponentsScreen, MediaScreen, StartupScreen } from './Screens3';
import { AccountScreen, LabAccount } from './AccountScreens';
import { ReadinessScreen } from './ReadinessScreen';

// Vilox Lab for HarmonyOS. Element ids follow lab/spec.yaml via .id(...).
// This file: home, chrome, render delay, login, list, overlays, network.
// Screens2.ets: anim, dup, gesture, keyboard, hybrid, lifecycle, delay, shop.

interface ScreenDef {
  id: string;
  title: string;
}

interface LoginDiagnosticError {
  code: number;
  message: string;
}

interface LoginProxyDiagnostic {
  status: string;
  host?: string;
  port?: number;
  exclusionList?: string[];
  error?: LoginDiagnosticError;
}

interface LoginDefaultNetDiagnostic {
  status: string;
  netId?: number;
  error?: LoginDiagnosticError;
}

interface LoginConnectionDiagnostic {
  status: string;
  interfaceName?: string;
  linkAddresses?: connection.LinkAddress[];
  error?: LoginDiagnosticError;
  reason?: string;
}

interface LoginNetworkDiagnostic {
  code: number;
  message: string;
  scope: string;
  httpProxy: LoginProxyDiagnostic;
  defaultNet: LoginDefaultNetDiagnostic;
  connectionProperties: LoginConnectionDiagnostic;
}

const SCREENS: ScreenDef[] = [
  { id: 'login', title: 'Login & Forms' }, { id: 'list', title: 'Long List' },
  { id: 'anim', title: 'Animations' }, { id: 'overlay', title: 'Overlays' },
  { id: 'dup', title: 'Duplicates' }, { id: 'gesture', title: 'Gestures' },
  { id: 'keyboard', title: 'Keyboard' }, { id: 'hybrid', title: 'Hybrid' },
  { id: 'network', title: 'Network' }, { id: 'lifecycle', title: 'Lifecycle' },
  { id: 'delay', title: 'Random Delay' }, { id: 'shop', title: 'Shop' },
  { id: 'render', title: 'Rendering' }, { id: 'components', title: 'Components' },
  { id: 'media', title: 'Media' }, { id: 'startup', title: 'Startup' },
];

function titleOf(route: string): string {
  const s = SCREENS.find((d: ScreenDef) => d.id === route);
  if (s !== undefined) { return s.title; }
  if (route.startsWith('detail/')) { return 'Product'; }
  if (route === 'cart') { return 'Cart'; }
  if (route === 'orders') { return 'Orders'; }
  if (route === 'account') { return 'My account'; }
  if (route === 'profile') { return 'Profile'; }
  if (route === 'search') { return 'Search'; }
  if (route === 'panes') { return 'Independent lists'; }
  if (route === 'readiness') { return 'Target readiness'; }
  return route;
}

function delayMs(): number {
  const v = AppStorage.get<string>('labRenderDelay') ?? 'random';
  if (v === 'off') { return 0; }
  if (v === 'random') { return Math.floor(Math.random() * 2001); }
  const n = Number.parseInt(v);
  return Number.isNaN(n) ? Math.floor(Math.random() * 2001) : Math.min(Math.max(n, 0), 10000);
}

// viloxlab://screen/{screen}
function screenFromLink(uri: string): string {
  const m = /^viloxlab:\/\/screen\/([a-z]+)/.exec(uri);
  if (m === null) { return ''; }
  const screen = m[1];
  return SCREENS.some((d: ScreenDef) => d.id === screen) ? screen : '';
}

function range(n: number): number[] {
  const out: number[] = [];
  for (let i = 0; i < n; i++) { out.push(i); }
  return out;
}

@Entry
@Component
struct Index {
  @State stack: string[] = [];
  @State entry: number = 0;
  @State autoStartStartup: boolean = false;
  @StorageProp('labDeepLink') deepLink: string = '';
  // Watch the sequence, not the uri, so the same link twice still navigates.
  @StorageProp('labDeepLinkSeq') @Watch('onDeepLink') deepLinkSeq: number = 0;

  aboutToAppear(): void {
    if (AppStorage.get<boolean>('labStartup') === true) {
      this.autoStartStartup = true;
      this.stack = ['startup'];
      this.entry++;
      return;
    }
    this.onDeepLink();
  }

  onDeepLink(): void {
    if (this.deepLink.length === 0) { return; }
    this.autoStartStartup = false;
    const s = screenFromLink(this.deepLink);
    this.stack = s.length > 0 ? [s] : [];
    this.entry++;
  }

  onBackPress(): boolean {
    if (this.stack.length === 0) { return false; }
    this.pop();
    return true;
  }

  push(route: string): void {
    this.autoStartStartup = false;
    this.stack = this.stack.concat([route]);
    this.entry++;
  }

  pop(): void {
    this.autoStartStartup = false;
    this.stack = this.stack.slice(0, this.stack.length - 1);
    this.entry++;
  }

  build() {
    Column() {
      if (this.stack.length === 0) {
        Scroll() {
          Column({ space: 8 }) {
            Text('Vilox Lab').fontSize(26).fontWeight(FontWeight.Bold)
            ForEach(SCREENS, (s: ScreenDef) => {
              Button(s.title).width('100%').id('lab-nav-' + s.id).onClick(() => { this.push(s.id); })
            }, (s: ScreenDef) => s.id)
          }.padding(16)
        }.id('lab-home').height('100%')
      } else {
        // Keyed by entry so every navigation re-creates the screen and its state.
        ForEach([this.entry], (_: number) => {
          ScreenHost({
            route: this.stack[this.stack.length - 1],
            autoStartStartup: this.autoStartStartup,
            onBack: () => { this.pop(); },
            onPush: (route: string) => { this.push(route); },
            onReplace: (route: string) => { this.stack = [route]; this.entry++; },
          })
        }, (n: number) => n.toString())
      }
    }.width('100%').height('100%')
  }
}

@Component
struct ScreenHost {
  route: string = '';
  autoStartStartup: boolean = false;
  onBack: () => void = () => {};
  onPush: (route: string) => void = (_: string) => {};
  onReplace: (route: string) => void = (_: string) => {};
  @State ready: boolean = false;
  private timer: number = -1;

  aboutToAppear(): void {
    const ms = delayMs();
    if (ms === 0) { this.ready = true; return; }
    this.timer = setTimeout(() => { this.ready = true; }, ms);
  }

  aboutToDisappear(): void { if (this.timer >= 0) { clearTimeout(this.timer); } }

  build() {
    Column() {
      Row({ space: 12 }) {
        Button('Back').id('lab-back').onClick(() => { this.onBack(); })
        Text(titleOf(this.route)).fontSize(20).id('lab-screen-title')
      }.width('100%').padding(8)
      Stack() {
        if (!this.ready) {
          LoadingProgress().width(48).height(48).id('lab-screen-loading')
        } else if (this.route === 'login') {
          LoginScreen({ onPush: this.onPush })
        } else if (this.route === 'account' || this.route === 'profile' || this.route === 'search') {
          AccountScreen({ route: this.route, onPush: this.onPush, onLogout: () => { this.onReplace('login'); } })
        } else if (this.route === 'list') {
          ListScreen({ onPush: this.onPush })
        } else if (this.route === 'panes') {
          IndependentListsScreen()
        } else if (this.route === 'overlay') {
          OverlayScreen()
        } else if (this.route === 'network') {
          NetworkScreen()
        } else if (this.route === 'anim') {
          AnimScreen({ onPush: this.onPush })
        } else if (this.route === 'readiness') {
          ReadinessScreen()
        } else if (this.route === 'dup') {
          DupScreen()
        } else if (this.route === 'gesture') {
          GestureScreen()
        } else if (this.route === 'keyboard') {
          KeyboardScreen()
        } else if (this.route === 'hybrid') {
          HybridScreen()
        } else if (this.route === 'lifecycle') {
          LifecycleScreen()
        } else if (this.route === 'delay') {
          DelayScreen()
        } else if (this.route === 'shop') {
          ShopScreen({ onPush: this.onPush })
        } else if (this.route === 'render') {
          RenderScreen()
        } else if (this.route === 'components') {
          ComponentsScreen()
        } else if (this.route === 'media') {
          MediaScreen()
        } else if (this.route === 'startup') {
          StartupScreen({ autoStart: this.autoStartStartup })
        } else if (this.route === 'cart') {
          CartScreen()
        } else if (this.route === 'orders') {
          OrdersScreen()
        } else if (this.route.startsWith('detail/')) {
          DetailScreen({ productId: this.route.substring(7), onPush: this.onPush })
        } else {
          Text('Unknown screen: ' + this.route)
        }
      }.width('100%').layoutWeight(1)
    }.width('100%').height('100%')
  }
}

// ---- login ---------------------------------------------------------------

function truncateUnits(s: string, limit: number): string {
  if (s.length <= limit) { return s; }
  let cut = limit;
  // Do not split a surrogate pair.
  const c = s.charCodeAt(cut - 1);
  if (c >= 0xD800 && c <= 0xDBFF) { cut--; }
  return s.substring(0, cut);
}

@Component
struct LoginScreen {
  onPush: (route: string) => void = () => {};
  @State disabledTaps: number = 0;
  @State consent: boolean = false;
  @State username: string = '';
  @State password: string = '';
  @State nickname: string = '';
  @State punct: string = '';
  @State bio: string = '';
  @State error: string = '';
  @State welcome: string = '';
  @State loginNetworkDiagnostic: string = '';
  private previousKeyboardAvoidMode?: KeyboardAvoidMode;

  aboutToAppear(): void {
    const ui = this.getUIContext();
    this.previousKeyboardAvoidMode = ui.getKeyboardAvoidMode();
    // Resize the percentage-based form viewport so keyboard coverage creates
    // a real scroll range instead of only hiding the bottom controls.
    ui.setKeyboardAvoidMode(KeyboardAvoidMode.RESIZE);
  }

  aboutToDisappear(): void {
    if (this.previousKeyboardAvoidMode !== undefined) {
      this.getUIContext().setKeyboardAvoidMode(this.previousKeyboardAvoidMode);
    }
  }

  async submit(): Promise<void> {
    this.error = '';
    this.welcome = '';
    this.loginNetworkDiagnostic = '';
    const prior = LabAccount.token;
    LabAccount.clear();
    if (this.username.length === 0) { this.error = '请输入用户名'; return; }
    if (this.password.length < 6) { this.error = '密码至少 6 位'; return; }
    try {
      const payload: Record<string, string> = { 'username': this.username, 'password': this.password };
      const res: NetResult = await labPost('/api/login', JSON.stringify(payload), prior);
      if (res.code === 200) { LabAccount.accept(res.body); this.welcome = LabAccount.username; }
      else if (res.code === 401) { this.error = '用户名或密码错误'; }
      else { this.error = 'HTTP ' + res.code; }
    } catch (e) {
      const failure = e as BusinessError;
      this.error = '网络错误';
      await this.collectLoginNetworkDiagnostic(failure);
    }
  }

  async collectLoginNetworkDiagnostic(failure: BusinessError): Promise<void> {
    // These are post-failure process defaults, not evidence of the request's connection.
    const diagnostic: LoginNetworkDiagnostic = {
      code: failure.code,
      message: failure.message,
      scope: 'lab_process_defaults_after_failure_not_request_connection',
      httpProxy: { status: 'pending' },
      defaultNet: { status: 'pending' },
      connectionProperties: { status: 'not_queried', reason: 'awaiting_default_net' },
    };
    this.loginNetworkDiagnostic = JSON.stringify(diagnostic);
    try {
      const proxy = await connection.getDefaultHttpProxy();
      // Select non-credential fields; HttpProxy can also contain username/password.
      diagnostic.httpProxy = {
        status: 'succeeded', host: proxy.host, port: proxy.port, exclusionList: proxy.exclusionList,
      };
    } catch (e) {
      const error = e as BusinessError;
      diagnostic.httpProxy = { status: 'failed', error: { code: error.code, message: error.message } };
    }
    this.loginNetworkDiagnostic = JSON.stringify(diagnostic);
    let network: connection.NetHandle;
    try {
      network = await connection.getDefaultNet();
      diagnostic.defaultNet = { status: 'succeeded', netId: network.netId };
    } catch (e) {
      const error = e as BusinessError;
      diagnostic.defaultNet = { status: 'failed', error: { code: error.code, message: error.message } };
      diagnostic.connectionProperties = { status: 'not_queried', reason: 'getDefaultNet_failed' };
      this.loginNetworkDiagnostic = JSON.stringify(diagnostic);
      return;
    }
    diagnostic.connectionProperties = { status: 'pending' };
    this.loginNetworkDiagnostic = JSON.stringify(diagnostic);
    try {
      const properties = await connection.getConnectionProperties(network);
      diagnostic.connectionProperties = {
        status: 'succeeded', interfaceName: properties.interfaceName, linkAddresses: properties.linkAddresses,
      };
    } catch (e) {
      const error = e as BusinessError;
      diagnostic.connectionProperties = { status: 'failed', error: { code: error.code, message: error.message } };
    }
    this.loginNetworkDiagnostic = JSON.stringify(diagnostic);
  }

  build() {
    Scroll() {
      Column({ space: 8 }) {
        TextInput({ placeholder: 'Username', text: this.username }).id('lab-login-username')
          .onChange((v: string) => { this.username = v; })
        TextInput({ placeholder: 'Password', text: this.password }).type(InputType.Password).id('lab-login-password')
          .onChange((v: string) => { this.password = v; })
        TextInput({ placeholder: 'Nickname', text: this.nickname }).id('lab-login-nickname')
          .onChange((v: string) => { this.nickname = v; })
        Text('Nickname: ' + this.nickname).id('lab-login-nickname-echo')
        // ArkTS string length is UTF-16 code units, matching the spec.
        Text('Length: ' + this.nickname.length).id('lab-login-nickname-length')
        Row({ space: 8 }) {
          Text('Remember selection')
          Toggle({ type: ToggleType.Switch, isOn: this.consent }).id('lab-form-consent')
            .onChange((value: boolean) => { this.consent = value; })
        }
        TextInput({ placeholder: 'Punctuation', text: this.punct }).id('lab-login-punct')
          .onChange((v: string) => { this.punct = v; })
        Text('Punct: ' + this.punct).id('lab-login-punct-echo')
        TextArea({ placeholder: 'Bio', text: this.bio }).height(120).id('lab-login-bio')
          .onChange((v: string) => { this.bio = truncateUnits(v, 2000); })
        Text('Bio: ' + this.bio.length + '/2000').id('lab-login-bio-count')
        Button('登录').id('lab-login-submit').onClick(() => { this.submit(); })
        if (this.error.length > 0) { Text(this.error).fontColor(Color.Red).id('lab-login-error') }
        if (this.loginNetworkDiagnostic.length > 0) {
          Text(this.loginNetworkDiagnostic).id('lab-login-network-diagnostic')
        }
        if (this.welcome.length > 0) { Text('Welcome, ' + this.welcome).id('lab-login-result') }
        if (this.welcome.length > 0) {
          Button('My account').id('lab-account-open').onClick(() => { this.onPush('account'); })
        }
        Button('Disabled action').id('lab-ui-disabled').enabled(false).onClick(() => { this.disabledTaps++; })
        Text('Disabled taps: ' + this.disabledTaps).id('lab-ui-disabled-count')
      }.padding(16).alignItems(HorizontalAlign.Start)
    }.height('100%').id('lab-login-scroll')
  }
}

// ---- list ----------------------------------------------------------------

class RowSource implements IDataSource {
  private count: number = 100;
  private listeners: DataChangeListener[] = [];

  totalCount(): number { return this.count; }

  getData(index: number): number { return index; }

  registerDataChangeListener(l: DataChangeListener): void { this.listeners.push(l); }

  unregisterDataChangeListener(l: DataChangeListener): void {
    const i = this.listeners.indexOf(l);
    if (i >= 0) { this.listeners.splice(i, 1); }
  }

  setCount(n: number): void {
    this.count = n;
    this.listeners.forEach((l: DataChangeListener) => { l.onDataReloaded(); });
  }
}

@Component
struct ListScreen {
  onPush: (route: string) => void = () => {};
  @State loaded: number = 100;
  @State refreshes: number = 0;
  @State refreshing: boolean = false;
  @State selected: string = 'none';
  private rows: RowSource = new RowSource();
  private cards: number[] = range(30);
  private loading: boolean = false;

  loadMore(): void {
    if (this.loading || this.loaded >= 1000) { return; }
    this.loading = true;
    setTimeout(() => {
      this.loaded = Math.min(this.loaded + 100, 1000);
      this.rows.setCount(this.loaded);
      this.loading = false;
    }, 300);
  }

  build() {
    Column() {
      Row({ space: 16 }) {
        Text('Refreshes: ' + this.refreshes).id('lab-list-refresh-count')
        Text('Selected: ' + this.selected).id('lab-list-selected')
      }.padding({ left: 16, right: 16 })
      Refresh({ refreshing: $$this.refreshing }) {
        List() {
          ListItem() {
            List({ space: 8 }) {
              ForEach(this.cards, (n: number) => {
                ListItem() {
                  Text('Card ' + n).width(120).height(80).textAlign(TextAlign.Center).backgroundColor('#E0E7FF')
                }.id('lab-card-' + n)
              }, (n: number) => n.toString())
            }.listDirection(Axis.Horizontal).height(96).id('lab-carousel')
          }
          ListItem() {
            Button('Independent lists').id('lab-list-panes-open').onClick(() => { this.onPush('panes'); })
          }
          LazyForEach(this.rows, (n: number) => {
            ListItem() {
              Button('Row ' + n, { type: ButtonType.Normal }).width('100%').height(48)
                .backgroundColor(Color.Transparent).fontColor(Color.Black)
                .id('lab-row-' + n)
                .onClick(() => { this.selected = n.toString(); })
            }
          }, (n: number) => n.toString())
          ListItem() {
            Text(this.loaded >= 1000 ? 'End of list' : 'Loaded ' + this.loaded + '/1000').padding(16)
              .id('lab-list-footer')
              .onAppear(() => { this.loadMore(); })
          }
        }.id('lab-list').layoutWeight(1)
          .onReachEnd(() => { this.loadMore(); })
      }
      .layoutWeight(1)
      .onRefreshing(() => {
        setTimeout(() => {
          this.loaded = 100;
          this.rows.setCount(100);
          this.refreshes++;
          this.refreshing = false;
        }, 300);
      })
    }.height('100%')
  }
}

@Component
struct IndependentListsScreen {
  build() {
    Row({ space: 8 }) {
      ForEach(['left', 'right'], (side: string) => {
        Scroll() {
          Column() {
            ForEach(range(21), (index: number) => {
              Text('Repeated row ' + index).width('100%').height(56)
            }, (index: number) => index.toString())
          }.width('100%')
        }.layoutWeight(1).height('100%').id('lab-pane-' + side)
      }, (side: string) => side)
    }.width('100%').height('100%')
  }
}

// ---- overlays ------------------------------------------------------------

@Component
struct OverlayScreen {
  @State dialog: boolean = false;
  @State dialogResult: string = 'none';
  @State sheet: boolean = false;
  @State sheetResult: string = 'none';
  @State toast: boolean = false;
  @State overlayVisible: boolean = true;
  @State maskedTaps: number = 0;
  @State temporaryOverlayVisible: boolean = false;
  @State temporaryTaps: number = 0;
  @State permission: string = 'unknown';
  private toastTimer: number = -1;
  private temporaryOverlayTimer: number = -1;
  private options: number[] = [0, 1, 2];

  async requestPermission(): Promise<void> {
    this.permission = 'requesting';
    try {
      await notificationManager.requestEnableNotification(getContext(this) as common.UIAbilityContext);
      this.permission = await notificationManager.isNotificationEnabled() ? 'granted' : 'denied';
    } catch (error) {
      const failure = error as BusinessError;
      // A user rejection is a platform result; service/parameter failures are errors.
      this.permission = failure.code === 1600004 ? 'denied' : 'error:' + failure.code;
    }
  }

  @Builder sheetContent() {
    Column({ space: 8 }) {
      ForEach(this.options, (n: number) => {
        Button('Option ' + n).width('100%').id('lab-sheet-option-' + n)
          .onClick(() => { this.sheetResult = 'Option ' + n; this.sheet = false; })
      }, (n: number) => n.toString())
    }.padding(16).id('lab-sheet')
  }

  showToast(): void {
    this.toast = true;
    if (this.toastTimer >= 0) { clearTimeout(this.toastTimer); }
    this.toastTimer = setTimeout(() => { this.toast = false; this.toastTimer = -1; }, 2000);
  }

  showTemporaryOverlay(): void {
    this.temporaryOverlayVisible = true;
    if (this.temporaryOverlayTimer >= 0) { clearTimeout(this.temporaryOverlayTimer); }
    this.temporaryOverlayTimer = setTimeout(() => {
      this.temporaryOverlayVisible = false;
      this.temporaryOverlayTimer = -1;
    }, 3000);
  }

  aboutToDisappear(): void {
    if (this.toastTimer >= 0) { clearTimeout(this.toastTimer); }
    if (this.temporaryOverlayTimer >= 0) { clearTimeout(this.temporaryOverlayTimer); }
  }

  build() {
    Stack({ alignContent: Alignment.Bottom }) {
      Scroll() {
        Column({ space: 8 }) {
          Button('Open dialog').id('lab-overlay-open-dialog').onClick(() => { this.dialog = true; })
          Text('Dialog: ' + this.dialogResult).id('lab-overlay-dialog-result')
          Button('Open sheet').id('lab-overlay-open-sheet').onClick(() => { this.sheet = true; })
            .bindSheet($$this.sheet, this.sheetContent(), { height: 240, onDisappear: () => { this.sheet = false; } })
          Text('Sheet: ' + this.sheetResult).id('lab-overlay-sheet-result')
          Button('Show toast').id('lab-overlay-show-toast').onClick(() => { this.showToast(); })
          Stack() {
            Button('Masked action').width('100%').height('100%').id('lab-overlay-masked').onClick(() => { this.maskedTaps++; })
            if (this.overlayVisible) {
              // Translucent layer that swallows taps aimed at the button below.
              Column().width('100%').height('100%').backgroundColor('#66000000')
                .id('lab-overlay-mask')
                .hitTestBehavior(HitTestMode.Default)
                .onClick(() => {})
            }
          }.width('100%').height(56)
          Text('Masked taps: ' + this.maskedTaps).id('lab-overlay-masked-count')
          Button('Remove mask').id('lab-overlay-unmask').onClick(() => { this.overlayVisible = false; })
          Button('Request permission').id('lab-overlay-permission').onClick(() => { this.requestPermission(); })
          Text('Permission: ' + this.permission).id('lab-overlay-permission-result')
          Button('Show temporary mask').id('lab-overlay-temporary-show').onClick(() => { this.showTemporaryOverlay(); })
          Text('Temporary taps: ' + this.temporaryTaps).id('lab-overlay-temporary-count')
          Stack() {
            Button('Temporary action').width('100%').height('100%').id('lab-overlay-temporary-target')
              .onClick(() => { this.temporaryTaps++; })
            if (this.temporaryOverlayVisible) {
              Column().width('100%').height('100%').backgroundColor('#66000000')
                .id('lab-overlay-temporary-mask').hitTestBehavior(HitTestMode.Default).onClick(() => {})
            }
          }.width('100%').height(56)
        }.padding(16).alignItems(HorizontalAlign.Start).width('100%')
      }.height('100%').id('lab-overlay-scroll')
      if (this.toast) {
        Text('已保存').fontColor(Color.White).backgroundColor('#DD333333')
          .padding({ left: 16, right: 16, top: 8, bottom: 8 }).margin(32).id('lab-toast')
      }
      if (this.dialog) {
        // Custom dialog layer so the container itself carries lab-dialog.
        Stack() {
          Column({ space: 16 }) {
            Text('确认删除？')
            Row({ space: 24 }) {
              Button('取消').id('lab-dialog-cancel').onClick(() => { this.dialog = false; this.dialogResult = 'cancelled'; })
              Button('确定').id('lab-dialog-confirm').onClick(() => { this.dialog = false; this.dialogResult = 'confirmed'; })
            }
          }.padding(24).backgroundColor(Color.White).borderRadius(12).id('lab-dialog')
        }.width('100%').height('100%').backgroundColor('#4D000000')
      }
    }.width('100%').height('100%')
  }
}

// ---- network -------------------------------------------------------------

@Component
struct NetworkScreen {
  @State inFlight: number = 0;
  @State rest: string = '';
  @State grpc: string = '';
  @State grpcFacts: string = '';
  @State ws: string = '';
  @State sse: string = '';
  @State longSse: string = '';
  @State longSseFacts: string = '';
  @State longSseRunning: boolean = false;
  @State bodyAscii: string = '';
  @State bodyAsciiFacts: string = '';
  @State bodyBinary: string = '';
  @State bodyBinaryFacts: string = '';
  private requests: Map<string, LabRequestCancellation> = new Map();
  private requestSequence: number = 0;
  @State h2: string = '';
  @State slow: string = '';
  @State drop: string = '';
  @State failed: string = '';
  @State retryOk: boolean = false;
  private flakyKey: string = Math.floor(Math.random() * 0xFFFFFFFF).toString(16);

  async track(work: (cancellation: LabRequestCancellation) => Promise<void>, key: string = ''): Promise<void> {
    const ownedKey = key.length > 0 ? key : 'request-' + (++this.requestSequence);
    if (this.requests.has(ownedKey)) { return; }
    const cancellation = new LabRequestCancellation();
    this.requests.set(ownedKey, cancellation);
    this.inFlight++;
    try { await work(cancellation); } finally { this.inFlight--; this.requests.delete(ownedKey); }
  }

  aboutToDisappear(): void { this.requests.forEach((request: LabRequestCancellation) => { request.cancel(); }); }

  async doBody(fixture: LabBodyFixture, cancellation: LabRequestCancellation): Promise<void> {
    if (fixture === LabBodyFixture.ASCII) { this.bodyAscii = labBodyLabel(fixture) + ': pending'; this.bodyAsciiFacts = ''; }
    else { this.bodyBinary = labBodyLabel(fixture) + ': pending'; this.bodyBinaryFacts = ''; }
    try {
      const result = await labBodyFixture(fixture, cancellation);
      if (fixture === LabBodyFixture.ASCII) { this.bodyAscii = result.summary; this.bodyAsciiFacts = result.facts; }
      else { this.bodyBinary = result.summary; this.bodyBinaryFacts = result.facts; }
    } catch (error) {
      const result = labBodyLabel(fixture) + (cancellation.cancelled ? ': cancelled' : ': error: ' + (error as Error).message);
      if (fixture === LabBodyFixture.ASCII) { this.bodyAscii = result; } else { this.bodyBinary = result; }
    }
  }

  async doLongSse(cancellation: LabRequestCancellation): Promise<void> {
    let received = 0;
    let ordered = true;
    this.longSseRunning = true;
    this.longSseFacts = '';
    this.longSse = 'Long SSE: receiving, received=0';
    try {
      const end = await labSse('/api/sse?count=100&intervalMs=100', (tick: string) => {
        received++;
        ordered = ordered && tick === 'tick-' + received;
        this.longSse = 'Long SSE: receiving, received=' + received;
      }, cancellation);
      const complete = received === 100 && ordered && end.doneObserved && end.eofObserved;
      this.longSseFacts = JSON.stringify({ received: received, ordered: ordered,
        doneObserved: end.doneObserved, eofObserved: end.eofObserved, complete: complete });
      this.longSse = 'Long SSE: ' + (complete ? 'complete' : 'incomplete') + ', received=' + received +
        ', done=' + end.doneObserved + ', eof=' + end.eofObserved;
    } catch (error) {
      this.longSse = 'Long SSE: ' + (cancellation.cancelled ? 'cancelled' : 'error') + ', received=' + received +
        (cancellation.cancelled ? '' : ': ' + (error as Error).message);
    } finally { this.longSseRunning = false; }
  }

  async flaky(retry: boolean): Promise<void> {
    let code = -1;
    try { code = (await labGet('/api/flaky?key=' + this.flakyKey + '&fails=1')).code; } catch (e) { code = -1; }
    if (code === 200) { this.failed = ''; if (retry) { this.retryOk = true; } }
    else { this.failed = code < 0 ? 'network error' : code.toString(); }
  }

  async doRest(): Promise<void> {
    try {
      const res = await labGet('/api/items?page=0&size=3');
      if (res.code !== 200) { this.rest = 'REST: error ' + res.code; return; }
      const body = JSON.parse(res.body) as Record<string, Object>;
      const items = body['items'] as Record<string, Object>[];
      this.rest = 'REST: ' + items.map((i: Record<string, Object>) => i['title'] as string).join(', ');
    } catch (e) { this.rest = 'REST: network error'; }
  }

  async doWs(): Promise<void> {
    try { this.ws = 'WebSocket: ' + await labWsEcho('ping'); } catch (e) { this.ws = 'WebSocket: error'; }
  }

  async doSse(): Promise<void> {
    // Streamed: the result text updates per event, as on Android and iOS.
    const ticks: string[] = [];
    this.sse = 'SSE: ';
    try {
      await labSse('/api/sse?count=3&intervalMs=100', (tick: string) => {
        ticks.push(tick);
        this.sse = 'SSE: ' + ticks.join(',');
      });
    } catch (e) { this.sse = 'SSE: error'; }
  }

  async doGrpc(): Promise<void> {
    this.grpcFacts = 'gRPC wire facts: pending';
    try {
      const reply = await labGrpcEcho('hello');
      this.grpc = 'gRPC: ' + reply.message;
      this.grpcFacts = labGrpcFacts(reply);
    } catch (e) {
      this.grpc = 'gRPC: error';
      this.grpcFacts = 'gRPC wire facts: decode/request failed: ' + (e as Error).message;
    }
  }

  async doH2(): Promise<void> {
    try {
      const res = await labGet('/api/proto', true);
      const body = JSON.parse(res.body) as Record<string, string>;
      this.h2 = 'HTTP/2: ' + (body['proto'] ?? '?');
    } catch (e) { this.h2 = 'HTTP/2: error'; }
  }

  async doSlow(): Promise<void> {
    try { this.slow = (await labGet('/api/slow?ms=3000')).code === 200 ? 'Slow: done' : 'Slow: error'; }
    catch (e) { this.slow = 'Slow: error'; }
  }

  async doDrop(): Promise<void> {
    try { this.drop = 'Drop: unexpected ' + (await labGet('/api/drop')).code; }
    catch (e) { this.drop = 'Drop: network error'; }
  }

  build() {
    Scroll() {
      Column({ space: 6 }) {
        Row({ space: 12 }) {
          Text('Server: ' + labServer()).id('lab-net-server')
          if (this.inFlight > 0) { LoadingProgress().width(20).height(20).id('lab-net-loading') }
        }
        Button('REST').id('lab-net-rest').onClick(() => { this.track(() => this.doRest()); })
        if (this.rest.length > 0) { Text(this.rest).id('lab-net-rest-result') }
        Button('gRPC').id('lab-net-grpc').onClick(() => { this.track(() => this.doGrpc()); })
        if (this.grpc.length > 0) { Text(this.grpc).id('lab-net-grpc-result') }
        if (this.grpcFacts.length > 0) { Text(this.grpcFacts).id('lab-net-grpc-facts') }
        Button('WebSocket').id('lab-net-ws').onClick(() => { this.track(() => this.doWs()); })
        if (this.ws.length > 0) { Text(this.ws).id('lab-net-ws-result') }
        Button('SSE').id('lab-net-sse').onClick(() => { this.track(() => this.doSse()); })
        if (this.sse.length > 0) { Text(this.sse).id('lab-net-sse-result') }
        Button('Long SSE').id('lab-net-sse-long').enabled(!this.longSseRunning)
          .onClick(() => { this.track((cancellation: LabRequestCancellation) => this.doLongSse(cancellation), 'sse-long'); })
        if (this.longSse.length > 0) { Text(this.longSse).id('lab-net-sse-long-result') }
        Button('Cancel long SSE').id('lab-net-sse-long-cancel').enabled(this.longSseRunning)
          .onClick(() => { this.requests.get('sse-long')?.cancel(); })
        if (this.longSseFacts.length > 0) { Text(this.longSseFacts).id('lab-net-sse-long-facts') }
        Button('Large body').id('lab-net-body-ascii')
          .onClick(() => { this.track((cancellation: LabRequestCancellation) => this.doBody(LabBodyFixture.ASCII, cancellation), 'body-ascii'); })
        if (this.bodyAscii.length > 0) { Text(this.bodyAscii).id('lab-net-body-ascii-result') }
        if (this.bodyAsciiFacts.length > 0) { Text(this.bodyAsciiFacts).id('lab-net-body-ascii-facts') }
        Button('Binary body').id('lab-net-body-binary')
          .onClick(() => { this.track((cancellation: LabRequestCancellation) => this.doBody(LabBodyFixture.BINARY, cancellation), 'body-binary'); })
        if (this.bodyBinary.length > 0) { Text(this.bodyBinary).id('lab-net-body-binary-result') }
        if (this.bodyBinaryFacts.length > 0) { Text(this.bodyBinaryFacts).id('lab-net-body-binary-facts') }
        Button('HTTP/2').id('lab-net-h2').onClick(() => { this.track(() => this.doH2()); })
        if (this.h2.length > 0) { Text(this.h2).id('lab-net-h2-result') }
        Button('Slow').id('lab-net-slow').onClick(() => { this.track(() => this.doSlow()); })
        if (this.slow.length > 0) { Text(this.slow).id('lab-net-slow-result') }
        Button('Fail then retry').id('lab-net-fail').onClick(() => {
          this.retryOk = false;
          this.track(() => this.flaky(false));
        })
        if (this.failed.length > 0) {
          Row({ space: 12 }) {
            Text('Failed: ' + this.failed).fontColor(Color.Red).id('lab-net-error')
            Button('重试').id('lab-net-retry').onClick(() => { this.track(() => this.flaky(true)); })
          }
        }
        if (this.retryOk) { Text('Retry: ok').id('lab-net-retry-result') }
        Button('Drop').id('lab-net-drop').onClick(() => { this.track(() => this.doDrop()); })
        if (this.drop.length > 0) { Text(this.drop).id('lab-net-drop-result') }
      }.padding(16).alignItems(HorizontalAlign.Start).width('100%')
    }.height('100%')
  }
}
