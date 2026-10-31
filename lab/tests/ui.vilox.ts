import { expect, test } from '@vilox/test';
import { id, open, recovery } from './lab';

// List, animation, overlay, duplicate, gesture, keyboard and delay traps.

test('长列表：虚拟列表无限加载到第 999 行', {
  recovery, timeoutMs: 240000, requires: { last: 'ui', selected: 'ui', footer: 'ui' },
}, async context => {
  await open(context, 'list');
  const list = id(context, 'lab-list');
  const row = id(context, 'lab-row-999');
  await row.scrollIntoViewIfNeeded({ container: list, maxSwipes: 400, timeoutMs: 200000 });
  await expect(row, 'last').toBeVisible();
  await row.click();
  await expect(id(context, 'lab-list-selected'), 'selected').toHaveText('Selected: 999');
  const footer = id(context, 'lab-list-footer');
  await footer.scrollIntoViewIfNeeded({ container: list });
  await expect(footer, 'footer').toHaveText('End of list');
});

test('长列表：横向嵌套滚动不影响纵向位置', {
  recovery, requires: { card: 'ui', rowZero: 'ui' },
}, async context => {
  await open(context, 'list');
  const carousel = id(context, 'lab-carousel');
  const card = id(context, 'lab-card-29');
  await card.scrollIntoViewIfNeeded({ container: carousel, direction: 'left' });
  await expect(card, 'card').toBeVisible();
  await expect(id(context, 'lab-row-0'), 'rowZero').toBeVisible();
});

test('长列表：下拉刷新重置并计数', {
  recovery, requires: { refreshed: 'ui' },
}, async context => {
  await open(context, 'list');
  const box = await id(context, 'lab-list').boundingBox();
  if (!box) throw new Error('LAB_LIST_BOUNDS_UNAVAILABLE');
  const x = box.x + box.width / 2;
  await context.ui.swipe({ from: [x, box.y + 40], to: [x, box.y + box.height * 0.8], durationMs: 600 });
  await expect(id(context, 'lab-list-refresh-count'), 'refreshed').toHaveText('Refreshes: 1');
});

test('动画：入场动画中的按钮旁有永久转圈，点击仍命中', {
  recovery, requires: { tapped: 'ui', confirmed: 'ui' },
}, async context => {
  await open(context, 'anim');
  await id(context, 'lab-anim-enter').click();
  await expect(id(context, 'lab-anim-count'), 'tapped').toHaveText('Taps: 1');
  await id(context, 'lab-anim-push').click();
  await id(context, 'lab-anim-detail-confirm').click();
  await expect(id(context, 'lab-anim-detail-result'), 'confirmed').toHaveText('Confirmed: 1');
});

test('遮挡：半透明遮罩下的按钮不可点，移除后可点', {
  recovery, requires: { refused: 'value', untouched: 'ui', counted: 'ui' },
}, async context => {
  await open(context, 'overlay');
  const masked = id(context, 'lab-overlay-masked');
  // Vilox must refuse the tap (hit test lands on the mask), not tap through it.
  let refused = false;
  try { await masked.click(); } catch { refused = true; }
  await expect(refused, 'refused').toEqual(true);
  await expect(id(context, 'lab-overlay-masked-count'), 'untouched').toHaveText('Masked taps: 0');
  await id(context, 'lab-overlay-unmask').click();
  await masked.click();
  await expect(id(context, 'lab-overlay-masked-count'), 'counted').toHaveText('Masked taps: 1');
});

test('弹层：对话框、底部弹层与自动消失的 Toast', {
  recovery, requires: { dialog: 'ui', sheet: 'ui', toast: 'ui' },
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
  recovery, requires: { ambiguous: 'value', deleted: 'ui', remaining: 'ui' },
}, async context => {
  await open(context, 'dup');
  await expect(await context.ui.getByText('删除').count(), 'ambiguous').toEqual(10);
  await id(context, 'lab-dup-shuffle').click();
  // Scope by the stable row id; the button id itself changes on every shuffle.
  await id(context, 'lab-dup-row-7').locator({ text: '删除' }).click();
  await expect(id(context, 'lab-dup-result'), 'deleted').toHaveText('Deleted: Item 7');
  await expect(id(context, 'lab-dup-count'), 'remaining').toHaveText('Remaining: 9');
});

test('手势：拖拽排序把 A 放到 C 的位置', {
  recovery, requires: { order: 'ui' },
}, async context => {
  await open(context, 'gesture');
  await id(context, 'lab-reorder-A').dragTo(id(context, 'lab-reorder-C'), { durationMs: 1000 });
  await expect(id(context, 'lab-reorder-order'), 'order').toHaveText('Order: B,C,A,D,E');
});

test('手势：捏合放大到 2.0', {
  recovery, requires: { scale: 'ui' },
}, async context => {
  await open(context, 'gesture');
  await id(context, 'lab-gesture-image').pinch(2);
  await expect(id(context, 'lab-gesture-scale'), 'scale').toHaveText('Scale: 2.0');
});

test('手势：长按菜单与双击不被拆成两次单击', {
  recovery, requires: { menu: 'ui', doubles: 'ui', singles: 'ui' },
}, async context => {
  await open(context, 'gesture');
  // Long press = zero-distance gesture held past the platform threshold.
  const box = await id(context, 'lab-gesture-press').boundingBox();
  if (!box) throw new Error('LAB_PRESS_BOUNDS_UNAVAILABLE');
  const point = [box.x + box.width / 2, box.y + box.height / 2];
  await context.ui.drag({ from: point, to: point, durationMs: 1200 });
  await id(context, 'lab-menu-share').click();
  await expect(id(context, 'lab-gesture-menu-result'), 'menu').toHaveText('Menu: 分享');
  // Double tap is not yet a first-class Vilox action; two taps in one observation
  // is the closest the current API offers (see report gaps).
  const double = id(context, 'lab-gesture-double');
  await double.click();
  await double.click();
  await expect(id(context, 'lab-gesture-double-count'), 'doubles').toHaveText('Double taps: 1');
  await expect(id(context, 'lab-gesture-single-count'), 'singles').toHaveText('Single taps: 0');
});

test('键盘：键盘盖住输入框仍可输入，回车发送，收起键盘', {
  recovery, requires: { keyboard: 'value', sent: 'ui', hidden: 'value', focus: 'ui' },
}, async context => {
  await open(context, 'keyboard');
  const input = id(context, 'lab-kb-input');
  await input.click();
  await expect(await context.ui.keyboardVisible(), 'keyboard').toEqual(true);
  await input.fill('你好 Vilox');
  await context.ui.key('Enter');
  await expect(id(context, 'lab-kb-result'), 'sent').toHaveText('Sent: 你好 Vilox');
  await id(context, 'lab-kb-hide').click();
  await expect(await context.ui.keyboardVisible(), 'hidden').toEqual(false);
  await expect(id(context, 'lab-kb-focused'), 'focus').toHaveText('Focused: no');
});

test('随机延迟：每次 0–2 秒随机渲染，靠状态等待而非睡眠', {
  recovery, requires: { first: 'ui', second: 'ui', third: 'ui' },
}, async context => {
  await open(context, 'delay');
  const content = id(context, 'lab-delay-content');
  await expect(content, 'first').toHaveText('Loaded #1');
  await id(context, 'lab-delay-reload').click();
  await expect(content, 'second').toHaveText('Loaded #2');
  await id(context, 'lab-delay-reload').click();
  await expect(content, 'third').toHaveText('Loaded #3');
});
