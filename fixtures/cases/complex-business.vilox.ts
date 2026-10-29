import { asset, expect, fixture, flowOptions, inlineFlow, parseFlow, test, type TestContext } from '@vilox/test';
import { account, type DemoAccount } from './demo-account';

const sessionFlow = asset('flows/complex-session.flow.yaml').toString('utf8');
const stateFlow = asset('flows/complex-state.flow.yaml').toString('utf8');
const session = parseFlow(sessionFlow);
const state = parseFlow(stateFlow);
const longResult = '长结果-' + '0123456789Ω🙂汉字'.repeat(70) + '-尾部必须完整-END-4829';
const unicodeQuery = '中文 Ω🙂 &?=+%/# \'"';
const unicodeResults = [
  '第一条 · Ω🙂 &?=+%/# \'"',
  '<b>这是文本而不是HTML</b>',
  '反斜杠 \\ 和引号 " 保留',
].join('\n');

const secondAccount = fixture<DemoAccount>('second-demo-account', async ({ backend }, use) => {
  const user = await backend.post<DemoAccount>('/qa/users', {
    displayName: '周同学', tier: 'premium', password: 'fixture-only',
  });
  try { await use(user); }
  finally {
    await backend.delete('/qa/users/' + user.id);
    const result = await backend.get<{ exists: boolean }>('/qa/users/' + user.id + '/state');
    if (result.exists !== false) throw new Error('DEMO_ACCOUNT_CLEANUP_UNCONFIRMED');
  }
});

async function launch(context: TestContext, user: DemoAccount): Promise<void> {
  const proxy = await context.net.proxy();
  if (proxy.proxyAuthRequired) throw new Error('DEMO_PROXY_AUTH_INJECTION_UNAVAILABLE');
  await context.app.terminate();
  await context.app.launch({ arguments: {
    VILOX_DEMO_API_ORIGIN: user.apiOrigin,
    VILOX_DEMO_PROXY_URL: 'http://' + proxy.proxyAddress,
  } });
}

for (const platform of ['android', 'ios', 'harmony'] as const) {
  const errors = {
    loginError: platform === 'harmony' ? 'Business error: request failed' : 'Business error: HTTP 401',
    throttleError: platform === 'harmony' ? 'Business error: request failed' : 'Business error: HTTP 429',
    searchError: platform === 'harmony' ? 'Business error: request failed' : 'Business error: HTTP 503',
    unauthSearchError: platform === 'android' ? 'Business error: Login required'
      : platform === 'ios' ? 'Business error: HTTP 401' : 'Business error: request failed',
  };

  test('复杂业务 · 双账户令牌轮换 · ' + platform, {
    ...flowOptions(session), platforms: [platform], timeoutMs: 300000,
    requires: { ...session.requires, backendA: 'backend', backendB: 'backend' },
  }, async context => {
    const a = await context.use(account);
    const b = await context.use(secondAccount);
    try {
      await launch(context, a);
      await inlineFlow(sessionFlow, {
        usernameA: a.username, usernameB: b.username, password: 'fixture-only', ...errors,
      });
      await expect.backend('backendA', '/qa/users/' + a.id + '/state').toEqual({
        exists: true, displayName: '林同学', tier: 'basic',
        loginCount: 2, homeCount: 2, profileCount: 2, searchCount: 2,
      });
      await expect.backend('backendB', '/qa/users/' + b.id + '/state').toEqual({
        exists: true, displayName: '周同学', tier: 'premium',
        loginCount: 1, homeCount: 1, profileCount: 1, searchCount: 1,
      });
    } finally { await context.app.terminate(); }
  });

  // Reuse identical scopes in separate attempts: each must start at 401/503,
  // proving state isolation instead of merely running different rule names.
  for (const round of [1, 2]) {
    test('复杂业务 · 五阶段状态机与长文本 · ' + platform + ' · ' + round, {
      ...flowOptions(state), platforms: [platform], timeoutMs: 300000,
      requires: { ...state.requires, backendUntouched: 'backend' },
    }, async context => {
      const user = await context.use(account);
      try {
        await launch(context, user);
        await inlineFlow(stateFlow, {
          username: user.username, password: 'fixture-only', ...errors,
          unicodeQuery, unicodeResults, longQuery: 'super-long', longResult,
        });
        await expect.backend('backendUntouched', '/qa/users/' + user.id + '/state').toEqual({
          exists: true, displayName: '林同学', tier: 'basic',
          loginCount: 0, homeCount: 0, profileCount: 0, searchCount: 0,
        });
      } finally { await context.app.terminate(); }
    });
  }
}
