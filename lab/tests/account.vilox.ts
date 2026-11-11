import { expect, test } from '@vilox/test';
import { accountJourney, accountState, enterAccount, login } from './accounts';
import { deviceBackendURL, id } from './lab';

for (const tier of ['basic', 'premium'] as const) test(`账号 ${tier}：真实登录、首页与资料各收到一次，UI 和独立后端状态一致`, {
  network: { environment: {} }, timeoutMs: 120000,
  requires: { name: 'ui', tier: 'ui', badge: 'ui', window: 'value', loginOnce: 'network', homeOnce: 'network', profileOnce: 'network', backend: 'value' },
}, async context => {
  const journey = await context.use(accountJourney);
  const { run } = journey;
  const account = tier === 'basic' ? journey.first : journey.second;
  const match = { host: new URL(deviceBackendURL(context, '/')).hostname, headers: { 'X-Lab-Run': run } };
  const recording = await context.net.record({ match });
  await login(context, account);
  await enterAccount(context);
  await expect(id(context, 'lab-account-name'), 'name').toHaveText('Hello, ' + account.displayName);
  await expect(id(context, 'lab-account-tier'), 'tier').toHaveText('Tier: ' + account.tier);
  await id(context, 'lab-account-profile').click();
  await expect(id(context, 'lab-profile-badge'), 'badge').toHaveText(account.tier + ' member');
  const closed = await recording.stop();
  await expect(closed.state, 'window').toEqual('complete');
  await expect(context.net.request({ ...match, method: 'POST', path: '/api/login' }), 'loginOnce')
    .toHaveBeenCalled({ recordingId: closed.recordingId, times: 1 });
  await expect(context.net.request({ ...match, method: 'GET', path: '/api/account' }), 'homeOnce')
    .toHaveBeenCalled({ recordingId: closed.recordingId, times: 1 });
  await expect(context.net.request({ ...match, method: 'GET', path: '/api/profile' }), 'profileOnce')
    .toHaveBeenCalled({ recordingId: closed.recordingId, times: 1 });
  await expect(await accountState(context, run, account.username), 'backend').toEqual({ exists: true,
    account: { username: account.username, displayName: account.displayName, tier: account.tier,
      counts: { login: 1, home: 1, profile: 1, search: 0 } } });
});

test('账号搜索：Unicode 查询原样传输，成功与空结果清理前一轮内容', {
  network: { environment: {} }, timeoutMs: 120000,
  requires: { result: 'ui', empty: 'ui', cleared: 'value', query: 'network', backend: 'value' },
}, async context => {
  const { run, first } = await context.use(accountJourney);
  await login(context, first);
  await enterAccount(context);
  await id(context, 'lab-account-search').click();
  const query = '中文 Ω🙂 &?=+%/# \'"';
  await id(context, 'lab-search-query').fill(query);
  await id(context, 'lab-search-submit').click();
  await expect(id(context, 'lab-search-item-1'), 'result').toHaveText(query + ' · 2');
  await expect(context.net.request({ method: 'GET', path: '/api/search', headers: { 'X-Lab-Run': run } }), 'query')
    .toHaveBeenCalledWith({ query: { q: query } });
  await id(context, 'lab-search-query').clear();
  await id(context, 'lab-search-submit').click();
  await expect(id(context, 'lab-search-count'), 'empty').toHaveText('Results: 0');
  await expect(await id(context, 'lab-search-item-0').count(), 'cleared').toEqual(0);
  await expect(await accountState(context, run, first.username), 'backend').toEqual({ exists: true,
    account: { username: first.username, displayName: first.displayName, tier: first.tier,
      counts: { login: 1, home: 1, profile: 0, search: 2 } } });
});

test('账号隔离：退出后换号使用新令牌，失败登录清理原会话入口', {
  network: { environment: {} }, timeoutMs: 180000,
  requires: { first: 'ui', second: 'ui', wrong: 'ui', cleared: 'value', window: 'value', tokens: 'value', prior: 'value', accounts: 'value' },
}, async context => {
  const { run, first, second } = await context.use(accountJourney);
  const match = { headers: { 'X-Lab-Run': run } };
  const recording = await context.net.record({ match });
  await login(context, first);
  await enterAccount(context);
  await expect(id(context, 'lab-account-name'), 'first').toHaveText('Hello, 林同学');
  await id(context, 'lab-account-logout').click();
  await login(context, second);
  await enterAccount(context);
  await expect(id(context, 'lab-account-tier'), 'second').toHaveText('Tier: premium');
  await id(context, 'lab-back').click();
  await login(context, first, 'wrong-password');
  await id(context, 'lab-login-error').scrollIntoViewIfNeeded({ container: id(context, 'lab-login-scroll') });
  await expect(id(context, 'lab-login-error'), 'wrong').toHaveText('用户名或密码错误');
  await expect(await id(context, 'lab-account-open').count(), 'cleared').toEqual(0);
  const closed = await recording.stop();
  await expect(closed.state, 'window').toEqual('complete');
  const homes = await context.net.request({ ...match, method: 'GET', path: '/api/account' }).wait({ recordingId: closed.recordingId });
  const header = (headers: Record<string, string[]>) => Object.entries(headers)
    .find(([key]) => key.toLowerCase() === 'authorization')?.[1]?.[0];
  const tokens = homes.requests.map(request => header(request.headers));
  await expect(tokens.length === 2 && tokens.every(token => token?.startsWith('Bearer ')) &&
    tokens[0] !== tokens[1], 'tokens').toEqual(true);
  const logins = await context.net.request({ ...match, method: 'POST', path: '/api/login' }).wait({ recordingId: closed.recordingId });
  await expect(logins.count === 3 && header(logins.requests[2].headers) === tokens[1], 'prior').toEqual(true);
  const states = await Promise.all([first, second].map(account => accountState(context, run, account.username)));
  await expect(states.map(state => state.account?.counts), 'accounts').toEqual([
    { login: 1, home: 1, profile: 0, search: 0 }, { login: 1, home: 1, profile: 0, search: 0 },
  ]);
});
