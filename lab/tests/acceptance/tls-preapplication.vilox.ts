import { expect, test } from '@vilox/test';
import { randomUUID } from 'node:crypto';
import { DEVICE_ORIGIN, HOST_ORIGIN, backendState, id, launchArguments, open } from '../lab';

interface Preparation {
  instance: string;
  untrustedTlsOrigins: string[];
}

test.afterEach(async context => { await context.app.terminate(); });

test('TLS 资格：不受信任上游在应用数据前被拒绝，后续请求按录制边界计数', {
  platforms: ['android', 'ios', 'harmony'], runtimeKinds: ['simulator', 'physical'], retry: 0, timeoutMs: 180000,
  requires: { tlsError: 'ui', tlsBackendZero: 'value', httpResult: 'ui',
    httpBackendOnce: 'value', recording: 'value', httpOnce: 'network' },
}, async context => {
  const prepared = await context.backend.get<Preparation>('/qa/preparation', { origin: HOST_ORIGIN });
  const tlsOrigin = prepared.untrustedTlsOrigins?.[0];
  if (!tlsOrigin || new URL(tlsOrigin).protocol !== 'https:') {
    throw new Error('TLS_PREAPPLICATION_FIXTURE_REQUIRED');
  }
  const tlsRun = randomUUID();
  await context.app.terminate();
  const args = await launchArguments(context, tlsRun, 'off');
  // Engine 代理解密后的上游证书不受信任，应在 application data 之前拒绝；
  // App 本身只使用系统/用户证书，不接收任何 lab-server 私有证书材料。
  await context.app.launch({ arguments: { ...args, labServer: tlsOrigin,
    labServerInstance: prepared.instance } });
  await id(context, 'lab-nav-network').scrollIntoViewIfNeeded({ direction: 'up' });
  await id(context, 'lab-nav-network').click();
  await id(context, 'lab-net-rest').click();
  const tlsResult = id(context, 'lab-net-rest-result');
  await tlsResult.waitFor();
  const observed = await tlsResult.textContent();
  await context.testInfo.attach('tls-preapplication-trigger', { contentType: 'application/json',
    body: JSON.stringify({ tlsRun, origin: tlsOrigin, observed }) });
  if (observed !== 'REST: network error') {
    throw new Error('TLS_PREAPPLICATION_BRANCH_NOT_COVERED: expected untrusted-certificate rejection; observed ' + observed);
  }
  await expect(tlsResult, 'tlsError').toHaveText('REST: network error');
  await expect((await backendState(context, tlsRun)).counts['GET /api/items'] ?? 0, 'tlsBackendZero').toEqual(0);

  // Start a fresh recording after the TLS attempt has ended. The captured
  // request must be attributed only to this normal run and this recording.
  const host = new URL(DEVICE_ORIGIN).hostname;
  const recording = await context.net.record({ match: { host } });
  const httpRun = await open(context, 'network', { renderDelay: 'off' });
  await id(context, 'lab-net-rest').click();
  await expect(id(context, 'lab-net-rest-result'), 'httpResult').toHaveText('REST: Item 0, Item 1, Item 2');
  await expect((await backendState(context, httpRun)).counts['GET /api/items'] ?? 0, 'httpBackendOnce').toEqual(1);
  const closed = await recording.stop();
  await expect(closed.state, 'recording').toEqual('complete');
  await expect(context.net.request({ host, method: 'GET', path: '/api/items',
    headers: { 'X-Lab-Run': httpRun } }), 'httpOnce')
    .toHaveBeenCalled({ recordingId: closed.recordingId, times: 1 });
  await context.testInfo.attach('tls-preapplication-recording', { contentType: 'application/json',
    body: JSON.stringify({ tlsRun, httpRun, recording: closed, postRejectionRecordingVerified: true }) });
});
