import {
  ArrowUpRight,
  Camera,
  CheckCircle2,
  CircleAlert,
  CircleX,
  CornerDownLeft,
  Eye,
  FileBox,
  FileCheck2,
  KeyRound,
  ListTree,
  LoaderCircle,
  MessageCircleQuestion,
  MousePointerClick,
  Play,
  RadioTower,
  ScanEye,
  ScrollText,
  ShieldAlert,
  Sparkles,
  TriangleAlert,
  Wrench,
} from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { formatDuration } from "../../run-submission";
import { StudioError } from "../../bridge";
import { Badge, Button, Input, Switch } from "../../ui";
import { canDemonstrateNode, canLocalInputNode } from "./session";
import { fetchAgentEvidence } from "./agentAdapter";
import type {
  HomeApprovalPreview,
  HomeConfirmEntry,
  HomeConversationEntry,
  HomeDemonstrateAction,
  HomeDemonstration,
  HomeEvidenceKind,
  HomeEvidenceRef,
  HomeReportEntry,
  HomeScreenNode,
  HomeTextEntry,
  HomeToolEntry,
} from "./session";

const TOOL_STATUS = {
  running: { tone: "info" as const, label: "执行中" },
  ok: { tone: "ok" as const, label: "完成" },
  error: { tone: "err" as const, label: "失败" },
};

const EVIDENCE_ICON: Record<HomeEvidenceKind, typeof Camera> = {
  screenshot: Camera,
  tree: ListTree,
  log: ScrollText,
  network: RadioTower,
  run: Play,
  file: FileBox,
};

const EVIDENCE_KIND_LABEL: Record<HomeEvidenceKind, string> = {
  screenshot: "截图",
  tree: "界面树",
  log: "日志",
  network: "抓包",
  run: "运行",
  file: "文件",
};

const EVIDENCE_PRIORITY: Record<HomeEvidenceKind, number> = {
  screenshot: 6,
  tree: 5,
  network: 4,
  log: 3,
  run: 2,
  file: 1,
};

const RISK = {
  low: { tone: "muted" as const, label: "低风险", hint: "" },
  medium: { tone: "warn" as const, label: "会改动工作区或设备", hint: "确认后会改动工作区或设备。" },
  high: { tone: "err" as const, label: "高风险操作", hint: "请核对操作对象和影响范围后再确认。" },
};

const METHOD_LABEL: Record<string, string> = {
  "device.list": "设备列表",
  "device.observe": "界面观察",
  "device.act": "设备操作",
  "agent.localInput": "本机敏感输入（内容不记录）",
  "web.observe": "网页观察",
  "web.click": "点击网页元素",
  "web.fill": "填写网页输入",
  "web.scroll": "滚动网页元素",
  "device.prepare": "准备设备",
  "device.logs": "读取设备日志",
  "app.install": "安装应用",
  "app.launch": "启动应用",
  "app.stop": "停止应用",
  "case.list": "列出用例",
  "case.read": "读取用例",
  "case.check": "检查用例",
  "case.save": "保存用例",
  "case.qualify": "验证用例",
  "run.start": "启动运行",
  "run.get": "读取运行",
  "run.list": "列出运行",
  "run.cancel": "取消运行",
  "run.triage": "分析运行",
  "run.quality": "查看版本趋势与用例资产",
  "run.impact": "预览精准回归",
  "run.diagnose": "检查运行与失败分组",
  "capture.start": "开始抓包",
  "capture.stop": "停止抓包",
  "capture.flows": "读取抓包",
  "capture.flow": "读取请求",
  "capture.ca": "抓包证书",
  "mock.list": "列出 Mock",
  "mock.fromFlow": "从请求生成 Mock",
  "mock.save": "保存 Mock",
  "mock.scene": "Mock 场景",
  "mock.select": "选择 Mock",
  "env.get": "读取环境",
  "env.vars.get": "读取环境变量",
  "plugin.list": "列出插件",
  "plugin.invoke": "调用插件",
  "model.get": "读取模型",
  "context.sources": "读取资料来源",
  "context.search": "搜索资料",
  "context.read": "读取资料",
  "task.plan": "规划任务",
  "task.start": "启动任务",
  "task.get": "读取任务",
  "task.list": "列出任务",
};

function duration(value?: number) {
  return value === undefined ? "" : formatDuration(value);
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function parseRecord(value?: string) {
  if (!value) return undefined;
  try {
    const parsed: unknown = JSON.parse(value);
    return isRecord(parsed) ? parsed : undefined;
  } catch {
    return undefined;
  }
}

function textValue(value: unknown) {
  return typeof value === "string" && value.trim() ? value.trim() : undefined;
}

interface GroundingRegion {
  label: string;
  box?: [number, number, number, number];
}

function groundingBox(value: unknown): [number, number, number, number] | undefined {
  if (!Array.isArray(value) || value.length !== 4) return undefined;
  if (!value.every(item => typeof item === "number" && Number.isFinite(item))) return undefined;
  return [value[0], value[1], value[2], value[3]];
}

function groundingRegions(value: unknown): GroundingRegion[] {
  if (!Array.isArray(value)) return [];
  const regions: GroundingRegion[] = [];
  for (const raw of value) {
    if (!isRecord(raw)) continue;
    const label = textValue(raw.label);
    if (!label) continue;
    const box = groundingBox(raw.box);
    regions.push({ label, ...(box ? { box } : {}) });
  }
  return regions;
}

function observationGrounding(result: Record<string, unknown> | undefined) {
  const description = textValue(result?.description);
  const grounding = isRecord(result?.grounding) ? result.grounding : undefined;
  let regions = groundingRegions(grounding?.regions);
  if (regions.length === 0) regions = groundingRegions(result?.regions);
  return { description, regions };
}

function shortTimestamp(value?: string) {
  if (!value) return "";
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  const options: Intl.DateTimeFormatOptions = date.toDateString() === new Date().toDateString()
    ? { hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false }
    : { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false };
  return date.toLocaleString("zh-CN", options);
}

function dedupeEvidence(items: HomeEvidenceRef[]) {
  const seen = new Map<string, number>();
  const unique: HomeEvidenceRef[] = [];
  for (const item of items) {
    const key = item.ref ? `ref:${item.ref}` : item.runId ? `run:${item.runId}` : "";
    if (!key) {
      unique.push(item);
      continue;
    }
    const index = seen.get(key);
    if (index === undefined) {
      seen.set(key, unique.length);
      unique.push(item);
      continue;
    }
    if (EVIDENCE_PRIORITY[item.kind] > EVIDENCE_PRIORITY[unique[index].kind]) {
      unique[index] = item;
    }
  }
  return unique;
}

type EvidenceAvailability = "available" | "expired" | "missing";

function evidenceAvailability(item: HomeEvidenceRef): EvidenceAvailability | undefined {
  const value = (item as HomeEvidenceRef & { availability?: unknown }).availability;
  return value === "available" || value === "expired" || value === "missing" ? value : undefined;
}

function evidenceStatusLabel(availability?: EvidenceAvailability) {
  if (availability === "expired") return "已过期";
  if (availability === "missing") return "缺失";
  return undefined;
}

function selectorLabel(selector: unknown): string | undefined {
  if (typeof selector === "string") return textValue(selector);
  if (!isRecord(selector)) return undefined;
  const direct = textValue(selector.text)
    ?? textValue(selector.label)
    ?? textValue(selector.id)
    ?? textValue(selector.value);
  if (direct) return direct;
  return selectorLabel(selector.locator);
}

function actionLabel(params: Record<string, unknown>) {
  const action = textValue(params.action);
  if (!action) return undefined;
  const labels: Record<string, string> = {
    tap: "点按",
    click: "点按",
    longPress: "长按",
    type: "输入文本",
    key: "按键",
    back: "返回",
    home: "回到主屏",
    swipe: "滑动",
    tapPoint: "点按坐标",
  };
  const base = labels[action] ?? action;
  if (action === "key") {
    const key = textValue(params.key);
    return key ? `${base} ${key}` : base;
  }
  if (action === "back" || action === "home") return base;
  const target = selectorLabel(params.selector)
    ?? (typeof params.nodeRef === "number" ? `#${params.nodeRef}` : undefined);
  if (action === "type") return target ? `${base}到「${target}」` : base;
  return target ? `${base}「${target}」` : base;
}

function derivedToolTitle(method: string, params?: Record<string, unknown>) {
  if (!params) return undefined;
  if (method === "device.act") return actionLabel(params);
  if (method === "web.click" || method === "web.fill" || method === "web.scroll") {
    const base = method === "web.click"
      ? "点击网页元素"
      : method === "web.fill"
        ? "填写网页输入"
        : "滚动网页元素";
    const target = selectorLabel(params.selector)
      ?? (typeof params.nodeRef === "number" ? `#${params.nodeRef}` : undefined)
      ?? (typeof params.ref === "number" ? `#${params.ref}` : undefined);
    return target ? `${base}「${target}」` : base;
  }
  if (method === "app.launch" || method === "app.stop") {
    const app = textValue(params.appId) ?? textValue(params.app);
    const base = method === "app.launch" ? "启动应用" : "停止应用";
    return app ? `${base} · ${app}` : base;
  }
  if (method === "device.prepare" || method === "capture.start" || method === "capture.stop") {
    const base = method === "device.prepare" ? "准备设备" : method === "capture.start" ? "开始抓包" : "停止抓包";
    const device = textValue(params.deviceId);
    return device ? `${base} · ${device}` : base;
  }
  if (method === "run.start") {
    const parts: string[] = [];
    if (Array.isArray(params.cases)) parts.push(`${params.cases.length} 条用例`);
    if (Array.isArray(params.deviceIds)) parts.push(`${params.deviceIds.length} 台设备`);
    const base = params.kind === "qualify" ? "验证用例" : "启动运行";
    return parts.length ? `${base} · ${parts.join(" / ")}` : base;
  }
  return undefined;
}

function observationView(entry: HomeToolEntry) {
  const params = parseRecord(entry.params);
  const result = parseRecord(entry.result);
  const isWeb = entry.method === "web.observe";
  const origin = isWeb ? "网页" : "原生";
  const question = textValue(params?.visualQuestion);
  const waitForChange = params?.waitForChange === true;
  const { description, regions } = observationGrounding(result);
  const rawSource = textValue(result?.source);
  const stale = typeof result?.stale === "boolean" ? result.stale : undefined;
  const isRetained = rawSource === "run-evidence" || stale === true;
  const truncated = result?.truncated === true;

  let source: { tone: "warn" | "muted"; label: string; title: string } | undefined;
  let note: string | undefined;
  if (isRetained) {
    source = {
      tone: "warn",
      label: "运行留证",
      title: "运行时采集的证据，不代表当前设备状态",
    };
    note = "仅代表运行时采集到的画面，不代表当前设备状态。";
  } else if (result) {
    source = {
      tone: "muted",
      label: "当时观察",
      title: "采集当时的界面，不代表当前设备状态",
    };
    note = "仅代表采集时的画面，不代表当前设备状态。";
  }

  const genericTitle = `调用 ${entry.method}`;
  const title = question
    ? "视觉观察"
    : waitForChange
      ? "等待界面变化"
      : entry.title && entry.title !== genericTitle
        ? entry.title
        : isWeb
          ? "网页观察"
          : "原生界面观察";
  const progress = entry.status === "running"
    ? question
      ? `正在读取${isWeb ? "网页" : "界面"}并等待视觉描述…`
      : waitForChange
        ? "正在等待界面发生变化…"
        : `正在读取当前${isWeb ? "网页" : "界面"}…`
    : undefined;

  return {
    title,
    origin,
    source,
    note,
    appId: textValue(result?.appId),
    deviceId: textValue(params?.deviceId) ?? textValue(result?.deviceId),
    capturedAt: textValue(result?.capturedAt),
    rawSource,
    stale,
    question,
    description,
    regions,
    progress,
    truncated,
    missingDescription: Boolean(entry.status === "ok" && result && !truncated && question && !description),
  };
}

function TextEntry({ entry }: { entry: HomeTextEntry }) {
  if (entry.role === "user") {
    return (
      <div className="home-message home-message--user">
        <div className="home-user-bubble">{entry.text}</div>
      </div>
    );
  }
  // The adapter currently turns terminal session failures into an assistant
  // text entry; show those as errors until entries carry a dedicated kind.
  const failure = entry.text.match(/^会话失败[：:]\s*([\s\S]*)$/);
  if (failure) {
    const message = failure[1].trim();
    return (
      <div className="home-message home-message--error">
        <span className="home-message--error-mark" aria-hidden="true">
          <CircleAlert size={15} strokeWidth={1.75} />
        </span>
        <div className="home-message--error-copy">
          <strong>会话失败</strong>
          {message && <p>{message}</p>}
        </div>
      </div>
    );
  }
  return (
    <div className="home-message home-message--assistant">
      <span className="home-assistant-mark" aria-hidden="true">
        <Sparkles size={15} strokeWidth={1.75} />
      </span>
      <div className="home-assistant-copy">{entry.text}</div>
    </div>
  );
}

function TechnicalDetails({
  method,
  source,
  stale,
  params,
  result,
  resultLabel = "运行结果",
  detail,
  evidence,
}: {
  method?: string;
  source?: string;
  stale?: boolean;
  params?: string;
  result?: string;
  resultLabel?: string;
  detail?: string;
  evidence?: HomeEvidenceRef[];
}) {
  const sourceFact = [source, stale === undefined ? "" : `stale=${stale}`].filter(Boolean).join(" · ");
  const refs = dedupeEvidence(evidence ?? []).flatMap((item, index) => {
    const ref = textValue(item.ref) ?? textValue(item.runId);
    return ref ? [{ item, ref, index }] : [];
  });
  if (!method && !sourceFact && !params && !result && !detail && refs.length === 0) return null;
  return (
    <details className="home-tool-technical">
      <summary>技术详情</summary>
      <div className="home-tool-technical-body">
        {(method || sourceFact) && (
          <dl className="home-tool-technical-facts">
            {method && (
              <div>
                <dt>方法</dt>
                <dd><code>{method}</code></dd>
              </div>
            )}
            {sourceFact && (
              <div>
                <dt>来源</dt>
                <dd><code>{sourceFact}</code></dd>
              </div>
            )}
          </dl>
        )}
        {params && (
          <div className="home-tool-technical-block">
            <span>调用参数</span>
            <pre>{params}</pre>
          </div>
        )}
        {result && (
          <div className="home-tool-technical-block">
            <span>{resultLabel}</span>
            <pre>{result}</pre>
          </div>
        )}
        {detail && (
          <div className="home-tool-technical-block">
            <span>补充信息</span>
            <pre>{detail}</pre>
          </div>
        )}
        {refs.length > 0 && (
          <div className="home-tool-technical-block">
            <span>证据引用</span>
            <ul className="home-tool-technical-refs">
              {refs.map(({ item, ref, index }) => {
                const availability = evidenceAvailability(item);
                return (
                  <li key={`${item.kind}:${ref}:${index}`}>
                    <span>{EVIDENCE_KIND_LABEL[item.kind] ?? item.kind}</span>
                    <code>{ref}</code>
                    {availability && availability !== "available" && (
                      <span>{evidenceStatusLabel(availability)}</span>
                    )}
                  </li>
                );
              })}
            </ul>
          </div>
        )}
      </div>
    </details>
  );
}

function ToolError({ detail, summary }: { detail?: string; summary?: string }) {
  const body = detail ?? summary;
  if (!body) return null;
  const title = summary && summary !== "工具调用失败" && summary !== body ? summary : "失败原因";
  return (
    <div className="home-tool-error" role="note">
      <CircleAlert size={14} strokeWidth={1.75} aria-hidden="true" />
      <div className="home-tool-error-copy">
        <strong>{title}</strong>
        {body !== title && <pre>{body}</pre>}
      </div>
    </div>
  );
}

function ToolEntry({ entry, onOpenRun }: { entry: HomeToolEntry; onOpenRun: (runId: string) => void }) {
  const status = TOOL_STATUS[entry.status];
  const localInput = entry.method === "agent.localInput";
  const derived = derivedToolTitle(entry.method, parseRecord(entry.params));
  const genericTitle = `调用 ${entry.method}`;
  const title = derived
    ?? (entry.title && entry.title !== genericTitle ? entry.title : METHOD_LABEL[entry.method] ?? entry.title);
  const showSummary = Boolean(entry.summary && entry.status !== "error" && entry.summary !== title);
  return (
    <article className={"home-tool home-tool--" + entry.status} aria-busy={entry.status === "running"}>
      <span className="home-tool-mark" aria-hidden="true">
        {entry.status === "running"
          ? <LoaderCircle className="home-tool-spinner" size={15} strokeWidth={1.75} />
          : entry.status === "error"
            ? <CircleX size={15} strokeWidth={1.75} />
            : <Wrench size={15} strokeWidth={1.75} />}
      </span>
      <div className="home-tool-copy">
        <div className="home-tool-line">
          {title && <span className="home-tool-title">{title}</span>}
          <Badge tone={status.tone}>{status.label}</Badge>
          {entry.durationMs !== undefined && <span className="home-tool-duration">用时 {duration(entry.durationMs)}</span>}
        </div>
        {showSummary && <p className="home-tool-summary">{entry.summary}</p>}
        {entry.status === "error" && <ToolError summary={entry.summary} detail={entry.detail} />}
        {entry.evidence && entry.evidence.length > 0 && (
          <div className="home-tool-evidence">
            <span className="home-tool-section-label">关联证据</span>
            <EvidenceItems items={entry.evidence} onOpenRun={onOpenRun} />
          </div>
        )}
        <TechnicalDetails
          method={entry.method}
          params={localInput ? undefined : entry.params}
          result={localInput ? undefined : entry.result}
          detail={entry.status !== "error" ? entry.detail : undefined}
          evidence={entry.evidence}
        />
      </div>
    </article>
  );
}

function ObservationEntry({ entry, onOpenRun }: { entry: HomeToolEntry; onOpenRun: (runId: string) => void }) {
  const status = TOOL_STATUS[entry.status];
  const view = observationView(entry);
  return (
    <article
      className={"home-tool home-observation home-tool--" + entry.status}
      aria-busy={entry.status === "running"}
    >
      <span className="home-tool-mark" aria-hidden="true">
        {entry.status === "running"
          ? <LoaderCircle className="home-tool-spinner" size={15} strokeWidth={1.75} />
          : entry.status === "error"
            ? <CircleX size={15} strokeWidth={1.75} />
            : <ScanEye size={15} strokeWidth={1.75} />}
      </span>
      <div className="home-tool-copy">
        <div className="home-tool-line">
          <span className="home-observation-title">{view.title}</span>
          {view.source && <Badge tone={view.source.tone} title={view.source.title}>{view.source.label}</Badge>}
          <Badge tone={status.tone}>{status.label}</Badge>
          {entry.durationMs !== undefined && <span className="home-tool-duration">用时 {duration(entry.durationMs)}</span>}
        </div>
        {(view.origin || view.appId || view.deviceId || view.capturedAt) && (
          <div className="home-observation-context">
            <span className="home-observation-context-item" title={`观察来源：${view.origin}`}>
              来源 {view.origin}
            </span>
            {view.appId && (
              <span className="home-observation-context-item" title={view.appId}>App {view.appId}</span>
            )}
            {view.deviceId && (
              <span className="home-observation-context-item" title={view.deviceId}>设备 {view.deviceId}</span>
            )}
            {view.capturedAt && (
              <span className="home-observation-context-item">
                采集于 <time dateTime={view.capturedAt} title={view.capturedAt}>{shortTimestamp(view.capturedAt)}</time>
              </span>
            )}
          </div>
        )}
        {view.progress && <p className="home-observation-progress">{view.progress}</p>}
        {view.note && (
          <p className={"home-observation-note home-observation-note--" + (view.source?.tone ?? "muted")}>
            {view.source?.tone === "warn" && <TriangleAlert size={13} strokeWidth={1.75} aria-hidden="true" />}
            <span>{view.note}</span>
          </p>
        )}
        {view.question && (
          <div className="home-observation-block home-observation-block--question">
            <span>视觉问题</span>
            <p>{view.question}</p>
          </div>
        )}
        {view.description && (
          <div className="home-observation-block">
            <span>观察结果</span>
            <p>{view.description}</p>
          </div>
        )}
        {view.regions.length > 0 && (
          <div className="home-observation-block">
            <span>定位区域</span>
            <ul className="home-grounding-regions">
              {view.regions.map((region, index) => {
                const box = region.box;
                const boxLabel = box ? box.map(value => Math.round(value)).join(", ") : undefined;
                return (
                  <li key={`${region.label}:${index}`}>
                    <span className="home-grounding-label">{region.label}</span>
                    {boxLabel && (
                      <code className="home-grounding-box" title={box ? `[${box.join(", ")}]` : undefined}>
                        {boxLabel}
                      </code>
                    )}
                  </li>
                );
              })}
            </ul>
          </div>
        )}
        {view.truncated && <p className="home-observation-empty">原始结果已截断，证据引用仍可查看。</p>}
        {view.missingDescription && <p className="home-observation-empty">本次观察未返回视觉描述。</p>}
        {entry.summary && entry.status !== "error" && <p className="home-tool-summary">{entry.summary}</p>}
        {entry.status === "error" && <ToolError summary={entry.summary} detail={entry.detail} />}
        {entry.evidence && entry.evidence.length > 0 && (
          <div className="home-tool-evidence">
            <span className="home-tool-section-label">关联证据</span>
            <EvidenceItems items={entry.evidence} onOpenRun={onOpenRun} />
          </div>
        )}
        <TechnicalDetails
          method={entry.method}
          source={view.rawSource}
          stale={view.stale}
          detail={entry.status !== "error" ? entry.detail : undefined}
          params={entry.params}
          result={entry.result}
          resultLabel="原始观察结果"
          evidence={entry.evidence}
        />
      </div>
    </article>
  );
}

function base64ToText(base64: string) {
  try {
    const binary = atob(base64);
    const bytes = Uint8Array.from(binary, char => char.charCodeAt(0));
    return new TextDecoder("utf-8").decode(bytes);
  } catch {
    return undefined;
  }
}

interface EvidencePreviewContent {
  kind: string;
  mediaType: string;
  bodyBase64: string;
  imageUrl?: string;
  text?: string;
}

function evidencePreviewContent(body: { kind: string; mediaType: string; bodyBase64: string }): EvidencePreviewContent {
  const content: EvidencePreviewContent = { ...body };
  if (body.kind === "screenshot") {
    content.imageUrl = `data:${body.mediaType};base64,${body.bodyBase64}`;
    return content;
  }
  const text = base64ToText(body.bodyBase64);
  if (text !== undefined) {
    try {
      content.text = JSON.stringify(JSON.parse(text), null, 2);
    } catch {
      content.text = text;
    }
  }
  return content;
}

function evidencePreviewErrorCopy(error: unknown) {
  if (error instanceof StudioError && error.code === "EVIDENCE_NOT_FOUND") {
    return "这份证据已缺失或过期，无法读取内容。";
  }
  if (error instanceof StudioError && error.code === "AGENT_EVIDENCE_INVALID") {
    return "证据内容格式无效，无法预览。";
  }
  return error instanceof Error && error.message ? error.message : "读取证据失败。";
}

// On-demand preview for evidence-store backed items. Bytes are fetched only
// when the operator expands the item, through the exact workspace and session
// the adapter stamped onto the reference, so a session switch can never show
// another session's artifact. Results cache per item; closing and reopening
// does not refetch, while an error can be retried explicitly.
function EvidencePreviewItem({
  workspaceId,
  sessionId,
  evidenceId,
  label,
  children,
}: {
  workspaceId: string;
  sessionId: string;
  evidenceId: string;
  label: string;
  children: React.ReactNode;
}) {
  const [expanded, setExpanded] = useState(false);
  const [content, setContent] = useState<EvidencePreviewContent | undefined>();
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | undefined>();
  const generation = useRef(0);
  const inflight = useRef(false);

  const load = () => {
    if (inflight.current) return;
    inflight.current = true;
    const ticket = ++generation.current;
    setLoading(true);
    setError(undefined);
    void fetchAgentEvidence(workspaceId, sessionId, evidenceId).then(body => {
      if (generation.current !== ticket) return;
      setContent(evidencePreviewContent(body));
      setLoading(false);
    }).catch(reason => {
      if (generation.current !== ticket) return;
      setError(evidencePreviewErrorCopy(reason));
      setLoading(false);
    }).finally(() => {
      inflight.current = false;
    });
  };

  useEffect(() => {
    if (!expanded || content || error || loading) return;
    load();
  }, [expanded]);

  return (
    <div className="home-evidence-preview-item">
      <button
        type="button"
        className="home-evidence-item home-evidence-item--action"
        aria-expanded={expanded}
        title={expanded ? `收起 ${label} 预览` : `预览 ${label}`}
        aria-label={`${expanded ? "收起" : "预览"} ${label}`}
        onClick={() => setExpanded(value => !value)}
      >
        {children}
      </button>
      {expanded && (
        <div className="home-evidence-preview">
          {loading && (
            <p className="home-evidence-preview-status" role="status">
              <LoaderCircle className="home-tool-spinner" size={13} strokeWidth={1.75} aria-hidden="true" />
              <span>正在读取证据内容…</span>
            </p>
          )}
          {!loading && error && (
            <div className="home-evidence-preview-error" role="note">
              <CircleAlert size={13} strokeWidth={1.75} aria-hidden="true" />
              <span>{error}</span>
              <Button size="sm" variant="secondary" onClick={load}>重试</Button>
            </div>
          )}
          {!loading && !error && content?.imageUrl && (
            <img
              className="home-evidence-preview-image"
              src={content.imageUrl}
              alt={`${label} 原图`}
            />
          )}
          {!loading && !error && content && !content.imageUrl && content.text !== undefined && (
            <pre className="home-evidence-preview-tree">{content.text}</pre>
          )}
          {!loading && !error && content && !content.imageUrl && content.text === undefined && (
            <p className="home-evidence-preview-status">证据内容不是可预览的文本，无法展示。</p>
          )}
        </div>
      )}
    </div>
  );
}

function EvidenceItems({ items, onOpenRun }: { items: HomeEvidenceRef[]; onOpenRun: (runId: string) => void }) {
  const unique = dedupeEvidence(items);
  if (unique.length === 0) return null;
  return (
    <div className="home-evidence-items">
      {unique.map((item, index) => {
        const Icon = EVIDENCE_ICON[item.kind] ?? FileBox;
        const kindLabel = EVIDENCE_KIND_LABEL[item.kind] ?? item.kind;
        const label = textValue(item.label) ?? kindLabel;
        const showKind = label !== kindLabel;
        const availability = evidenceAvailability(item);
        const statusLabel = evidenceStatusLabel(availability);
        const runId = textValue(item.runId);
        const canOpenRun = Boolean(runId) && !statusLabel;
        const canPreview = !statusLabel
          && typeof item.workspaceId === "string" && Boolean(item.workspaceId)
          && typeof item.sessionId === "string" && Boolean(item.sessionId)
          && Boolean(textValue(item.ref));
        const body = (
          <>
            <span className={"home-evidence-icon home-evidence-icon--" + item.kind} aria-hidden="true">
              <Icon size={14} strokeWidth={1.75} />
            </span>
            <span className="home-evidence-copy">
              <span className="home-evidence-title">
                <strong title={label}>{label}</strong>
                {showKind && <span className="home-evidence-kind">{kindLabel}</span>}
              </span>
              {statusLabel && (
                <span className={"home-evidence-state" + (availability === "missing" ? " home-evidence-state--missing" : "")}>
                  {statusLabel}
                </span>
              )}
            </span>
            {canPreview && (
              <span className="home-evidence-open" aria-hidden="true">
                <span className="home-evidence-open-label">预览</span>
                <Eye size={12} strokeWidth={1.75} />
              </span>
            )}
            {!canPreview && canOpenRun && (
              <span className="home-evidence-open" aria-hidden="true">
                <span className="home-evidence-open-label">打开运行</span>
                <ArrowUpRight size={12} strokeWidth={1.75} />
              </span>
            )}
          </>
        );
        const key = `${item.kind}:${runId ?? item.ref ?? item.label}:${index}`;
        if (canPreview) {
          return (
            <EvidencePreviewItem
              key={key}
              workspaceId={item.workspaceId as string}
              sessionId={item.sessionId as string}
              evidenceId={item.ref as string}
              label={label}
            >
              {body}
            </EvidencePreviewItem>
          );
        }
        return canOpenRun && runId
          ? (
            <button
              type="button"
              className="home-evidence-item home-evidence-item--action"
              key={key}
              title={`打开运行 ${runId}`}
              aria-label={`打开运行 ${label} ${runId}`}
              onClick={() => onOpenRun(runId)}
            >
              {body}
            </button>
          )
          : <div className="home-evidence-item home-evidence-item--static" key={key}>{body}</div>;
      })}
    </div>
  );
}

function ReportEntry({ entry, onOpenRun }: { entry: HomeReportEntry; onOpenRun: (runId: string) => void }) {
  const items = dedupeEvidence(entry.items);
  const runIds = Array.from(new Set(items.flatMap(item => {
    const runId = textValue(item.runId);
    const statusLabel = evidenceStatusLabel(evidenceAvailability(item));
    return runId && !statusLabel ? [runId] : [];
  })));
  const evidence = items.filter(item => {
    const runId = textValue(item.runId);
    return !runId || Boolean(evidenceStatusLabel(evidenceAvailability(item)));
  });
  return (
    <article className="home-ai-report">
      <header className="home-ai-report-head">
        <span className="home-ai-report-title">
          <FileCheck2 size={15} strokeWidth={1.75} aria-hidden="true" />
          <span>验证报告</span>
        </span>
        {runIds.length > 0 && (
          <div className="home-ai-report-actions">
            {runIds.map(runId => (
              <button
                key={runId}
                type="button"
                className="home-ai-link home-ai-link--primary"
                onClick={() => onOpenRun(runId)}
                title={runId}
                aria-label={`打开运行详情 ${runId}`}
              >
                打开运行详情 {runIds.length > 1 && runId.slice(-6)}
                <ArrowUpRight size={12} strokeWidth={1.75} aria-hidden="true" />
              </button>
            ))}
          </div>
        )}
      </header>
      {entry.summary && <div className="home-ai-report-body"><p>{entry.summary}</p></div>}
      {evidence.length > 0 && <EvidenceItems items={evidence} onOpenRun={onOpenRun} />}
      <TechnicalDetails evidence={items} />
    </article>
  );
}

function demonstrationNodeCopy(node: HomeScreenNode) {
  const primary = node.text || node.label || node.id || node.role || `节点 #${node.ref}`;
  const meta = [
    node.role,
    node.id && node.id !== primary ? node.id : undefined,
  ].filter(Boolean).join(" · ");
  return { primary, meta };
}

function localInputNodeCopy(node: HomeScreenNode) {
  const localLabel = node.localInputLabel?.trim() ?? "";
  const label = node.label?.trim() ?? "";
  const role = node.role?.trim() ?? "";
  const id = node.id?.trim() ?? "";
  const primary = localLabel || label || id || role || "受保护输入框";
  const meta = [role, !localLabel ? id : ""].filter(value => value && value !== primary).join(" · ");
  return { primary, meta };
}

function localInputUnavailableCopy(reason?: string) {
  if (reason === "AGENT_LOCAL_INPUT_SELECTOR_UNAVAILABLE") {
    return "受保护输入框缺少唯一可定位的节点 ID，无法安全输入。";
  }
  if (reason === "AGENT_NODE_DISABLED") {
    return "受保护输入框当前不可用。";
  }
  return "当前观察中的受保护输入框无法安全定位。";
}

const PREVIEW_PRIMITIVE_LABEL: Record<string, string> = {
  tap: "点按",
  longPress: "长按",
  type: "输入文本",
  key: "按键",
  back: "返回",
  home: "回到主屏",
  act: "界面操作",
  "web.click": "点击网页元素",
  "web.fill": "填写网页输入",
};

// Reason tokens are stable machine codes from the scope resolver; localize
// the known ones and show unknown tokens verbatim so a new verdict never
// renders as a misleading explanation.
const PREVIEW_REASON_LABEL: Record<string, string> = {
  data_scope_unclassified: "无法确认本次操作涉及的数据范围。",
  data_scope_resolution_unavailable: "暂时无法读取测试环境配置。",
  data_scope_not_declared: "当前应用尚未声明可重置的测试环境。",
  data_scope_declaration_stale: "应用或网络配置已变化，请重新确认测试范围。",
  data_scope_device_unknown: "当前会话缺少目标设备。",
  data_scope_receiver_unknown: "无法确认当前接收操作的应用。",
  data_scope_package_mismatch: "前台应用与已授权的测试应用不一致。",
  data_scope_document_origin_unverified: "无法确认当前网页来源。",
  data_scope_frame_origin_unverified: "无法确认嵌入页面来源。",
  data_scope_origin_not_declared: "网页来源超出已授权的测试范围。",
};

function previewPrimitiveLabel(primitive?: string) {
  if (!primitive) return undefined;
  return PREVIEW_PRIMITIVE_LABEL[primitive] ?? primitive;
}

function previewTargetCopy(preview: HomeApprovalPreview) {
  const target = preview.target;
  if (!target) return undefined;
  const primary = textValue(target.text) ?? textValue(target.label) ?? textValue(target.id) ?? textValue(target.tag);
  const meta: string[] = [];
  const role = textValue(target.role) ?? textValue(target.tag);
  if (role && role !== primary) meta.push(role);
  const id = textValue(target.id);
  if (id && id !== primary) meta.push(id);
  const selector = selectorLabel(target.selector);
  if (selector && selector !== primary && !meta.includes(selector)) meta.push(selector);
  if (!primary && meta.length === 0) return undefined;
  return { primary: primary ?? meta[0] ?? "", meta: meta.filter(item => item !== primary).join(" · ") };
}

function previewInputCopy(preview: HomeApprovalPreview) {
  const input = preview.input;
  if (!input?.present) return undefined;
  const details: string[] = [];
  if (input.replace !== undefined) details.push(input.replace ? "覆盖" : "追加");
  if (input.length !== undefined) details.push(`${input.length} 个字符`);
  const meta = details.join(" · ");
  if (input.redacted) {
    return { sensitive: true, text: `受保护内容，已隐去${meta ? "，" + meta : ""}` };
  }
  const text = input.length === 0 ? "空文本" : input.preview;
  if (!text) return undefined;
  return { sensitive: false, text, meta };
}

function PreviewFact({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div className="home-confirm-preview-row">
      <dt>{label}</dt>
      <dd>{children}</dd>
    </div>
  );
}

// Structured rendering of pending.data.preview for app_action approvals.
// Everything shown here comes from the engine's sanitized preview shape; raw
// dispatch params never reach this card.
function ApprovalPreviewFacts({ preview }: { preview: HomeApprovalPreview }) {
  const appId = textValue(preview.appId);
  const packageId = textValue(preview.package);
  const deviceId = textValue(preview.deviceId);
  const surface = preview.surface;
  const isWeb = surface?.kind === "web";
  const surfaceApp = !isWeb ? textValue(surface?.appId) : undefined;
  const target = previewTargetCopy(preview);
  const input = previewInputCopy(preview);
  const primitive = previewPrimitiveLabel(preview.primitive);
  const reason = preview.reason
    ? PREVIEW_REASON_LABEL[preview.reason] ?? preview.reason
    : undefined;

  const appLabel = appId && packageId && packageId !== appId
    ? `${appId}（${packageId}）`
    : packageId ?? appId;
  const objectParts: { value: string; code?: boolean }[] = [];
  if (appLabel) objectParts.push({ value: appLabel, code: true });
  if (isWeb && surface && (textValue(surface.title) || textValue(surface.url))) {
    const page = [textValue(surface.title), textValue(surface.url)].filter(Boolean).join(" · ");
    objectParts.push({ value: page });
  }
  if (surfaceApp && surfaceApp !== packageId) objectParts.push({ value: `前台应用 ${surfaceApp}`, code: true });
  if (deviceId) objectParts.push({ value: `设备 ${deviceId}`, code: true });

  return (
    <dl className="home-confirm-preview">
      {objectParts.length > 0 && (
        <PreviewFact label="操作对象">
          {objectParts.map((part, index) => (
            <span className="home-confirm-preview-part" key={index}>
              {part.code ? <code>{part.value}</code> : part.value}
            </span>
          ))}
        </PreviewFact>
      )}
      {primitive && (
        <PreviewFact label="动作">
          {primitive}{preview.durationMs !== undefined && " · " + preview.durationMs + " 毫秒"}
        </PreviewFact>
      )}
      {target && (
        <PreviewFact label="控件">
          <span className="home-confirm-preview-control">
            <strong title={target.primary}>{target.primary}</strong>
            {target.meta && <span title={target.meta}>{target.meta}</span>}
          </span>
        </PreviewFact>
      )}
      {input && (
        <PreviewFact label="输入内容">
          {input.sensitive
            ? <span className="home-confirm-preview-sensitive">{input.text}</span>
            : (
              <span className="home-confirm-preview-control">
                <code className="home-confirm-preview-input">{input.text}</code>
                {input.meta && <span>{input.meta}</span>}
              </span>
            )}
        </PreviewFact>
      )}
      {reason && <PreviewFact label="原因">{reason}</PreviewFact>}
    </dl>
  );
}

export interface LocalInputControls {
  observationId?: string;
  nodeRef?: number;
  text: string;
  replace: boolean;
  disabledReason?: string;
  onSelectNode: (observationId: string, nodeRef: number) => void;
  onTextChange: (text: string) => void;
  onReplaceChange: (replace: boolean) => void;
  onSubmit: (entryId: string, observationId: string, nodeRef: number) => void;
}

function DemonstrationPicker({
  entryId,
  demonstration,
  disabledReason,
  localInput,
  onDemonstrate,
}: {
  entryId: string;
  demonstration: HomeDemonstration;
  disabledReason?: string;
  localInput?: LocalInputControls;
  onDemonstrate: (observationId: string, nodeRef: number, action: HomeDemonstrateAction) => void;
}) {
  const nodes = demonstration.screen.nodes.filter(canDemonstrateNode);
  const pinned = demonstration.localInputTarget;
  const localNodes = localInput ? demonstration.screen.nodes.filter(node =>
    canLocalInputNode(node) && (!pinned || pinned.nodeRef === node.ref)) : [];
  const unavailableLocalNodes = localInput
    ? demonstration.screen.nodes.filter(node => Boolean(node.localInputReason))
    : [];
  const localInputBlockedReason = localInput && pinned &&
    (pinned.observationId !== demonstration.screen.observationId || localNodes.length !== 1)
    ? "输入目标已变化，请重新观察后再输入。"
    : Boolean(localInput)
    && demonstration.screen.truncated
    && Boolean(demonstration.screen.protected || demonstration.screen.valuesRedacted)
    ? "本次观察已截断，无法唯一定位受保护输入框。请重新观察完整页面后再输入。"
    : unavailableLocalNodes.length > 0 && localNodes.length === 0
      ? localInputUnavailableCopy(unavailableLocalNodes[0].localInputReason)
      : undefined;
  const partialLocalInputNote = !localInputBlockedReason
    && !pinned
    && localNodes.length > 0
    && unavailableLocalNodes.length > 0
    ? "部分受保护输入框缺少唯一可定位的节点 ID，未列入可选目标。"
    : undefined;
  const hasLocalInput = Boolean(localInput)
    && (localNodes.length > 0 || Boolean(localInputBlockedReason));
  if (nodes.length === 0 && !hasLocalInput) return null;
  const observationId = demonstration.screen.observationId;
  const selectedNode = localInput && !localInputBlockedReason
    ? localNodes.find(node =>
      localInput.observationId === observationId
      && localInput.nodeRef === node.ref)
    : undefined;
  const selectedCopy = selectedNode ? localInputNodeCopy(selectedNode) : undefined;
  return (
    <details className="home-demonstrate" open>
      <summary>
        <span className="home-demonstrate-summary">
          {nodes.length > 0
            ? <MousePointerClick size={14} strokeWidth={1.75} aria-hidden="true" />
            : <KeyRound size={14} strokeWidth={1.75} aria-hidden="true" />}
          <span>{nodes.length > 0 ? "手动示范" : "本机输入"}</span>
          <span className="home-demonstrate-count">
            {nodes.length > 0
              ? `${nodes.length} 个节点`
              : localNodes.length > 0
                ? `${localNodes.length} 个节点`
                : "不可用"}
          </span>
        </span>
      </summary>
      {nodes.length > 0 && (
        <p className="home-demonstrate-note">
          仅对本次观察有效。点击「点按」或「长按」才会执行，随后自动读回并继续会话。
        </p>
      )}
      {demonstration.screen.truncated && (
        <p className="home-demonstrate-note">本次观察已截断，仅列出已返回的节点。</p>
      )}
      {nodes.length > 0 && (
        <div className="home-demonstrate-list" role="group" aria-label="当前观察节点">
          {nodes.map(node => {
            const { primary, meta } = demonstrationNodeCopy(node);
            return (
              <div className="home-demonstrate-node" key={node.ref}>
                <div className="home-demonstrate-node-copy">
                  <code className="home-demonstrate-ref">#{node.ref}</code>
                  <div className="home-demonstrate-label">
                    <strong title={primary}>{primary}</strong>
                    {meta && <span title={meta}>{meta}</span>}
                  </div>
                </div>
                <div className="home-demonstrate-actions">
                  <Button
                    size="sm"
                    variant="secondary"
                    disabledReason={disabledReason}
                    aria-label={`点按节点 #${node.ref} ${primary}`}
                    onClick={() => onDemonstrate(observationId, node.ref, "tap")}
                  >点按</Button>
                  <Button
                    size="sm"
                    variant="secondary"
                    disabledReason={disabledReason}
                    aria-label={`长按节点 #${node.ref} ${primary}`}
                    onClick={() => onDemonstrate(observationId, node.ref, "longPress")}
                  >长按</Button>
                </div>
              </div>
            );
          })}
        </div>
      )}
      {hasLocalInput && localInput && (
        <div
          className={"home-local-input" + (localInputBlockedReason ? " is-unavailable" : "")}
          aria-disabled={localInputBlockedReason ? "true" : undefined}
        >
          {nodes.length > 0 && (
            <div className="home-local-input-head">
              <span className="home-local-input-title">
                <KeyRound size={14} strokeWidth={1.75} aria-hidden="true" />
                <span>本机输入</span>
              </span>
              <span className="home-demonstrate-count">
                {localInputBlockedReason ? "不可用" : `${localNodes.length} 个节点`}
              </span>
            </div>
          )}
          {localInputBlockedReason && (
            <p className="home-demonstrate-note" role="status">{localInputBlockedReason}</p>
          )}
          {!localInputBlockedReason && localNodes.length > 0 && (
            <>
              {partialLocalInputNote && (
                <p className="home-demonstrate-note">{partialLocalInputNote}</p>
              )}
              <div
                className="home-demonstrate-list home-local-input-list"
                role="group"
                aria-label="可本机输入的节点"
              >
                {localNodes.map(node => {
                  const { primary, meta } = localInputNodeCopy(node);
                  const selected = selectedNode?.ref === node.ref;
                  return (
                    <div
                      className={"home-demonstrate-node home-local-input-node" + (selected ? " is-selected" : "")}
                      key={node.ref}
                    >
                      <div className="home-demonstrate-node-copy">
                        <code className="home-demonstrate-ref">#{node.ref}</code>
                        <div className="home-demonstrate-label">
                          <strong title={primary}>{primary}</strong>
                          {meta && <span title={meta}>{meta}</span>}
                        </div>
                      </div>
                      <div className="home-demonstrate-actions">
                        <Button
                          size="sm"
                          variant={selected ? "primary" : "secondary"}
                          disabledReason={localInput.disabledReason}
                          aria-pressed={selected}
                          onClick={() => localInput.onSelectNode(observationId, node.ref)}
                        >{selected ? "已选择" : "选择"}</Button>
                      </div>
                    </div>
                  );
                })}
              </div>
              {selectedNode && (
                <form
                  className="home-local-input-form"
                  onSubmit={event => {
                    event.preventDefault();
                    if (localInput.text.length === 0 || localInput.disabledReason) return;
                    localInput.onSubmit(entryId, observationId, selectedNode.ref);
                  }}
                >
                  <div className="home-local-input-target">
                    <KeyRound size={13} strokeWidth={1.75} aria-hidden="true" />
                    <span className="home-local-input-target-label">输入到</span>
                    <code className="home-demonstrate-ref">#{selectedNode.ref}</code>
                    <span className="home-local-input-target-name" title={selectedCopy?.primary}>
                      {selectedCopy?.primary}
                    </span>
                  </div>
                  <Input
                    className="home-local-input-field"
                    size="sm"
                    type="password"
                    autoComplete="off"
                    spellCheck={false}
                    aria-label="本机输入内容"
                    placeholder="输入受保护内容"
                    value={localInput.text}
                    disabled={Boolean(localInput.disabledReason)}
                    onChange={event => localInput.onTextChange(event.target.value)}
                  />
                  <div className="home-local-input-actions">
                    <Switch
                      checked={localInput.replace}
                      onChange={localInput.onReplaceChange}
                      label="替换当前内容"
                      disabled={Boolean(localInput.disabledReason)}
                    />
                    <Button
                      type="submit"
                      size="sm"
                      variant="primary"
                      disabledReason={localInput.disabledReason}
                      disabled={localInput.text.length === 0}
                    >提交</Button>
                  </div>
                  <p className="home-local-input-note">
                    内容只在本机发送给设备，不保存、不展示、不进入聊天记录
                  </p>
                </form>
              )}
            </>
          )}
        </div>
      )}
    </details>
  );
}

function ConfirmEntry({
  entry,
  disabled,
  readOnly,
  demonstration,
  demonstrating,
  demoDisabledReason,
  localInput,
  localInputSubmitting,
  onChoose,
  onDemonstrate,
}: {
  entry: HomeConfirmEntry;
  disabled: boolean;
  readOnly?: boolean;
  demonstration?: HomeDemonstration;
  demonstrating: boolean;
  demoDisabledReason?: string;
  localInput?: LocalInputControls;
  localInputSubmitting?: boolean;
  onChoose: (entryId: string, optionId: string) => void;
  onDemonstrate: (
    entryId: string,
    observationId: string,
    nodeRef: number,
    action: HomeDemonstrateAction,
  ) => void;
}) {
  const isQuestion = entry.options.length === 0;
  const resolved = entry.options.find(option => option.id === entry.resolvedOptionId);
  const risk = entry.risk ? RISK[entry.risk] : undefined;
  const showRisk = Boolean(risk && (!isQuestion || entry.risk !== "low"));
  const hasReplyHint = Boolean(entry.detail?.includes("输入框"));
  const preview = entry.preview;
  const activeDemonstration = demonstration?.pendingId === entry.id
    ? demonstration
    : undefined;
  return (
    <article
      className={isQuestion ? "home-confirm home-confirm--question" : "home-confirm"}
      aria-busy={disabled}
    >
      <div className="home-confirm-head">
        <span className="home-confirm-mark" aria-hidden="true">
          {isQuestion
            ? <MessageCircleQuestion size={16} strokeWidth={1.75} />
            : <ShieldAlert size={16} strokeWidth={1.75} />}
        </span>
        <div className="home-confirm-copy">
          <div className="home-confirm-title">
            <strong>{isQuestion ? "需要你的回复" : "需要你确认"}</strong>
            {showRisk && risk && <Badge tone={risk.tone}>{risk.label}</Badge>}
          </div>
          <p>{entry.question}</p>
          {preview && <ApprovalPreviewFacts preview={preview} />}
          {entry.detail && !preview && <span className="home-confirm-detail">{entry.detail}</span>}
        </div>
      </div>
      {!isQuestion && risk?.hint && !resolved && (
        <p className="home-confirm-risk-hint">{risk.hint}</p>
      )}
      {resolved ? (
        <p className="home-confirm-resolved">
          <CheckCircle2 size={14} strokeWidth={1.75} aria-hidden="true" />
          已选择：{resolved.label}
        </p>
      ) : (
        <>
          {localInputSubmitting ? (
            <p className="home-confirm-hint" role="status">
              <LoaderCircle className="home-tool-spinner" size={13} strokeWidth={1.75} aria-hidden="true" />
              <span>正在发送本机输入并读回界面…</span>
            </p>
          ) : demonstrating ? (
            <p className="home-confirm-hint" role="status">
              <LoaderCircle className="home-tool-spinner" size={13} strokeWidth={1.75} aria-hidden="true" />
              <span>正在执行示范并读回界面…</span>
            </p>
          ) : readOnly ? (
            <p className="home-confirm-hint">当前工作区已关闭首页 Agent，仅可查看历史记录。</p>
          ) : activeDemonstration && (
            <DemonstrationPicker
              entryId={entry.id}
              demonstration={activeDemonstration}
              disabledReason={demoDisabledReason}
              localInput={localInput}
              onDemonstrate={(observationId, nodeRef, action) =>
                onDemonstrate(entry.id, observationId, nodeRef, action)}
            />
          )}
          {isQuestion && !hasReplyHint && !readOnly && !demonstrating && !localInputSubmitting && (
            <p className="home-confirm-hint">
              <CornerDownLeft size={13} strokeWidth={1.75} aria-hidden="true" />
              <span>在下方输入框回复即可继续当前会话。</span>
            </p>
          )}
        </>
      )}
      {!resolved && !isQuestion && !readOnly && !demonstrating && !localInputSubmitting && (
        <div className="home-confirm-actions">
          {entry.options.map(option => (
            <Button
              key={option.id}
              size="sm"
              variant={option.tone === "danger" ? "danger" : option.tone === "primary" ? "primary" : "secondary"}
              disabled={disabled || Boolean(demoDisabledReason)}
              onClick={() => onChoose(entry.id, option.id)}
            >
              {option.label}
            </Button>
          ))}
          {disabled && <span className="home-confirm-pending" role="status">正在提交…</span>}
        </div>
      )}
    </article>
  );
}

export function ConversationEntry({
  entry,
  confirming,
  readOnly,
  demonstration,
  demonstrating,
  demoDisabledReason,
  localInput,
  localInputSubmitting,
  onConfirm,
  onDemonstrate,
  onOpenRun,
}: {
  entry: HomeConversationEntry;
  confirming: boolean;
  readOnly?: boolean;
  demonstration?: HomeDemonstration;
  demonstrating: boolean;
  demoDisabledReason?: string;
  localInput?: LocalInputControls;
  localInputSubmitting?: boolean;
  onConfirm: (entryId: string, optionId: string) => void;
  onDemonstrate: (
    entryId: string,
    observationId: string,
    nodeRef: number,
    action: HomeDemonstrateAction,
  ) => void;
  onOpenRun: (runId: string) => void;
}) {
  if (entry.kind === "text") return <TextEntry entry={entry} />;
  if (entry.kind === "tool") {
    return entry.method === "device.observe" || entry.method === "web.observe"
      ? <ObservationEntry entry={entry} onOpenRun={onOpenRun} />
      : <ToolEntry entry={entry} onOpenRun={onOpenRun} />;
  }
  if (entry.kind === "report") return <ReportEntry entry={entry} onOpenRun={onOpenRun} />;
  return (
    <ConfirmEntry
      entry={entry}
      disabled={confirming}
      readOnly={readOnly}
      demonstration={demonstration}
      demonstrating={demonstrating}
      demoDisabledReason={demoDisabledReason}
      localInput={localInput}
      localInputSubmitting={localInputSubmitting}
      onChoose={onConfirm}
      onDemonstrate={onDemonstrate}
    />
  );
}

export function ConversationError({ message }: { message: string }) {
  return (
    <div className="home-conversation-error" role="alert">
      <span className="home-conversation-error-icon" aria-hidden="true">
        <CircleAlert size={15} strokeWidth={1.75} />
      </span>
      <div className="home-conversation-error-copy">
        <strong>操作未完成</strong>
        <p>{message}</p>
      </div>
    </div>
  );
}
