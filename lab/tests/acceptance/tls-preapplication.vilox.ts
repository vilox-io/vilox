import { expect, runtime, test, type TestContext } from '@vilox/test';
import { randomUUID } from 'node:crypto';
import { backendState, id, launchArguments, open } from '../lab';

interface QualificationPreparation {
  serverInstance: string;
  deviceId: string;
  httpOrigin: string;
  tlsRoute: { routeId: string; deviceOrigin: string; hostOrigin: string; state: string; proofRef: string };
}

test.afterEach(async context => { await context.app.terminate(); });

test('TLS 资格：原始握手 alert 空 application 域与历史录制边界重验', {
  platforms: ['harmony'], runtimeKinds: ['simulator'], retry: 0, timeoutMs: 180000,
  network: { environment: {} },
  requires: { tlsError: 'ui', tlsBackendZero: 'value', httpResult: 'ui',
    httpBackendOnce: 'value', recording: 'value', httpOnce: 'network' },
}, async context => {
  const prepared = runtime().projectConfig?.tlsPreapplicationQualification as QualificationPreparation | undefined;
  if (!prepared || prepared.deviceId !== context.deviceId || prepared.tlsRoute.state !== 'ready' ||
      !prepared.tlsRoute.routeId || !prepared.tlsRoute.proofRef ||
      prepared.tlsRoute.deviceOrigin !== prepared.tlsRoute.hostOrigin ||
      new URL(prepared.tlsRoute.deviceOrigin).protocol !== 'https:') {
    throw new Error('TLS_QUALIFICATION_PREPARATION_REQUIRED');
  }
  const tlsRun = randomUUID();
  const args = await launchArguments(context, tlsRun, 'off', { network: true });
  if (args.labServer !== prepared.httpOrigin || args.labServerInstance !== prepared.serverInstance) {
    throw new Error('TLS_QUALIFICATION_FROZEN_ORIGIN_CHANGED');
  }
  // Only this independent qualification selects HTTPS. The App's ordinary REST
  // implementation, system trust and original request path remain unchanged.
  await context.app.terminate();
  await context.app.launch({ arguments: { ...args, labServer: prepared.tlsRoute.deviceOrigin } });
  await id(context, 'lab-nav-network').scrollIntoViewIfNeeded({ direction: 'up' });
  await id(context, 'lab-nav-network').click();
  await id(context, 'lab-net-rest').click();
  const tlsResult = id(context, 'lab-net-rest-result');
  await tlsResult.waitFor();
  const observed = await tlsResult.textContent();
  await context.testInfo.attach('tls-preapplication-trigger', { contentType: 'application/json',
    body: JSON.stringify({ tlsRun, origin: prepared.tlsRoute.deviceOrigin, observed }) });
  if (observed !== 'REST: network error') {
    throw new Error('TLS_PREAPPLICATION_BRANCH_NOT_COVERED: expected system TLS rejection; observed ' + observed);
  }
  await expect(tlsResult, 'tlsError').toHaveText('REST: network error');
  await expect((await backendState(context, tlsRun)).counts['GET /api/items'] ?? 0, 'tlsBackendZero').toEqual(0);

  // A start boundary must account for the already terminal TLS source. The
  // subsequent recordingId query re-reads the immutable historical boundaries.
  const host = new URL(prepared.httpOrigin).hostname;
  const recording = await context.net.record({ match: { host } });
  const httpRun = await open(context, 'network', { renderDelay: 'off', network: true });
  await id(context, 'lab-net-rest').click();
  await expect(id(context, 'lab-net-rest-result'), 'httpResult').toHaveText('REST: Item 0, Item 1, Item 2');
  await expect((await backendState(context, httpRun)).counts['GET /api/items'] ?? 0, 'httpBackendOnce').toEqual(1);
  const closed = await recording.stop();
  await expect(closed.state, 'recording').toEqual('complete');
  await expect(context.net.request({ host, method: 'GET', path: '/api/items',
    headers: { 'X-Lab-Run': httpRun } }), 'httpOnce')
    .toHaveBeenCalled({ recordingId: closed.recordingId, times: 1 });
  await context.testInfo.attach('tls-preapplication-recording', { contentType: 'application/json',
    body: JSON.stringify({ tlsRun, httpRun, recording: closed, mandatoryPostSealBranchAudit: true }) });
});
