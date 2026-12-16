import { call, type EngineEvent } from "../../bridge";
import type {
  HomeConfirmEntry,
  HomeConfirmOption,
  HomeConversationEntry,
  HomeDemonstrateAction,
  HomeDemonstration,
  HomeEvidenceKind,
  HomeEvidenceRef,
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
}

interface AgentScreen {
  observationId?: string;
  nodes?: AgentScreenNode[];
  truncated?: boolean;
}

interface AgentSession {
  id?: string;
  workspaceId?: string;
  title?: string;
  status?: string;
  mainConnectionId?: string;
  messages?: AgentMessage[];
  calls?: AgentToolCall[];
  modelCalls?: unknown;
  pending?: AgentApproval | null;
  screen?: AgentScreen | null;
  error?: string;
  target?: { deviceId?: string };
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

function riskOf(kind?: string): HomeConfirmEntry["risk"] {
  if (kind === "install_app" || kind === "install_ca" || kind === "occupancy_conflict") return "high";
  if (kind === "overwrite_case" || kind === "new_case" || kind === "new_mock") return "medium";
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
    if (node.enabled !== true || node.protected === true) continue;
    nodes.push({
      ref: node.ref as number,
      enabled: true,
      ...(typeof node.id === "string" && node.id ? { id: node.id } : {}),
      ...(typeof node.text === "string" && node.text ? { text: node.text } : {}),
      ...(typeof node.label === "string" && node.label ? { label: node.label } : {}),
      ...(typeof node.role === "string" && node.role ? { role: node.role } : {}),
      ...(node.editable === true ? { editable: true } : {}),
    });
  }
  if (!nodes.length) return undefined;
  return {
    observationId: raw.observationId,
    nodes,
    ...(raw.truncated === true ? { truncated: true } : {}),
  };
}

function demonstrationOf(session: AgentSession): HomeDemonstration | undefined {
  if (session.status !== "waiting_user") return undefined;
  const pending = session.pending;
  if (!pending?.id || !pending.kind || !DEMONSTRATION_PENDING_KINDS.has(pending.kind)) return undefined;
  const screen = screenSnapshot(session.screen);
  if (!screen) return undefined;
  return { pendingId: pending.id, screen };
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

function approvalOptions(pending: AgentApproval): HomeConfirmOption[] {
  // Convention shared with confirm(): the first option is always approval
  // (approved: true), every other option is a denial. Ask-kind approvals are
  // really answered with free text via the composer; rendering the buttons
  // still lets the user explicitly approve or reject the pending request.
  if (!pending.method) return [];
  return [
    { id: "approve", label: "批准执行", tone: "primary" },
    { id: "deny", label: "拒绝", tone: "danger" },
  ];
}

function approvalEntry(pending: AgentApproval): HomeConfirmEntry | undefined {
  if (!pending.id) return undefined;
  return {
    kind: "confirm",
    id: pending.id,
    question: pending.reason || "这个操作需要你的确认。",
    detail: approvalDetail(pending),
    risk: riskOf(pending.kind),
    options: approvalOptions(pending),
  };
}

function toolEntry(call: AgentToolCall): HomeToolEntry | undefined {
  if (!call.id || !call.method) return undefined;
  const evidence = (call.evidence ?? [])
    .map(value => evidenceRef(value))
    .filter((item): item is HomeEvidenceRef => Boolean(item));
  const params = compactJSON(call.params);
  const result = compactJSON(call.result);
  return {
    kind: "tool",
    id: call.id,
    method: call.method,
    title: `调用 ${call.method}`,
    status: toolStatus(call.status),
    ...(call.error ? { detail: call.error, summary: "工具调用失败" } : {}),
    ...(params ? { params } : {}),
    ...(result ? { result } : {}),
    ...(evidence.length ? { evidence } : {}),
    durationMs: durationOf(call.startedAt, call.endedAt),
  };
}

function reportEntry(message: AgentMessage): HomeReportEntry | undefined {
  if (!message.id || !message.text) return undefined;
  const items = (message.data?.evidence as AgentEvidenceRef[] | undefined ?? [])
    .map(evidenceRef)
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

function translate(session: AgentSession): Translation {
  const entries: HomeConversationEntry[] = [];
  const userMessageIds = new Set<string>();
  const seen = new Set<string>();
  const push = (entry: HomeConversationEntry | undefined) => {
    if (!entry || seen.has(entry.id)) return;
    seen.add(entry.id);
    entries.push(entry);
  };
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
        push(toolEntry(call));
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
    push(reportEntry(message));
  }

  // Tool calls without a linked tool message (for example the currently
  // running call) still need a card; append any not emitted above.
  for (const call of session.calls ?? []) {
    if (!call.id || seen.has(call.id)) continue;
    push(toolEntry(call));
  }

  if (session.pending) push(approvalEntry(session.pending));

  if (session.error && session.status === "failed") {
    push({
      kind: "text",
      id: `${session.id ?? "session"}:error`,
      role: "assistant",
      text: `会话失败：${session.error}`,
    });
  }

  return { entries, userMessageIds };
}

export interface AgentAdapterDeps {
  subscribeEngineEvents?: (listener: (event: EngineEvent) => void) => () => void;
}

export interface AgentAdapter extends Omit<HomeSessionAdapter, "create" | "subscribe"> {
  create(context: HomeSessionContext & { mainConnectionId: string }): Promise<{ sessionId: string }>;
  subscribe(
    sessionId: string,
    onEntry: (entry: HomeConversationEntry) => void,
    onError: (message: string) => void,
    onMainConnection?: (mainConnectionId: string) => void,
    onDemonstration?: (demonstration: HomeDemonstration | undefined) => void,
    onModelCalls?: (calls: HomeModelCall[]) => void,
  ): () => void;
  disconnect(): void;
}

// Real adapter for the agent.* task-loop contract. create() is lazy: it only
// records the target context and hands back a local correlation key, because
// agent.create requires the first user text while Home.tsx calls create()
// before the first send(). The engine session is created inside the first
// send() — agent.create already ingests that first message, so it must not
// be re-sent through agent.message — and every later call uses the resolved
// engine session id.
export function createAgentAdapter(deps: AgentAdapterDeps = {}): AgentAdapter {
  interface SessionState {
    workspaceId: string;
    deviceId?: string;
    appId?: string;
    engineId?: string;
    enginePromise?: Promise<string>;
    mainConnectionId: string;
    notify?: () => void;
    pushed: Map<string, string>;
    userMessages: Set<string>;
    pendingEchoes: string[];
    active: boolean;
  }

  const sessions = new Map<string, SessionState>();
  const subscriptions = new Set<() => void>();

  function stateFor(key: string) {
    const state = sessions.get(key);
    if (!state) throw new Error("AGENT_SESSION_UNKNOWN");
    return state;
  }

  function lookup(sessionId: string) {
    const direct = sessions.get(sessionId);
    if (direct) return direct;
    for (const state of sessions.values()) {
      if (state.engineId === sessionId) return state;
    }
    return undefined;
  }

  async function fetchSession(state: SessionState) {
    if (!state.engineId) return undefined;
    const session = await call("agent.get", state.workspaceId, { sessionId: state.engineId }) as AgentSession;
    state.mainConnectionId = session.mainConnectionId ?? "";
    return session;
  }

function entryFingerprint(entry: HomeConversationEntry): string {
  if (entry.kind === "tool") {
    return ["tool", entry.status, entry.summary ?? "", entry.detail ?? "", entry.params ?? "", entry.result ?? "", entry.evidence?.map(item => `${item.kind}:${item.ref ?? ""}:${item.runId ?? ""}`).join(",") ?? "", entry.durationMs ?? 0].join("|");
  }
  if (entry.kind === "confirm") {
    return ["confirm", entry.question, entry.resolvedOptionId ?? ""].join("|");
  }
  if (entry.kind === "report") {
    return ["report", entry.summary ?? "", entry.items.map(item => `${item.kind}:${item.ref ?? ""}:${item.runId ?? ""}`).join(",")].join("|");
  }
  return ["text", entry.text].join("|");
}

  function publish(
    state: {
      pushed: Map<string, string>;
      userMessages: Set<string>;
      pendingEchoes: string[];
    },
    session: AgentSession,
    onEntry: (entry: HomeConversationEntry) => void,
  ) {
    const { entries, userMessageIds } = translate(session);
    for (const id of userMessageIds) state.userMessages.add(id);
    for (const entry of entries) {
      const fingerprint = entryFingerprint(entry);
      if (state.pushed.get(entry.id) === fingerprint) continue;
      state.pushed.set(entry.id, fingerprint);
      // Drop the engine replay of a user message the UI already echoed at
      // send time: the echo carries a random uuid, so an unseen engine id
      // with the same text is the same message arriving from the server.
      // The id is still marked pushed so a later snapshot re-pull stays
      // idempotent; only the UI emission is skipped.
      if (
        entry.kind === "text"
        && entry.role === "user"
        && state.pendingEchoes.includes(entry.text)
      ) {
        const index = state.pendingEchoes.indexOf(entry.text);
        state.pendingEchoes.splice(index, 1);
        continue;
      }
      onEntry(entry);
    }
  }

  function ensureEngineSession(state: SessionState, text: string): Promise<string> {
    if (state.engineId) return Promise.resolve(state.engineId);
    if (!state.enginePromise) {
      const target = state.deviceId || state.appId
        ? {
          ...(state.deviceId ? { deviceId: state.deviceId } : {}),
          ...(state.appId ? { app: state.appId } : {}),
        }
        : undefined;
      const params = {
        text,
        ...(state.deviceId ? { deviceId: state.deviceId } : {}),
        ...(target ? { target } : {}),
        mainConnectionId: state.mainConnectionId,
      };
      state.enginePromise = call("agent.create", state.workspaceId, params)
        .then(value => {
          const created = value as AgentSession;
          if (!created.id) throw new Error("AGENT_SESSION_ID_MISSING");
          if (!state.active) return created.id;
          state.engineId = created.id;
          if (created.mainConnectionId !== undefined) {
            state.mainConnectionId = created.mainConnectionId;
          }
          sessions.set(created.id, state);
          // The subscription's first pump ran before the engine id existed
          // and found nothing; wake it now that agent.get can succeed. This
          // also covers create()'s synchronous advancement: the loop may
          // already be several steps in or waiting on the user.
          state.notify?.();
          return created.id;
        })
        .catch(reason => {
          state.enginePromise = undefined;
          throw reason instanceof Error ? reason : new Error(messageOf(reason));
        });
    }
    return state.enginePromise;
  }

  return {
    available: true,

    disconnect() {
      for (const dispose of subscriptions) dispose();
      for (const state of sessions.values()) state.active = false;
      sessions.clear();
    },

    async create(context: HomeSessionContext & { mainConnectionId: string }) {
      if (!context.workspaceId) throw new Error("WORKSPACE_REQUIRED");
      const key = `home:${crypto.randomUUID()}`;
      sessions.set(key, {
        workspaceId: context.workspaceId,
        ...(context.deviceId ? { deviceId: context.deviceId } : {}),
        ...(context.appId ? { appId: context.appId } : {}),
        mainConnectionId: context.mainConnectionId,
        pushed: new Map(),
        userMessages: new Set(),
        pendingEchoes: [],
        active: true,
      });
      return { sessionId: key };
    },

    async attach(sessionId: string, workspaceId: string) {
      if (!sessionId) throw new Error("AGENT_SESSION_ID_MISSING");
      if (!workspaceId) throw new Error("WORKSPACE_REQUIRED");
      const cached = sessions.get(sessionId);
      if (cached) {
        if (cached.workspaceId !== workspaceId) throw new Error("AGENT_WORKSPACE_SWITCH_DENIED");
        return;
      }
      // Adopt the engine session under its real id: subscribe() pumps replay
      // the full conversation via agent.get, and send()/confirm()/cancel()
      // hit the engine directly without the lazy-create path.
      sessions.set(sessionId, {
        workspaceId,
        engineId: sessionId,
        mainConnectionId: "",
        pushed: new Map(),
        userMessages: new Set(),
        pendingEchoes: [],
        active: true,
      });
    },

    async list(workspaceId: string) {
      if (!workspaceId) return [];
      const rows = await call("agent.list", workspaceId, {}) as AgentSession[];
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
      // The first send becomes the agent.create payload; agent.create already
      // ingests it, so re-sending through agent.message would double it. The
      // echo is recorded either way so the engine replay can be deduplicated
      // against the optimistic bubble Home.tsx renders locally.
      state.pendingEchoes.push(value);
      if (!state.engineId && !state.enginePromise) {
        await ensureEngineSession(state, value);
        return;
      }
      await state.enginePromise;
      if (!state.active) return;
      if (!state.engineId) throw new Error("AGENT_SESSION_ID_MISSING");
      try {
        await call("agent.message", state.workspaceId, { sessionId: state.engineId, text: value });
      } finally {
        if (state.active) state.notify?.();
      }
    },

    async confirm(sessionId: string, entryId: string, optionId: string) {
      const state = stateFor(sessionId);
      await state.enginePromise;
      if (!state.active) return;
      if (!state.engineId) throw new Error("AGENT_SESSION_ID_MISSING");
      const approved = APPROVE_OPTION_IDS.has(optionId);
      try {
        await call("agent.approve", state.workspaceId, { sessionId: state.engineId, approvalId: entryId, approved });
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
      await state.enginePromise;
      if (!state.active) return;
      if (!state.engineId) throw new Error("AGENT_SESSION_ID_MISSING");
      try {
        await call("agent.demonstrate", state.workspaceId, {
          sessionId: state.engineId,
          observationId,
          nodeRef,
          action,
        });
      } finally {
        if (state.active) state.notify?.();
      }
    },

    async cancel(sessionId: string) {
      const state = lookup(sessionId);
      if (!state) return;
      state.active = false;
      sessions.delete(sessionId);
      if (state.engineId) sessions.delete(state.engineId);
      if (!state.engineId) return;
      try {
        await call("agent.cancel", state.workspaceId, { sessionId: state.engineId });
      } catch {
        // Cancelling a terminal session is a no-op server side, and the user
        // is resetting the conversation either way.
      }
    },

    subscribe(sessionId, onEntry, onError, onMainConnection, onDemonstration, onModelCalls) {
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

      // The lazy create path resolves the engine id after subscribe() has
      // already run its first pump; notify lets the adapter re-pull as soon
      // as the id exists instead of waiting for the next engine event.
      state.notify = schedule;

      // Initial pull covers the just-created session and refresh recovery.
      // A slow poller backstops events dropped while the SSE stream is
      // reconnecting; every tick re-reads the full session via agent.get,
      // which the contract explicitly supports.
      pump();
      const poll = window.setInterval(() => {
        if (!disposed && state.engineId) schedule();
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
