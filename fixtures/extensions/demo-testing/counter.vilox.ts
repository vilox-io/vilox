import { expect, test } from '@vilox/test';

test('Demo 计数器', { requires: { counter: 'ui' } }, async context => {
  await context.app.terminate();
  await context.app.launch();
  const counter = context.ui.locator({ id: 'vilox-counter' });
  await counter.click();
  await expect(counter, 'counter').toHaveText('Tap count: 1');
});
