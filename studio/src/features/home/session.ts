export type HomeRole = "user" | "assistant";

export interface HomeTextEntry {
  kind: "text";
  id: string;
  role: HomeRole;
  text: string;
  at?: string;
}

export interface HomeToolEntry {
  kind: "tool";
  id: string;
  method: string;
  title: string;
  summary?: string;
  status: "running" | "ok" | "error";
  durationMs?: number;
  detail?: string;
  params?: string;
  result?: string;
  evidence?: HomeEvidenceRef[];
}

export type HomeEvidenceKind = "screenshot" | "tree" | "log" | "network" | "run" | "file";

export interface HomeEvidenceRef {
  kind: HomeEvidenceKind;
  label: string;
  ref?: string;
  runId?: string;
}

export interface HomeReportEntry {
  kind: "report";
  id: string;
  items: HomeEvidenceRef[];
  summary?: string;
}

export type HomeConfirmTone = "primary" | "secondary" | "danger";

export interface HomeConfirmOption {
  id: string;
  label: string;
  tone?: HomeConfirmTone;
}

export interface HomeConfirmEntry {
  kind: "confirm";
  id: string;
  question: string;
  detail?: string;
  risk?: "low" | "medium" | "high";
  options: HomeConfirmOption[];
  resolvedOptionId?: string;
}

export type HomeDemonstrateAction = "tap" | "longPress";

export interface HomeScreenNode {
  ref: number;
  id?: string;
  text?: string;
  label?: string;
  role?: string;
  enabled: boolean;
  editable?: boolean;
  protected?: boolean;
}

export interface HomeScreenSnapshot {
  observationId: string;
  nodes: HomeScreenNode[];
  truncated?: boolean;
}

export interface HomeDemonstration {
  pendingId: string;
  screen: HomeScreenSnapshot;
}

export type HomeModelCapability = "generate" | "decide" | "vision";

export interface HomeModelCall {
  startedAt: string;
  capability: HomeModelCapability;
  model: string;
  durationMs: number;
  inputTokens?: number;
  outputTokens?: number;
  errorCode?: string;
  connectionId: string;
  provider: string;
}

export type HomeConversationEntry =
  | HomeTextEntry
  | HomeToolEntry
  | HomeReportEntry
  | HomeConfirmEntry;

export interface HomeSessionContext {
  workspaceId: string;
  deviceId?: string;
  appId?: string;
}

export interface HomeSessionSummary {
  id: string;
  title: string;
  status: string;
  updatedAt: string;
  deviceId?: string;
  pending?: boolean;
}

export interface HomeSessionAdapter {
  readonly available: boolean;
  // create() may be lazy: implementations that need the first user text to
  // open the engine session can defer the real creation into the first
  // send(). Callers must treat the returned id as an opaque correlation key
  // and keep using it for every later adapter call.
  create(context: HomeSessionContext): Promise<{ sessionId: string }>;
  // attach() adopts a session that already exists in the engine (for example
  // one picked from the history list) under its real engine id, so subscribe()
  // pumps replay the full conversation. Unlike create() it is not lazy: the
  // id is the engine session id from the start.
  attach(sessionId: string, workspaceId: string): Promise<void>;
  list(workspaceId: string): Promise<HomeSessionSummary[]>;
  send(sessionId: string, text: string): Promise<void>;
  confirm(sessionId: string, entryId: string, optionId: string): Promise<void>;
  demonstrate(
    sessionId: string,
    observationId: string,
    nodeRef: number,
    action: HomeDemonstrateAction,
  ): Promise<void>;
  cancel(sessionId: string): Promise<void>;
  subscribe(
    sessionId: string,
    onEntry: (entry: HomeConversationEntry) => void,
    onError: (message: string) => void,
    onMainConnection?: (mainConnectionId: string) => void,
    onDemonstration?: (demonstration: HomeDemonstration | undefined) => void,
    onModelCalls?: (calls: HomeModelCall[]) => void,
  ): () => void;
}

export class HomeSessionUnavailableError extends Error {
  readonly code = "HOME_SESSION_NOT_CONFIGURED";

  constructor() {
    super("首页会话循环尚未接入 Engine");
  }
}

// Placeholder adapter kept for tests and for documenting the unavailable
// state shape; the live home page uses homeSessionAdapter() below.
export const pendingHomeSessionAdapter: HomeSessionAdapter = {
  available: false,
  async create() {
    throw new HomeSessionUnavailableError();
  },
  async attach() {
    throw new HomeSessionUnavailableError();
  },
  async list() {
    throw new HomeSessionUnavailableError();
  },
  async send() {
    throw new HomeSessionUnavailableError();
  },
  async confirm() {
    throw new HomeSessionUnavailableError();
  },
  async demonstrate() {
    throw new HomeSessionUnavailableError();
  },
  async cancel() {
    throw new HomeSessionUnavailableError();
  },
  subscribe() {
    return () => {};
  },
};
