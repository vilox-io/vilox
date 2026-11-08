import test from 'node:test'
import assert from 'node:assert/strict'
import manifest from '../vilox-plugin.json' with { type: 'json' }
import { createBilibili, neuronEvents, advertisingReports, wiseFeedExpected, wisePopularExpected } from '../business.ts'
const neuron = { flowId: 'flow-neuron', status: 'decoded', sections: [{ kind: 'neuron', status: 'decoded', data: { batch: { events: [{ event: { event_id: 'batch', app_exposure_info: { content_infos: [{ event_id: 'fixture.show', extended_fields: { epid: '96852', extra: 'kept' } }] } } }], issues: [], errors: [] } } }] }
test('real decode adapter, batched Neuron, evidence proof and incomplete rejection', async () => {
  const calls = []
  const business = createBilibili({ async decode(flowId, decoder) { calls.push({ flowId, decoder }); return { output: neuron, evidenceId: 'decode-evidence' } } })
  const result = await business.flow('flow-neuron').neuron.event('fixture.show').toHaveBeenReported({ extendedFields: { epid: '96852' } })
  assert.equal(result.evidenceId, 'decode-evidence')
  assert.equal(result.matches.length, 1)
  assert.equal(calls.length, 1)
  assert.equal(calls[0].decoder.pluginVersion, manifest.version)
  assert.throws(() => neuronEvents({ ...neuron, sections: [{ ...neuron.sections[0], status: 'partial' }] }, 'fixture.show'), /INCOMPLETE/)
  await assert.rejects(business.flow('foreign-flow').neuron.event('fixture.show').toHaveBeenReported(), /FLOW_ID_MISMATCH/)
})
test('all ad uploads correlation and precision guard', () => {
  const details = { flowId: 'ad-flow', status: 'decoded', sections: [{ kind: 'advertising', status: 'decoded', data: { reportKind: 'billing', reports: [{ ad_cb: 'other', event: 'show' }, { ad_cb: 'fixture', event: 'show', resource_id: '9223372036854775807' }, { ad_cb: 'fixture', event: 'click' }] } }] }
  assert.equal(advertisingReports(details, 'billing', 'fixture', 'show', { resource_id: '9223372036854775807' }).length, 1)
  details.sections[0].data.reports.push({ ad_cb: 'fixture', event: 'show', resource_id: 9223372036854775807 })
  assert.throws(() => advertisingReports(details, 'billing', 'fixture'), /UNSAFE_JSON_INTEGER/)
})
test('feed expectation uses real legacy null versus absent semantics', () => {
  assert.deepEqual(wiseFeedExpected({ source: 1, resource: 'resource', client_ip: '192.0.2.1', index: null, extra: null }), { src_id: 1, resource_id: 'resource', ip: '192.0.2.1', network: 'wifi', is_ad: '1', card_index: '-1', server_type: '-1' })
})
test('event-backed live Neuron resolves pending, advances private cursor and deduplicates flow publications', async () => {
 const cursors = [], decodes = []
 let batch = 0
 const business = createBilibili({
  async observe(params) {
   cursors.push(params.afterSeq)
   return [
    {afterSeq: 2, pendingFlowIds:['upload'], resolvedFlowIds:[], requests:[], complete:true},
    {afterSeq: 4, pendingFlowIds:[], resolvedFlowIds:['upload'], requests:[{flow:{flowId:'flow-neuron'}},{flow:{flowId:'flow-neuron'}}], complete:true},
   ][batch++]
  },
  async decode(id) { decodes.push(id); return {output:neuron,evidenceId:'live-proof'} },
 })
 const result = await business.neuron.event('fixture.show').toHaveBeenReported({afterSeq:0,extendedFields:{epid:'96852'}})
 assert.deepEqual(cursors,[0,2])
 assert.deepEqual(decodes,['flow-neuron'])
 assert.equal(result.afterSeq,4)
 assert.equal(result.complete,true)
 assert.deepEqual(result.pendingFlowIds,[])
})
test('terminal incomplete permits proven positive but never an exact-count success', async () => {
 const adapter = { request(match){return {async wait({recordingId}){return {bindingId:'binding',readAt:'closed-fixture',requests:[],count:0,complete:false,window:{recordingId,afterSeq:0,throughSeq:1,match,evidenceRefs:[]}}}}}, async observe(){return {afterSeq:1,pendingFlowIds:[],resolvedFlowIds:[],requests:[{flow:{flowId:'flow-neuron'}}],complete:false}}, async decode(){return {output:neuron,evidenceId:'positive-proof'}} }
 const result = await createBilibili(adapter).neuron.event('fixture.show').toHaveBeenReported({afterSeq:0})
 assert.equal(result.complete,false)
 await assert.rejects(createBilibili(adapter).neuron.event('fixture.show').toHaveBeenReported({recordingId:'closed-neuron',times:1}), /RECORDING_INCOMPLETE/)
})
test('descriptor context asset is explicit and forwarded unchanged', async () => {
 let selected
 const business = createBilibili({async decode(flowId, decoder){selected=decoder.contextAsset;return {output:neuron,evidenceId:'context-proof'}}}, {contextAsset:'fixtures/proto-context.json'})
 await business.flow('flow-neuron').neuron.event('fixture.show').toHaveBeenReported()
 assert.equal(selected,'fixtures/proto-context.json')
})
test('explicit empty advertising expected cannot inherit the old empty-subset success', () => {
  const details = { flowId: 'popular-report', status: 'decoded', sections: [{ kind: 'advertising', status: 'decoded', data: { reportKind: 'billing', reports: [{ ad_cb: 'TEST_IDENTIFIER', event: 'show', src_id: 9999 }] } }] }
  assert.throws(() => advertisingReports(details, 'billing', 'TEST_IDENTIFIER', 'show', {}), /BILIBILI_AD_EXPECTED_FIELDS_REQUIRED/)
})

// Minimal exact excerpts from parent-reviewed M6 response assets. These are
// source data, not captured billing reports or runnable legacy test cases.
// Android/iOS ordinary response SHA-256:
// 38e762942094c4ff8232bac8655ff8637b3096bc488d45b3abe076f2b4b32cf4
const popularAdInfo = Object.freeze({ source: 5320, resource: '5318', index: 5, cardIndex: 5, clientIp: '120.92.134.147', isAd: true })
// Both inventory responses SHA-256:
// b1d8b936ec70c5550da2c56b571aabff46c573a147749abaddb733acf86a278a
const popularInventoryBase = Object.freeze({ param: '902942994', adInfo: Object.freeze({ source: 5321, resource: '5316', index: 5, cardIndex: 5, clientIp: '120.92.134.147', isAd: false }) })
// Actual generate_wise_ad_info results; field types are retained.
// Ordinary expected SHA-256 c558084e67eb2004f892785bbb676b40ec96e6a3af93b11c336a73a00176e4f4.
const popularAdExpected = Object.freeze({ src_id: 5320, resource_id: '5318', idx: 5, card_index: 5, ip: '120.92.134.147', network: 'wifi', is_ad: '1' })
// Android inventory expected SHA-256 61854b7e828ce55e61e7a884de64a0336aeb6afe660a9f15b97ae93fdc4abf0f.
const androidInventoryExpected = Object.freeze({ src_id: 5321, resource_id: '5316', idx: 5, card_index: 5, ip: '120.92.134.147', network: 'wifi', is_ad: '0', av_id: '902942994' })
// iOS inventory expected SHA-256 d06f5e711b90f149ffad2178c21ede7e8bb079367df475db6e5cceec6ad95a9b.
const iosInventoryExpected = Object.freeze({ src_id: 5321, resource_id: '5316', idx: 5, card_index: 5, ip: '120.92.134.147', network: 'wifi', is_ad: '0' })

function adDetails(reports, kind = 'billing', flowId = 'popular-report') {
  return { flowId, status: 'decoded', sections: [{ kind: 'advertising', status: 'decoded', data: { reportKind: kind, reports } }] }
}
function observed(reports, { complete = true, pending = [], resolved = [], afterSeq = 1, kind = 'billing' } = {}) {
  return {
    request(match) { return { async wait({recordingId}) { return { bindingId:'binding',readAt:'fixture-read',requests:[{flow:{flowId:'popular-report'}}],count:1,complete:complete && pending.length===0,window:{recordingId,afterSeq:0,throughSeq:afterSeq,match,evidenceRefs:[]} } } } },
    async observe() { return { bindingId: 'binding', readAt: 'fixture-read', afterSeq, requests: [{ flow: { flowId: 'popular-report' } }], complete, pendingFlowIds: pending, resolvedFlowIds: resolved } },
    async decode() { return { output: adDetails(reports, kind), evidenceId: 'fixture-decode-evidence' } },
  }
}
const correlatedShow = { ...popularAdExpected, ad_cb: 'TEST_IDENTIFIER', event: 'show' }

test('Popular mapper matches the actual nonempty ordinary helper result without modifying its source', () => {
  assert.deepEqual(wisePopularExpected(popularAdInfo), popularAdExpected)
  assert.equal(Object.hasOwn(wisePopularExpected(popularAdInfo), 'av_id'), false)
  assert.equal(popularAdInfo.isAd, true)
  assert.equal(Object.hasOwn(wisePopularExpected(popularAdInfo), 'server_type'), false)
})
test('Popular Android inventory explicitly supplies base.param while iOS omits avId', () => {
  assert.deepEqual(wisePopularExpected(popularInventoryBase.adInfo, { avId: popularInventoryBase.param }), androidInventoryExpected)
  assert.deepEqual(wisePopularExpected(popularInventoryBase.adInfo), iosInventoryExpected)
  assert.deepEqual(wisePopularExpected(popularInventoryBase.adInfo, { avId: 0 }), iosInventoryExpected)
  assert.deepEqual(wisePopularExpected(popularInventoryBase.adInfo, { avId: '0' }), { ...iosInventoryExpected, av_id: '0' })
  // The asset does not prove a unique inventory billing correlation. No
  // request_id is invented by the mapper or accepted as an ad_cb substitute.
  assert.equal(Object.hasOwn(androidInventoryExpected, 'request_id'), false)
  assert.throws(() => advertisingReports(adDetails([androidInventoryExpected]), 'billing', '', 'show', androidInventoryExpected), /CORRELATION_REQUIRED/)
})
test('Popular required camelCase fields cannot fall back to snake_case or guessed defaults', () => {
  for (const field of ['source', 'resource', 'index', 'cardIndex', 'clientIp', 'isAd']) {
    const incomplete = { ...popularAdInfo }
    delete incomplete[field]
    assert.throws(() => wisePopularExpected(incomplete), new RegExp('POPULAR_FIELD_REQUIRED: ' + field))
  }
  assert.throws(() => wisePopularExpected({ source: 5320, resource: '5318', index: 5, card_index: 5, client_ip: '120.92.134.147', is_ad: true }), /POPULAR_FIELD_REQUIRED: cardIndex/)
  for (const isAd of [0, 1, '0', '1', null, undefined]) assert.throws(() => wisePopularExpected({ ...popularAdInfo, isAd }), /POPULAR_FIELD_INVALID: isAd/)
  for (const clientIp of ['', null, 123]) assert.throws(() => wisePopularExpected({ ...popularAdInfo, clientIp }), /POPULAR_FIELD_INVALID: clientIp/)
  assert.throws(() => wisePopularExpected(null), /POPULAR_AD_INFO_REQUIRED/)
})
test('Popular numeric identifiers are exact and lossless strings retain their types', () => {
  for (const field of ['source', 'resource', 'index', 'cardIndex']) {
    assert.throws(() => wisePopularExpected({ ...popularAdInfo, [field]: Number.MAX_SAFE_INTEGER + 1 }), /UNSAFE_JSON_INTEGER/)
    for (const value of [null, undefined, '', NaN, Infinity, 1.5]) assert.throws(() => wisePopularExpected({ ...popularAdInfo, [field]: value }), /POPULAR_FIELD_INVALID/)
  }
  assert.throws(() => wisePopularExpected(popularAdInfo, { avId: Number.MAX_SAFE_INTEGER + 1 }), /UNSAFE_JSON_INTEGER/)
  assert.throws(() => wisePopularExpected(popularAdInfo, { avId: NaN }), /POPULAR_FIELD_INVALID: avId/)
  assert.deepEqual(wisePopularExpected({ ...popularAdInfo, resource: '9223372036854775807' }, { avId: '9223372036854775807' }), { ...popularAdExpected, resource_id: '9223372036854775807', av_id: '9223372036854775807' })
})
test('Popular field matching follows actual JSON types and exposes explicit migration projection', async () => {
  const expected = wisePopularExpected(popularAdInfo)
  assert.equal(advertisingReports(adDetails([correlatedShow]), 'billing', 'TEST_IDENTIFIER', 'show', expected).length, 1)
  // The decoder preserves uploads JSON types. Source is_ad is a string, so
  // a numeric captured is_ad needs a visible author choice, not loose equality.
  const numericIsAd = { ...correlatedShow, is_ad: 1 }
  assert.equal(advertisingReports(adDetails([numericIsAd]), 'billing', 'TEST_IDENTIFIER', 'show', expected).length, 0)
  assert.equal(advertisingReports(adDetails([numericIsAd]), 'billing', 'TEST_IDENTIFIER', 'show', { ...expected, is_ad: Number(expected.is_ad) }).length, 1)
  const business = createBilibili(observed([correlatedShow]))
  const proof = await business.flow('popular-report').ad.billing({ correlationId: 'TEST_IDENTIFIER', event: 'show' }).toHaveBeenReported({ expected })
  assert.equal(proof.evidenceId, 'fixture-decode-evidence')
  assert.deepEqual(proof.matches, [correlatedShow])
})
test('declared fields, correlation and event each constrain decoded reports', async () => {
  const expected = wisePopularExpected(popularAdInfo)
  for (const reports of [[], [{ ...correlatedShow, src_id: 9999 }], [{ ...correlatedShow, ad_cb: 'FOREIGN_CASE' }], [{ ...correlatedShow, event: 'click' }], [{ ad_cb: 'TEST_IDENTIFIER', event: 'show' }]]) {
    const business = createBilibili(observed(reports))
    await assert.rejects(business.flow('popular-report').ad.billing({ correlationId: 'TEST_IDENTIFIER', event: 'show' }).toHaveBeenReported({ expected }), /REPORT_COUNT|EXPECTED_FIELDS_MISMATCH/)
    await assert.rejects(business.ad.billing({ correlationId: 'TEST_IDENTIFIER', event: 'show' }).toHaveBeenReported({ recordingId:'closed-popular', times:1, expected }), /REPORT_COUNT|EXPECTED_FIELDS_MISMATCH/)
  }
})
test('empty advertising comparisons fail before observing or decoding for both endpoints', async () => {
  const calls = []
  const business = createBilibili({ async observe() { calls.push('observe'); throw new Error('unexpected observation') }, async decode() { calls.push('decode'); throw new Error('unexpected decode') } })
  for (const kind of ['billing', 'ui']) {
    await assert.rejects(business.ad[kind]({ correlationId: 'TEST_IDENTIFIER', event: 'show' }).toHaveBeenReported({ afterSeq: 0, expected: {} }), /AD_EXPECTED_FIELDS_REQUIRED/)
    await assert.rejects(business.flow('popular-report').ad[kind]({ correlationId: 'TEST_IDENTIFIER', event: 'show' }).toHaveBeenReported({ expected: {} }), /AD_EXPECTED_FIELDS_REQUIRED/)
  }
  assert.deepEqual(calls, [])
})
test('omitting expected preserves count-only advertising assertions and Neuron empty filters', async () => {
  for (const kind of ['billing', 'ui']) {
    const business = createBilibili(observed([correlatedShow], { kind }))
    assert.equal((await business.flow('popular-report').ad[kind]({ correlationId: 'TEST_IDENTIFIER', event: 'show' }).toHaveBeenReported()).matches.length, 1)
    assert.equal((await business.ad[kind]({ correlationId: 'TEST_IDENTIFIER', event: 'show' }).toHaveBeenReported({ recordingId:'closed-count-only', times: 1 })).matches.length, 1)
  }
  assert.equal(neuronEvents(neuron, 'fixture.show', {}).length, 1)
  assert.equal(neuronEvents(neuron, 'foreign.event', {}).length, 0)
})
test('Popular exact counts reject terminal gaps or pending windows while proven positive retains coverage', async () => {
  const expected = wisePopularExpected(popularAdInfo)
  for (const state of [{ complete: false }, { pending: ['unresolved-other-flow'] }]) {
    const business = createBilibili(observed([correlatedShow], state))
    await assert.rejects(business.ad.billing({ correlationId: 'TEST_IDENTIFIER', event: 'show' }).toHaveBeenReported({ recordingId:'closed-incomplete', times:1, expected }), /RECORDING_INCOMPLETE/)
  }
  const positive = await createBilibili(observed([correlatedShow], { complete: false })).ad.billing({ correlationId: 'TEST_IDENTIFIER', event: 'show' }).toHaveBeenReported({ afterSeq: 0, expected })
  assert.equal(positive.complete, false)
  assert.equal(positive.matches.length, 1)
})
test('Popular exact count consumes its original recording after trigger and stop', async () => {
  const lifecycle = []
  let closed = false
  const net = {
    async record() {
      lifecycle.push('record')
      return {recordingId:'popular-recording',async stop(){lifecycle.push('stop');closed=true}}
    },
    request(match) {
      return {async wait({recordingId}) {
        lifecycle.push('read')
        assert.equal(closed,true)
        return {bindingId:'binding',readAt:'closed-fixture',requests:[{flow:{flowId:'popular-report'}},{flow:{flowId:'other-report'}}],count:2,complete:true,window:{recordingId,afterSeq:7,throughSeq:9,match,evidenceRefs:['closed-window-proof']}}
      }}
    },
    async decode(flowId) {
      lifecycle.push('decode')
      return {output:adDetails(flowId==='popular-report'?[correlatedShow]:[{...correlatedShow,ad_cb:'OTHER_CASE'}],'billing',flowId),evidenceId:flowId+'-proof'}
    },
  }
  const recording = await net.record()
  lifecycle.push('trigger')
  await recording.stop()
  const result = await createBilibili(net).ad.billing({ correlationId: 'TEST_IDENTIFIER', event: 'show' }).toHaveBeenReported({ recordingId:recording.recordingId, times:1, expected:wisePopularExpected(popularAdInfo) })
  assert.deepEqual(lifecycle,['record','trigger','stop','read','decode','decode'])
  assert.deepEqual(result.window,{recordingId:'popular-recording',afterSeq:7,throughSeq:9,match:{host:'cm.bilibili.com',path:'/cm/api/fees/wise'},evidenceRefs:['closed-window-proof']})
  assert.equal(result.matches.length,1)
  assert.deepEqual(result.flowIds,['popular-report','other-report'])
})
