import type { AgentDraftAvailability, MethodParams } from "../../generated/protocol";
import { call, type EngineEvent } from "../../bridge";
import type {
  HomeApprovalPreview,
  HomeApprovalPreviewInput,
  HomeApprovalPreviewSurface,
  HomeConfirmEntry,
  HomeConfirmOption,
  HomeConversationEntry,
  HomeDemonstrateAction,
  HomeDemonstration,
  HomeEvidenceKind,
  HomeEvidenceRef,
  HomeLocalInputTarget,
  HomeModelCall,
  HomeModelCapability,
  HomeReportEntry,
  HomeScreenNode,
  HomeScreenSnapshot,
  HomeSessionAdapter,
  HomeSessionContext,
  HomeSessionSummary,
  HomeToolEntry,
} from "./session";

interface AgentEvidenceRef {
  kind?: string;
  ref?: string;
}

interface AgentToolCall {
  id?: string;
  method?: string;
  params?: unknown;
  status?: string;
  result?: unknown;
  error?: string;
  evidence?: AgentEvidenceRef[];
  startedAt?: string;
  endedAt?: string;
}

interface AgentMessage {
  id?: string;
  role?: string;
  text?: string;
  toolCallId?: string;
  data?: Record<string, unknown>;
  createdAt?: string;
}

interface AgentApproval {
  id?: string;
  kind?: string;
  reason?: string;
  method?: string;
  params?: unknown;
  data?: Record<string, unknown>;
  createdAt?: string;
}

interface AgentScreenNode {
  ref?: number;
  id?: string;
  text?: string;
  label?: string;
  role?: string;
  enabled?: boolean;
  editable?: boolean;
  protected?: boolean;
  inputProtection?: string;
  localInputAvailable?: boolean;
  localInputReason?: string;
  localInputLabel?: string;
}

interface AgentScreen {
  observationId?: string;
  nodes?: AgentScreenNode[];
  truncated?: boolean;
  protected?: boolean;
  valuesRedacted?: boolean;
}

export interface AgentSession {
  revision?: number;
  id?: string;
  workspaceId?: string;
  library?: boolean;
  title?: string;
  status?: string;
  mainConnectionId?: string;
  messages?: AgentMessage[];
  calls?: AgentToolCall[];
  modelCalls?: unknown;
  pending?: AgentApproval | null;
  screen?: AgentScreen | null;
  error?: string;
  outcomeBlocked?: boolean;
  target?: { workspaceId?: string; deviceId?: string; appId?: string; app?: unknown };
  draftAvailability?: AgentDraftAvailability;
  createdAt?: string;
  updatedAt?: string;
}

function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

const MODEL_CAPABILITIES = new Set<HomeModelCapability>(["generate", "decide", "vision"]);

function nonNegativeTokenCount(value: unknown) {
  return typeof value === "number" && Number.isFinite(value) && value >= 0 ? value : undefined;
}

function modelCallsOf(session: AgentSession): HomeModelCall[] {
  if (!Array.isArray(session.modelCalls)) return [];
  const calls: HomeModelCall[] = [];
  for (const raw of session.modelCalls) {
    if (!raw || typeof raw !== "object" || Array.isArray(raw)) continue;
    const value = raw as Record<string, unknown>;
    const capability = typeof value.capability === "string"
      && MODEL_CAPABILITIES.has(value.capability as HomeModelCapability)
      ? value.capability as HomeModelCapability
      : undefined;
    const durationMs = typeof value.durationMs === "number"
      && Number.isFinite(value.durationMs)
      && value.durationMs >= 0
      ? value.durationMs
      : undefined;
    if (!capability || durationMs === undefined) continue;
    const inputTokens = nonNegativeTokenCount(value.inputTokens);
    const outputTokens = nonNegativeTokenCount(value.outputTokens);
    const errorCode = typeof value.errorCode === "string" && value.errorCode.trim()
      ? value.errorCode.trim()
      : undefined;
    calls.push({
      startedAt: typeof value.startedAt === "string" ? value.startedAt : "",
      capability,
      model: typeof value.model === "string" ? value.model : "",
      durationMs,
      ...(inputTokens !== undefined ? { inputTokens } : {}),
      ...(outputTokens !== undefined ? { outputTokens } : {}),
      ...(errorCode ? { errorCode } : {}),
      connectionId: typeof value.connectionId === "string" ? value.connectionId : "",
      provider: typeof value.provider === "string" ? value.provider : "",
    });
  }
  return calls;
}

function modelCallsFingerprint(calls: HomeModelCall[]) {
  return JSON.stringify(calls.map(call => [
    call.startedAt,
    call.capability,
    call.model,
    call.durationMs,
    call.inputTokens ?? null,
    call.outputTokens ?? null,
    call.errorCode ?? null,
    call.connectionId,
    call.provider,
  ]));
}

function durationOf(startedAt?: string, endedAt?: string) {
  if (!startedAt || !endedAt) return undefined;
  const start = Date.parse(startedAt);
  const end = Date.parse(endedAt);
  if (Number.isNaN(start) || Number.isNaN(end) || end < start) return undefined;
  return end - start;
}

function compactJSON(value: unknown) {
  if (value === undefined || value === null) return undefined;
  try {
    const encoded = JSON.stringify(value, null, 2);
    return encoded && encoded !== "{}" && encoded !== "[]" ? encoded : undefined;
  } catch {
    return undefined;
  }
}

function toolStatus(status?: string): HomeToolEntry["status"] {
  if (status === "done") return "ok";
  if (status === "failed") return "error";
  return "running";
}

const EVIDENCE_KINDS: Record<string, HomeEvidenceKind> = {
  screenshot: "screenshot",
  tree: "tree",
  log: "log",
  flow: "network",
  network: "network",
  run: "run",
  file: "file",
  evidence: "file",
};

const EVIDENCE_LABELS: Record<HomeEvidenceKind, string> = {
  screenshot: "截图",
  tree: "界面树",
  log: "日志",
  network: "抓包",
  run: "运行",
  file: "文件",
};

// Option ids that mean "approve" when a confirm card is resolved. The first
// rendered option is always one of these; any other id maps to a denial.
const APPROVE_OPTION_IDS = new Set(["approve", "yes", "confirm", "allow", "ok"]);

function evidenceRef(ref: AgentEvidenceRef): HomeEvidenceRef | undefined {
  const raw = (ref.ref ?? "").trim();
  if (!raw) return undefined;
  const kind = EVIDENCE_KINDS[ref.kind ?? ""] ?? "file";
  return {
    kind,
    label: EVIDENCE_LABELS[kind],
    ref: raw,
    ...(kind === "run" ? { runId: raw } : {}),
  };
}

// Evidence kinds whose bytes live in the agent evidence store and can be
// fetched through agent.evidence. "evidence" is the generic kind web
// observations carry. File paths, captured flows and run references
// are never stamped, so they never offer the on-demand preview.
const EVIDENCE_STORE_KINDS = new Set(["screenshot", "tree", "evidence"]);

interface EvidenceOwner {
  workspaceId: string;
  sessionId: string;
}

function ownedEvidenceRef(ref: AgentEvidenceRef, owner?: EvidenceOwner): HomeEvidenceRef | undefined {
  const item = evidenceRef(ref);
  if (!item || !owner) return item;
  if (!EVIDENCE_STORE_KINDS.has(ref.kind ?? "")) return item;
  return { ...item, workspaceId: owner.workspaceId, sessionId: owner.sessionId };
}

export interface AgentEvidenceBody {
  kind: string;
  mediaType: string;
  bodyBase64: string;
}

// Read one evidence artifact through the session that recorded it. Callers
// must pass the exact workspace and session stamped onto the reference at
// translation time; the engine rejects anything outside that ownership.
export async function fetchAgentEvidence(
  workspaceId: string,
  sessionId: string,
  evidenceId: string,
): Promise<AgentEvidenceBody> {
  const result = await call("agent.evidence", workspaceId, { sessionId, evidenceId }) as Record<string, unknown>;
  const kind = typeof result?.kind === "string" ? result.kind : "";
  const mediaType = typeof result?.mediaType === "string" ? result.mediaType : "";
  const bodyBase64 = typeof result?.bodyBase64 === "string" ? result.bodyBase64 : "";
  if (!kind || !mediaType || !bodyBase64) throw new Error("AGENT_EVIDENCE_INVALID");
  return { kind, mediaType, bodyBase64 };
}

function riskOf(kind?: string): HomeConfirmEntry["risk"] {
  if (kind === "install_app" || kind === "install_ca" || kind === "occupancy_conflict") return "high";
  if (kind === "overwrite_case" || kind === "new_case" || kind === "new_mock") return "medium";
  if (kind === "app_action") return "high";
  return "low";
}

const DEMONSTRATION_PENDING_KINDS = new Set(["answer", "step_budget"]);

function screenSnapshot(raw?: AgentScreen | null): HomeScreenSnapshot | undefined {
  if (!raw || typeof raw.observationId !== "string" || !raw.observationId.trim() || !Array.isArray(raw.nodes)) {
    return undefined;
  }
  const nodes: HomeScreenNode[] = [];
  for (const node of raw.nodes) {
    if (!node || !Number.isInteger(node.ref) || (node.ref as number) < 1) continue;
    if (node.enabled !== true) continue;
    nodes.push({
      ref: node.ref as number,
      enabled: true,
      ...(typeof node.id === "string" && node.id ? { id: node.id } : {}),
      ...(typeof node.text === "string" && node.text ? { text: node.text } : {}),
      ...(typeof node.label === "string" && node.label ? { label: node.label } : {}),
      ...(typeof node.role === "string" && node.role ? { role: node.role } : {}),
      ...(node.editable === true ? { editable: true } : {}),
      ...(typeof node.inputProtection === "string" && node.inputProtection
        ? { inputProtection: node.inputProtection }
        : {}),
      ...(node.protected === true ? { protected: true } : {}),
      ...(node.localInputAvailable === true ? { localInputAvailable: true } : {}),
      ...(typeof node.localInputReason === "string" && node.localInputReason
        ? { localInputReason: node.localInputReason }
        : {}),
      ...(typeof node.localInputLabel === "string" && node.localInputLabel.trim()
        ? { localInputLabel: node.localInputLabel }
        : {}),
    });
  }
  if (!nodes.length) return undefined;
  return {
    observationId: raw.observationId,
    nodes,
    ...(raw.truncated === true ? { truncated: true } : {}),
    ...(raw.protected === true ? { protected: true } : {}),
    ...(raw.valuesRedacted === true ? { valuesRedacted: true } : {}),
  };
}

function localInputTargetOf(value: unknown): HomeLocalInputTarget | undefined {
  if (!value || typeof value !== "object") return undefined;
  const { observationId, nodeRef } = value as Record<string, unknown>;
  if (typeof observationId !== "string" || typeof nodeRef !== "number" || !Number.isInteger(nodeRef)) {
    return undefined;
  }
  return { observationId, nodeRef };
}

function demonstrationOf(session: AgentSession): HomeDemonstration | undefined {
  if (session.status !== "waiting_user") return undefined;
  const pending = session.pending;
  if (!pending?.id || !pending.kind || !DEMONSTRATION_PENDING_KINDS.has(pending.kind)) return undefined;
  const screen = screenSnapshot(session.screen);
  if (!screen) return undefined;
  const pinned = localInputTargetOf(pending.data?.localInput);
  return {
    pendingId: pending.id,
    screen,
    ...(pinned ? { localInputTarget: pinned } : {}),
  };
}

function approvalDetail(pending: AgentApproval) {
  const lines: string[] = [];
  if (pending.method) lines.push(`操作：${pending.method}`);
  const params = compactJSON(pending.params);
  if (params) lines.push(`参数：\n${params}`);
  const description = pending.data?.description;
  if (typeof description === "string" && description.trim()) lines.push(description.trim());
  if (!pending.method) lines.push("也可以直接在输入框里回复，回答会作为消息继续会话。");
  return lines.join("\n") || undefined;
}

function textField(value: unknown) {
  return typeof value === "string" && value.trim() ? value.trim() : undefined;
}

// Validate the preview shape crossing the engine boundary. Malformed fields
// are dropped one by one so a broken field never blocks the rest of the card;
// nothing here re-exposes raw params.
function approvalPreview(value: unknown): HomeApprovalPreview | undefined {
  if (typeof value !== "object" || value === null || Array.isArray(value)) return undefined;
  const raw = value as Record<string, unknown>;
  const preview: HomeApprovalPreview = {
    action: textField(raw.action),
    primitive: textField(raw.primitive),
    scope: textField(raw.scope),
    reason: textField(raw.reason),
    deviceId: textField(raw.deviceId),
    appId: textField(raw.appId),
    package: textField(raw.package),
    impact: textField(raw.impact),
  };
  const surface = raw.surface;
  if (typeof surface === "object" && surface !== null && !Array.isArray(surface)) {
    const rawSurface = surface as Record<string, unknown>;
    const shaped: HomeApprovalPreviewSurface = {
      kind: textField(rawSurface.kind),
      appId: textField(rawSurface.appId),
      title: textField(rawSurface.title),
      url: textField(rawSurface.url),
    };
    if (shaped.kind || shaped.appId || shaped.title || shaped.url) preview.surface = shaped;
  }
  if (typeof raw.target === "object" && raw.target !== null && !Array.isArray(raw.target)) {
    const target = raw.target as Record<string, unknown>;
    if (Object.keys(target).length > 0) preview.target = target;
  }
  const input = raw.input;
  if (typeof input === "object" && input !== null && !Array.isArray(input)) {
    const rawInput = input as Record<string, unknown>;
    const shaped: HomeApprovalPreviewInput = {};
    if (rawInput.present === true) shaped.present = true;
    if (typeof rawInput.length === "number" && Number.isFinite(rawInput.length) && rawInput.length >= 0) {
      shaped.length = rawInput.length;
    }
    if (rawInput.redacted === true) shaped.redacted = true;
    const inputPreviewText = textField(rawInput.preview);
    if (inputPreviewText) shaped.preview = inputPreviewText;
    if (shaped.present || shaped.length !== undefined || shaped.redacted || shaped.preview) {
      preview.input = shaped;
    }
  }
  if (!preview.action && !preview.surface && !preview.target) return undefined;
  return preview;
}

function approvalOptions(pending: AgentApproval): HomeConfirmOption[] {
  if (pending.kind === "step_budget") {
    return [
      { id: "approve", label: "继续探索", tone: "primary" },
      { id: "deny", label: "先停在这里" },
    ];
  }
  if (!pending.method) return [];
  return [
    { id: "approve", label: "批准执行", tone: "primary" },
    { id: "deny", label: "拒绝", tone: "danger" },
  ];
}

function approvalEntry(pending: AgentApproval): HomeConfirmEntry | undefined {
  if (!pending.id) return undefined;
  const entry: HomeConfirmEntry = {
    kind: "confirm",
    id: pending.id,
    question: pending.reason || "这个操作需要你的确认。",
    detail: pending.kind === "app_action" ? undefined : approvalDetail(pending),
    risk: riskOf(pending.kind),
    options: approvalOptions(pending),
  };
  if (pending.kind === "app_action") {
    const preview = approvalPreview(pending.data?.preview);
    if (preview) entry.preview = preview;
  }
  return entry;
}

function toolEntry(call: AgentToolCall, owner?: EvidenceOwner): HomeToolEntry | undefined {
  if (!call.id || !call.method) return undefined;
  const evidence = (call.evidence ?? [])
    .map(value => ownedEvidenceRef(value, owner))
    .filter((item): item is HomeEvidenceRef => Boolean(item));
  const localInput = call.method === "agent.localInput";
  const params = localInput ? undefined : compactJSON(call.params);
  const result = localInput ? undefined : compactJSON(call.result);
  return {
    kind: "tool",
    id: call.id,
    method: call.method,
    title: localInput ? "本机敏感输入（内容不记录）" : `调用 ${call.method}`,
    status: toolStatus(call.status),
    ...(call.error ? { detail: call.error, summary: "工具调用失败" } : {}),
    ...(params ? { params } : {}),
    ...(result ? { result } : {}),
    ...(evidence.length ? { evidence } : {}),
    durationMs: durationOf(call.startedAt, call.endedAt),
  };
}

function reportEntry(message: AgentMessage, owner?: EvidenceOwner): HomeReportEntry | undefined {
  if (!message.id || !message.text) return undefined;
  const items = (message.data?.evidence as AgentEvidenceRef[] | undefined ?? [])
    .map(value => ownedEvidenceRef(value, owner))
    .filter((item): item is HomeEvidenceRef => Boolean(item));
  if (!items.length) return undefined;
  const result = message.data?.result;
  const summary = result && typeof result === "object" && typeof (result as Record<string, unknown>).summary === "string"
    ? (result as Record<string, unknown>).summary as string
    : undefined;
  return {
    kind: "report",
    id: `${message.id}:report`,
    items,
    ...(summary ? { summary } : {}),
  };
}

interface Translation {
  entries: HomeConversationEntry[];
  userMessageIds: Set<string>;
}

function sessionFailureText(session: AgentSession) {
  if (!session.outcomeBlocked) return `会话失败：${session.error}`;
  const detail = session.error === "TEXT_MUTATION_UNCONFIRMED"
    ? "无法确认文字是否已追加"
    : "无法确认操作结果";
  return `${detail}。为避免重复操作，会话已停止。请先查看设备状态。`;
}

function translate(session: AgentSession, workspaceId: string): Translation {
  const entries: HomeConversationEntry[] = [];
  const userMessageIds = new Set<string>();
  const seen = new Set<string>();
  const push = (entry: HomeConversationEntry | undefined) => {
    if (!entry || seen.has(entry.id)) return;
    seen.add(entry.id);
    entries.push(entry);
  };
  const owner = session.id && workspaceId
    ? { workspaceId, sessionId: session.id }
    : undefined;
  const calls = new Map<string, AgentToolCall>();
  for (const call of session.calls ?? []) {
    if (call.id) calls.set(call.id, call);
  }

  for (const message of session.messages ?? []) {
    if (!message.id) continue;
    if (message.role === "user") {
      userMessageIds.add(message.id);
      push({
        kind: "text",
        id: message.id,
        role: "user",
        text: message.text ?? "",
        at: message.createdAt,
      });
      continue;
    }
    if (message.role === "tool") {
      const linked = message.toolCallId
        ?? (typeof message.data?.toolCallId === "string" ? message.data.toolCallId : "");
      const call = linked ? calls.get(linked) : undefined;
      if (call) {
        push(toolEntry(call, owner));
      }
      continue;
    }
    if (!message.text) continue;
    push({
      kind: "text",
      id: message.id,
      role: "assistant",
      text: message.text,
      at: message.createdAt,
    });
    push(reportEntry(message, owner));
  }

  // Tool calls without a linked tool message (for example the currently
  // running call) still need a card; append any not emitted above.
  for (const call of session.calls ?? []) {
    if (!call.id || seen.has(call.id)) continue;
    push(toolEntry(call, owner));
  }

  if (session.pending) push(approvalEntry(session.pending));

  if (session.error && session.status === "failed") {
    push({
      kind: "text",
      id: `${session.id ?? "session"}:error`,
      role: "assistant",
      text: sessionFailureText(session),
    });
  }

  return { entries, userMessageIds };
}

export interface AgentAdapterDeps {
  subscribeEngineEvents?: (listener: (event: EngineEvent) => void) => () => void;
}

export interface AgentAdapter extends Omit<HomeSessionAdapter, "create" | "subscribe"> {
  create(context: HomeSessionContext & { mainConnectionId: string; text: string }): Promise<{ sessionId: string }>;
  subscribe(
    sessionId: string,
    onEntry: (entry: HomeConversationEntry) => void,
    onError: (message: string) => void,
    onMainConnection?: (mainConnectionId: string) => void,
    onDemonstration?: (demonstration: HomeDemonstration | undefined) => void,
    onModelCalls?: (calls: HomeModelCall[]) => void,
    onStatus?: (session: AgentSession) => void,
  ): () => void;
  disconnect(): void;
}

export function createAgentAdapter(deps: AgentAdapterDeps = {}): AgentAdapter {
  interface SessionState {
    workspaceId: string;
    engineId: string;
    mainConnectionId: string;
    notify?: () => void;
    pushed: Map<string, string>;
    userMessages: Set<string>;
    active: boolean;
  }

  const sessions = new Map<string, SessionState>();
  const subscriptions = new Set<() => void>();

  function stateFor(key: string) {
    const state = sessions.get(key);
    if (!state) throw new Error("AGENT_SESSION_UNKNOWN");
    return state;
  }

  async function fetchSession(state: SessionState) {
    if (!state.engineId) return undefined;
    const session = await call("agent.get", state.workspaceId, { sessionId: state.engineId }) as AgentSession;
    if (session.workspaceId && session.workspaceId !== state.workspaceId) {
      throw new Error("AGENT_WORKSPACE_SWITCH_DENIED");
    }
    state.mainConnectionId = session.mainConnectionId ?? "";
    return session;
  }

function entryFingerprint(entry: HomeConversationEntry): string {
  if (entry.kind === "tool") {
    return ["tool", entry.status, entry.summary ?? "", entry.detail ?? "", entry.params ?? "", entry.result ?? "", entry.evidence?.map(item => `${item.kind}:${item.ref ?? ""}:${item.runId ?? ""}`).join(",") ?? "", entry.durationMs ?? 0].join("|");
  }
  if (entry.kind === "confirm") {
    return [
      "confirm",
      entry.question,
      entry.resolvedOptionId ?? "",
      JSON.stringify(entry.preview ?? null),
    ].join("|");
  }
  if (entry.kind === "report") {
    return ["report", entry.summary ?? "", entry.items.map(item => `${item.kind}:${item.ref ?? ""}:${item.runId ?? ""}`).join(",")].join("|");
  }
  return ["text", entry.text].join("|");
}

  function publish(
    state: {
      workspaceId: string;
      pushed: Map<string, string>;
      userMessages: Set<string>;
      },
    session: AgentSession,
    onEntry: (entry: HomeConversationEntry) => void,
  ) {
    const { entries, userMessageIds } = translate(session, state.workspaceId);
    for (const id of userMessageIds) state.userMessages.add(id);
    for (const entry of entries) {
      const fingerprint = entryFingerprint(entry);
      if (state.pushed.get(entry.id) === fingerprint) continue;
      state.pushed.set(entry.id, fingerprint);
      onEntry(entry);
    }
  }

  return {
    available: true,

    disconnect() {
      for (const dispose of subscriptions) dispose();
      for (const state of sessions.values()) state.active = false;
      sessions.clear();
    },

    async create(context: HomeSessionContext & { mainConnectionId: string; text: string }) {
      if (!context.workspaceId) throw new Error("WORKSPACE_REQUIRED");
      const params: MethodParams<"agent.create"> = {
        text: context.text,
        mainConnectionId: context.mainConnectionId,
        background: true,
      };
      if (context.library) {
        params.library = true;
      } else {
        const deviceId = context.deviceId?.trim() ?? "";
        const appId = context.appId?.trim() ?? "";
        const app = context.app?.trim() ?? "";
        if (appId) params.appId = appId;
        const target: Record<string, unknown> = {};
        if (deviceId) target.deviceId = deviceId;
        if (app) target.app = app;
        if (Object.keys(target).length > 0) params.target = target;
        if (deviceId && app) params.liveOnly = true;
      }
      const created = await call("agent.create", context.workspaceId, params) as AgentSession;
      if (!created.id) throw new Error("AGENT_SESSION_ID_MISSING");
      if (created.workspaceId && created.workspaceId !== context.workspaceId) {
        throw new Error("AGENT_WORKSPACE_SWITCH_DENIED");
      }
      await this.attach(created.id, context.workspaceId);
      const state = stateFor(created.id);
      state.mainConnectionId = context.mainConnectionId;
      return { sessionId: created.id };
    },

    async attach(sessionId: string, workspaceId: string) {
      if (!sessionId) throw new Error("AGENT_SESSION_ID_MISSING");
      if (!workspaceId) throw new Error("WORKSPACE_REQUIRED");
      const cached = sessions.get(sessionId);
      if (cached) {
        if (cached.workspaceId !== workspaceId) throw new Error("AGENT_WORKSPACE_SWITCH_DENIED");
        cached.pushed.clear();
        return;
      }
      sessions.set(sessionId, {
        workspaceId,
        engineId: sessionId,
        mainConnectionId: "",
        pushed: new Map(),
        userMessages: new Set(),
        active: true,
      });
    },

    async list(workspaceId: string) {
      if (!workspaceId) return [];
      const rows = await call("agent.list", workspaceId, { summary: true }) as AgentSession[];
      const summaries: HomeSessionSummary[] = [];
      for (const row of Array.isArray(rows) ? rows : []) {
        if (!row.id || (row.workspaceId && row.workspaceId !== workspaceId)) continue;
        summaries.push({
          id: row.id,
          title: row.title?.trim() || "未命名会话",
          status: row.status ?? "",
          updatedAt: row.updatedAt ?? "",
          ...(row.target?.deviceId ? { deviceId: row.target.deviceId } : {}),
          ...(row.pending?.id ? { pending: true } : {}),
        });
      }
      summaries.sort((a, b) => b.updatedAt.localeCompare(a.updatedAt));
      return summaries;
    },

    async send(sessionId: string, text: string) {
      const state = stateFor(sessionId);
      const value = text.trim();
      if (!value) throw new Error("AGENT_INPUT_REQUIRED");
      if (!state.active) return;
      if (!state.engineId) throw new Error("AGENT_SESSION_ID_MISSING");
      try {
        await call("agent.message", state.workspaceId, { sessionId: state.engineId, text: value, background: true });
      } finally {
        if (state.active) state.notify?.();
      }
    },

    async confirm(sessionId: string, entryId: string, optionId: string) {
      const state = stateFor(sessionId);
      if (!state.active) return;
      if (!state.engineId) throw new Error("AGENT_SESSION_ID_MISSING");
      const approved = APPROVE_OPTION_IDS.has(optionId);
      try {
        await call("agent.approve", state.workspaceId, { sessionId: state.engineId, approvalId: entryId, approved, background: true });
      } finally {
        if (state.active) state.notify?.();
      }
    },

    async demonstrate(
      sessionId: string,
      observationId: string,
      nodeRef: number,
      action: HomeDemonstrateAction,
    ) {
      const state = stateFor(sessionId);
      if (!state.active) return;
      if (!state.engineId) throw new Error("AGENT_SESSION_ID_MISSING");
      try {
        await call("agent.demonstrate", state.workspaceId, {
          sessionId: state.engineId,
          observationId,
          nodeRef,
          action,
          background: true,
        });
      } finally {
        if (state.active) state.notify?.();
      }
    },

    async localInput(
      sessionId: string,
      observationId: string,
      nodeRef: number,
      text: string,
      replace: boolean,
      slot?: string,
    ) {
      const state = stateFor(sessionId);
      if (!state.active) return;
      if (!state.engineId) throw new Error("AGENT_SESSION_ID_MISSING");
      const params: MethodParams<"agent.localInput"> = {
        sessionId: state.engineId,
        observationId,
        nodeRef,
        text,
        replace,
        background: true,
      };
      const normalizedSlot = slot?.trim();
      if (normalizedSlot) params.slot = normalizedSlot;
      try {
        await call("agent.localInput", state.workspaceId, params);
      } finally {
        if (state.active) state.notify?.();
      }
    },

    async cancel(sessionId: string) {
      const state = stateFor(sessionId);
      try {
        await call("agent.cancel", state.workspaceId, { sessionId: state.engineId });
      } finally {
        state.notify?.();
      }
    },

    subscribe(sessionId, onEntry, onError, onMainConnection, onDemonstration, onModelCalls, onStatus) {
      const state = sessions.get(sessionId);
      if (!state) {
        onError("AGENT_SESSION_UNKNOWN");
        return () => {};
      }
      state.active = true;

      const matches = (event: EngineEvent) => {
        if (!state.engineId) return false;
        if (event.workspaceId && event.workspaceId !== state.workspaceId) return false;
        const data = event.data as { sessionId?: string } | undefined;
        if (data?.sessionId) return data.sessionId === state.engineId;
        return event.subjectId === state.engineId;
      };

      let disposed = false;
      let settled = false;
      let timer = 0;
      let inflight = false;
      let dirty = false;
      let reportedMainConnection: string | undefined;
      let reportedModelCalls: string | undefined;
      const reportMainConnection = () => {
        const mainConnectionId = state.mainConnectionId;
        if (reportedMainConnection === mainConnectionId) return;
        reportedMainConnection = mainConnectionId;
        onMainConnection?.(mainConnectionId);
      };
      const reportDemonstration = (session: AgentSession) => {
        if (!onDemonstration) return;
        onDemonstration(demonstrationOf(session));
      };
      const reportModelCalls = (session: AgentSession) => {
        if (!onModelCalls) return;
        const calls = modelCallsOf(session);
        const fingerprint = modelCallsFingerprint(calls);
        if (fingerprint === reportedModelCalls) return;
        reportedModelCalls = fingerprint;
        onModelCalls(calls);
      };
      const pump = () => {
        if (disposed || !state.active) return;
        if (inflight) {
          dirty = true;
          return;
        }
        inflight = true;
        void fetchSession(state).then(session => {
          if (disposed || !state.active || !session) return;
          settled = ["done", "failed", "cancelled", "waiting_user"].includes(session.status ?? "");
          onStatus?.(session);
          reportMainConnection();
          reportModelCalls(session);
          publish(state, session, onEntry);
          reportDemonstration(session);
        }).catch(reason => {
          if (!disposed && state.active) onError(messageOf(reason));
        }).finally(() => {
          inflight = false;
          if (dirty && !disposed) {
            dirty = false;
            pump();
          }
        });
      };
      const schedule = () => {
        window.clearTimeout(timer);
        timer = window.setTimeout(pump, 150);
      };

      const unsubscribeEvents = deps.subscribeEngineEvents?.(event => {
        if (!disposed && matches(event)) schedule();
      }) ?? (() => {});

      state.notify = schedule;

      pump();
      const poll = window.setInterval(() => {
        if (!disposed && !settled) schedule();
      }, 5000);

      const dispose = () => {
        if (disposed) return;
        disposed = true;
        subscriptions.delete(dispose);
        if (state.notify === schedule) state.notify = undefined;
        window.clearTimeout(timer);
        window.clearInterval(poll);
        unsubscribeEvents();
      };
      subscriptions.add(dispose);
      return dispose;
    },
  };
}

// Factory used by the home page. Kept here rather than in session.ts so the
// type module stays dependency-free; the deps argument lets Home.tsx inject
// the engine event bus it owns through useStudio().
export function homeSessionAdapter(deps: AgentAdapterDeps = {}): AgentAdapter {
  return createAgentAdapter(deps);
}
