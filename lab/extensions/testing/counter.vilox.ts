import { expect, test } from '@vilox/test';

test('Lab 原生计数', { requires: { counter: 'ui' } }, async context => {
  await context.app.terminate();
  await context.app.launch({ arguments: { labRenderDelay: 'off', labStartup: 'off' } });
  const entry = context.ui.locator({ id: 'lab-nav-hybrid' });
  await entry.scrollIntoViewIfNeeded();
  await entry.click();
  const counter = context.ui.locator({ id: 'lab-hybrid-counter' });
  await counter.click();
  await expect(context.ui.locator({ text: 'Native taps: 1' }), 'counter').toBeVisible();
});
