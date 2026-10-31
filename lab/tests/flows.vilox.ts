import { expect, test, type TestContext } from '@vilox/test';
import { backendState, id, open, recovery } from './lab';

// Network, hybrid, lifecycle and business-flow traps. Backend assertions use
// /qa/state filtered by the per-attempt run id.

test('网络：REST、WebSocket、SSE 各一屏且后端确实收到', {
  recovery, requires: { rest: 'ui', ws: 'ui', sse: 'ui', backend: 'value' },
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

test('网络：gRPC 与 HTTP/2 走 h2c', {
  recovery, platforms: ['android'], requires: { grpc: 'ui', h2: 'ui' },
}, async context => {
  await open(context, 'network');
  await id(context, 'lab-net-grpc').click();
  await expect(id(context, 'lab-net-grpc-result'), 'grpc').toHaveText('gRPC: hello');
  await id(context, 'lab-net-h2').click();
  await expect(id(context, 'lab-net-h2-result'), 'h2').toHaveText('HTTP/2: HTTP/2.0');
});

test('网络：慢请求靠状态等待，不写睡眠', {
  recovery, requires: { slow: 'ui' },
}, async context => {
  await open(context, 'network');
  await id(context, 'lab-net-slow').click();
  await expect(id(context, 'lab-net-slow-result'), 'slow').toHaveText('Slow: done');
});

test('网络：失败后显示重试，重试成功且后端收到两次', {
  recovery, requires: { failed: 'ui', retried: 'ui', backend: 'value' },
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
  recovery, requires: { dropped: 'ui' },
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

test('混合页：网页表单、跨域 iframe、网页跳回原生', {
  recovery, platforms: ['android'], timeoutMs: 180000,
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
  const frame = await page.frame('#lab-web-frame', '/web/frame');
  await frame.locator('#lab-frame-button').click();
  await expect(frame.locator('#lab-frame-result'), 'frame').toHaveText('Frame clicks: 1');
  await page.locator('#lab-web-to-native').click();
  await expect(id(context, 'lab-hybrid-native-result'), 'native').toHaveText('From web: web');
});

test('生命周期：前后台切换计数，冷启动计数递增', {
  recovery, requires: { resumed: 'ui', cold: 'value' },
}, async context => {
  await open(context, 'lifecycle');
  const before = await id(context, 'lab-life-cold').textContent();
  await context.app.background(1000);
  await expect(id(context, 'lab-life-resumes'), 'resumed').toHaveText('Resumes: 1');
  await context.app.terminate();
  await context.app.launch({ arguments: { labRenderDelay: 'off' } });
  await id(context, 'lab-nav-lifecycle').scrollIntoViewIfNeeded({ direction: 'up' });
  await id(context, 'lab-nav-lifecycle').click();
  const n = Number(/Cold starts: (\d+)/.exec(before ?? '')?.[1] ?? NaN);
  await expect(await id(context, 'lab-life-cold').textContent(), 'cold').toEqual('Cold starts: ' + (n + 1));
});

test('生命周期：崩溃按钮后可冷启动恢复', {
  recovery: { max: 0, baseline: 'beforeEach' }, requires: { relaunched: 'ui' },
}, async context => {
  await open(context, 'lifecycle');
  // The tap may report success or a lost process depending on platform timing;
  // the proof is that the next launch is a working cold start. Asserting the
  // crash itself needs an Engine crash-detection signal (not in the API yet).
  try { await id(context, 'lab-life-crash').click(); } catch { /* process died mid-tap */ }
  await context.app.launch({ arguments: { labRenderDelay: 'off' } });
  await expect(id(context, 'lab-nav-lifecycle'), 'relaunched').toBeVisible();
});

test('业务流：浏览、详情、加购、下单、订单列表，后端有订单', {
  recovery, timeoutMs: 180000,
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
  await id(context, 'lab-order-success').waitFor(30000);
  const state = await backendState(context, run);
  if (state.orders.length !== 1) throw new Error('LAB_ORDER_NOT_RECEIVED');
  const orderId = state.orders[0].id;
  await expect(id(context, 'lab-order-success'), 'placed').toHaveText('Order ' + orderId + ' placed');
  await id(context, 'lab-back').click();
  await id(context, 'lab-orders-open').click();
  await expect(id(context, 'lab-order-' + orderId), 'listed').toHaveText(orderId + ' · ¥23.80');
  await expect(state.orders[0].totalCents, 'backend').toEqual(2380);
});
