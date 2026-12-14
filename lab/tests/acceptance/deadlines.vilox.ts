import { expect, OpError, test } from '@vilox/test';
import { id, open } from '../lab';

test('期限：动作继承用例剩余时间，条件满足立即继续', {
  network: { proxyOptional: true },
  timeoutMs: 90000, requires: { ready: 'ui', counted: 'ui' },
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
  network: { proxyOptional: true },
  timeoutMs: 90000, requires: { timeout: 'value', effect: 'value', counted: 'ui' },
}, async context => {
  await open(context, 'anim');
  let caughtError: unknown, code: unknown, effect: unknown;
  try {
    await id(context, 'lab-deadline-never-present').click({ timeoutMs: 800 });
  } catch (error) {
    if (!(error instanceof OpError) || error.code !== 'TIMEOUT') throw error;
    caughtError = error;
    const outcome = error.details as { code?: unknown; act?: { effect?: unknown } };
    code = outcome.code;
    effect = outcome.act?.effect;
  }
  await expect(code, 'timeout').toEqual('TIMEOUT');
  await expect.rejection(caughtError, 'timeoutRejection').toHaveCode('TIMEOUT');
  await expect(effect, 'effect').toEqual('not_applied');
  await id(context, 'lab-anim-enter').click();
  await expect(id(context, 'lab-anim-count'), 'counted').toHaveText('Taps: 1');
});

// A long action wait must outlast the removed thirty-second cap and end without input.
test('期限：长动作等待超过旧的三十秒上限，到期不输入', {
  network: { proxyOptional: true },
  timeoutMs: 60000, requires: { timeout: 'value', effect: 'value', waited: 'value', untouched: 'ui' },
}, async context => {
  await open(context, 'anim');
  const started = Date.now();
  let caughtError: unknown, code: unknown, effect: unknown;
  try {
    await id(context, 'lab-deadline-never-present').click({ timeoutMs: 40000 });
  } catch (error) {
    if (!(error instanceof OpError) || error.code !== 'TIMEOUT') throw error;
    caughtError = error;
    const outcome = error.details as { code?: unknown; act?: { effect?: unknown } };
    code = outcome.code;
    effect = outcome.act?.effect;
  }
  await expect(code, 'timeout').toEqual('TIMEOUT');
  await expect.rejection(caughtError, 'timeoutRejection').toHaveCode('TIMEOUT');
  await expect(effect, 'effect').toEqual('not_applied');
  await expect(Date.now() - started > 30000, 'waited').toEqual(true);
  await expect(id(context, 'lab-anim-count'), 'untouched').toHaveText('Taps: 0');
});

test('期限续跑：前一用例到期后独立用例仍可完成', {
  network: { proxyOptional: true },
  timeoutMs: 90000, requires: { counted: 'ui' },
}, async context => {
  await open(context, 'anim');
  await id(context, 'lab-anim-enter').click({ timeoutMs: 120000 });
  await expect(id(context, 'lab-anim-count'), 'counted').toHaveText('Taps: 1');
});
