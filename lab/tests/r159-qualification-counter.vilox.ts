import { beforeEach, afterEach, expect, test } from '@vilox/test';

beforeEach(async context => {
  await context.app.terminate({ expectedApp: 'dev.vilox.lab' });
  await context.app.launch({ expectedApp: 'dev.vilox.lab', arguments: {
    labStartup: 'off', labRenderDelay: 'off',
  } });
  await context.ui.locator({ id: 'lab-nav-anim' }).scrollIntoViewIfNeeded({ direction: 'up' });
  await context.ui.locator({ id: 'lab-nav-anim' }).click();
});

afterEach(async context => {
  await context.app.terminate({ expectedApp: 'dev.vilox.lab' });
});

test('自包含 UI 资格：冷启动后计数与详情确认', {
  platforms: ['android', 'ios', 'harmony'],
  runtimeKinds: ['physical', 'simulator'],
  retry: 0,
  timeoutMs: 90000,
  requires: { initialCount: 'ui', initialDetail: 'ui', counted: 'ui', confirmed: 'ui' },
}, async context => {
  await expect(context.ui.locator({ id: 'lab-anim-count' }), 'initialCount').toHaveText('Taps: 0');
  await expect(context.ui.locator({ id: 'lab-anim-detail-result' }), 'initialDetail').toHaveText('Confirmed: 0');
  await context.ui.locator({ id: 'lab-anim-enter' }).click();
  await expect(context.ui.locator({ id: 'lab-anim-count' }), 'counted').toHaveText('Taps: 1');
  await context.ui.locator({ id: 'lab-anim-push' }).click();
  await context.ui.locator({ id: 'lab-anim-detail-confirm' }).click();
  await expect(context.ui.locator({ id: 'lab-anim-detail-result' }), 'confirmed').toHaveText('Confirmed: 1');
});
