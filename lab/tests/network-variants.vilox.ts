import { expect, test } from '@vilox/test';
import { accountJourney, accountState, enterAccount, login } from './accounts';
import { backendState, deviceBackendURL, id, open } from './lab';

test('Mock REST：同一入口先请求真实列表，再显示 Mock 列表', {
  network: { environment: {} },
  requires: { live: 'ui', mocked: 'ui', window: 'value', calls: 'network', backend: 'value' },
}, async context => {
  const run = await open(context, 'network', { renderDelay: 'off' });
  const match = { host: new URL(deviceBackendURL(context, '/')).hostname, method: 'GET' as const,
    path: '/api/items', headers: { 'X-Lab-Run': run } };
  const trigger = id(context, 'lab-net-rest');
  const result = id(context, 'lab-net-rest-result');
  await trigger.click();
  await expect(result, 'live').toHaveText('REST: Item 0, Item 1, Item 2');
  const mock = await context.net.mock([{ id: 'lab-rest-list-mock', action: 'mock', method: match.method,
    host: match.host, path: match.path, requestHeaders: match.headers,
    status: 200, headers: { 'Content-Type': ['application/json'] },
    body: JSON.stringify({ items: [{ id: 42, title: 'Mock item' }], page: 0, size: 3, total: 1 }) }]);
  try {
    const recording = await context.net.record({ match });
    await trigger.click();
    await expect(result, 'mocked').toHaveText('REST: Mock item');
    const closed = await recording.stop();
    await expect(closed.state, 'window').toEqual('complete');
    await expect(context.net.request(match), 'calls')
      .toHaveBeenCalled({ recordingId: closed.recordingId, times: 1 });
    await expect((await backendState(context, run)).counts['GET /api/items'] ?? 0, 'backend').toEqual(1);
  } finally { await mock.stop(); }
});

test('Mock 登录：401、429、成功按有限顺序推进，首页与资料来自变体且后端未执行', {
  network: { environment: {} }, timeoutMs: 180000,
  requires: { rejected: 'ui', throttled: 'ui', cleared: 'value', name: 'ui', badge: 'ui', window: 'value', calls: 'network', backend: 'value' },
}, async context => {
  const { run, first } = await context.use(accountJourney);
  const host = new URL(deviceBackendURL(context, '/')).hostname;
  const requestHeaders = { 'X-Lab-Run': run };
  const headers = { 'Content-Type': ['application/json'] };
  const mock = await context.net.mock([
    { id: 'lab-login-cycle', action: 'mock', method: 'POST', host, path: '/api/login', requestHeaders,
      state: { stateId: 'lab-login-cycle', exhaustion: 'failClosed', sequence: [
        { count: 1, response: { status: 401, headers, body: '{"error":"invalid credentials"}' } },
        { count: 1, response: { status: 429, headers, body: '{"error":"throttled"}' } },
        { count: 1, response: { status: 200, headers, body: JSON.stringify({ token: 'mock-session',
          username: first.username, displayName: '状态机账号', tier: 'premium' }) } },
      ] } },
    { id: 'lab-account-cycle', action: 'mock', method: 'GET', host, path: '/api/account', requestHeaders,
      status: 200, headers, body: JSON.stringify({ username: first.username, displayName: '状态机账号', tier: 'premium' }) },
    { id: 'lab-profile-cycle', action: 'mock', method: 'GET', host, path: '/api/profile', requestHeaders,
      status: 200, headers, body: JSON.stringify({ displayName: '状态机账号', tier: 'premium', badge: 'sequence member' }) },
  ]);
  try {
    const recording = await context.net.record({ match: { host, headers: requestHeaders } });
    await login(context, first);
    await id(context, 'lab-login-error').scrollIntoViewIfNeeded({ container: id(context, 'lab-login-scroll') });
    await expect(id(context, 'lab-login-error'), 'rejected').toHaveText('用户名或密码错误');
    await login(context, first);
    await id(context, 'lab-login-error').scrollIntoViewIfNeeded({ container: id(context, 'lab-login-scroll') });
    await expect(id(context, 'lab-login-error'), 'throttled').toHaveText('HTTP 429');
    await expect(await id(context, 'lab-account-open').count(), 'cleared').toEqual(0);
    await login(context, first); await enterAccount(context);
    await expect(id(context, 'lab-account-name'), 'name').toHaveText('Hello, 状态机账号');
    await id(context, 'lab-account-profile').click();
    await expect(id(context, 'lab-profile-badge'), 'badge').toHaveText('sequence member');
    const closed = await recording.stop();
    await expect(closed.state, 'window').toEqual('complete');
    await expect(context.net.request({ host, method: 'POST', path: '/api/login', headers: requestHeaders }), 'calls')
      .toHaveBeenCalled({ recordingId: closed.recordingId, times: 3 });
    await expect((await accountState(context, run, first.username)).account?.counts, 'backend')
      .toEqual({ login: 0, home: 0, profile: 0, search: 0 });
  } finally { await mock.stop(); }
});

test('Mock 资料：手机显示变体，真实资料接口零请求且账号没有被修改', {
  network: { environment: {}, transport: 'tls' }, timeoutMs: 120000,
  requires: { badge: 'ui', calls: 'network', window: 'value', backend: 'value' },
}, async context => {
  const { run, first } = await context.use(accountJourney);
  const match = { host: new URL(deviceBackendURL(context, '/')).hostname, headers: { 'X-Lab-Run': run } };
  const mock = await context.net.mock([{ id: 'lab-profile-premium', action: 'mock', method: 'GET',
    host: match.host, path: '/api/profile', requestHeaders: match.headers,
    status: 200, headers: { 'Content-Type': ['application/json'] },
    body: JSON.stringify({ displayName: first.displayName, tier: 'premium', badge: 'Mock premium member' }) }]);
  try {
    const recording = await context.net.record({ match });
    await login(context, first);
    await enterAccount(context);
    await id(context, 'lab-account-profile').click();
    await expect(id(context, 'lab-profile-badge'), 'badge').toHaveText('Mock premium member');
    const closed = await recording.stop();
    await expect(closed.state, 'window').toEqual('complete');
    await expect(context.net.request({ ...match, path: '/api/profile' }), 'calls')
      .toHaveBeenCalled({ recordingId: closed.recordingId, times: 1 });
    await expect(await accountState(context, run, first.username), 'backend').toEqual({ exists: true,
      account: { username: first.username, displayName: first.displayName, tier: first.tier,
        counts: { login: 1, home: 1, profile: 0, search: 0 } } });
  } finally { await mock.stop(); }
});

test('Mock 搜索：有限序列的错误、Unicode、空结果、完整长值与尾项均替换旧状态', {
  network: { environment: {} }, timeoutMs: 240000,
  requires: { firstError: 'ui', unicode: 'ui', secondError: 'ui', cleared: 'value', empty: 'ui', noOld: 'value', long: 'ui', tail: 'ui', noExtra: 'value', window: 'value', calls: 'network', backend: 'value' },
}, async context => {
  const { run, first } = await context.use(accountJourney);
  const host = new URL(deviceBackendURL(context, '/')).hostname;
  const longValue = '长结果-' + '0123456789Ω🙂汉字'.repeat(70) + '-尾部必须完整-END-4829';
  const unicode = '中文 Ω🙂 &?=+%/# \'"';
  const response = (status: number, items: string[]) => ({ count: 1,
    response: { status, headers: { 'Content-Type': ['application/json'] }, body: JSON.stringify({ query: unicode, items }) } });
  const mock = await context.net.mock([{ id: 'lab-search-cycle', action: 'mock', method: 'GET', host,
    path: '/api/search', requestHeaders: { 'X-Lab-Run': run },
    state: { stateId: 'lab-search-cycle', exhaustion: 'failClosed', sequence: [
      response(503, []), response(200, ['中文 <tag>', unicode, '尾部🙂']), response(503, []),
      response(200, []), response(200, [longValue]), response(200, ['final tail']),
    ] } }]);
  try {
    await login(context, first); await enterAccount(context);
    await id(context, 'lab-account-search').click();
    await id(context, 'lab-search-query').fill(unicode);
    const recording = await context.net.record({ match: { host, path: '/api/search', headers: { 'X-Lab-Run': run } } });
    const submit = id(context, 'lab-search-submit');
    await submit.click();
    await expect(id(context, 'lab-account-error'), 'firstError').toHaveText('HTTP 503');
    await submit.click();
    await expect(id(context, 'lab-search-item-1'), 'unicode').toHaveText(unicode);
    await submit.click();
    await expect(id(context, 'lab-account-error'), 'secondError').toHaveText('HTTP 503');
    await expect(await id(context, 'lab-search-count').count(), 'cleared').toEqual(0);
    await submit.click();
    await expect(id(context, 'lab-search-count'), 'empty').toHaveText('Results: 0');
    await expect(await id(context, 'lab-search-item-0').count(), 'noOld').toEqual(0);
    await submit.click();
    await expect(id(context, 'lab-search-item-0'), 'long').toHaveText(longValue);
    await submit.click();
    await expect(id(context, 'lab-search-item-0'), 'tail').toHaveText('final tail');
    await expect(await id(context, 'lab-search-item-1').count(), 'noExtra').toEqual(0);
    const closed = await recording.stop();
    await expect(closed.state, 'window').toEqual('complete');
    await expect(context.net.request({ host, path: '/api/search', headers: { 'X-Lab-Run': run } }), 'calls')
      .toHaveBeenCalled({ recordingId: closed.recordingId, times: 6 });
    await expect((await accountState(context, run, first.username)).account?.counts.search, 'backend').toEqual(0);
  } finally { await mock.stop(); }
});

test('Mock 尝试隔离：相同状态标识在独立尝试重新从首个响应开始', {
  network: { environment: {} }, timeoutMs: 120000,
  requires: { initial: 'ui', next: 'ui', backend: 'value' },
}, async context => {
  const { run, first } = await context.use(accountJourney);
  const mock = await context.net.mock([{ id: 'lab-search-cycle', action: 'mock', method: 'GET',
    host: new URL(deviceBackendURL(context, '/')).hostname, path: '/api/search', requestHeaders: { 'X-Lab-Run': run },
    state: { stateId: 'lab-search-cycle', exhaustion: 'failClosed', sequence: [
      { count: 1, response: { status: 503, body: '{}' } },
      { count: 1, response: { status: 200, headers: { 'Content-Type': ['application/json'] }, body: '{"query":"fresh","items":["fresh attempt"]}' } },
    ] } }]);
  try {
    await login(context, first); await enterAccount(context);
    await id(context, 'lab-account-search').click();
    await id(context, 'lab-search-query').fill('fresh');
    await id(context, 'lab-search-submit').click();
    await expect(id(context, 'lab-account-error'), 'initial').toHaveText('HTTP 503');
    await id(context, 'lab-search-submit').click();
    await expect(id(context, 'lab-search-item-0'), 'next').toHaveText('fresh attempt');
    await expect((await accountState(context, run, first.username)).account?.counts.search, 'backend').toEqual(0);
  } finally { await mock.stop(); }
});
