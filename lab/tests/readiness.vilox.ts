import { expect, test, type TestContext } from '@vilox/test';
import { id, open } from './lab';

async function start(context: TestContext, mode: string) {
  await open(context, 'anim', { renderDelay: 'off' });
  await id(context, 'lab-anim-readiness-open').scrollIntoViewIfNeeded();
  await id(context, 'lab-anim-readiness-open').click();
  await id(context, 'lab-ready-mode-' + mode).click();
  await id(context, 'lab-ready-arm').click();
}

test('动作就绪：无关动画持续运行时仍可完成普通点击', {
  network: { proxyOptional: true },
  requires: { hit: 'ui', early: 'ui', blocker: 'ui', phase: 'ui' },
}, async context => {
  await start(context, 'unrelated');
  const began = Date.now();
  await id(context, 'lab-ready-target').click();
  await context.testInfo.attach('target-action-time', { contentType: 'application/json', body: JSON.stringify({ elapsedMs: Date.now() - began }) });
  await expect(id(context, 'lab-ready-hits'), 'hit').toHaveText('Target hits: 1');
  await expect(id(context, 'lab-ready-early'), 'early').toHaveText('Early hits: 0');
  await expect(id(context, 'lab-ready-blocker-hits'), 'blocker').toHaveText('Blocker hits: 0');
  await expect(id(context, 'lab-ready-phase'), 'phase').toHaveText('Phase: running');
});

test('动作就绪：移动目标结束后点击，实际处理器未提前触发', {
  network: { proxyOptional: true },
  requires: { hit: 'ui', early: 'ui', blocker: 'ui', phase: 'ui' },
}, async context => {
  await start(context, 'moving');
  await id(context, 'lab-ready-target').click();
  await expect(id(context, 'lab-ready-hits'), 'hit').toHaveText('Target hits: 1');
  await expect(id(context, 'lab-ready-early'), 'early').toHaveText('Early hits: 0');
  await expect(id(context, 'lab-ready-blocker-hits'), 'blocker').toHaveText('Blocker hits: 0');
  await expect(id(context, 'lab-ready-phase'), 'phase').toHaveText('Phase: ready');
});

test('动作就绪：延迟启用遵循原生 enabled 状态，不提前触发处理器', {
  network: { proxyOptional: true },
  requires: { hit: 'ui', early: 'ui', blocker: 'ui', phase: 'ui' },
}, async context => {
  await start(context, 'delayed');
  await id(context, 'lab-ready-target').click();
  await expect(id(context, 'lab-ready-hits'), 'hit').toHaveText('Target hits: 1');
  await expect(id(context, 'lab-ready-early'), 'early').toHaveText('Early hits: 0');
  await expect(id(context, 'lab-ready-blocker-hits'), 'blocker').toHaveText('Blocker hits: 0');
  await expect(id(context, 'lab-ready-phase'), 'phase').toHaveText('Phase: ready');
});

test('动作就绪：已知临时遮挡消失后重新定位，目标和阻挡层独立计数', {
  network: { proxyOptional: true },
  requires: { hit: 'ui', early: 'ui', blocker: 'ui', phase: 'ui' },
}, async context => {
  await start(context, 'overlay');
  await id(context, 'lab-ready-blocker').waitFor();
  await id(context, 'lab-ready-blocker').waitFor({ state: 'hidden' });
  await id(context, 'lab-ready-target').click();
  await expect(id(context, 'lab-ready-hits'), 'hit').toHaveText('Target hits: 1');
  await expect(id(context, 'lab-ready-early'), 'early').toHaveText('Early hits: 0');
  await expect(id(context, 'lab-ready-blocker-hits'), 'blocker').toHaveText('Blocker hits: 0');
  await expect(id(context, 'lab-ready-phase'), 'phase').toHaveText('Phase: ready');
});
