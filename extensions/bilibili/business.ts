import manifest from './vilox-plugin.json' with { type: 'json' }

export interface BusinessDetails { flowId: string; status: string; sections: { kind: string; status: string; data?: Record<string, unknown> }[] }

export const bilibiliDecoder = { pluginId: 'vilox-bilibili', pluginVersion: manifest.version, decoderId: 'flow-details' } as const
export type BusinessDecoder = typeof bilibiliDecoder & {contextAsset?:string}
export type Scalar = string | number | boolean | null
export interface ObserveOptions { afterSeq: number; timeoutMs?: number; signal?: AbortSignal; times?: never; recordingId?: never }
export interface RecordedReportOptions { recordingId: string; times: number; signal?: AbortSignal; afterSeq?: never; timeoutMs?: never }
export type ReportOptions = ObserveOptions | RecordedReportOptions
export interface BusinessMatch { host: string; path?: string; pathRegex?: string }
export interface RecordingWindow { recordingId: string; afterSeq: number; throughSeq: number; match: {host?: string; path?: string; pathRegex?: string}; evidenceRefs: string[] }
export interface RecordedRequests { bindingId: string; readAt: string; requests: { flow: { flowId: string } }[]; count: number; complete: boolean; window?: RecordingWindow }
export interface Observation { bindingId: string; readAt: string; afterSeq: number; requests: { flow: { flowId: string } }[]; complete: boolean; pendingFlowIds: string[]; resolvedFlowIds: string[] }
export interface BusinessNet {
  request?(match: BusinessMatch): { wait(options: {recordingId: string; signal?: AbortSignal; timeoutMs?: never}): Promise<RecordedRequests> }
  observe?(params: { match: { host: string; path?: string; pathRegex?: string }; afterSeq: number; timeoutMs?: number }, options?: { signal?: AbortSignal }): Promise<Observation>
  decode(flowId: string, decoder: BusinessDecoder, options?: { signal?: AbortSignal }): Promise<{ output: BusinessDetails; evidenceId: string }>
}
interface MatchProof { flowId: string; evidenceId: string; matches: Record<string, unknown>[] }
function object(value: unknown): value is Record<string, unknown> { return typeof value === 'object' && value !== null && !Array.isArray(value) }
function subset(actual: Record<string, unknown>, expected: Record<string, unknown>): boolean {
  return Object.entries(expected).every(([key, value]) => object(value) ? object(actual[key]) && subset(actual[key], value) : Object.is(actual[key], value))
}
function sectionData(details: BusinessDetails, kind: string): Record<string, unknown>[] {
  const sections = details.sections.filter(section => section.kind === kind)
  if (!sections.length) throw new Error(`BILIBILI_SECTION_REQUIRED: ${kind}`)
  // A valid event beside a corrupt batch is useful evidence, but cannot prove
  // an exact count or successful assertion about the complete upload.
  if (sections.some(section => section.status !== 'decoded')) throw new Error(`BILIBILI_SECTION_INCOMPLETE: ${kind}`)
  return sections.flatMap(section => section.data ? [section.data] : [])
}
export function neuronEvents(details: BusinessDetails, eventId: string, extendedFields: Record<string, string> = {}): Record<string, unknown>[] {
  const found: Record<string, unknown>[] = []
  for (const data of sectionData(details, 'neuron')) {
    if (!object(data.batch) || !Array.isArray(data.batch.events)) throw new Error('BILIBILI_NEURON_BATCH_INVALID')
    for (const record of data.batch.events) {
      if (!object(record) || !object(record.event)) throw new Error('BILIBILI_NEURON_EVENT_INVALID')
      const event = record.event
      const fields = event.extended_fields ?? {}
      if (event.event_id === eventId && object(fields) && subset(fields, extendedFields)) found.push(event)
      if (object(event.app_exposure_info) && Array.isArray(event.app_exposure_info.content_infos)) {
        for (const content of event.app_exposure_info.content_infos) {
          if (!object(content)) throw new Error('BILIBILI_NEURON_CONTENT_INVALID')
          const fields = content.extended_fields ?? {}
          if (content.event_id === eventId && object(fields) && subset(fields, extendedFields)) found.push(content)
        }
      }
    }
  }
  return found
}
function validateAdvertisingExpected(expected?: Record<string, unknown>): void {
  if (expected !== undefined) {
    if (!object(expected) || Object.keys(expected).length === 0) throw new Error('BILIBILI_AD_EXPECTED_FIELDS_REQUIRED')
    requireSafeJSONIntegers(expected)
  }
}
function advertisingSelector(kind: 'billing' | 'ui', correlationId: string, event?: string, expected?: Record<string, unknown>): (details: BusinessDetails) => Record<string, unknown>[] {
  if (!correlationId) throw new Error('BILIBILI_AD_CORRELATION_REQUIRED')
  validateAdvertisingExpected(expected)
  return details => sectionData(details, 'advertising').flatMap(data => {
    if (data.reportKind !== kind) return []
    if (!Array.isArray(data.reports)) throw new Error('BILIBILI_AD_REPORTS_REQUIRED')
    for (const report of data.reports) requireSafeJSONIntegers(report)
    return data.reports.filter((report): report is Record<string, unknown> => object(report) && report.ad_cb === correlationId && (event === undefined || report.event === event) && (expected === undefined || subset(report, expected)))
  })
}
function advertisingAssertion(kind: 'billing' | 'ui', correlationId: string, event?: string, expected?: Record<string, unknown>): (details: BusinessDetails) => Record<string, unknown>[] {
  validateAdvertisingExpected(expected)
  const select = advertisingSelector(kind, correlationId, event)
  return details => {
    const matches = select(details)
    // A wrong-field duplicate remains in the original correlation/event
    // denominator. It must fail, never disappear before exact counting.
    if (expected !== undefined && matches.some(report => !subset(report, expected))) throw new Error('BILIBILI_AD_EXPECTED_FIELDS_MISMATCH')
    return matches
  }
}
export function advertisingReports(details: BusinessDetails, kind: 'billing' | 'ui', correlationId: string, event?: string, expected?: Record<string, unknown>): Record<string, unknown>[] {
  return advertisingSelector(kind, correlationId, event, expected)(details)
}

/** Assertions over explicit, complete flow evidence. Waiting for future reports
 * belongs to the generic event cursor API, never repeated historical reads. */
export function createBilibili(net: BusinessNet, options: {contextAsset?:string} = {}) {
 const decoder: BusinessDecoder = {...bilibiliDecoder,...options}
  async function proof(flowId: string, match: (details: BusinessDetails) => Record<string, unknown>[], times: number, signal?: AbortSignal): Promise<MatchProof> {
    if (!Number.isSafeInteger(times) || times < 1) throw new Error('BILIBILI_REPORT_TIMES_INVALID')
    const decoded = await net.decode(flowId, decoder, { signal })
    if (decoded.output.flowId !== flowId) throw new Error('BILIBILI_FLOW_ID_MISMATCH')
    const matches = match(decoded.output)
    if (matches.length !== times) throw new Error(`BILIBILI_REPORT_COUNT: expected ${times}, received ${matches.length}, flow ${flowId}`)
    return { flowId, evidenceId: decoded.evidenceId, matches }
  }
  async function recorded(match: BusinessMatch, options: RecordedReportOptions, select: (details: BusinessDetails) => Record<string, unknown>[]) {
    if (!net.request) throw new Error('BILIBILI_RECORDING_CAPABILITY_REQUIRED')
    if (!options.recordingId || options.afterSeq !== undefined || options.timeoutMs !== undefined) throw new Error('BILIBILI_CLOSED_RECORDING_REQUIRED')
    if (!Number.isSafeInteger(options.times) || options.times < 0) throw new Error('BILIBILI_REPORT_TIMES_INVALID')
    // A request may upload multiple business events. Read every matching request
    // in the closed window, then count decoded events rather than HTTP uploads.
    const reply = await net.request(match).wait({recordingId: options.recordingId, signal: options.signal})
    if (!reply.window || reply.window.recordingId !== options.recordingId) throw new Error('BILIBILI_RECORDING_WINDOW_MISMATCH')
    if (!reply.complete) throw new Error('BILIBILI_RECORDING_INCOMPLETE')
    const seen = new Set<string>(), matches: Record<string, unknown>[] = [], evidenceIds: string[] = [], flowIds: string[] = []
    for (const request of reply.requests) {
      const id = request.flow.flowId
      if (seen.has(id)) continue
      const decoded = await net.decode(id, decoder, {signal: options.signal})
      if (decoded.output.flowId !== id) throw new Error('BILIBILI_FLOW_ID_MISMATCH')
      seen.add(id)
      matches.push(...select(decoded.output))
      // All inspected flows, including nonmatching reports, establish the count.
      flowIds.push(id)
      evidenceIds.push(decoded.evidenceId)
    }
    if (matches.length !== options.times) throw new Error(`BILIBILI_REPORT_COUNT: expected ${options.times}, received ${matches.length}, recording ${options.recordingId}`)
    return {matches, flowIds, evidenceIds, window: reply.window, readAt: reply.readAt, complete: true}
  }
  async function observe(match: BusinessMatch, options: ObserveOptions, select: (details: BusinessDetails) => Record<string, unknown>[]) {
    if (!net.observe) throw new Error('BILIBILI_OBSERVE_CAPABILITY_REQUIRED')
    if (options.times !== undefined || options.recordingId !== undefined) throw new Error('BILIBILI_CLOSED_RECORDING_REQUIRED')
    if (!Number.isSafeInteger(options.afterSeq) || options.afterSeq < 0) throw new Error('BILIBILI_OBSERVATION_CURSOR_INVALID')
    if (options.timeoutMs !== undefined && (!Number.isFinite(options.timeoutMs) || options.timeoutMs < 0)) throw new Error('BILIBILI_REPORT_TIMEOUT_INVALID')
    const deadline = options.timeoutMs === undefined ? undefined : Date.now() + options.timeoutMs
    const pending = new Set<string>(), seen = new Set<string>()
    const matches: Record<string, unknown>[] = [], evidenceIds: string[] = [], flowIds: string[] = []
    let afterSeq = options.afterSeq, complete = true
    for (;;) {
      const remaining = deadline === undefined ? undefined : Math.max(0, deadline - Date.now())
      const reply = await net.observe({ match, afterSeq, timeoutMs: remaining }, {signal: options.signal})
      if (reply.afterSeq < afterSeq) throw new Error('BILIBILI_OBSERVATION_CURSOR_REGRESSED')
      afterSeq = reply.afterSeq
      complete = complete && reply.complete
      reply.pendingFlowIds.forEach(id => pending.add(id))
      reply.resolvedFlowIds.forEach(id => pending.delete(id))
      for (const request of reply.requests) {
        const id = request.flow.flowId
        if (seen.has(id)) continue
        const decoded = await net.decode(id, decoder, {signal: options.signal})
        if (decoded.output.flowId !== id) throw new Error('BILIBILI_FLOW_ID_MISMATCH')
        const selected = select(decoded.output)
        seen.add(id)
        matches.push(...selected)
        if (selected.length) {evidenceIds.push(decoded.evidenceId);flowIds.push(id)}
      }
      if (matches.length > 0) return { matches, flowIds, evidenceIds, afterSeq, readAt: reply.readAt, complete, pendingFlowIds: [...pending] }
      if (deadline !== undefined && Date.now() >= deadline) throw new Error(`BILIBILI_REPORT_TIMEOUT: ${matches.length} matches, complete=${complete}, pending=${pending.size}`)
      // Next call blocks on producer events after this private cursor.
    }
  }
  function reported(match: BusinessMatch, options: ReportOptions, select: (details: BusinessDetails) => Record<string, unknown>[]) {
    return options.recordingId !== undefined ? recorded(match, options, select) : observe(match, options, select)
  }
  function advertising(kind: 'billing' | 'ui', query: {correlationId: string; event?: string}) {
    const match: BusinessMatch = kind === 'billing' ? {host:'cm.bilibili.com',path:'/cm/api/fees/wise'} : {host:'cm.bilibili.com',pathRegex:'^/cm/api/conversion/mobile/v[12]$'}
    return {toHaveBeenReported: (options: ReportOptions & {expected?: Record<string, unknown>}) => {
      // Live existence can wait for a matching report. Exact counts retain
      // all reports for the correlation/event and compare every target's fields.
      const select = options.recordingId === undefined ? advertisingSelector(kind,query.correlationId,query.event,options.expected) : advertisingAssertion(kind,query.correlationId,query.event,options.expected)
      return reported(match,options,select)
    }}
  }
  return {
    neuron: { event: (eventId: string) => ({toHaveBeenReported: (options: ReportOptions & { extendedFields?: Record<string,string> }) => reported({host:'dataflow.biliapi.com',pathRegex:'^/log/(mobile|pbmobile/(un)?realtime)$'},options, details => neuronEvents(details,eventId,options.extendedFields))}) },
    ad: {
      billing: (query: {correlationId:string;event?:string}) => advertising('billing',query),
      ui: (query: {correlationId:string;event?:string}) => advertising('ui',query),
    },
    flow: (flowId: string) => ({
      neuron: { event: (eventId: string) => ({ toHaveBeenReported: (options: { extendedFields?: Record<string, string>; times?: number; signal?: AbortSignal } = {}) => proof(flowId, details => neuronEvents(details, eventId, options.extendedFields), options.times ?? 1, options.signal) }) },
      ad: {
        billing: (query: { correlationId: string; event?: string }) => ({ toHaveBeenReported: async (options: { expected?: Record<string, unknown>; times?: number; signal?: AbortSignal } = {}) => proof(flowId, advertisingAssertion('billing', query.correlationId, query.event, options.expected), options.times ?? 1, options.signal) }),
        ui: (query: { correlationId: string; event?: string }) => ({ toHaveBeenReported: async (options: { expected?: Record<string, unknown>; times?: number; signal?: AbortSignal } = {}) => proof(flowId, advertisingAssertion('ui', query.correlationId, query.event, options.expected), options.times ?? 1, options.signal) }),
      },
    }),
  }
}

/** Explicit legacy feed expectation mapping. Values retain their original
 * types; callers choose any legacy string coercion as a visible migration. */
export function wiseFeedExpected(ad: Record<string, unknown>): Record<string, unknown> {
  if (!object(ad)) throw new Error('BILIBILI_FEED_AD_INFO_REQUIRED')
  for (const field of ['source', 'resource', 'client_ip']) {
    if (!Object.hasOwn(ad, field) || ad[field] === undefined) throw new Error(`BILIBILI_FEED_FIELD_REQUIRED: ${field}`)
  }
  const result: Record<string, unknown> = { src_id: ad.source, resource_id: ad.resource, ip: ad.client_ip, network: 'wifi', is_ad: Object.hasOwn(ad, 'extra') ? '1' : '0' }
  // generate_wise_item uses strings only for absent fields; present values
  // keep their source types, and explicit null leaves the expectation absent.
  for (const [target, source, fallback] of [['idx', 'index', '0'], ['card_index', 'card_index', '-1'], ['server_type', 'server_type', '-1']] as const) {
    const value = Object.hasOwn(ad, source) ? ad[source] : fallback
    if (value !== null) result[target] = value
  }
  return result
}

/** One-time migration of generate_wise_source_content, used by pause-page
 * and related-video cases. An absent adContent means inventory; explicit null
 * leaves is_ad unspecified in the original oracle. Preserve that distinction. */
export function wiseSourceContentExpected(sourceContent: Record<string, unknown>, options: {avId?: string | number} = {}): Record<string, unknown> {
  if (!object(sourceContent)) throw new Error('BILIBILI_SOURCE_CONTENT_REQUIRED')
  for (const field of ['sourceId', 'resourceId', 'index', 'clientIp', 'serverType']) {
    if (!Object.hasOwn(sourceContent, field) || sourceContent[field] === undefined) throw new Error(`BILIBILI_SOURCE_CONTENT_FIELD_REQUIRED: ${field}`)
  }
  const result: Record<string, unknown> = {
    src_id: sourceContent.sourceId,
    resource_id: sourceContent.resourceId,
    idx: sourceContent.index,
    ip: sourceContent.clientIp,
    server_type: sourceContent.serverType,
    network: 'wifi',
  }
  if (!Object.hasOwn(sourceContent, 'cardIndex')) result.card_index = '-1'
  else if (sourceContent.cardIndex !== null) result.card_index = sourceContent.cardIndex
  if (!Object.hasOwn(sourceContent, 'adContent')) {
    result.is_ad = '0'
    result.av_id = options.avId ?? 0
  } else if (sourceContent.adContent !== null) result.is_ad = '1'
  requireSafeJSONIntegers(result)
  return result
}

/** Migration of generate_wise_ad_info for Popular's camelCase adInfo only.
 * The caller chooses avId explicitly; no platform or report correlation is
 * inferred. Output types are retained for strict decoder-field comparison. */
export function wisePopularExpected(adInfo: Record<string, unknown>, options: {avId?: string | number} = {}): Record<string, unknown> {
  if (!object(adInfo)) throw new Error('BILIBILI_POPULAR_AD_INFO_REQUIRED')
  for (const field of ['source', 'resource', 'index', 'cardIndex', 'clientIp', 'isAd']) {
    if (!Object.hasOwn(adInfo, field)) throw new Error(`BILIBILI_POPULAR_FIELD_REQUIRED: ${field}`)
  }
  if (typeof adInfo.clientIp !== 'string' || !adInfo.clientIp) throw new Error('BILIBILI_POPULAR_FIELD_INVALID: clientIp')
  if (typeof adInfo.isAd !== 'boolean') throw new Error('BILIBILI_POPULAR_FIELD_INVALID: isAd')
  const result: Record<string, unknown> = {
    src_id: popularIdentifier(adInfo.source, 'source'),
    resource_id: popularIdentifier(adInfo.resource, 'resource'),
    idx: popularIdentifier(adInfo.index, 'index'),
    card_index: popularIdentifier(adInfo.cardIndex, 'cardIndex'),
    ip: adInfo.clientIp,
    network: 'wifi',
    is_ad: adInfo.isAd ? '1' : '0',
  }
  if (options.avId !== undefined) {
    const avId = popularIdentifier(options.avId, 'avId')
    // The source helper omits numeric 0, while the string "0" is an
    // explicitly supplied value and remains present.
    if (avId !== 0) result.av_id = avId
  }
  return result
}

function popularIdentifier(value: unknown, field: string): string | number {
  if (typeof value === 'number') {
    requireSafeJSONIntegers(value)
    if (Number.isSafeInteger(value)) return value
  }
  if (typeof value === 'string' && value.length > 0) return value
  throw new Error(`BILIBILI_POPULAR_FIELD_INVALID: ${field}`)
}

function requireSafeJSONIntegers(value: unknown): void {
  if (typeof value === 'number' && Number.isInteger(value) && !Number.isSafeInteger(value)) throw new Error('BILIBILI_UNSAFE_JSON_INTEGER: use the lossless ad query CLI for this capture')
  if (Array.isArray(value)) value.forEach(requireSafeJSONIntegers)
  else if (object(value)) Object.values(value).forEach(requireSafeJSONIntegers)
}
