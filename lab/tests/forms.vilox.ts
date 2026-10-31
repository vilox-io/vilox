import { expect, test } from '@vilox/test';
import { backendState, id, open, recovery } from './lab';

// Login & Forms traps: CJK/emoji/combining text, 2000-char limit, password, IME punctuation.

test('表单：中文、emoji 与组合字符原样回显并按 UTF-16 计数', {
  recovery, requires: { echo: 'ui', length: 'ui', readback: 'value' },
}, async context => {
  await open(context, 'login');
  // 👩‍💻 is a ZWJ sequence (5 UTF-16 units), é is e + U+0301 (2 units).
  const value = '小明 👩‍💻 café';
  const input = id(context, 'lab-login-nickname');
  await input.fill(value);
  await expect(id(context, 'lab-login-nickname-echo'), 'echo').toHaveText('Nickname: ' + value);
  await expect(id(context, 'lab-login-nickname-length'), 'length').toHaveText('Length: ' + value.length);
  await expect(await input.inputValue(), 'readback').toEqual(value);
});

test('表单：2000 字上限丢弃第 2001 个字符', {
  recovery, timeoutMs: 120000, requires: { full: 'ui', capped: 'ui' },
}, async context => {
  await open(context, 'login');
  const bio = id(context, 'lab-login-bio');
  await bio.fill('汉'.repeat(2000));
  await expect(id(context, 'lab-login-bio-count'), 'full').toHaveText('Bio: 2000/2000');
  await bio.type('尾');
  await expect(id(context, 'lab-login-bio-count'), 'capped').toHaveText('Bio: 2000/2000');
});

test('表单：输入法改写标点时回显实际收到的值', {
  recovery, requires: { punct: 'ui' },
}, async context => {
  await open(context, 'login');
  const input = id(context, 'lab-login-punct');
  await input.fill('你好, 世界.');
  // The echo is whatever the field holds after the IME, so assert against the readback.
  const actual = await input.inputValue();
  await expect(id(context, 'lab-login-punct-echo'), 'punct').toHaveText('Punct: ' + actual);
});

test('登录：校验失败不发请求，正确密码登录且后端收到一次', {
  recovery, requires: { emptyUser: 'ui', shortPassword: 'ui', welcome: 'ui', backendLogin: 'value' },
}, async context => {
  const run = await open(context, 'login');
  const submit = id(context, 'lab-login-submit');
  await submit.click();
  await expect(id(context, 'lab-login-error'), 'emptyUser').toHaveText('请输入用户名');
  await id(context, 'lab-login-username').fill('小明🙂');
  await id(context, 'lab-login-password').fill('123');
  await submit.click();
  await expect(id(context, 'lab-login-error'), 'shortPassword').toHaveText('密码至少 6 位');
  await id(context, 'lab-login-password').fill('vilox123');
  await submit.click();
  await expect(id(context, 'lab-login-result'), 'welcome').toHaveText('Welcome, 小明🙂');
  const state = await backendState(context, run);
  await expect(state.counts['POST /api/login'] ?? 0, 'backendLogin').toEqual(1);
});

test('登录：密码错误显示服务端错误', {
  recovery, requires: { wrong: 'ui' },
}, async context => {
  await open(context, 'login');
  await id(context, 'lab-login-username').fill('lab');
  await id(context, 'lab-login-password').fill('wrong-password');
  await id(context, 'lab-login-submit').click();
  await expect(id(context, 'lab-login-error'), 'wrong').toHaveText('用户名或密码错误');
});
