import { expect, test } from '@vilox/test';
import { id, open } from './lab';

// List, animation, overlay, duplicate, gesture, keyboard and delay traps.

test('长列表：虚拟列表无限加载到第 999 行', {
  network: { proxyOptional: true },
  timeoutMs: 340000, requires: { last: 'ui', selected: 'ui', footer: 'ui' },
}, async context => {
  await open(context, 'list');
  const list = id(context, 'lab-list');
  const row = id(context, 'lab-row-999');
  await row.scrollIntoViewIfNeeded({ container: list, maxSwipes: 400, timeoutMs: 300000 });
  await expect(row, 'last').toBeVisible();
  await row.click();
  await expect(id(context, 'lab-list-selected'), 'selected').toHaveText('Selected: 999');
  const footer = id(context, 'lab-list-footer');
  await footer.scrollIntoViewIfNeeded({ container: list });
  await expect(footer, 'footer').toHaveText('End of list');
});

test('长列表：横向嵌套滚动不影响纵向位置', {
  network: { proxyOptional: true },
  requires: { card: 'ui', rowZero: 'ui' },
}, async context => {
  await open(context, 'list');
  const carousel = id(context, 'lab-carousel');
  const card = id(context, 'lab-card-29');
  await card.scrollIntoViewIfNeeded({ container: carousel, direction: 'left' });
  await expect(card, 'card').toBeVisible();
  await expect(id(context, 'lab-row-0'), 'rowZero').toBeVisible();
});

test('长列表：下拉刷新重置并计数', {
  network: { proxyOptional: true },
  requires: { refreshed: 'ui' },
}, async context => {
  await open(context, 'list');
  const box = await id(context, 'lab-list').boundingBox();
  if (!box) throw new Error('LAB_LIST_BOUNDS_UNAVAILABLE');
  const x = box.x + box.width / 2;
  await context.ui.swipe({ from: [x, box.y + 40], to: [x, box.y + box.height * 0.8], durationMs: 600 });
  await expect(id(context, 'lab-list-refresh-count'), 'refreshed').toHaveText('Refreshes: 1');
});

test('滚动：并排纵向容器使用相同文本，定向与反向滚动互不干扰', {
  network: { proxyOptional: true },
  timeoutMs: 180000,
  requires: { leftEnd: 'ui', rightStart: 'ui', rightEnd: 'ui', leftStillEnd: 'ui', leftStart: 'ui', rightStillEnd: 'ui' },
}, async context => {
  await open(context, 'list');
  await id(context, 'lab-list-panes-open').scrollIntoViewIfNeeded({ container: id(context, 'lab-list') });
  await id(context, 'lab-list-panes-open').click();
  const left = id(context, 'lab-pane-left'), right = id(context, 'lab-pane-right');
  const leftEnd = left.locator({ text: 'Repeated row 20' });
  await leftEnd.scrollIntoViewIfNeeded({ container: left });
  await expect(leftEnd, 'leftEnd').toBeVisible();
  await expect(right.locator({ text: 'Repeated row 0' }), 'rightStart').toBeVisible();
  const rightEnd = right.locator({ text: 'Repeated row 20' });
  await rightEnd.scrollIntoViewIfNeeded({ container: right });
  await expect(rightEnd, 'rightEnd').toBeVisible();
  await expect(leftEnd, 'leftStillEnd').toBeVisible();
  const leftStart = left.locator({ text: 'Repeated row 0' });
  await leftStart.scrollIntoViewIfNeeded({ container: left, direction: 'down' });
  await expect(leftStart, 'leftStart').toBeVisible();
  await expect(rightEnd, 'rightStillEnd').toBeVisible();
});

test('动画：入场动画中的按钮旁有永久转圈，点击仍命中', {
  network: { proxyOptional: true },
  requires: { tapped: 'ui', confirmed: 'ui' },
}, async context => {
  await open(context, 'anim');
  await id(context, 'lab-anim-enter').click();
  await expect(id(context, 'lab-anim-count'), 'tapped').toHaveText('Taps: 1');
  await id(context, 'lab-anim-push').click();
  await id(context, 'lab-anim-detail-confirm').click();
  await expect(id(context, 'lab-anim-detail-result'), 'confirmed').toHaveText('Confirmed: 1');
});

test('遮挡：等待临时遮罩消失后重新定位并点击', {
  network: { proxyOptional: true },
  requires: { counted: 'ui' },
}, async context => {
  await open(context, 'overlay');
  await id(context, 'lab-overlay-temporary-target').scrollIntoViewIfNeeded({ container: id(context, 'lab-overlay-scroll') });
  await id(context, 'lab-overlay-temporary-show').click();
  await id(context, 'lab-overlay-temporary-mask').waitFor();
  await id(context, 'lab-overlay-temporary-mask').waitFor({ state: 'hidden' });
  await id(context, 'lab-overlay-temporary-target').click();
  await expect(id(context, 'lab-overlay-temporary-count'), 'counted').toHaveText('Temporary taps: 1');
});

test('弹层：对话框、底部弹层与自动消失的 Toast', {
  network: { proxyOptional: true },
  requires: { dialog: 'ui', sheet: 'ui', toast: 'ui' },
}, async context => {
  await open(context, 'overlay');
  await id(context, 'lab-overlay-open-dialog').click();
  await id(context, 'lab-dialog-confirm').click();
  await expect(id(context, 'lab-overlay-dialog-result'), 'dialog').toHaveText('Dialog: confirmed');
  await id(context, 'lab-overlay-open-sheet').click();
  await id(context, 'lab-sheet-option-2').click();
  await expect(id(context, 'lab-overlay-sheet-result'), 'sheet').toHaveText('Sheet: Option 2');
  await id(context, 'lab-overlay-show-toast').click();
  await expect(id(context, 'lab-toast'), 'toast').toHaveText('已保存');
});

test('重名：10 个“删除”按作用域定位，动态 id 不可依赖', {
  network: { proxyOptional: true },
  requires: { ambiguous: 'value', deleted: 'ui', remaining: 'ui' },
}, async context => {
  await open(context, 'dup');
  // count() reads one frame; wait for the rows after the screen's render delay.
  await id(context, 'lab-dup-row-7').waitFor();
  await expect(await context.ui.getByText('删除').count(), 'ambiguous').toEqual(10);
  await id(context, 'lab-dup-shuffle').click();
  // Scope by the stable row id; the button id itself changes on every shuffle.
  await id(context, 'lab-dup-row-7').locator({ text: '删除' }).click();
  await expect(id(context, 'lab-dup-result'), 'deleted').toHaveText('Deleted: Item 7');
  await expect(id(context, 'lab-dup-count'), 'remaining').toHaveText('Remaining: 9');
});

test('手势：拖拽排序把 A 放到 C 的位置', {
  network: { proxyOptional: true },
  requires: { order: 'ui' },
}, async context => {
  await open(context, 'gesture');
  await id(context, 'lab-reorder-A').dragTo(id(context, 'lab-reorder-C'), { durationMs: 1000 });
  await expect(id(context, 'lab-reorder-order'), 'order').toHaveText('Order: B,C,A,D,E');
});

test('手势：捏合放大到 2.0', {
  network: { proxyOptional: true },
  requires: { scale: 'ui' },
}, async context => {
  await open(context, 'gesture');
  await id(context, 'lab-gesture-image').pinch(2);
  await expect(id(context, 'lab-gesture-scale'), 'scale').toHaveText('Scale: 2.0');
});

test('手势：长按菜单与双击不被拆成两次单击', {
  network: { proxyOptional: true },
  requires: { menu: 'ui', doubles: 'ui', singles: 'ui' },
}, async context => {
  await open(context, 'gesture');
  await id(context, 'lab-gesture-press').longPress({ durationMs: 1500 });
  await id(context, 'lab-menu-share').click();
  await expect(id(context, 'lab-gesture-menu-result'), 'menu').toHaveText('Menu: 分享');
  await id(context, 'lab-gesture-double').doubleTap();
  const doubles = id(context, 'lab-gesture-double-count');
  await doubles.scrollIntoViewIfNeeded();
  await expect(doubles, 'doubles').toHaveText('Double taps: 1');
  const singles = id(context, 'lab-gesture-single-count');
  await singles.scrollIntoViewIfNeeded();
  await expect(singles, 'singles').toHaveText('Single taps: 0');
});

test('键盘：键盘盖住输入框仍可输入，回车发送，收起键盘', {
  network: { proxyOptional: true },
  requires: { keyboard: 'ui', sent: 'ui', hidden: 'ui', focus: 'ui' },
}, async context => {
  await open(context, 'keyboard');
  const input = id(context, 'lab-kb-input');
  await input.click();
  // Harmony may cold-start its system IME after the first focus request; the
  // observed service startup and first keyboard render can exceed 10 seconds.
  await expect.uiState('keyboard', { property: 'keyboardVisible' }).toEqual(true, { timeoutMs: 30000 });
  await input.fill('你好 Vilox');
  await context.ui.key('Enter');
  // Enter submission can trail the native key receipt while the Harmony IME and
  // UI renderer are busy. Keep the exact result assertion and use a bounded
  // render window instead of treating a transient frame as a business failure.
  await expect(id(context, 'lab-kb-result'), 'sent').toHaveText('Sent: 你好 Vilox', { timeoutMs: 30000 });
  await id(context, 'lab-kb-hide').click();
  await expect.uiState('hidden', { property: 'keyboardVisible' }).toEqual(false);
  await expect(id(context, 'lab-kb-focused'), 'focus').toHaveText('Focused: no');
});

test('随机延迟：每次 0–2 秒随机渲染，靠状态等待而非睡眠', {
  network: { proxyOptional: true },
  requires: { first: 'ui', second: 'ui', third: 'ui' },
}, async context => {
  await open(context, 'delay');
  const content = id(context, 'lab-delay-content');
  await expect(content, 'first').toHaveText('Loaded #1');
  await id(context, 'lab-delay-reload').click();
  await expect(content, 'second').toHaveText('Loaded #2');
  await id(context, 'lab-delay-reload').click();
  await expect(content, 'third').toHaveText('Loaded #3');
});
