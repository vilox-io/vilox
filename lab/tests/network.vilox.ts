import { expect, test } from '@vilox/test';
import { backendState, id, open } from './lab';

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
  network: { transport: 'tls', protocol: 'http2' },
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
