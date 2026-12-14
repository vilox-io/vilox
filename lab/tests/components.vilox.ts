import { expect, test, type TestContext } from '@vilox/test';
import { randomUUID } from 'node:crypto';
import { id, launchArguments, open } from './lab';

// Deterministic interaction/decoder checks. Screenshots are retained evidence,
// not an assertion that the displayed pixels match a baseline or model verdict.
async function capture(context: TestContext, target: string, name: string) {
  const locator = id(context, target);
  await locator.waitFor();
  const body = await locator.screenshot();
  await context.testInfo.attach(name, { contentType: 'image/png', body });
}

async function seek(context: TestContext, target: string, container: string, direction: 'up' | 'down' = 'up') {
  const locator = id(context, target);
  await locator.scrollIntoViewIfNeeded({ container: id(context, container), direction });
  return locator;
}

test('自绘：原生画布嵌入声明式 UI，点击与重置保留画面证据', {
  network: { proxyOptional: true },
  requires: { tapped: 'ui', reset: 'ui' },
}, async context => {
  await open(context, 'render');
  await capture(context, 'lab-render-surface', 'custom-surface-before');
  await id(context, 'lab-render-surface').click();
  await expect(id(context, 'lab-render-taps'), 'tapped').toHaveText('Custom taps: 1');
  await capture(context, 'lab-render-surface', 'custom-surface-after');
  await id(context, 'lab-render-reset').click();
  await expect(id(context, 'lab-render-taps'), 'reset').toHaveText('Custom taps: 0');
});

test('自绘：双图审查使用同次运行的点击前后观察', {
  network: { proxyOptional: true },
  requires: {
    before: 'ui', after: 'ui',
    comparison: { source: 'visual', sourceStrength: 'model-review' },
  },
}, async context => {
  await open(context, 'render');
  await expect(id(context, 'lab-render-taps'), 'before').toHaveText('Custom taps: 0');
  const reference = await context.ui.observe({ projection: 'combined' }) as { obsId: string };
  await id(context, 'lab-render-surface').click();
  await expect(id(context, 'lab-render-taps'), 'after').toHaveText('Custom taps: 1');
  const current = await context.ui.observe({ projection: 'combined' }) as { obsId: string };
  await context.agent.check(
    'Compare the supplied REFERENCE and CURRENT screenshots. Both must show the Vilox Lab custom rendering page. ' +
    'The visible Custom taps counter must change from 0 in REFERENCE to 1 in CURRENT. ' +
    'Cite both screenshots. If either counter cannot be read, keep the comparison unverified.',
    'comparison', { observations: {
      current: { observationId: current.obsId },
      reference: { observationId: reference.obsId },
    } },
  );
});

test('组合控件：Tab、图片 Banner 与 BottomSheet 切换后保留状态', {
  network: { proxyOptional: true },
  requires: { tab: 'ui', banner: 'ui', sheet: 'ui', tabPreserved: 'ui', bannerPreserved: 'ui' },
}, async context => {
  await open(context, 'components');
  await id(context, 'lab-components-tab-1').click();
  await expect(id(context, 'lab-components-tab-result'), 'tab').toHaveText('Tab: 1');
  await (await seek(context, 'lab-banner-next', 'lab-components-scroll')).click();
  await expect(id(context, 'lab-banner-result'), 'banner').toHaveText('Banner: 1');
  await (await seek(context, 'lab-components-open-sheet', 'lab-components-scroll')).click();
  await id(context, 'lab-components-sheet-option-1').click();
  await seek(context, 'lab-components-sheet-result', 'lab-components-scroll');
  await expect(id(context, 'lab-components-sheet-result'), 'sheet').toHaveText('Sheet: Option 1');
  await seek(context, 'lab-components-tab-result', 'lab-components-scroll', 'down');
  await expect(id(context, 'lab-components-tab-result'), 'tabPreserved').toHaveText('Tab: 1');
  await seek(context, 'lab-banner-result', 'lab-components-scroll');
  await expect(id(context, 'lab-banner-result'), 'bannerPreserved').toHaveText('Banner: 1');
});

test('动态组件：真实异步追加后切 Tab，已加载内容不丢失', {
  network: { proxyOptional: true },
  requires: { loaded: 'ui', retained: 'ui' },
}, async context => {
  await open(context, 'components');
  await (await seek(context, 'lab-components-load', 'lab-components-scroll')).click();
  await seek(context, 'lab-components-items', 'lab-components-scroll');
  await expect(id(context, 'lab-components-items'), 'loaded').toHaveText('Items: 6');
  await (await seek(context, 'lab-components-tab-1', 'lab-components-scroll', 'down')).click();
  await id(context, 'lab-components-tab-0').click();
  await seek(context, 'lab-components-items', 'lab-components-scroll');
  await expect(id(context, 'lab-components-items'), 'retained').toHaveText('Items: 6');
});

test('图片：真实解码失败后可以重新加载同一份本地 PNG', {
  network: { proxyOptional: true },
  requires: { ready: 'ui', failed: 'ui', recovered: 'ui' },
}, async context => {
  await open(context, 'media');
  await expect(id(context, 'lab-media-image-state'), 'ready').toHaveText('Image: ready');
  await capture(context, 'lab-media-image', 'decoded-image');
  await id(context, 'lab-media-image-break').click();
  await expect(id(context, 'lab-media-image-state'), 'failed').toHaveText('Image: error');
  await id(context, 'lab-media-image-load').click();
  await expect(id(context, 'lab-media-image-state'), 'recovered').toHaveText('Image: ready');
});

test('视频：真实本地 H264 播放进度前进，暂停得到原生播放器状态', {
  network: { proxyOptional: true },
  requires: { ready: 'ui', playing: 'ui', progressed: 'ui', paused: 'ui' },
}, async context => {
  await open(context, 'media');
  await seek(context, 'lab-media-video-state', 'lab-media-scroll');
  await expect(id(context, 'lab-media-video-state'), 'ready').toHaveText('Video: ready');
  await id(context, 'lab-media-play').click();
  await expect(id(context, 'lab-media-video-state'), 'playing').toHaveText('Video: playing');
  await expect(id(context, 'lab-media-progress'), 'progressed').toHaveText('Video progress: started');
  await id(context, 'lab-media-pause').click();
  await expect(id(context, 'lab-media-video-state'), 'paused').toHaveText('Video: paused');
});

test('应用内闪屏：可跳过并显示启动后的内容', {
  network: { proxyOptional: true },
  requires: { showing: 'ui', skipped: 'ui', content: 'ui' },
}, async context => {
  await open(context, 'startup');
  await id(context, 'lab-startup-start').click();
  await expect(id(context, 'lab-startup-overlay'), 'showing').toBeVisible();
  await id(context, 'lab-startup-skip').click();
  await expect(id(context, 'lab-startup-state'), 'skipped').toHaveText('Startup: skipped');
  await expect(id(context, 'lab-startup-content'), 'content').toBeVisible();
});

test('应用内闪屏：自动完成以状态为准，不在用例里睡眠', {
  network: { proxyOptional: true },
  requires: { completed: 'ui', content: 'ui' },
}, async context => {
  await open(context, 'startup');
  await id(context, 'lab-startup-start').click();
  await expect(id(context, 'lab-startup-state'), 'completed').toHaveText('Startup: completed');
  await expect(id(context, 'lab-startup-content'), 'content').toBeVisible();
});

test('应用内闪屏：从真实冷启动入口进入，完成后内容可交互', {
  network: { proxyOptional: true },
  requires: { startedFromLaunch: 'ui', content: 'ui' },
}, async context => {
  const args = await launchArguments(context, randomUUID(), 'off');
  await context.app.terminate();
  await context.app.launch({ arguments: { ...args, labStartup: 'on' } });
  await expect(id(context, 'lab-startup-state'), 'startedFromLaunch').toHaveText('Startup: completed');
  await expect(id(context, 'lab-startup-content'), 'content').toBeVisible();
});
