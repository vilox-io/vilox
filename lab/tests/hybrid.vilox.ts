import { expect, test, type TestContext } from '@vilox/test';
import { deviceBackendURL, id, open } from './lab';

async function hybridPage(context: TestContext) {
  const target = await context.agent.waitFor(async () => {
    const matches = (await context.web.targets()).filter(t => t.title === 'Vilox Lab Hybrid');
    if (matches.length > 1) throw new Error('LAB_HYBRID_TARGET_AMBIGUOUS');
    return matches[0] ?? false;
  }, { projection: 'none', timeoutMs: context.timeouts.remainingMs() });
  return context.web.page({ url: target.url, targetId: target.targetId });
}

test('Web 准入：disabled 与 aria-disabled 在输入前拒绝，两个普通点击处理器均未调用', {
  requires: {
    disabled: { source: 'ui', sourceStrength: 'dom-tree' },
    ariaDisabled: { source: 'ui', sourceStrength: 'dom-tree' }, refused: 'value',
    untouched: { source: 'ui', sourceStrength: 'dom-tree' },
  },
}, async context => {
  await open(context, 'hybrid');
  await id(context, 'lab-hybrid-open-web').click();
  const page = await hybridPage(context);
  await expect(page.locator('#lab-web-disabled'), 'disabled').toBeDisabled();
  await expect(page.locator('#lab-web-aria-disabled'), 'ariaDisabled').toBeDisabled();
  let rejected = 0;
  for (const name of ['lab-web-disabled', 'lab-web-aria-disabled']) {
    try { await page.locator('#' + name).click(); }
    catch (error) {
      if (!(error instanceof Error) || error.message !== 'WEB_TARGET_NOT_ACTIONABLE') throw error;
      rejected++;
    }
  }
  await expect(rejected, 'refused').toEqual(2);
  await expect(page.locator('#lab-web-disabled-count'), 'untouched').toHaveText('Disabled taps: 0');
});

test('Web URL 绑定：同文档 URL 变化拒绝旧绑定，重新绑定仍保留原内容', {
  requires: { original: { source: 'ui', sourceStrength: 'dom-tree' }, stale: 'value',
    retained: { source: 'ui', sourceStrength: 'dom-tree' } },
}, async context => {
  await open(context, 'hybrid');
  await id(context, 'lab-hybrid-open-web').click();
  const page = await hybridPage(context);
  await page.locator('#lab-web-name').fill('same document Ω🙂');
  await page.locator('#lab-web-submit').click();
  await expect(page.locator('#lab-web-result'), 'original').toHaveText('Hello, same document Ω🙂');
  await page.locator('#lab-web-change-url').click();
  let rejected = false;
  try { await page.locator('#lab-web-result').textContent(); }
  catch (error) {
    if (!(error instanceof Error) || error.message !== 'WEBVIEW_DOCUMENT_UNAVAILABLE') throw error;
    rejected = true;
  }
  await expect(rejected, 'stale').toEqual(true);
  const current = await context.web.page({ url: page.binding.url + '#changed', targetId: page.binding.targetId });
  await expect(current.locator('#lab-web-result'), 'retained').toHaveText('Hello, same document Ω🙂');
});

test('Web 文档生命周期：真实导航重新绑定新文档，不继承旧表单状态', {
  timeoutMs: 120000,
  requires: { old: { source: 'ui', sourceStrength: 'dom-tree' },
    generation: { source: 'ui', sourceStrength: 'dom-tree' },
    fresh: { source: 'ui', sourceStrength: 'dom-tree' } },
}, async context => {
  await open(context, 'hybrid');
  await id(context, 'lab-hybrid-open-web').click();
  const page = await hybridPage(context);
  await page.locator('#lab-web-name').fill('old document Ω🙂');
  await page.locator('#lab-web-submit').click();
  await expect(page.locator('#lab-web-result'), 'old').toHaveText('Hello, old document Ω🙂');
  await page.locator('#lab-web-navigate').click();
  const target = await context.agent.waitFor(async () => {
    const targets = (await context.web.targets()).filter(value => value.targetId === page.binding.targetId &&
      new URL(value.url).searchParams.get('generation') === 'next');
    return targets.length === 1 ? targets[0] : false;
  }, { projection: 'none' });
  const current = await context.web.page({ url: target.url, targetId: target.targetId });
  await expect(current.locator('#lab-web-generation'), 'generation').toHaveText('Document: next');
  await expect(current.locator('#lab-web-name'), 'fresh').toHaveValue('');
});

test('混合渲染：Web Canvas、Shadow DOM、Tab 和异步内容各自保留状态', {
  requires: {
    canvas: { source: 'ui', sourceStrength: 'dom-tree' },
    shadow: { source: 'ui', sourceStrength: 'dom-tree' },
    tab: { source: 'ui', sourceStrength: 'dom-tree' },
    dynamic: { source: 'ui', sourceStrength: 'dom-tree' },
    image: { source: 'ui', sourceStrength: 'dom-tree' },
  },
}, async context => {
  await open(context, 'hybrid');
  await id(context, 'lab-hybrid-open-web').click();
  const page = await hybridPage(context);
  await page.locator('#lab-web-canvas').click();
  await expect(page.locator('#lab-web-canvas-result'), 'canvas').toHaveText('Canvas taps: 1');
  const shadow = await page.shadow('#lab-web-shadow');
  await shadow.locator('#lab-shadow-button').click();
  await expect(shadow.locator('#lab-shadow-result'), 'shadow').toHaveText('Shadow taps: 1');
  await page.locator('#lab-web-tab-1').click();
  await expect(page.locator('#lab-web-tab-result'), 'tab').toHaveText('Tab: 1');
  await page.locator('#lab-web-load').click();
  await expect(page.locator('#lab-web-item-count'), 'dynamic').toHaveText('Items: 6');
  await expect(page.locator('#lab-web-image-state'), 'image').toHaveText('Image: ready');
});

test('混合页：网页表单、跨域 iframe、网页跳回原生', {
  timeoutMs: 180000,
  requires: {
    origin: { source: 'ui', sourceStrength: 'dom-tree' }, hello: { source: 'ui', sourceStrength: 'dom-tree' },
    frame: { source: 'ui', sourceStrength: 'dom-tree' }, native: 'ui',
  },
}, async context => {
  await open(context, 'hybrid');
  await id(context, 'lab-hybrid-open-web').click();
  const page = await hybridPage(context);
  await expect(page.locator('#lab-web-origin'), 'origin').toHaveText('Opened from: native');
  await page.locator('#lab-web-name').fill('小明🙂');
  await page.locator('#lab-web-submit').click();
  await expect(page.locator('#lab-web-result'), 'hello').toHaveText('Hello, 小明🙂');
  // Cross-origin iframe served by lab/server; the URL binds the frame identity.
  const frame = await page.frame('#lab-web-frame', deviceBackendURL(context, '/web/frame'));
  await frame.locator('#lab-frame-button').click();
  await expect(frame.locator('#lab-frame-result'), 'frame').toHaveText('Frame clicks: 1');
  await page.locator('#lab-web-to-native').click();
  await expect(id(context, 'lab-hybrid-native-result'), 'native').toHaveText('From web: web');
});

test('混合上下文：模型打开网页，frame 与 shadow 隔离，返回后保留原生输入和选择', {
  timeoutMs: 180000,
  requires: {
    goal: 'value', inputs: 'value', background: 'ui',
    form: { source: 'ui', sourceStrength: 'dom-tree' },
    frame: { source: 'ui', sourceStrength: 'dom-tree' },
    isolated: { source: 'ui', sourceStrength: 'dom-tree' },
    shadow: { source: 'ui', sourceStrength: 'dom-tree' },
    parent: { source: 'ui', sourceStrength: 'dom-tree' },
    returnGoal: 'value', returnInputs: 'value', counter: 'ui', note: 'value', selected: 'ui',
  },
}, async context => {
  await open(context, 'hybrid');
  await id(context, 'lab-hybrid-note').fill('bridge Ω🙂');
  await context.ui.key('Enter');
  await id(context, 'lab-hybrid-counter').click();
  await id(context, 'lab-hybrid-counter').click();
  await id(context, 'lab-hybrid-toggle').check();
  await context.app.background(1000);
  await expect(context.ui.locator({ text: 'Native taps: 2' }), 'background').toBeVisible();
  const goal = await context.agent.act('在当前 Hybrid 页面打开网页。保留原生表单和选择，不退出或重启 App。', {
    decisionSource: 'model', allowVision: false,
    until: [{ selector: { id: 'lab-hybrid-close-web' }, condition: 'visible', expected: true }],
  });
  await expect(goal.status, 'goal').toEqual('completed');
  await expect(goal.inputs.length > 0, 'inputs').toEqual(true);
  await context.testInfo.attach('model-open-web', { contentType: 'application/json', body: JSON.stringify(goal) });
  const page = await hybridPage(context);
  await page.locator('#lab-web-name').fill('native ↔ web Ω🙂');
  await page.locator('#lab-web-submit').click();
  await expect(page.locator('#lab-web-result'), 'form').toHaveText('Hello, native ↔ web Ω🙂');
  const frame = await page.frame('#lab-web-frame', deviceBackendURL(context, '/web/frame'));
  const shadow = await page.shadow('#lab-web-shadow');
  await frame.locator('#lab-frame-button').click();
  await expect(frame.locator('#lab-frame-result'), 'frame').toHaveText('Frame clicks: 1');
  await expect(shadow.locator('#lab-shadow-result'), 'isolated').toHaveText('Shadow taps: 0');
  await shadow.locator('#lab-shadow-button').click();
  await expect(shadow.locator('#lab-shadow-result'), 'shadow').toHaveText('Shadow taps: 1');
  await expect(page.locator('#lab-web-result'), 'parent').toHaveText('Hello, native ↔ web Ω🙂');
  const returned = await context.agent.act('关闭当前网页，返回当前 Hybrid 原生页面，然后把 Native taps: 2 的计数按钮再点一次，变为 Native taps: 3。保留原生输入和开关，不退出或重启 App。', {
    decisionSource: 'model', allowVision: false,
    until: [{ selector: { text: 'Native taps: 3' }, condition: 'visible', expected: true }],
  });
  await expect(returned.status, 'returnGoal').toEqual('completed');
  await expect(returned.inputs.length >= 2, 'returnInputs').toEqual(true);
  await context.testInfo.attach('model-return-native', { contentType: 'application/json', body: JSON.stringify(returned) });
  await expect(context.ui.locator({ text: 'Native taps: 3' }), 'counter').toBeVisible();
  await expect(await id(context, 'lab-hybrid-note').inputValue(), 'note').toEqual('bridge Ω🙂');
  await expect(id(context, 'lab-hybrid-toggle'), 'selected').toBeChecked();
});
