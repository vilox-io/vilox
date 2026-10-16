import assert from 'node:assert/strict';
import test from 'node:test';
import {BilibiliProfile, bilibiliPatchValue, linkFeedAdExposure, linkViewAdExposure} from '@vilox/profile-bilibili';
import {CaseSchema, WrightCorePolicy, ProjectSchema, ScenarioSchema, type NetworkFlow} from '@vilox/wright';

const base = {scenarioId: 'scene', startedAt: '2026-01-01T00:00:00.000Z', status: 200, complete: true, requestComplete: true, method: 'POST'};
await test('Bilibili View exposure links frozen response identity to wise events', () => {
  const flows: NetworkFlow[] = [
    {...base, id: 'view', url: 'https://grpc.biliapi.net/bilibili.app.viewunite.v1.View/View', grpcStatus: '0', requestJson: {aid: '42'}, responseJson: {arc: {aid: '42'}, cm: {sourceContentItem: [{sourceContent: {requestId: 'vilox-request', sourceId: '11', resourceId: '12', adContent: {creativeId: '13', cardType: 75}}}]}}, endedAt: '2026-01-01T00:00:01.000Z'},
    {...base, id: 'wise', url: 'https://cm.bilibili.com/cm/api/fees/wise', startedAt: '2026-01-01T00:00:02.000Z', requestJson: {uploads: [{creative_id: '13', request_id: 'vilox-request', src_id: '11', resource_id: '12', av_id: '42', event: 'show'}]}, responseJson: {code: 0}},
  ];
  const links = linkViewAdExposure(flows);
  assert.equal(links.length, 1);
  assert.deepEqual(links[0]?.events.map(event => event.event), ['show']);
});

await test('Bilibili feed exposure only links an injected marker to later wise events', () => {
  const flows: NetworkFlow[] = [
    {...base, id: 'feed', method: 'GET', ruleId: 'feed_rule', url: 'https://app.bilibili.com/x/v2/feed/index?pull=true', responseJson: {data: {items: [{ad_info: {ad_cb: 'vilox-marker-1234', request_id: 'vilox-marker-1234', creative_id: 7, card_type: 4}}]}}, endedAt: '2026-01-01T00:00:01.000Z'},
    {...base, id: 'wise', url: 'https://cm.bilibili.com/cm/api/fees/wise', startedAt: '2026-01-01T00:00:02.000Z', requestJson: {uploads: [{ad_cb: 'vilox-marker-1234', request_id: 'vilox-marker-1234', event: 'show'}]}, responseJson: {code: 0}},
  ];
  const links = linkFeedAdExposure(flows);
  assert.equal(links.length, 1);
  assert.equal(links[0]?.ruleId, 'feed_rule');
  assert.deepEqual(links[0]?.events.map(event => event.event), ['show']);
});

await test('fixture patch guards refuse an occupied feed slot', () => {
  const input = {data: {items: [{idx: 1, ad_info: {creative_id: 9}}]}};
  assert.throws(() => bilibiliPatchValue(input, [{op: 'inject_feed_item', path: '/data/items/0', value: {ad_info: {creative_id: 10}}}]), /occupied/);
});

await test('Bilibili business checks live in the Bilibili profile instead of ViloxWright contracts', () => {
  const profile = new BilibiliProfile();
  const project = ProjectSchema.parse({id: 'bili', name: 'Bilibili', appId: 'tv.danmaku.bili', platform: 'android', profileId: 'bilibili', updatedAt: new Date().toISOString()});
  const testCase = CaseSchema.parse({id: 'exposure', title: 'Exposure', goal: 'Verify one show', profileData: {placementId: 'under_player'}, preconditions: [], constraints: [], sourceIds: [], unresolved: [],
    steps: [{id: 'observe', title: 'Observe', action: {type: 'observe', screenshot: true, tree: true}}],
    checks: [{id: 'show', kind: 'profile', profileCheck: 'bilibili.view_ad_exposure', profileData: {cardType: 75}, description: 'one show', target: '42', expected: {show: 1}}]});
  profile.validateProject(project);
  assert.doesNotThrow(() => profile.validateCase(testCase));
  const scenario = ScenarioSchema.parse({id: 'scene', name: 'Bilibili ACK', projectId: project.id, baselineHash: 'baseline', patches: [], caseIds: [testCase.id], strictHosts: ['cm.bilibili.com'], notes: '', createdAt: new Date().toISOString(), hash: 'materialized', rules: [{id: 'wise_ack', host: 'cm.bilibili.com', path: '/cm/api/fees/wise', method: 'POST', protocol: 'json', mode: 'event_ack', marker: 'vilox-ack-12345678', body: {code: 0}}]});
  assert.doesNotThrow(() => profile.validateScenario(scenario));
  assert.throws(() => new WrightCorePolicy().validateScenario(scenario), /does not support rule mode/);
  const verdict = profile.evaluate(testCase.checks[0]!, undefined, {flows: [], inflight: 0, droppedFlows: 0, interceptionFailures: [{id: 'a'.repeat(24), scenarioId: scenario.id, host: 'grpc.biliapi.net:443', kind: 'tls_handshake', reason: 'certificate_rejected', firstAt: new Date().toISOString(), lastAt: new Date().toISOString(), count: 1}]});
  assert.equal(verdict?.verdict, 'inconclusive');
});
