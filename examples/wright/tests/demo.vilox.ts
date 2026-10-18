import {expect,test} from '@vilox/wright';

test('输入、提交并读取结果',{tags:['smoke']},async({screen})=>{
  await screen.getByTestId('vilox-input').fill('Vilox');
  await expect(screen.getByTestId('vilox-echo')).toHaveText('Value: Vilox');
  await screen.getByTestId('vilox-submit').tap();
  await expect(screen.getByTestId('vilox-submitted')).toHaveText('Submitted: Vilox');
});

test('计数器可交互',{tags:['smoke']},async({screen})=>{
  await screen.getByTestId('vilox-counter').tap();
  await expect(screen.getByTestId('vilox-counter')).toHaveText('Tap count: 1');
});


test('输入可替换和清空',{tags:['input']},async({screen})=>{
  const input=screen.getByTestId('vilox-input');
  await input.fill('Vilox first');
  await expect(screen.getByTestId('vilox-echo')).toHaveText('Value: Vilox first');
  await input.fill('Vilox second');
  await expect(input).toHaveValue('Vilox second');
  await input.fill('');
  await expect(screen.getByTestId('vilox-echo')).toHaveText('Value: ');
});

test('列表末项可滚动定位',{tags:['scroll']},async({screen})=>{
  const row=screen.getByTestId('vilox-row-11');
  await row.scrollIntoViewIfNeeded({timeoutMs:20000,maxSwipes:12});
  await expect(row).toBeVisible();
  await expect(row).toHaveText('Fixture row 11');
});

test('嵌套双列列表按作用域滚动且互不干扰',{tags:['scroll','scope']},async({screen})=>{
  await screen.getByTestId('vilox-open-lists').tap();
  const left=screen.getByTestId('vilox-pane-left'),right=screen.getByTestId('vilox-pane-right');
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
  const opener=screen.getByTestId('vilox-open-dialog');
  await opener.scrollIntoViewIfNeeded({timeoutMs:20000});
  await opener.tap();
  await expect(screen.getByText('Confirm')).toBeVisible();
  await screen.getByText('Confirm').tap();
  await expect(screen.getByTestId('vilox-dialog-result')).toHaveText('Dialog confirmations: 1');
  await expect(screen.getByTestId('vilox-counter')).toHaveText('Tap count: 0');
});

test('输入按键和 Locator 读取',{tags:['input','api']},async({screen,device,testInfo})=>{
  const input=screen.getByTestId('vilox-input');await input.fill('ViloxX');
  const keyboard=await device.execute({operation:'keyboard.read'}) as {visible:boolean};
  // A second tap in an already focused editor can select a word on iOS.
  // Preserve the caret established by fill when the native keyboard is visible.
  if(!keyboard.visible||!await input.isFocused())await input.tap();
  await device.press('Backspace');
  await expect(input).toHaveValue('Vilox');await expect(await input.inputValue()).toBe('Vilox');
  await expect(await input.isEnabled()).toBe(true);await expect(await input.isFocused()).toBe(true);
  await expect((await device.execute({operation:'keyboard.read'}) as {visible:boolean}).visible).toBe(true);
  await expect((await device.execute({operation:'apps.foreground'}) as {appId:string}).appId).toBe('dev.vilox.demo');
  const box=await input.boundingBox();await expect(box?.width).toBeGreaterThan(0);
  const image=await input.screenshot();await expect(image.byteLength).toBeGreaterThan(24);await testInfo.attach('input-element',{contentType:'image/png',body:image});
  await input.clear();await expect(input).toHaveValue('');
});

test('鸿蒙键盘状态与收起',{platform:'harmony',tags:['input','system']},async({screen,device})=>{
  await screen.getByTestId('vilox-input').fill('keyboard');
  await expect((await device.execute({operation:'keyboard.read'}) as {visible:boolean}).visible).toBe(true);
  await device.execute({operation:'keyboard.hide'});
  await expect((await device.execute({operation:'keyboard.read'}) as {visible:boolean}).visible).toBe(false);
  await expect((await device.execute({operation:'apps.foreground'}) as {appId:string}).appId).toBe('dev.vilox.demo');
});

test('横向容器可往返定位',{tags:['scroll','horizontal']},async({screen})=>{
  await screen.getByTestId('vilox-open-lists').tap();const pane=screen.getByTestId('vilox-horizontal');
  await pane.scrollIntoViewIfNeeded({timeoutMs:30000});
  const end=pane.getByText('Horizontal page 3');await end.scrollIntoViewIfNeeded({direction:'left',timeoutMs:30000});await expect(end).toBeVisible();
  const start=pane.getByText('Horizontal page 0');await start.scrollIntoViewIfNeeded({direction:'right',timeoutMs:30000});await expect(start).toBeVisible();
});

test('拖动绑定源与目标元素',{tags:['gesture']},async({screen})=>{
  await screen.getByTestId('vilox-open-lists').tap();const source=screen.getByTestId('vilox-drag-source');await source.scrollIntoViewIfNeeded({container:screen.getByTestId('vilox-nested-page'),timeoutMs:30000});
  await source.dragTo(screen.getByTestId('vilox-drag-target'),{timeoutMs:10000});await expect(screen.getByTestId('vilox-drag-result')).toHaveText('Drop count: 1');
});

for(const platform of ['android','ios'] as const)test(`${platform} 双指缩放`,{platform,tags:['gesture','pinch']},async({screen})=>{
  await screen.getByTestId('vilox-open-lists').tap();const pad=screen.getByTestId('vilox-gesture-pad');await pad.scrollIntoViewIfNeeded({timeoutMs:30000});
  await pad.pinch(1.8,{timeoutMs:10000,durationMs:800});await expect(screen.getByTestId('vilox-pinch-result')).toHaveText('Pinch count: 1');
});


test('勾选设置可重复执行且原生状态准确',{tags:['state']},async({screen})=>{
 const toggle=screen.getByTestId('vilox-toggle');await toggle.scrollIntoViewIfNeeded({timeoutMs:30000});
 await expect(await toggle.count()).toBe(1);await expect(toggle).not.toBeChecked();
 await toggle.check({timeoutMs:15000});await toggle.check({timeoutMs:15000});await expect(toggle).toBeChecked();
 await toggle.uncheck({timeoutMs:15000});await toggle.uncheck({timeoutMs:15000});await expect(toggle).not.toBeChecked();
});

test('后台切回保留 App 状态',{tags:['lifecycle']},async({screen,device})=>{
 await screen.getByTestId('vilox-counter').tap();await device.background(1000);
 await expect(screen.getByTestId('vilox-counter')).toHaveText('Tap count: 1');
});
