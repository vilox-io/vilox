import { expect, test } from '@vilox/test';

test('登录表单显示输入的昵称', {
  requires: { echo: 'ui' },
}, async context => {
  await context.app.launch();
  await context.ui.getByTestId('lab-nav-login').click();
  await context.ui.getByTestId('lab-login-nickname').fill('Vilox');
  await expect(context.ui.getByTestId('lab-login-nickname-echo'), 'echo')
    .toHaveText('Nickname: Vilox');
});
