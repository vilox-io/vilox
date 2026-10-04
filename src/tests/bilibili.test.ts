import assert from 'node:assert/strict';
import test from 'node:test';
import {linkFeedAdExposure, linkViewAdExposure} from '../ad-exposure.js';
import {patchValue} from '../scenarios.js';
import type {NetworkFlow} from '../contracts.js';

const base = {scenarioId: 'scene', startedAt: '2026-01-01T00:00:00.000Z', status: 200, complete: true, requestComplete: true, method: 'POST'};
await test('Bilibili View exposure links frozen response identity to wise events', () => {
  const flows: NetworkFlow[] = [
    {...base, id: 'view', url: 'https://grpc.biliapi.net/bilibili.app.viewunite.v1.View/View', grpcStatus: '0', requestJson: {aid: '42'}, responseJson: {arc: {aid: '42'}, cm: {sourceContentItem: [{sourceContent: {requestId: 'vela-request', sourceId: '11', resourceId: '12', adContent: {creativeId: '13', cardType: 75}}}]}}, endedAt: '2026-01-01T00:00:01.000Z'},
    {...base, id: 'wise', url: 'https://cm.bilibili.com/cm/api/fees/wise', startedAt: '2026-01-01T00:00:02.000Z', requestJson: {uploads: [{creative_id: '13', request_id: 'vela-request', src_id: '11', resource_id: '12', av_id: '42', event: 'show'}]}, responseJson: {code: 0}},
  ];
  const links = linkViewAdExposure(flows);
  assert.equal(links.length, 1);
  assert.deepEqual(links[0]?.events.map(event => event.event), ['show']);
});

await test('Bilibili feed exposure only links an injected marker to later wise events', () => {
  const flows: NetworkFlow[] = [
    {...base, id: 'feed', method: 'GET', ruleId: 'feed_rule', url: 'https://app.bilibili.com/x/v2/feed/index?pull=true', responseJson: {data: {items: [{ad_info: {ad_cb: 'vela-marker-1234', request_id: 'vela-marker-1234', creative_id: 7, card_type: 4}}]}}, endedAt: '2026-01-01T00:00:01.000Z'},
    {...base, id: 'wise', url: 'https://cm.bilibili.com/cm/api/fees/wise', startedAt: '2026-01-01T00:00:02.000Z', requestJson: {uploads: [{ad_cb: 'vela-marker-1234', request_id: 'vela-marker-1234', event: 'show'}]}, responseJson: {code: 0}},
  ];
  const links = linkFeedAdExposure(flows);
  assert.equal(links.length, 1);
  assert.equal(links[0]?.ruleId, 'feed_rule');
  assert.deepEqual(links[0]?.events.map(event => event.event), ['show']);
});

await test('fixture patch guards refuse an occupied feed slot', () => {
  const input = {data: {items: [{idx: 1, ad_info: {creative_id: 9}}]}};
  assert.throws(() => patchValue(input, [{op: 'inject_feed_item', path: '/data/items/0', value: {ad_info: {creative_id: 10}}}]), /occupied/);
});
