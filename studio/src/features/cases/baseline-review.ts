import { StudioError } from "../../bridge";
import { runFilePath } from "../../run-submission";
import type { BaselineCandidate, BaselineDiff, BaselineSelector } from "./api";

const BASELINE_ERRORS: Record<string, string> = {
  BASELINE_VARIANT_EXISTS: "该渲染档位已有正式基线，请确认差异后勾选允许替换再发布",
  CASE_BASELINE_CANDIDATE_REJECTED: "已拒绝的候选不能发布",
  CASE_BASELINE_CANDIDATE_NOT_FOUND: "找不到该候选",
  CASE_BASELINE_STEP_NOT_FOUND: "这次运行里没有该步骤的截图",
  CASE_BASELINE_STEP_REQUIRED: "请填写步骤序号",
  CASE_BASELINE_STEP_INVALID: "步骤序号无效",
  CASE_BASELINE_SCREENSHOT_INVALID: "该步骤没有可用截图",
  CASE_BASELINE_RUN_NOT_FINISHED: "运行尚未结束，不能采集",
  CASE_BASELINE_CASE_MISMATCH: "运行结果不属于这个用例",
  CASE_BASELINE_REF_INVALID: "基线标识无效",
  CASE_BASELINE_TARGET_TREE_UNAVAILABLE: "该步骤没有界面树，不能按组件采集",
  CASE_BASELINE_REPLACE_INVALID: "替换选项无效",
  VISUAL_TARGET_INVALID: "组件 selector 无效",
  VISUAL_TARGET_EXPAND_INVALID: "组件扩边无效",
};

function errorCode(cause: unknown): string {
  if (cause instanceof StudioError && cause.code) return cause.code;
  if (cause instanceof Error) {
    const code = cause.message.split(":")[0]?.trim() ?? "";
    if (/^[A-Z][A-Z0-9_]+$/.test(code)) return code;
  }
  return "";
}

export function baselineActionError(cause: unknown, fallback: string): string {
  const code = errorCode(cause);
  if (code && BASELINE_ERRORS[code]) return BASELINE_ERRORS[code];
  if (cause instanceof Error && cause.message && cause.message !== code) return cause.message;
  return fallback;
}

export function baselineCandidateId(candidate: { candidateId?: string; id?: string } | undefined): string {
  return candidate?.candidateId?.trim() || candidate?.id?.trim() || "";
}

export function baselineStatusView(status?: string): { label: string; tone: "ok" | "warn" | "muted" } {
  if (status === "approved") return { label: "已发布", tone: "ok" };
  if (status === "rejected") return { label: "已拒绝", tone: "muted" };
  return { label: "待审核", tone: "warn" };
}

function signed(value: number): string {
  return value > 0 ? `+${value}` : String(value);
}

export function baselineDiffText(diff?: BaselineDiff): string {
  if (!diff) return "无差异摘要";
  if (diff.sameBytes || diff.state === "identical") return "与当前正式基线一致";
  switch (diff.state) {
    case "baseline_missing":
      return "尚无正式基线";
    case "baseline_invalid":
      return "正式基线清单无法读取";
    case "profile_missing":
      return "该渲染档位尚无正式基线";
    case "baseline_file_missing":
      return "正式基线图片缺失";
    case "baseline_image_invalid":
      return "正式基线图片无法读取";
    case "candidate_image_invalid":
      return "候选图片无法读取";
    case "dimension_changed":
      return `尺寸变化 ${signed(diff.widthDelta ?? 0)} × ${signed(diff.heightDelta ?? 0)} px`;
    case "different":
      return typeof diff.diffPercentage === "number"
        ? `像素差异 ${diff.diffPercentage.toFixed(2)}%`
        : "与正式基线不同";
    default:
      return "无差异摘要";
  }
}

export function baselineSelector(kind: string, value: string): BaselineSelector | undefined {
  const trimmed = value.trim();
  if (!trimmed || (kind !== "id" && kind !== "text" && kind !== "role")) return undefined;
  return { [kind]: trimmed };
}

export function baselineCaptureSelectorError(kind: string, value: string): string {
  const trimmed = value.trim();
  if (!kind && !trimmed) return "";
  if (kind !== "id" && kind !== "text" && kind !== "role") return "请选择 selector 类型：id、text 或 role。";
  if (!trimmed) return "请填写组件 selector，或改为不指定。";
  return "";
}

export function baselinePublishTargetError(edited: string, recorded?: string): string {
  const next = edited.trim();
  if (!next || next === (recorded ?? "").trim()) return "";
  if (next.startsWith("/") || next.startsWith("..") || next.includes("/../") || next.startsWith("__baseline-candidates__")) {
    return "基线位置无效，不能指向候选区或上级目录";
  }
  return "";
}

function text(value: unknown): string {
  return typeof value === "string" ? value.trim() : "";
}

export function baselineProfileText(profile?: Record<string, unknown>, profileKey?: string): string {
  if (!profile && !profileKey) return "渲染档在采集后由引擎计算";
  const theme = text(profile?.theme);
  const themeLabel = theme === "dark" ? "深色" : theme === "light" ? "浅色" : theme;
  const viewport = profile?.logicalViewport;
  let size = "";
  if (viewport && typeof viewport === "object") {
    const width = (viewport as { width?: unknown }).width;
    const height = (viewport as { height?: unknown }).height;
    if (typeof width === "number" && typeof height === "number") size = `${width}×${height}`;
  }
  const parts = [text(profile?.platform), size, themeLabel, profileKey?.trim() ?? ""].filter(Boolean);
  return parts.join(" · ") || "渲染档在采集后由引擎计算";
}

export function baselineSourcePreviewPath(candidate: BaselineCandidate | undefined): string {
  const source = candidate?.source;
  if (!source?.runId || !source.screenshot || !source.caseId || !source.deviceId || !source.attempt) return "";
  return runFilePath(source.runId, {
    caseId: source.caseId,
    deviceId: source.deviceId,
    attempt: source.attempt,
  }, source.screenshot);
}
