import { expect, OpError, test } from '@vilox/test';
import { id, open } from '../lab';

test('期限：动作继承用例剩余时间，条件满足立即继续', {
  timeoutMs: 90000, retry: 0, requires: { ready: 'ui', counted: 'ui' },
}, async context => {
  await open(context, 'anim');
  await expect(id(context, 'lab-anim-enter'), 'ready').toBeVisible({ timeoutMs: 90000 });
  await context.testInfo.attach('deadline-before-action', {
    contentType: 'application/json', body: JSON.stringify({ remainingMs: context.timeouts.remainingMs() }),
  });
  await id(context, 'lab-anim-enter').click();
  await expect(id(context, 'lab-anim-count'), 'counted').toHaveText('Taps: 1');
});

test('期限：显式短动作超时不续期、不输入，后续正常动作可执行', {
  timeoutMs: 90000, retry: 0, requires: { timeout: 'value', effect: 'value', counted: 'ui' },
}, async context => {
  await open(context, 'anim');
  let code: unknown, effect: unknown;
  try {
    await id(context, 'lab-deadline-never-present').click({ timeoutMs: 800 });
  } catch (error) {
    if (!(error instanceof OpError) || error.code !== 'TIMEOUT') throw error;
    const outcome = error.details as { code?: unknown; act?: { effect?: unknown } };
    code = outcome.code;
    effect = outcome.act?.effect;
  }
  await expect(code, 'timeout').toEqual('TIMEOUT');
  await expect(effect, 'effect').toEqual('not_applied');
  await id(context, 'lab-anim-enter').click();
  await expect(id(context, 'lab-anim-count'), 'counted').toHaveText('Taps: 1');
});

// This is an intentional raw timeout. Parent acceptance must inspect the sealed
// failure, original native settlement and independent continuation, not count it
// as a passed business case or replay its input.
test('期限反例：默认动作持续等待到用例截止，不被旧的三十秒提前截断', {
  timeoutMs: 45000, retry: 0, requires: { mustRemainUnreached: 'value' },
}, async context => {
  await open(context, 'anim');
  await context.testInfo.attach('deadline-before-expiry', {
    contentType: 'application/json', body: JSON.stringify({ remainingMs: context.timeouts.remainingMs() }),
  });
  await id(context, 'lab-deadline-never-present').click();
  await expect(true, 'mustRemainUnreached').toEqual(false);
});

test('期限续跑：前一用例到期后独立用例仍可完成', {
  timeoutMs: 90000, retry: 0, requires: { counted: 'ui' },
}, async context => {
  await open(context, 'anim');
  await id(context, 'lab-anim-enter').click({ timeoutMs: 120000 });
  await expect(id(context, 'lab-anim-count'), 'counted').toHaveText('Taps: 1');
});
