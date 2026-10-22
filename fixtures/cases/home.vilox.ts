import { test, expect, data } from '@vilox/wright';
import { account, accountState, loginDemo } from './demo-account';

test('真实账号登录后读取首页', {
  requires: { 首页姓名: 'ui', 登录流量: 'network', 首页流量: 'network', 账号状态: 'backend' },
  network: { scope: 'demo-live' }, timeoutMs: 90000,
}, async (context) => {
  const user = await context.use(account);
  await loginDemo(context, user);
  await expect.ui('首页姓名', { id: 'greeting' }).toHaveText('你好，林同学');
  await context.net.expectHit('登录流量', { rule: 'demo-login-live' });
  await context.net.expectHit('首页流量', { rule: 'demo-home-live' });
  await expect.backend('账号状态', '/qa/users/' + user.id + '/state').toEqual(accountState(user));
});

test.each(data.csv('data/tiers.csv'))('真实账号等级 $tier 的徽章', {
  requires: { 徽章: 'ui', 资料流量: 'network', 账号状态: 'backend' },
  network: { scope: 'demo-live' }, timeoutMs: 90000,
}, async (context) => {
  const user = await context.use(account);
  await loginDemo(context, user);
  await expect.ui('徽章', { id: 'badge' }).toHaveText(context.row?.label ?? '');
  await context.net.expectHit('资料流量', { rule: 'demo-profile-live' });
  await expect.backend('账号状态', '/qa/users/' + user.id + '/state').toEqual(accountState(user));
});

test('Mock资料改变手机徽章而不修改真实账号', {
  requires: { 首页姓名: 'ui', Mock徽章: 'ui', 资料Mock: 'network', 真实账号未改: 'backend' },
  network: { scope: 'demo-profile-mock' }, timeoutMs: 90000,
}, async (context) => {
  const user = await context.use(account);
  await loginDemo(context, user);
  await expect.ui('首页姓名', { id: 'greeting' }).toHaveText('你好，林同学');
  await expect.ui('Mock徽章', { id: 'badge' }).toHaveText('高级会员');
  await context.net.expectHit('资料Mock', { rule: 'demo-profile-premium' });
  await expect.backend('真实账号未改', '/qa/users/' + user.id + '/state').toEqual(accountState(user, { profileCount: 0 }));
});
