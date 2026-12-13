import webview from '@ohos.web.webview';
import preferences from '@ohos.data.preferences';
import common from '@ohos.app.ability.common';
import { labGet, labPost, labServer, NetResult } from './LabNet';
import { openDeepLink } from './LabState';
import { RotationFixture, labRotation } from './RotationFixture';

// Remaining Lab screens for HarmonyOS: anim, dup, gesture, keyboard, hybrid,
// lifecycle, delay, shop (detail/cart/orders). Ids follow spec.yaml.

function range(n: number): number[] {
  const out: number[] = [];
  for (let i = 0; i < n; i++) { out.push(i); }
  return out;
}

// ---- animations ----------------------------------------------------------

@Component
export struct AnimScreen {
  onPush: (route: string) => void = () => {};
  @StorageLink('labRotationPresented') rotationPresented: boolean = false;
  @State offsetX: number = 300;
  @State enterOpacity: number = 0;
  @State taps: number = 0;
  @State detail: boolean = false;
  @State confirmed: number = 0;
  @State spin: number = 0;

  aboutToAppear(): void {
    // Entrance: slide in from 300vp right and fade in over 1200 ms.
    animateTo({ duration: 1200, curve: Curve.EaseOut }, () => { this.offsetX = 0; this.enterOpacity = 1; });
  }

  aboutToDisappear(): void { labRotation.leave(); }

  build() {
    Stack() {
    Scroll() {
      Column({ space: 8 }) {
        Row({ space: 16 }) {
          Button('Tap me').id('lab-anim-enter')
            .translate({ x: this.offsetX })
            .opacity(this.enterOpacity)
            .onClick(() => { this.taps++; })
          // LoadingProgress spins forever: the screen never becomes idle.
          LoadingProgress().width(40).height(40).id('lab-anim-spinner')
        }
        Text('Taps: ' + this.taps).id('lab-anim-count')
        Button('Open detail').id('lab-anim-push').onClick(() => {
          animateTo({ duration: 600 }, () => { this.detail = true; });
        })
        Text('Confirmed: ' + this.confirmed).id('lab-anim-detail-result')
        if (this.detail) {
          Column({ space: 8 }) {
            Text('Detail')
            Button('Confirm').id('lab-anim-detail-confirm').onClick(() => {
              this.confirmed++;
              animateTo({ duration: 600 }, () => { this.detail = false; });
            })
          }
          .padding(16).width('100%').alignItems(HorizontalAlign.Start)
          .backgroundColor('#F1F5F9').borderRadius(12)
          .transition(TransitionEffect.translate({ x: 400 }).animation({ duration: 600 }))
        }
        Button('Rotation fixture').id('lab-rotation-open').onClick(() => { labRotation.open(); })
        Button('Target readiness').id('lab-anim-readiness-open').onClick(() => { this.onPush('readiness'); })
      }.padding(16).alignItems(HorizontalAlign.Start).width('100%')
    }.height('100%')
    if (this.rotationPresented) { RotationFixture() }
    }.width('100%').height('100%')
  }
}

// ---- duplicates ----------------------------------------------------------

function randomHex(): string {
  const v = Math.floor(Math.random() * 0x100000000);
  return ('00000000' + v.toString(16)).slice(-8);
}

function freshIds(): string[] {
  return range(10).map((_: number) => randomHex());
}

@Component
export struct DupScreen {
  @State rows: number[] = range(10);
  @State ids: string[] = freshIds();
  @State result: string = 'Deleted: none';

  build() {
    Scroll() {
      Column({ space: 8 }) {
        Button('Shuffle ids').id('lab-dup-shuffle').onClick(() => { this.ids = freshIds(); })
        Text(this.result).id('lab-dup-result')
        Text('Remaining: ' + this.rows.length).id('lab-dup-count')
        // Key includes the generated id so a shuffle rebuilds the button ids.
        ForEach(this.rows, (n: number) => {
          Row() {
            Text('Item ' + n).layoutWeight(1)
            Button('删除').id('lab-dup-delete-' + this.ids[n]).onClick(() => {
              this.rows = this.rows.filter((r: number) => r !== n);
              this.result = 'Deleted: Item ' + n;
            })
          }.width('100%').id('lab-dup-row-' + n)
        }, (n: number) => n.toString() + '-' + this.ids[n])
      }.padding(16).alignItems(HorizontalAlign.Start).width('100%')
    }.height('100%')
  }
}

// ---- gestures ------------------------------------------------------------

const ROW_HEIGHT = 56;

@Component
export struct GestureScreen {
  @State order: string[] = ['A', 'B', 'C', 'D', 'E'];
  @State dragging: string = '';
  @State dragOffset: number = 0;
  @State gestureScale: number = 1;
  private baseScale: number = 1;
  @State menuResult: string = 'none';
  @State doubles: number = 0;
  @State singles: number = 0;

  @Builder pressMenu() {
    Menu() {
      MenuItem({ content: '复制' }).id('lab-menu-copy').onClick(() => { this.menuResult = '复制'; })
      MenuItem({ content: '分享' }).id('lab-menu-share').onClick(() => { this.menuResult = '分享'; })
    }
  }

  build() {
    Scroll() {
      Column({ space: 8 }) {
        Text('Order: ' + this.order.join(',')).id('lab-reorder-order')
        Row({ space: 16 }) {
          Column() {
            ForEach(this.order, (letter: string) => {
              Text(letter)
                .width('100%').height(ROW_HEIGHT).padding({ left: 16 })
                .backgroundColor(this.dragging === letter ? '#C7D2FE' : '#F1F5F9')
                .translate({ y: this.dragging === letter ? this.dragOffset : 0 })
                .zIndex(this.dragging === letter ? 1 : 0)
                .id('lab-reorder-' + letter)
                .gesture(
                  PanGesture({ direction: PanDirection.Vertical, distance: 4 })
                    .onActionStart(() => { this.dragging = letter; this.dragOffset = 0; })
                    .onActionUpdate((e: GestureEvent) => { this.dragOffset = e.offsetY; })
                    .onActionEnd(() => {
                      const from = this.order.indexOf(letter);
                      const to = Math.min(Math.max(from + Math.round(this.dragOffset / ROW_HEIGHT), 0), this.order.length - 1);
                      if (from !== to) {
                        const next = this.order.slice();
                        next.splice(from, 1);
                        next.splice(to, 0, letter);
                        this.order = next;
                      }
                      this.dragging = '';
                      this.dragOffset = 0;
                    })
                    .onActionCancel(() => { this.dragging = ''; this.dragOffset = 0; })
                )
            }, (letter: string) => letter)
          }
          .layoutWeight(2).alignItems(HorizontalAlign.Start)
          Column({ space: 8 }) {
            Text('Scale: ' + this.gestureScale.toFixed(1)).id('lab-gesture-scale')
            Stack() {
              Column().width(80).height(80).backgroundColor('#F97316').scale({ x: this.gestureScale, y: this.gestureScale })
            }
            .width('100%').height(200).clip(true).backgroundColor('#FFF7ED').id('lab-gesture-image')
            .gesture(
              PinchGesture()
                .onActionStart(() => { this.baseScale = this.gestureScale; })
                .onActionUpdate((e: GestureEvent) => {
                  this.gestureScale = Math.min(Math.max(this.baseScale * e.scale, 0.5), 4);
                })
            )
          }
          .layoutWeight(3).alignItems(HorizontalAlign.Start)
        }
        .width('100%').alignItems(VerticalAlign.Top)
        Text('Long press me').padding(16).backgroundColor('#DBEAFE').borderRadius(8)
          .id('lab-gesture-press')
          .bindContextMenu(this.pressMenu, ResponseType.LongPress)
        Text('Menu: ' + this.menuResult).id('lab-gesture-menu-result')
        Text('Double tap me').padding(16).backgroundColor('#E2E8F0').borderRadius(8)
          .id('lab-gesture-double')
          .gesture(
            GestureGroup(GestureMode.Exclusive,
              TapGesture({ count: 2 }).onAction(() => { this.doubles++; }),
              TapGesture({ count: 1 }).onAction(() => { this.singles++; }))
          )
        Text('Double taps: ' + this.doubles).id('lab-gesture-double-count')
        Text('Single taps: ' + this.singles).id('lab-gesture-single-count')
      }.padding(16).alignItems(HorizontalAlign.Start).width('100%')
    }.height('100%')
    // Dragging rows must not scroll the page.
    .enableScrollInteraction(this.dragging.length === 0)
  }
}

// ---- keyboard ------------------------------------------------------------

@Component
export struct KeyboardScreen {
  @State text: string = '';
  @State sent: string = 'none';
  @State focused: boolean = false;

  build() {
    Stack({ alignContent: Alignment.Bottom }) {
      Column({ space: 8 }) {
        Button('Hide keyboard').id('lab-kb-hide').onClick(() => {
          this.getUIContext().getFocusController().clearFocus();
        })
        Text('Focused: ' + (this.focused ? 'yes' : 'no')).id('lab-kb-focused')
        Text(this.sent === 'none' ? 'Sent: none' : 'Sent: ' + this.sent).id('lab-kb-result')
      }.padding(16).alignItems(HorizontalAlign.Start).width('100%').height('100%')
      TextInput({ placeholder: 'Message', text: this.text })
        .id('lab-kb-input')
        .margin(16)
        .enterKeyType(EnterKeyType.Send)
        .onChange((v: string) => { this.text = v; })
        .onFocus(() => { this.focused = true; })
        .onBlur(() => { this.focused = false; })
        .onSubmit(() => { this.sent = this.text; this.text = ''; })
    }
    .width('100%').height('100%')
    // Keyboard trap: the layout does not avoid the keyboard, so it covers the input.
    .expandSafeArea([SafeAreaType.KEYBOARD], [SafeAreaEdge.BOTTOM])
  }
}

// ---- hybrid --------------------------------------------------------------

@Component
export struct HybridScreen {
  @State open: boolean = false;
  @State note: string = '';
  @State taps: number = 0;
  @State selected: boolean = false;
  @StorageProp('labHybridFrom') fromWeb: string = '';
  private controller: webview.WebviewController = new webview.WebviewController();

  aboutToAppear(): void {
    webview.WebviewController.setWebDebuggingAccess(true, 9222);
  }

  build() {
    Column({ space: 8 }) {
      if (!this.open) {
        TextInput({ placeholder: 'Native note', text: this.note }).id('lab-hybrid-note')
          .onChange((value: string) => { this.note = value; })
          .onSubmit(() => { this.getUIContext().getFocusController().clearFocus(); })
        Row({ space: 8 }) {
          Button('Native taps: ' + this.taps).id('lab-hybrid-counter').onClick(() => { this.taps++; })
          Toggle({ type: ToggleType.Switch, isOn: this.selected }).id('lab-hybrid-toggle')
            .onChange((value: boolean) => { this.selected = value; })
        }
      }
      if (this.open) {
        Button('Close web page').id('lab-hybrid-close-web').onClick(() => { this.open = false; })
      } else {
        Button('Open web page').id('lab-hybrid-open-web').onClick(() => {
          this.getUIContext().getFocusController().clearFocus(); this.open = true;
        })
      }
      Text('From web: ' + (this.fromWeb.length > 0 ? this.fromWeb : 'none')).id('lab-hybrid-native-result')
      if (this.open) {
        Web({
          src: 'resource://rawfile/hybrid.html?from=native&server=' + encodeURIComponent(labServer()),
          controller: this.controller
        })
          .id('lab-webview')
          .javaScriptAccess(true)
          .domStorageAccess(true)
          .fileAccess(true)
          .width('100%').layoutWeight(1)
          .onLoadIntercept((event) => {
            const url = event.data.getRequestUrl();
            if (!url.startsWith('viloxlab://')) { return false; }
            this.open = false;
            if (url.startsWith('viloxlab://screen/hybrid?')) {
              const from = /[?&]from=([^&]*)/.exec(url);
              AppStorage.setOrCreate<string>('labHybridFrom', from === null ? '' : decodeURIComponent(from[1]));
            } else { openDeepLink(url); }
            return true;
          })
      }
    }.padding(16).alignItems(HorizontalAlign.Start).width('100%').height('100%')
  }
}

// ---- lifecycle -----------------------------------------------------------

@Component
export struct LifecycleScreen {
  @StorageProp('labColdStarts') coldStarts: number = 0;
  @StorageProp('labResumes') resumes: number = 0;
  @StorageProp('labDeepLink') deepLink: string = '';
  @StorageProp('labProcessId') processId: string = '';
  @StorageProp('labCrashSource') crashSource: string = 'none';

  build() {
    Column({ space: 8 }) {
      Text('Cold starts: ' + this.coldStarts).id('lab-life-cold')
      Text('Resumes: ' + this.resumes).id('lab-life-resumes')
      Text('Deep link: ' + (this.deepLink.length > 0 ? this.deepLink : 'none')).id('lab-life-deeplink')
      Text('Process: ' + this.processId).id('lab-life-process')
      Text('Crash source: ' + this.crashSource).id('lab-life-crash-source')
      Button('崩溃').id('lab-life-crash').backgroundColor(Color.Red).onClick(() => {
        const context = getContext(this) as common.UIAbilityContext;
        const prefs = preferences.getPreferencesSync(context, { name: 'lab' });
        prefs.putSync('crashSource', this.processId);
        prefs.flushSync();
        throw new Error('Vilox Lab crash button');
      })
    }.padding(16).alignItems(HorizontalAlign.Start).width('100%').height('100%')
  }
}

// ---- random delay --------------------------------------------------------

@Component
export struct DelayScreen {
  @State reloads: number = 1;
  @State loaded: boolean = false;
  private timer: number = -1;

  aboutToAppear(): void { this.load(); }

  aboutToDisappear(): void { if (this.timer >= 0) { clearTimeout(this.timer); } }

  load(): void {
    this.loaded = false;
    if (this.timer >= 0) { clearTimeout(this.timer); }
    this.timer = setTimeout(() => { this.loaded = true; this.timer = -1; }, Math.floor(Math.random() * 2001));
  }

  build() {
    Column({ space: 8 }) {
      Button('Reload').id('lab-delay-reload').onClick(() => { this.reloads++; this.load(); })
      if (this.loaded) {
        Text('Loaded #' + this.reloads).id('lab-delay-content')
      } else {
        LoadingProgress().width(40).height(40).id('lab-delay-pending')
      }
    }.padding(16).alignItems(HorizontalAlign.Start).width('100%').height('100%')
  }
}

// ---- shop ----------------------------------------------------------------

export interface Product {
  id: string;
  name: string;
  priceCents: number;
}

interface CartLine {
  productId: string;
  qty: number;
}

interface OrderRow {
  id: string;
  totalCents: number;
}

export function price(cents: number): string {
  const fen = cents % 100;
  return '¥' + Math.floor(cents / 100) + '.' + (fen < 10 ? '0' + fen : fen.toString());
}

// Module-level store: screens are re-created on every navigation and read it
// on creation; the cart badge follows labCartCount in AppStorage.
class ShopStore {
  products: Product[] = [];
  cart: CartLine[] = [];
  lastOrder: string = '';

  product(id: string): Product | undefined { return this.products.find((p: Product) => p.id === id); }

  count(): number { return this.cart.reduce((s: number, l: CartLine) => s + l.qty, 0); }

  totalCents(): number {
    return this.cart.reduce((s: number, l: CartLine) => {
      const p = this.product(l.productId);
      return s + (p === undefined ? 0 : p.priceCents) * l.qty;
    }, 0);
  }

  add(id: string): void {
    const line = this.cart.find((l: CartLine) => l.productId === id);
    if (line === undefined) { this.cart.push({ productId: id, qty: 1 }); } else { line.qty++; }
    AppStorage.setOrCreate<number>('labCartCount', this.count());
  }

  clear(): void {
    this.cart = [];
    AppStorage.setOrCreate<number>('labCartCount', 0);
  }
}

export const shop: ShopStore = new ShopStore();

@Component
struct CartBar {
  onPush: (route: string) => void = (_: string) => {};
  @StorageProp('labCartCount') cartCount: number = 0;

  build() {
    Row({ space: 8 }) {
      Text('Cart: ' + this.cartCount).id('lab-cart-badge').layoutWeight(1)
      Button('购物车').id('lab-cart-open').onClick(() => { this.onPush('cart'); })
      Button('我的订单').id('lab-orders-open').onClick(() => { this.onPush('orders'); })
    }.width('100%').padding({ left: 16, right: 16, top: 4, bottom: 4 })
  }
}

@Component
export struct ShopScreen {
  onPush: (route: string) => void = (_: string) => {};
  @State products: Product[] = [];
  @State error: string = '';
  @State ready: boolean = false;
  private entry: number = 0;

  async aboutToAppear(): Promise<void> {
    const entry = ++this.entry;
    this.ready = false;
    this.error = '';
    try {
      const res: NetResult = await labGet('/api/products');
      if (entry !== this.entry) { return; }
      if (res.code !== 200) { this.error = 'Failed: ' + res.code; return; }
      const body = JSON.parse(res.body) as Record<string, Product[]>;
      shop.products = body['products'] ?? [];
      this.products = shop.products;
      this.ready = true;
    } catch (e) {
      if (entry !== this.entry) { return; }
      this.error = 'Failed: network error';
    }
  }

  aboutToDisappear(): void { this.entry++; this.ready = false; }

  build() {
    Column() {
      CartBar({ onPush: this.onPush })
      if (this.ready) { Text('Products ready').id('lab-shop-ready') }
      if (this.error.length > 0) { Text(this.error).fontColor(Color.Red).padding(16) }
      List() {
        ForEach(this.products, (p: Product) => {
          ListItem() {
            Button(p.name + ' · ' + price(p.priceCents), { type: ButtonType.Normal })
              .width('100%').backgroundColor(Color.Transparent).fontColor(Color.Black)
              .id('lab-product-' + p.id)
              .onClick(() => { this.onPush('detail/' + p.id); })
          }
        }, (p: Product) => p.id)
      }.id('lab-shop-list').layoutWeight(1)
    }.width('100%').height('100%')
  }
}

@Component
export struct DetailScreen {
  productId: string = '';
  onPush: (route: string) => void = (_: string) => {};

  build() {
    Column({ space: 8 }) {
      CartBar({ onPush: this.onPush })
      if (shop.product(this.productId) !== undefined) {
        Column({ space: 8 }) {
          Text(shop.product(this.productId)!.name).fontSize(22).id('lab-detail-title')
          Text(price(shop.product(this.productId)!.priceCents)).id('lab-detail-price')
          Button('加入购物车').id('lab-detail-add').onClick(() => { shop.add(this.productId); })
        }.padding(16).alignItems(HorizontalAlign.Start).width('100%')
      } else {
        Text('No such product').padding(16)
      }
    }.width('100%').height('100%')
  }
}

@Component
export struct CartScreen {
  @State lines: CartLine[] = shop.cart.slice();
  @State total: number = shop.totalCents();
  @State lastOrder: string = shop.lastOrder;
  @State error: string = '';

  async checkout(): Promise<void> {
    this.error = '';
    const items: Record<string, Object>[] = this.lines.map((l: CartLine) => {
      const item: Record<string, Object> = { 'productId': l.productId, 'qty': l.qty };
      return item;
    });
    const payload: Record<string, Object> = { 'items': items };
    try {
      const res: NetResult = await labPost('/api/orders', JSON.stringify(payload));
      if (res.code !== 201) { this.error = 'Failed: ' + res.code; return; }
      const order = JSON.parse(res.body) as Record<string, Object>;
      shop.lastOrder = order['id'] as string;
      shop.clear();
      this.lastOrder = shop.lastOrder;
      this.lines = [];
      this.total = 0;
    } catch (e) {
      this.error = 'Failed: network error';
    }
  }

  build() {
    Scroll() {
      Column({ space: 8 }) {
        ForEach(this.lines, (l: CartLine) => {
          Text((shop.product(l.productId)?.name ?? l.productId) + ' × ' + l.qty).id('lab-cart-item-' + l.productId)
        }, (l: CartLine) => l.productId + '-' + l.qty)
        Text('Total: ' + price(this.total)).id('lab-cart-total')
        Button('下单').id('lab-cart-checkout').enabled(this.lines.length > 0).onClick(() => { this.checkout(); })
        if (this.lastOrder.length > 0) { Text('Order ' + this.lastOrder + ' placed').id('lab-order-success') }
        if (this.error.length > 0) { Text(this.error).fontColor(Color.Red) }
      }.padding(16).alignItems(HorizontalAlign.Start).width('100%')
    }.height('100%')
  }
}

@Component
export struct OrdersScreen {
  @State orders: OrderRow[] = [];
  @State error: string = '';

  async aboutToAppear(): Promise<void> {
    try {
      const res: NetResult = await labGet('/api/orders');
      if (res.code !== 200) { this.error = 'Failed: ' + res.code; return; }
      const body = JSON.parse(res.body) as Record<string, OrderRow[]>;
      this.orders = body['orders'] ?? [];
    } catch (e) {
      this.error = 'Failed: network error';
    }
  }

  build() {
    Scroll() {
      Column({ space: 8 }) {
        if (this.error.length > 0) { Text(this.error).fontColor(Color.Red) }
        ForEach(this.orders, (o: OrderRow) => {
          Text(o.id + ' · ' + price(o.totalCents)).id('lab-order-' + o.id)
        }, (o: OrderRow) => o.id)
      }.padding(16).alignItems(HorizontalAlign.Start).width('100%')
    }.height('100%')
  }
}
