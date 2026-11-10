import { expect, test, type TestContext } from '@vilox/test';

// UI-only acceptance: no backend, capture session or host proxy is needed.
const id = (context: TestContext, value: string) => context.ui.locator({ id: value });
async function openOverlay(context: TestContext) {
  await context.app.terminate();
  await context.app.launch({ arguments: { labStartup: 'off', labRenderDelay: 'random' } });
  const entry = id(context, 'lab-nav-overlay');
  await entry.scrollIntoViewIfNeeded({ direction: 'up' });
  await entry.click();
}

// This must remain a real failed attempt. The parent acceptance checks the exact
// timeout, untouched UI, absence of target input and the next independent case.
test('持续阻挡：等待超时保留失败且不点击目标', {
  retry: 0,
  requires: { blocker: 'ui', unblocked: 'value', untouched: 'ui', retained: 'ui' },
}, async context => {
  await openOverlay(context);
  await expect(id(context, 'lab-overlay-mask'), 'blocker').toBeVisible();
  let cleared = true;
  try {
    await context.ui.handleInterruption({
      id: 'persistent-blocker', source: { kind: 'app', app: 'dev.vilox.lab' },
      blocking: true, blocker: { id: 'lab-overlay-mask' },
      policy: { kind: 'wait-until-hidden' }, timeoutMs: 2000,
    });
  } catch (error) {
    // Only a confirmed visibility-condition timeout is an observed blocker
    // failure. Transport/read errors retain their original undetermined result.
    if (!(error instanceof Error) || !('code' in error) || error.code !== 'OBSERVATION_WAIT_TIMEOUT') throw error;
    cleared = false;
    await context.testInfo.attach('persistent-blocker-timeout', {
      contentType: 'application/json', body: JSON.stringify({ code: error.code, message: error.message }),
    });
  }
  await expect(cleared, 'unblocked').toEqual(true);
  await expect(id(context, 'lab-overlay-masked-count'), 'untouched').toHaveText('Masked taps: 0');
  await expect(id(context, 'lab-overlay-mask'), 'retained').toBeVisible();
  if (cleared) await id(context, 'lab-overlay-masked').click();
});

test('独立续跑：重新进入后移除遮挡并核对点击业务结果', {
  retry: 0,
  requires: { untouched: 'ui', removed: 'value', counted: 'ui' },
}, async context => {
  await openOverlay(context);
  await expect(id(context, 'lab-overlay-masked-count'), 'untouched').toHaveText('Masked taps: 0');
  await context.ui.handleInterruption({
    id: 'remove-known-blocker', source: { kind: 'app', app: 'dev.vilox.lab' },
    blocking: true, blocker: { id: 'lab-overlay-mask' },
    policy: { kind: 'tap-once', target: { id: 'lab-overlay-unmask' } },
  });
  await expect(await id(context, 'lab-overlay-mask').count(), 'removed').toEqual(0);
  await id(context, 'lab-overlay-masked').click();
  await expect(id(context, 'lab-overlay-masked-count'), 'counted').toHaveText('Masked taps: 1');
});
