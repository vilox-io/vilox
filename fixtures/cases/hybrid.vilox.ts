import { expect, test, type TestContext, type WebPage } from '@vilox/test';

const dom = { source: 'ui' as const, sourceStrength: 'dom-tree' };

test.beforeEach(async ({ app }) => { await app.terminate(); await app.launch(); });

async function hybrid(context: TestContext): Promise<WebPage> {
  const entry = context.ui.locator({ id: 'vilox-open-hybrid' });
  await entry.scrollIntoViewIfNeeded();
  await entry.click();
  const target = await context.agent.waitFor(async () => {
    const targets = (await context.web.targets()).filter(target => target.title === 'Vilox hybrid Demo');
    if (targets.length > 1) throw new Error('DEMO_HYBRID_TARGET_AMBIGUOUS');
    return targets[0] ?? false;
  }, { projection: 'none' });
  return context.web.page({ url: target.url, targetId: target.targetId });
}

test('Hybrid 表单通过真实 DOM 输入并回读', {
  recovery: { max: 1, baseline: "beforeEach" }, requires: { input: dom, result: dom },
}, async context => {
  const page = await hybrid(context);
  await page.getByTestId('web-name').fill('Vilox');
  await expect(page.getByTestId('web-name'), 'input').toHaveValue('Vilox');
  await page.getByTestId('web-submit').click();
  await expect(page.getByTestId('web-result'), 'result').toHaveText('Submitted: Vilox');
});

test('Hybrid frame 与 shadow root 独立绑定', {
  recovery: { max: 1, baseline: "beforeEach" }, requires: { frame: dom, shadow: dom, parent: dom },
}, async context => {
  const page = await hybrid(context);
  const frame = await page.frame('#frame', 'about:srcdoc');
  await frame.getByTestId('frame-button').click();
  await expect(frame.getByTestId('frame-button'), 'frame').toHaveText('Frame done');
  const shadow = await page.shadow('#shadow');
  await shadow.getByTestId('shadow-button').click();
  await expect(shadow.getByTestId('shadow-button'), 'shadow').toHaveText('Shadow done');
  await expect(page.getByTestId('web-result'), 'parent').toHaveText('Submitted: ');
});

test('Hybrid 禁用控件在发送输入前拒绝', {
  recovery: { max: 1, baseline: "beforeEach" }, requires: { disabled: dom, ariaDisabled: dom, refused: 'value' },
}, async context => {
  const page = await hybrid(context);
  await expect(page.getByTestId('web-disabled'), 'disabled').toBeDisabled();
  await expect(page.getByTestId('web-aria-disabled'), 'ariaDisabled').toBeDisabled();
  let rejected = 0;
  for (const field of [page.getByTestId('web-disabled'), page.getByTestId('web-aria-disabled')]) {
    try { await field.click(); }
    catch (error) {
      if (!(error instanceof Error) || error.message !== 'WEB_TARGET_NOT_ACTIONABLE') throw error;
      rejected++;
    }
  }
  await expect(rejected, 'refused').toEqual(2);
});
