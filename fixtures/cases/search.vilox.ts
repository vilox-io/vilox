import { expect, test, type TestContext } from '@vilox/wright';
import { account, accountState, loginDemo } from './demo-account';

async function search(context: TestContext) {
  const input = context.ui.locator({ id: 'search-input' });
  await input.scrollIntoViewIfNeeded({ timeoutMs: 15000 });
  await input.fill('Vilox');
  await context.ui.key('Enter');
  const submit = context.ui.locator({ id: 'search-submit' });
  await submit.scrollIntoViewIfNeeded({ timeoutMs: 15000 });
  await submit.click();
}

test('真实搜索流量和手机结果一致', {
  requires: { 搜索结果: 'ui', 搜索流量: 'network', 后端收到搜索: 'backend' },
  network: { scope: 'demo-live' }, timeoutMs: 90000,
}, async (context) => {
  const user = await context.use(account);
  await loginDemo(context, user);
  await search(context);
  await context.ui.wait({ id: 'search-count', text: 'Results: 2' }, 15000);
  await expect.ui('搜索结果', { id: 'search-count' }).toHaveText('Results: 2');
  await context.net.expectHit('搜索流量', { rule: 'demo-search-live' });
  await expect.backend('后端收到搜索', '/qa/users/' + user.id + '/state').toEqual(accountState(user, { searchCount: 1 }));
});

test('Mock空搜索结果显示在手机且未到后端', {
  requires: { 空结果空态: 'ui', 搜索Mock: 'network', 后端未收到搜索: 'backend' },
  network: { scope: 'demo-search-empty' }, timeoutMs: 90000,
}, async (context) => {
  const user = await context.use(account);
  await loginDemo(context, user);
  await search(context);
  await context.ui.wait({ id: 'empty-state' }, 15000);
  await expect.ui('空结果空态', { id: 'empty-state' }).toBeVisible();
  await context.net.expectHit('搜索Mock', { rule: 'demo-search-empty' });
  await expect.backend('后端未收到搜索', '/qa/users/' + user.id + '/state').toEqual(accountState(user));
});
