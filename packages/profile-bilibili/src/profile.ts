import {z} from 'zod';
import {
  compare,
  type Check,
  type CheckResult,
  type NetworkObservation,
  type NetworkFlow,
  type Observation,
  type Project,
  type Scenario,
  type TestCase,
  type TestProfile,
  validateProfileScenario,
} from '@vilox/wright';
import {linkFeedAdExposure, linkViewAdExposure} from './ad-exposure.js';
import {bindChecks} from './check-bindings.js';
import {placementById} from './placements.js';

const ViewData = z.object({cardType: z.number().int().nonnegative().optional()}).strict();
const FeedData = z.object({cardType: z.number().int().nonnegative().optional()}).strict();
const CaseData = z.object({placementId: z.string().min(1).optional()}).strict();
const eventCounts = (value: unknown) => Boolean(value && typeof value === 'object' && !Array.isArray(value) && Object.keys(value).length && Object.entries(value).every(([event, count]) => /^[a-z][a-z0-9_]{0,63}$/.test(event) && Number.isInteger(count) && Number(count) > 0 && Number(count) <= 100));
const base = (check: Check) => ({checkId: check.id, description: check.description, expected: check.expected, evidenceIds: [] as string[]});

export class BilibiliProfile implements TestProfile {
  readonly id = 'bilibili';
  readonly name = 'Bilibili advertising verification';
  planningInstructions() {
    return [
      'Design executable tests for the Bilibili application and identify the exact advertising placement or user journey.',
      'Keep UI expectations, network fixtures and exposure expectations explicit. Current code or captured traffic never becomes the expected result by itself.',
      'Use profile checks only for Bilibili exposure semantics; ordinary UI and network assertions stay in Wright Core.',
    ];
  }
  validateProject(project: Project) {
    if (project.profileId !== this.id) throw new Error(`Bilibili profile cannot execute project profile ${project.profileId}`);
  }
  validateCase(testCase: TestCase) {
    if (testCase.profileData !== undefined) {
      const data = CaseData.parse(testCase.profileData);
      if (data.placementId && !placementById(data.placementId)) throw new Error(`Unknown Bilibili advertising placement: ${data.placementId}`);
    }
    for (const check of testCase.checks) {
      if (check.kind !== 'profile') continue;
      if (!eventCounts(check.expected) || check.operator !== 'equals') throw new Error('Bilibili exposure checks require named positive exact event counts');
      if (check.profileCheck === 'bilibili.view_ad_exposure') {
        ViewData.parse(check.profileData ?? {});
        if (check.target && !/^\d+$/.test(check.target)) throw new Error('View exposure target must be a numeric aid');
      } else if (check.profileCheck === 'bilibili.feed_ad_exposure') {
        FeedData.parse(check.profileData ?? {});
        if (!(check.ruleId || check.ruleRef) || check.target) throw new Error('Feed exposure requires a scenario rule and no target');
      } else throw new Error(`Unsupported Bilibili profile check: ${check.profileCheck}`);
    }
  }
  validateScenario(scenario: Scenario) {
    validateProfileScenario(scenario, {modes: ['event_ack'], patches: ['assert_no_view_ad', 'assert_no_feed_ad', 'inject_feed_item', 'inject_story_item']});
    for (const rule of scenario.rules) {
      if (rule.mode === 'event_ack') {
        const endpoint = rule.host === 'cm.bilibili.com' && ['/cm/api/fees/wise', '/cm/api/conversion/mobile/v2'].includes(rule.path);
        const body = rule.body;
        const isolated = !Object.keys(rule.queryFields).length && !Object.keys(rule.requestFields).length && !Object.keys(rule.headers).length && !Object.keys(rule.trailers).length && !rule.patches.length && !rule.schemaHash && rule.delayMs === 0 && rule.grpcStatus === 0 && rule.status === 200;
        if (!endpoint || rule.method !== 'POST' || rule.protocol !== 'json' || !rule.marker || !isolated || !body || typeof body !== 'object' || Array.isArray(body) || (body as any).code !== 0 || Object.keys(body).length !== 1) throw new Error('Bilibili event acknowledgement requires an isolated exact endpoint, marker and code 0');
      }
      for (const patch of rule.patches) {
        if (patch.op === 'assert_no_view_ad') {
          if (rule.mode !== 'pb_patch' || rule.protocol !== 'grpc' || patch.path !== '/cm' || patch.value !== undefined || patch.selector) throw new Error('View ad guard requires /cm without a value or selector on a PB patch rule');
        }
        if (patch.op === 'assert_no_feed_ad') {
          if (rule.mode !== 'json_patch' || rule.protocol !== 'json' || !/^\/data\/items\/(0|[1-9]\d*)$/.test(patch.path) || patch.value !== undefined || patch.selector) throw new Error('Feed ad guard requires an item path without a value or selector on a JSON patch rule');
        }
        if (['inject_feed_item', 'inject_story_item'].includes(patch.op)) {
          if (rule.mode !== 'json_patch' || rule.protocol !== 'json' || !/^\/data\/items\/(0|[1-9]\d*)$/.test(patch.path) || !patch.value || typeof patch.value !== 'object' || Array.isArray(patch.value) || patch.selector) throw new Error('Feed and Story injection require an object item on a JSON patch rule');
        }
      }
    }
  }
  bindChecks(checks: readonly Check[], scenario: Scenario | undefined) { return bindChecks([...checks], scenario); }
  needsNetwork(check: Check) { return check.kind === 'profile' || ['network_count', 'network_field', 'event_count', 'mock_hit'].includes(check.kind); }
  summarizeNetwork(flows: readonly NetworkFlow[]) {
    return {
      adExposureLinks: linkViewAdExposure([...flows]),
      feedAdExposureLinks: linkFeedAdExposure([...flows]),
      profileScope: 'Bilibili exposure links correlate captured View or injected feed identity with observed event uploads; they are evidence, not a verdict.',
    };
  }
  evaluate(check: Check, _observation: Observation | undefined, network: NetworkObservation | undefined): CheckResult | undefined {
    if (check.kind !== 'profile') return undefined;
    const resultBase = base(check);
    if (!network) return {...resultBase, verdict: 'blocked', reason: '未接入本次运行的网络采集'};
    if (check.profileCheck === 'bilibili.view_ad_exposure') return this.viewExposure(check, network);
    if (check.profileCheck === 'bilibili.feed_ad_exposure') return this.feedExposure(check, network);
    return {...resultBase, verdict: 'blocked', reason: `未知 Bilibili 检查：${check.profileCheck}`};
  }
  private viewExposure(check: Check, network: NetworkObservation): CheckResult {
    const resultBase = base(check), viewUrl = 'https://grpc.biliapi.net/bilibili.app.viewunite.v1.View/View', wiseUrl = 'https://cm.bilibili.com/cm/api/fees/wise';
    const data = ViewData.parse(check.profileData ?? {}), views = network.flows.filter(flow => flow.method === 'POST' && flow.url === viewUrl);
    const candidates = views.filter(flow => !check.target || String((flow.requestJson as any)?.aid ?? '') === check.target || !flow.requestComplete || !flow.requestJson);
    const interception = this.interceptionFailure(resultBase, network, ['grpc.biliapi.net', 'cm.bilibili.com']);
    if (interception) return interception;
    if (network.archiveError || network.droppedFlows || network.observedRequestsComplete === false) return {...resultBase, evidenceIds: candidates.map(flow => flow.id), verdict: 'inconclusive', reason: '网络归档不完整，不能验收展点'};
    if (!candidates.length) return {...resultBase, verdict: 'blocked', reason: '未观察到目标视频的 View 响应'};
    if (candidates.some(flow => !flow.complete || flow.truncated || flow.error || flow.decodeError || !flow.requestComplete || flow.requestError)) return {...resultBase, evidenceIds: candidates.map(flow => flow.id), verdict: 'inconclusive', reason: '目标 View 请求或响应未完整解码'};
    if (candidates.some(flow => flow.status !== 200 || flow.grpcStatus !== '0')) return {...resultBase, evidenceIds: candidates.map(flow => flow.id), verdict: 'inconclusive', reason: '目标 View 返回失败，不能判定广告展点'};
    const links = linkViewAdExposure(network.flows).filter(link => (!check.target || link.aid === check.target) && (data.cardType === undefined || link.cardType === String(data.cardType)));
    if (!links.length) return {...resultBase, evidenceIds: candidates.map(flow => flow.id), verdict: 'blocked', reason: '本观察窗没有满足目标卡型的可识别广告'};
    if (links.length !== 1) return {...resultBase, evidenceIds: links.map(link => link.viewFlowId), verdict: 'blocked', reason: '目标广告不唯一'};
    const link = links[0]!, selectedView = views.find(flow => flow.id === link.viewFlowId)!;
    const wise = network.flows.filter(flow => flow.method === 'POST' && flow.url === wiseUrl && flow.startedAt >= (selectedView.endedAt ?? selectedView.startedAt));
    if (!wise.length) return {...resultBase, evidenceIds: [link.viewFlowId], verdict: 'blocked', reason: '未观察到展点通道'};
    const evidenceIds = [link.viewFlowId, ...wise.map(flow => flow.id)], expected = check.expected as Record<string, number>;
    if (link.incompleteFlowIds.length) return {...resultBase, evidenceIds, verdict: 'inconclusive', reason: '展点通道存在未完成或未解码的请求'};
    const counts = Object.fromEntries(Object.keys(expected).map(event => [event, link.events.filter(item => item.event === event).length]));
    const matchedWise = wise.filter(flow => link.events.some(item => item.flowId === flow.id));
    const actual = {aid: link.aid, creativeId: link.creativeId, cardType: link.cardType, counts, eventRefs: link.events.filter(item => Object.hasOwn(expected, item.event)), localAckFlowIds: matchedWise.filter(flow => flow.ruleId?.endsWith('_wise_ack')).map(flow => flow.id)};
    if (matchedWise.some(flow => flow.responseJson === undefined)) return {...resultBase, actual, evidenceIds, verdict: 'inconclusive', reason: '目标广告展点响应未解码'};
    if (matchedWise.some(flow => !(flow.status >= 200 && flow.status < 300) || (flow.responseJson as any)?.code !== 0)) return {...resultBase, actual, evidenceIds, verdict: 'failed', reason: '目标广告展点业务应答失败'};
    const passed = Object.entries(expected).every(([event, count]) => counts[event] === count);
    return {...resultBase, actual, evidenceIds, verdict: passed ? 'passed' : 'failed', reason: passed ? '广告身份与展点次数符合预期' : '广告展点次数不符合预期'};
  }
  private feedExposure(check: Check, network: NetworkObservation): CheckResult {
    const resultBase = base(check), feedUrl = 'https://app.bilibili.com/x/v2/feed/index', wiseUrl = 'https://cm.bilibili.com/cm/api/fees/wise';
    const data = FeedData.parse(check.profileData ?? {}), feeds = network.flows.filter(flow => flow.method === 'GET' && flow.url.split('?')[0] === feedUrl && (!check.ruleId || flow.ruleId === check.ruleId));
    const interception = this.interceptionFailure(resultBase, network, ['app.bilibili.com', 'cm.bilibili.com']);
    if (interception) return interception;
    if (network.archiveError || network.droppedFlows || network.observedRequestsComplete === false) return {...resultBase, evidenceIds: feeds.map(flow => flow.id), verdict: 'inconclusive', reason: '网络归档不完整，不能验收天马展点'};
    if (!feeds.length) return {...resultBase, verdict: 'blocked', reason: '未观察到目标天马请求'};
    if (feeds.some(flow => !flow.complete || flow.truncated || flow.error || flow.decodeError || flow.status !== 200)) return {...resultBase, evidenceIds: feeds.map(flow => flow.id), verdict: 'inconclusive', reason: '目标天马响应未完整成功解码'};
    const links = linkFeedAdExposure(feeds.concat(network.flows.filter(flow => flow.method === 'POST' && flow.url === wiseUrl))).filter(link => (!check.ruleId || link.ruleId === check.ruleId) && (data.cardType === undefined || link.cardType === String(data.cardType)));
    if (links.length !== 1) return {...resultBase, evidenceIds: feeds.map(flow => flow.id), verdict: 'blocked', reason: links.length ? '本观察窗注入广告不唯一' : '未找到本次注入广告的唯一身份'};
    const link = links[0]!, wise = network.flows.filter(flow => flow.method === 'POST' && flow.url === wiseUrl && flow.startedAt >= (feeds.find(item => item.id === link.feedFlowId)?.endedAt ?? ''));
    if (!wise.length) return {...resultBase, evidenceIds: [link.feedFlowId], verdict: 'blocked', reason: '未观察到展点通道'};
    const evidenceIds = [link.feedFlowId, ...wise.map(flow => flow.id)], expected = check.expected as Record<string, number>;
    if (link.incompleteFlowIds.length) return {...resultBase, evidenceIds, verdict: 'inconclusive', reason: '本次广告的 wise 请求未完整采集'};
    const counts = Object.fromEntries(Object.keys(expected).map(event => [event, link.events.filter(item => item.event === event).length]));
    const matchedWise = wise.filter(flow => link.events.some(item => item.flowId === flow.id));
    const actual = {slotIndex: link.slotIndex, cardType: link.cardType, creativeId: link.creativeId, marker: link.marker, counts, eventRefs: link.events.filter(item => Object.hasOwn(expected, item.event)), localAckFlowIds: matchedWise.filter(flow => flow.ruleId?.endsWith('_wise_ack')).map(flow => flow.id)};
    if (matchedWise.some(flow => flow.responseJson === undefined)) return {...resultBase, actual, evidenceIds, verdict: 'inconclusive', reason: '目标天马展点响应未解码'};
    if (matchedWise.some(flow => !(flow.status >= 200 && flow.status < 300) || (flow.responseJson as any)?.code !== 0)) return {...resultBase, actual, evidenceIds, verdict: 'failed', reason: '目标天马展点业务应答失败'};
    const passed = Object.entries(expected).every(([event, count]) => counts[event] === count);
    return {...resultBase, actual, evidenceIds, verdict: passed ? 'passed' : 'failed', reason: passed ? '天马广告身份和展点次数符合预期' : '天马广告展点次数不符合预期'};
  }
  private interceptionFailure(resultBase: ReturnType<typeof base>, network: NetworkObservation, hosts: readonly string[]): CheckResult | undefined {
    const failures = network.interceptionFailures?.filter(failure => {
      if (!failure.host) return true;
      try { return hosts.includes(new URL(`https://${failure.host}`).host); } catch { return true; }
    }) ?? [];
    if (!network.droppedInterceptionFailures && !failures.length) return undefined;
    return {...resultBase, actual: {interceptionFailures: failures, droppedInterceptionFailures: network.droppedInterceptionFailures}, evidenceIds: failures.map(failure => `intercept_${failure.id}`), verdict: 'inconclusive', reason: '相关 TLS 连接在请求解码前失败，不能用缺失流量验收广告事件'};
  }
}
