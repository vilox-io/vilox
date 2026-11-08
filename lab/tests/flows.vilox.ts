import { expect, test, type TestContext } from '@vilox/test';
import { backendState, deviceBackendURL, id, launchArguments, open } from './lab';

// Network, hybrid, lifecycle and business-flow traps. Backend assertions use
// /qa/state filtered by the per-attempt run id.

test('网络：REST、WebSocket、SSE 各一屏且后端确实收到', {
  requires: { rest: 'ui', ws: 'ui', sse: 'ui', backend: 'value' },
}, async context => {
  const run = await open(context, 'network');
  await id(context, 'lab-net-rest').click();
  await expect(id(context, 'lab-net-rest-result'), 'rest').toHaveText('REST: Item 0, Item 1, Item 2');
  await id(context, 'lab-net-ws').click();
  await expect(id(context, 'lab-net-ws-result'), 'ws').toHaveText('WebSocket: echo:ping');
  await id(context, 'lab-net-sse').click();
  await expect(id(context, 'lab-net-sse-result'), 'sse').toHaveText('SSE: tick-1,tick-2,tick-3');
  const state = await backendState(context, run);
  await expect({
    rest: state.counts['GET /api/items'] ?? 0,
    ws: state.counts['GET /api/ws'] ?? 0,
    sse: state.counts['GET /api/sse'] ?? 0,
  }, 'backend').toEqual({ rest: 1, ws: 1, sse: 1 });
});

test('网络：HTTP/2 实际协议与 gRPC 完整响应状态', {
  requires: { h2: 'ui', backend: 'value', grpc: 'ui' },
}, async context => {
  const run = await open(context, 'network');
  await id(context, 'lab-net-h2').click();
  await expect(id(context, 'lab-net-h2-result'), 'h2').toHaveText('HTTP/2: HTTP/2.0');
  const state = await backendState(context, run);
  await expect(state.requests.filter(r => r.path === '/api/proto').map(r => r.proto), 'backend')
    .toEqual(['HTTP/2.0']);
  await id(context, 'lab-net-grpc').click();
  await expect(id(context, 'lab-net-grpc-result'), 'grpc').toHaveText('gRPC: hello');
});

test('网络：慢请求靠状态等待，不写睡眠', {
  requires: { slow: 'ui' },
}, async context => {
  await open(context, 'network');
  await id(context, 'lab-net-slow').click();
  await expect(id(context, 'lab-net-slow-result'), 'slow').toHaveText('Slow: done');
});

test('网络：失败后显示重试，重试成功且后端收到两次', {
  requires: { failed: 'ui', retried: 'ui', backend: 'value' },
}, async context => {
  const run = await open(context, 'network');
  await id(context, 'lab-net-fail').click();
  await expect(id(context, 'lab-net-error'), 'failed').toHaveText('Failed: 503');
  await id(context, 'lab-net-retry').click();
  await expect(id(context, 'lab-net-retry-result'), 'retried').toHaveText('Retry: ok');
  const state = await backendState(context, run);
  await expect(state.counts['GET /api/flaky'] ?? 0, 'backend').toEqual(2);
});

test('网络：服务端断连显示网络错误', {
  requires: { dropped: 'ui' },
}, async context => {
  await open(context, 'network');
  await id(context, 'lab-net-drop').click();
  await expect(id(context, 'lab-net-drop-result'), 'dropped').toHaveText('Drop: network error');
});

async function hybridPage(context: TestContext) {
  const target = await context.agent.waitFor(async () => {
    const matches = (await context.web.targets()).filter(t => t.title === 'Vilox Lab Hybrid');
    if (matches.length > 1) throw new Error('LAB_HYBRID_TARGET_AMBIGUOUS');
    return matches[0] ?? false;
  }, { projection: 'none' });
  return context.web.page({ url: target.url, targetId: target.targetId });
}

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

test('生命周期：前后台切换计数，冷启动计数递增', {
  requires: { resumed: 'ui', cold: 'value' },
}, async context => {
  const run = await open(context, 'lifecycle');
  const args = await launchArguments(context, run);
  const before = await id(context, 'lab-life-cold').textContent();
  await context.app.background(1000);
  await expect(id(context, 'lab-life-resumes'), 'resumed').toHaveText('Resumes: 1');
  await context.app.terminate();
  await context.app.launch({ arguments: args });
  await id(context, 'lab-nav-lifecycle').scrollIntoViewIfNeeded({ direction: 'up' });
  await id(context, 'lab-nav-lifecycle').click();
  const n = Number(/Cold starts: (\d+)/.exec(before ?? '')?.[1] ?? NaN);
  await expect(await id(context, 'lab-life-cold').textContent(), 'cold').toEqual('Cold starts: ' + (n + 1));
});

test('生命周期：崩溃触发后以新的进程代际恢复', {
  requires: { generation: 'value', crashSource: 'ui', relaunched: 'ui' },
}, async context => {
  const run = await open(context, 'lifecycle');
  const args = await launchArguments(context, run);
  const before = await id(context, 'lab-life-process').textContent();
  if (!before?.startsWith('Process: ')) throw new Error('LAB_PROCESS_EVIDENCE_UNAVAILABLE');
  // Unknown/failed input remains a failure; no catch-all can turn it into a pass.
  await id(context, 'lab-life-crash').click();
  await context.app.launch({ arguments: args });
  await id(context, 'lab-nav-lifecycle').scrollIntoViewIfNeeded({ direction: 'up' });
  await id(context, 'lab-nav-lifecycle').click();
  const after = await id(context, 'lab-life-process').textContent();
  await expect(Boolean(after?.startsWith('Process: ') && after !== before), 'generation').toEqual(true);
  await expect(id(context, 'lab-life-crash-source'), 'crashSource').toHaveText('Crash source: ' + before.slice('Process: '.length));
  await expect(id(context, 'lab-life-cold'), 'relaunched').toBeVisible();
});

test('业务流：浏览、详情、加购、下单、订单列表，后端有订单', {
  timeoutMs: 180000,
  requires: { price: 'ui', badge: 'ui', total: 'ui', placed: 'ui', listed: 'ui', backend: 'value' },
}, async context => {
  const run = await open(context, 'shop');
  const product = id(context, 'lab-product-p03');
  await product.scrollIntoViewIfNeeded({ container: id(context, 'lab-shop-list') });
  await product.click();
  await expect(id(context, 'lab-detail-price'), 'price').toHaveText('¥11.90');
  await id(context, 'lab-detail-add').click();
  await id(context, 'lab-detail-add').click();
  await expect(id(context, 'lab-cart-badge'), 'badge').toHaveText('Cart: 2');
  await id(context, 'lab-cart-open').click();
  await expect(id(context, 'lab-cart-total'), 'total').toHaveText('Total: ¥23.80');
  await id(context, 'lab-cart-checkout').click();
  // Wait on the UI confirmation first so the backend read cannot race the POST.
  await id(context, 'lab-order-success').waitFor({ timeoutMs: 30000 });
  const state = await backendState(context, run);
  if (state.orders.length !== 1) throw new Error('LAB_ORDER_NOT_RECEIVED');
  const orderId = state.orders[0].id;
  await expect(id(context, 'lab-order-success'), 'placed').toHaveText('Order ' + orderId + ' placed');
  await id(context, 'lab-back').click();
  await id(context, 'lab-orders-open').click();
  await expect(id(context, 'lab-order-' + orderId), 'listed').toHaveText(orderId + ' · ¥23.80');
  await expect(state.orders[0].totalCents, 'backend').toEqual(2380);
});
