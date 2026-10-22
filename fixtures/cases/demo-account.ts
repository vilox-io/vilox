import { fixture, type TestContext } from '@vilox/wright';

export interface DemoAccount {
  id: string;
  username: string;
  displayName: string;
  tier: string;
  apiOrigin: string;
}

// Public synthetic fixture data; this never provisions or signs into a real
// account. Each selected attempt creates and deletes its own backend user.
export const account = fixture<DemoAccount>('demo-account', async ({ backend, row }, use) => {
  const user = await backend.post<DemoAccount>('/qa/users', {
    tier: row?.tier ?? 'basic', displayName: '林同学', password: 'fixture-only',
  });
  try { await use(user); }
  finally {
    await backend.delete('/qa/users/' + user.id);
    const result = await backend.get<{ exists: boolean }>('/qa/users/' + user.id + '/state');
    if (result.exists !== false) throw new Error('DEMO_ACCOUNT_CLEANUP_UNCONFIRMED');
  }
});

export async function loginDemo(context: TestContext, user: DemoAccount): Promise<void> {
  const route = await context.net.proxy();
  if (route.proxyAuthRequired) throw new Error('DEMO_PROXY_AUTH_INJECTION_UNAVAILABLE');
  await context.app.terminate();
  await context.app.launch({ arguments: {
    VILOX_DEMO_API_ORIGIN: user.apiOrigin,
    VILOX_DEMO_PROXY_URL: 'http://' + route.proxyAddress,
  } });
  await context.ui.locator({ id: 'vilox-open-business' }).click();
  await context.ui.locator({ id: 'username' }).fill(user.username);
  await context.ui.locator({ id: 'password' }).fill('fixture-only');
  await context.ui.key('Enter');
  const login = context.ui.locator({ id: 'login' });
  await login.scrollIntoViewIfNeeded({ timeoutMs: 15000 });
  await login.click();
  await context.ui.wait({ id: 'business-status', text: 'Business: ready' }, 15000);
}

export function accountState(user: DemoAccount, changes: Record<string, number> = {}) {
  return { exists: true, displayName: user.displayName, tier: user.tier,
    loginCount: 1, homeCount: 1, profileCount: 1, searchCount: 0, ...changes };
}
