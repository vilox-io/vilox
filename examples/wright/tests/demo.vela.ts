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

test('嵌套双列列表按作用域滚动且互不干扰',{tags:['scroll','scope']},async({screen})=>{
  await screen.getByTestId('vela-open-lists').tap();
  const left=screen.getByTestId('vela-pane-left'),right=screen.getByTestId('vela-pane-right');
  const leftEnd=left.getByText('Repeated row 20');
  await leftEnd.scrollIntoViewIfNeeded({timeoutMs:60000,maxSwipes:12});
  await expect(leftEnd).toBeVisible();
  await expect(right.getByText('Repeated row 0')).toBeVisible();
  const rightEnd=right.getByText('Repeated row 20');
  await rightEnd.scrollIntoViewIfNeeded({container:right,timeoutMs:60000,maxSwipes:12});
  await expect(rightEnd).toBeVisible();
  await expect(leftEnd).toBeVisible();
  await left.getByText('Repeated row 0').scrollIntoViewIfNeeded({direction:'down',timeoutMs:60000,maxSwipes:12});
  await expect(left.getByText('Repeated row 0')).toBeVisible();
  await expect(rightEnd).toBeVisible();
});

test('弹窗确认后回读结果与底层页面状态',{tags:['dialog']},async({screen})=>{
  const opener=screen.getByTestId('vela-open-dialog');
  await opener.scrollIntoViewIfNeeded({timeoutMs:20000});
  await opener.tap();
  await expect(screen.getByText('Confirm')).toBeVisible();
  await screen.getByText('Confirm').tap();
  await expect(screen.getByTestId('vela-dialog-result')).toHaveText('Dialog confirmations: 1');
  await expect(screen.getByTestId('vela-counter')).toHaveText('Tap count: 0');
});
