import { SCHEMA_HASH, type NetworkReview } from "./generated/protocol.ts";
import { parseNetworkRules } from "./network-rules.ts";

export interface NetworkReviewDraft {
  workspace: string;
  sourceKey: string;
  version: number;
  source: string;
  flowIds: readonly string[];
}
export interface ReviewedNetworkDraft {
  draft: NetworkReviewDraft;
  review: NetworkReview;
}
export const NETWORK_REVIEW_LOSSES: Record<string, string> = {
  NO_TRAFFIC_SAMPLES: "未选择流量样本；仅完成规则语义校验，没有回放请求匹配。",
  BROAD_REQUEST_MATCH: "方法、域名或路径未限定，规则可能匹配较广的请求。",
  QUERY_MATCHES_FIRST_VALUE: "重复的 query 参数只使用第一个值进行匹配。",
  HEADER_MATCHES_FIRST_VALUE: "重复的请求头只使用第一个值进行匹配。",
  REQUEST_BODY_SCHEME_PORT_NOT_MATCHED: "当前匹配条件不包含请求体、URL scheme 和端口。",
  STATIC_RESPONSE_NOT_TIMING_REPLAY: "静态响应没有验证真实后端行为，也没有回放原请求时序。",
  GRPC_MOCK_UNARY_ONLY: "gRPC 静态 Mock 仅支持 unary，不代表流式 RPC 已验证。",
  INCOMPLETE_EXCHANGE_NOT_REPLAYED: "原始交换不完整、被截断或尚未结束，此样本没有回放。",
  BODY_TRANSFORM_NOT_REPLAYED: "仅验证此请求会命中规则，没有执行或验证 body 变换。",
};
export function networkReviewLoss(code: string): string {
  return Object.hasOwn(NETWORK_REVIEW_LOSSES, code) ? NETWORK_REVIEW_LOSSES[code] : "Engine 报告了此审查局限，请复核；不能将其视为完整实战验证。";
}
export function networkReviewMatches(value: ReviewedNetworkDraft | null, draft: NetworkReviewDraft, now = Date.now()): value is ReviewedNetworkDraft {
  return !!value && value.draft.workspace === draft.workspace && value.draft.sourceKey === draft.sourceKey &&
    value.draft.version === draft.version && value.draft.source === draft.source &&
    JSON.stringify(value.draft.flowIds) === JSON.stringify(draft.flowIds) &&
    Date.parse(value.review.expiresAt) > now;
}
export async function reviewNetworkDraft(
  draft: NetworkReviewDraft,
  current: () => NetworkReviewDraft | null,
  invoke: (method: string, workspace: string, params: Record<string, unknown>) => Promise<NetworkReview>,
): Promise<ReviewedNetworkDraft | null> {
  const rules = parseNetworkRules(draft.source);
  if (!draft.workspace || !draft.sourceKey || draft.flowIds.length > 100 ||
      new Set(draft.flowIds).size !== draft.flowIds.length || draft.flowIds.some((id) => typeof id !== "string" || !id))
    throw new Error("请从当前已加载流量中明确选择最多 100 个不同样本，也可以不选样本。");
  const frozen = { ...draft, flowIds: [...draft.flowIds] };
  const belongs = () => {
    const latest = current();
    return !!latest && latest.workspace === frozen.workspace && latest.sourceKey === frozen.sourceKey &&
      latest.version === frozen.version && latest.source === frozen.source && JSON.stringify(latest.flowIds) === JSON.stringify(frozen.flowIds);
  };
  if (!belongs()) return null;
  const review = await invoke("network.review", frozen.workspace, { rules, flowIds: frozen.flowIds });
  if (!belongs()) return null;
  const ids = new Set(frozen.flowIds);
  const created = Date.parse(review?.createdAt), expires = Date.parse(review?.expiresAt);
  if (!review || typeof review.reviewId !== "string" || !review.reviewId ||
      typeof review.rulesHash !== "string" || !/^[a-f0-9]{64}$/.test(review.rulesHash) || review.schemaHash !== SCHEMA_HASH ||
      typeof review.createdAt !== "string" || typeof review.expiresAt !== "string" ||
      !Number.isFinite(created) || !Number.isFinite(expires) || created >= expires || expires <= Date.now() ||
      review.ruleCount !== rules.length || !Array.isArray(review.losses) ||
      review.losses.some((loss) => !loss || typeof loss.code !== "string" || !loss.code ||
        loss.ruleId !== undefined && typeof loss.ruleId !== "string" || loss.flowId !== undefined && typeof loss.flowId !== "string") ||
      !Array.isArray(review.samples) || review.samples.length !== ids.size ||
      review.samples.some((sample) => !sample || !ids.delete(sample.flowId) ||
        !["matched", "passthrough", "unavailable"].includes(sample.state) ||
        sample.state === "matched" && (!sample.ruleId || !sample.action || !rules.some((rule) => rule && typeof rule === "object" &&
          (rule as Record<string, unknown>).id === sample.ruleId && (rule as Record<string, unknown>).action === sample.action)) ||
        sample.state !== "matched" && (sample.ruleId !== undefined || sample.action !== undefined) ||
        sample.ruleId !== undefined && typeof sample.ruleId !== "string" || sample.action !== undefined && typeof sample.action !== "string") || ids.size)
    throw new Error("审查回执与当前草稿、协议或所选样本不一致，不能应用；请重新审查。");
  return { draft: frozen, review };
}
