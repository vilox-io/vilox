import { expect, test, type TestContext, type WebPage } from '@vilox/test';

const dom = { source: 'ui' as const, sourceStrength: 'dom-tree' };
const texts = [
  '中文 Ω🙂 &?=+%/# \'"',
  '<script>这是原样文字</script> & "quoted" \\ path',
  '长值-' + '0123456789汉字Ω🙂'.repeat(40) + '-完整尾部-END-5827',
];

async function page(context: TestContext): Promise<WebPage> {
  const target = await context.agent.waitFor(async () => {
    const matches = (await context.web.targets()).filter(value =>
      value.title === 'Vilox hybrid Demo');
    if (matches.length > 1) throw new Error('DEMO_HYBRID_TARGET_AMBIGUOUS');
    return matches[0] ?? false;
  }, { projection: 'none' });
  return context.web.page({ url: target.url, targetId: target.targetId });
}

test('复杂 Hybrid：模型导航、原生状态、DOM/frame/shadow、导航绑定与后台切回', {
  recovery: { max: 0, baseline: 'beforeEach' },
  timeoutMs: 300000,
  requires: {
    nativeEcho: 'ui', nativeSubmitted: 'ui', nativeReadback: 'value', counterThree: 'ui',
    toggleOn: 'ui', dialogOne: 'ui', dialogTwo: 'ui', backgroundCounter: 'ui',
    openGoalCompleted: 'value', openGoalInputs: 'value', initialDom: dom,
    ...Object.fromEntries(texts.flatMap((_, i) => [[`input${i}`, dom], [`result${i}`, dom]])),
    frameInitial: dom, shadowInitial: dom, frameDone: dom, shadowUntouched: dom,
    shadowDone: dom, parentUnchanged: dom, disabled: dom, ariaDisabled: dom,
    disabledRefusals: 'value', oldDocumentRefused: 'value', reboundResult: dom,
    reboundFrame: dom, reboundShadow: dom,
    returnGoalCompleted: 'value', returnGoalInputs: 'value', counterFour: 'ui',
    preservedInput: 'value', preservedSubmitted: 'ui', preservedToggle: 'ui',
    preservedDialog: 'ui', nativeAfterWeb: 'ui',
  },
}, async context => {
  await context.app.terminate();
  await context.app.launch();
  try {
    const native = context.ui.locator({ id: 'vilox-input' });
    const original = '原生状态 Ω🙂 A&B';
    await native.fill(original);
    await expect(context.ui.locator({ id: 'vilox-echo' }), 'nativeEcho').toHaveText('Value: ' + original);
    await expect(await native.inputValue(), 'nativeReadback').toEqual(original);
    await context.ui.key('Enter');
    const submit = context.ui.locator({ id: 'vilox-submit' });
    await submit.scrollIntoViewIfNeeded();
    await submit.click();
    await expect(context.ui.locator({ id: 'vilox-submitted' }), 'nativeSubmitted').toHaveText('Submitted: ' + original);
    const counter = context.ui.locator({ id: 'vilox-counter' });
    await counter.scrollIntoViewIfNeeded();
    for (let i = 0; i < 3; i++) await counter.click();
    await expect(counter, 'counterThree').toHaveText('Tap count: 3');
    const toggle = context.ui.locator({ id: 'vilox-toggle' });
    await toggle.scrollIntoViewIfNeeded();
    await toggle.check();
    await expect(toggle, 'toggleOn').toBeChecked();
    for (const [i, obligation] of ['dialogOne', 'dialogTwo'].entries()) {
      const opener = context.ui.locator({ id: 'vilox-open-dialog' });
      await opener.scrollIntoViewIfNeeded({ direction: 'down' });
      await opener.click();
      await context.ui.locator({ text: 'Confirm' }).click();
      await expect(context.ui.locator({ id: 'vilox-dialog-result' }), obligation).toHaveText('Dialog confirmations: ' + (i + 1));
    }
    await context.app.background(1000);
    await expect(counter, 'backgroundCounter').toHaveText('Tap count: 3');

    const opened = await context.agent.act('在当前测试 App 中找到并打开 Hybrid form 页面。不要重启或退出 App，不要改其他状态；必要时滚动寻找入口。', {
      decisionSource: 'model', allowVision: false,
      until: [{ selector: { id: 'vilox-close-hybrid' }, condition: 'visible', expected: true }],
    });
    await expect(opened.status, 'openGoalCompleted').toEqual('completed');
    await expect(opened.inputs.length > 0, 'openGoalInputs').toEqual(true);
    await context.testInfo.attach('model-open-hybrid', { contentType: 'application/json', body: JSON.stringify(opened) });

    const web = await page(context);
    await expect(web.getByTestId('web-result'), 'initialDom').toHaveText('Submitted: ');
    for (const [i, text] of texts.entries()) {
      await web.getByTestId('web-name').fill(text);
      await expect(web.getByTestId('web-name'), `input${i}`).toHaveValue(text);
      await web.getByTestId('web-submit').click();
      await expect(web.getByTestId('web-result'), `result${i}`).toHaveText('Submitted: ' + text);
    }
    const frame = await web.frame('#frame', 'about:srcdoc');
    const shadow = await web.shadow('#shadow');
    await expect(frame.getByTestId('frame-button'), 'frameInitial').toHaveText('Frame action');
    await expect(shadow.getByTestId('shadow-button'), 'shadowInitial').toHaveText('Shadow action');
    await frame.getByTestId('frame-button').click();
    await expect(frame.getByTestId('frame-button'), 'frameDone').toHaveText('Frame done');
    await expect(shadow.getByTestId('shadow-button'), 'shadowUntouched').toHaveText('Shadow action');
    await shadow.getByTestId('shadow-button').click();
    await expect(shadow.getByTestId('shadow-button'), 'shadowDone').toHaveText('Shadow done');
    await expect(web.getByTestId('web-result'), 'parentUnchanged').toHaveText('Submitted: ' + texts[2]);
    await expect(web.getByTestId('web-disabled'), 'disabled').toBeDisabled();
    await expect(web.getByTestId('web-aria-disabled'), 'ariaDisabled').toBeDisabled();
    let refused = 0;
    for (const id of ['web-disabled', 'web-aria-disabled']) {
      try { await web.getByTestId(id).click(); }
      catch (error) {
        if (!(error instanceof Error) || error.message !== 'WEB_TARGET_NOT_ACTIONABLE') throw error;
        refused++;
      }
    }
    await expect(refused, 'disabledRefusals').toEqual(2);

    await web.getByTestId('web-navigate').click();
    let stale = false;
    try { await web.getByTestId('web-result').textContent(); }
    catch (error) {
      if (!(error instanceof Error) || error.message !== 'WEBVIEW_DOCUMENT_UNAVAILABLE') throw error;
      stale = true;
    }
    await expect(stale, 'oldDocumentRefused').toEqual(true);
    const rebound = await context.web.page({ url: web.binding.url + '#changed', targetId: web.binding.targetId });
    await expect(rebound.getByTestId('web-result'), 'reboundResult').toHaveText('Submitted: ' + texts[2]);
    const reboundFrame = await rebound.frame('#frame', 'about:srcdoc');
    const reboundShadow = await rebound.shadow('#shadow');
    await expect(reboundFrame.getByTestId('frame-button'), 'reboundFrame').toHaveText('Frame done');
    await expect(reboundShadow.getByTestId('shadow-button'), 'reboundShadow').toHaveText('Shadow done');

    const returned = await context.agent.act('从 Hybrid form 返回测试 App 首页，然后找到计数按钮并再点击一次，将 Tap count: 3 变为 Tap count: 4。不要重启或退出 App，不改输入框和开关。', {
      decisionSource: 'model', allowVision: false,
      until: [{ selector: { id: 'vilox-counter' }, condition: 'text', expected: 'Tap count: 4' }],
    });
    await expect(returned.status, 'returnGoalCompleted').toEqual('completed');
    await expect(returned.inputs.length >= 2, 'returnGoalInputs').toEqual(true);
    await context.testInfo.attach('model-return-native', { contentType: 'application/json', body: JSON.stringify(returned) });
    await expect(counter, 'counterFour').toHaveText('Tap count: 4');
    await expect(await native.inputValue(), 'preservedInput').toEqual(original);
    await expect(context.ui.locator({ id: 'vilox-submitted' }), 'preservedSubmitted').toHaveText('Submitted: ' + original);
    await toggle.scrollIntoViewIfNeeded();
    await expect(toggle, 'preservedToggle').toBeChecked();
    const dialogResult = context.ui.locator({ id: 'vilox-dialog-result' });
    await dialogResult.scrollIntoViewIfNeeded({ direction: 'down' });
    await expect(dialogResult, 'preservedDialog').toHaveText('Dialog confirmations: 2');
    await native.scrollIntoViewIfNeeded({ direction: 'down' });
    await native.fill('原生链路仍可用');
    await expect(context.ui.locator({ id: 'vilox-echo' }), 'nativeAfterWeb').toHaveText('Value: 原生链路仍可用');
  } finally {
    await context.app.terminate();
  }
});
