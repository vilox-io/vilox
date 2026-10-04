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
