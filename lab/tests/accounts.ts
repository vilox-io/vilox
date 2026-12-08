import { fixture, type TestContext } from '@vilox/test';
import { backendOrigin, id, open } from './lab';

export interface Account {
  username: string;
  password: string;
  displayName: string;
  tier: 'basic' | 'premium';
}

export interface AccountState {
  exists: boolean;
  account?: Omit<Account, 'password'> & { counts: Record<string, number> };
}

const path = (run: string, username: string) => '/qa/accounts/' + encodeURIComponent(username) +
  '?run=' + encodeURIComponent(run);

export const createAccount = (context: TestContext, run: string, account: Account) =>
  context.backend.post('/qa/accounts', { run, ...account }, { origin: backendOrigin(context) });

export const accountState = (context: TestContext, run: string, username: string) =>
  context.backend.get<AccountState>(path(run, username), { origin: backendOrigin(context) });

export async function removeAccount(context: TestContext, run: string, username: string) {
  await context.backend.delete(path(run, username), { origin: backendOrigin(context) });
  if ((await accountState(context, run, username)).exists) throw new Error('LAB_ACCOUNT_CLEANUP_UNCONFIRMED');
}

export const accountJourney = fixture<{ run: string; first: Account; second: Account }>(
  'lab-account-journey', async (context, use) => {
    const run = await open(context, 'login', { renderDelay: 'off' });
    const first: Account = { username: 'lin', password: 'fixture-only', displayName: '林同学', tier: 'basic' };
    const second: Account = { username: 'zou', password: 'fixture-only', displayName: '周同学', tier: 'premium' };
    const created: string[] = [];
    try {
      for (const account of [first, second]) {
        await createAccount(context, run, account);
        created.push(account.username);
      }
      await use({ run, first, second });
    } finally {
      // Terminate only this attempt's target before deleting its synthetic data.
      await context.app.terminate();
      for (const username of created) await removeAccount(context, run, username);
    }
  });

export const formAccount = fixture<{ run: string; account: Account }>('lab-form-account', async (context, use) => {
  const run = await open(context, 'login');
  const account: Account = { username: '小明🙂', password: 'vilox123', displayName: '小明', tier: 'basic' };
  await createAccount(context, run, account);
  try { await use({ run, account }); }
  finally { await removeAccount(context, run, account.username); }
});

export async function login(context: TestContext, account: Account, password = account.password) {
  const container = id(context, 'lab-login-scroll');
  await id(context, 'lab-login-username').scrollIntoViewIfNeeded({ container, direction: 'down' });
  await id(context, 'lab-login-username').fill(account.username);
  await id(context, 'lab-login-password').scrollIntoViewIfNeeded({ container });
  await id(context, 'lab-login-password').fill(password);
  await id(context, 'lab-login-submit').scrollIntoViewIfNeeded({ container });
  await id(context, 'lab-login-submit').click();
}

export async function enterAccount(context: TestContext) {
  await id(context, 'lab-account-open').scrollIntoViewIfNeeded({
    container: id(context, 'lab-login-scroll'),
    direction: 'up',
  });
  await id(context, 'lab-account-open').click();
}
