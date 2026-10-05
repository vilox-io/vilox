import {expect,test} from '@vela/wright';

test('输入、提交并读取结果',{tags:['smoke']},async({screen})=>{
  await screen.getByTestId('vela-input').fill('Vela');
  await expect(screen.getByTestId('vela-echo')).toHaveText('Value: Vela');
  await screen.getByTestId('vela-submit').tap();
  await expect(screen.getByTestId('vela-submitted')).toHaveText('Submitted: Vela');
});

test('计数器可交互',{tags:['smoke']},async({screen})=>{
  await screen.getByTestId('vela-counter').tap();
  await expect(screen.getByTestId('vela-counter')).toHaveText('Tap count: 1');
});


test('输入可替换和清空',{tags:['input']},async({screen})=>{
  const input=screen.getByTestId('vela-input');
  await input.fill('Vela first');
  await expect(screen.getByTestId('vela-echo')).toHaveText('Value: Vela first');
  await input.fill('Vela second');
  await expect(input).toHaveValue('Vela second');
  await input.fill('');
  await expect(screen.getByTestId('vela-echo')).toHaveText('Value: ');
});

test('列表末项可滚动定位',{tags:['scroll']},async({screen})=>{
  const row=screen.getByTestId('vela-row-11');
  await row.scrollIntoViewIfNeeded({timeoutMs:20000,maxSwipes:12});
  await expect(row).toBeVisible();
  await expect(row).toHaveText('Fixture row 11');
});
