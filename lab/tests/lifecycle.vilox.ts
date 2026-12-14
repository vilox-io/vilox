import { expect, test } from '@vilox/test';
import { id, launchArguments, open } from './lab';

test('生命周期：前后台切换计数，冷启动计数递增', {
  network: { proxyOptional: true },
  requires: { resumed: 'ui', cold: 'value' },
}, async context => {
  const run = await open(context, 'lifecycle');
  const args = await launchArguments(context, run);
  const before = await id(context, 'lab-life-cold').textContent();
  await context.app.background(1000);
  await expect(id(context, 'lab-life-resumes'), 'resumed').toHaveText('Resumes: 1');
  await context.app.terminate();
  await context.app.launch({ arguments: args });
  await id(context, 'lab-nav-lifecycle').scrollIntoViewIfNeeded({ direction: 'up' });
  await id(context, 'lab-nav-lifecycle').click();
  const n = Number(/Cold starts: (\d+)/.exec(before ?? '')?.[1] ?? NaN);
  await expect(await id(context, 'lab-life-cold').textContent(), 'cold').toEqual('Cold starts: ' + (n + 1));
});

test('生命周期：崩溃触发后以新的进程代际恢复', {
  network: { proxyOptional: true },
  requires: { generation: 'value', crashSource: 'ui', relaunched: 'ui' },
}, async context => {
  const run = await open(context, 'lifecycle');
  const args = await launchArguments(context, run);
  const before = await id(context, 'lab-life-process').textContent();
  if (!before?.startsWith('Process: ')) throw new Error('LAB_PROCESS_EVIDENCE_UNAVAILABLE');
  // Unknown/failed input remains a failure; no catch-all can turn it into a pass.
  await id(context, 'lab-life-crash').click();
  await context.app.launch({ arguments: args });
  await id(context, 'lab-nav-lifecycle').scrollIntoViewIfNeeded({ direction: 'up' });
  await id(context, 'lab-nav-lifecycle').click();
  const after = await id(context, 'lab-life-process').textContent();
  await expect(Boolean(after?.startsWith('Process: ') && after !== before), 'generation').toEqual(true);
  await expect(id(context, 'lab-life-crash-source'), 'crashSource').toHaveText('Crash source: ' + before.slice('Process: '.length));
  await expect(id(context, 'lab-life-cold'), 'relaunched').toBeVisible();
});
