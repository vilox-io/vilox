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
}

export type HomeEvidenceKind = "screenshot" | "tree" | "log" | "network" | "run" | "file";

export interface HomeEvidenceRef {
  kind: HomeEvidenceKind;
  label: string;
  ref?: string;
  runId?: string;
}

export interface HomeEvidenceEntry {
  kind: "evidence";
  id: string;
  title: string;
  items: HomeEvidenceRef[];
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

export type HomeConversationEntry =
  | HomeTextEntry
  | HomeToolEntry
  | HomeEvidenceEntry
  | HomeConfirmEntry;

export interface HomeSessionContext {
  workspaceId: string;
  deviceId?: string;
  appId?: string;
}

export interface HomeSessionAdapter {
  readonly available: boolean;
  create(context: HomeSessionContext): Promise<{ sessionId: string }>;
  send(sessionId: string, text: string): Promise<void>;
  confirm(sessionId: string, entryId: string, optionId: string): Promise<void>;
  cancel(sessionId: string): Promise<void>;
  subscribe(
    sessionId: string,
    onEntry: (entry: HomeConversationEntry) => void,
    onError: (message: string) => void,
  ): () => void;
}

export class HomeSessionUnavailableError extends Error {
  readonly code = "HOME_SESSION_NOT_CONFIGURED";

  constructor() {
    super("首页会话循环尚未接入 Engine");
  }
}

// TODO(contract): replace this adapter when the Engine defines the task loop.
// Candidate surface: home.session.create, home.session.send, home.session.confirm,
// home.session.cancel and home.session.events (SSE). This must not be routed to
// task.plan: task.plan is the existing one-shot plan path, not a multi-turn loop.
export const pendingHomeSessionAdapter: HomeSessionAdapter = {
  available: false,
  async create() {
    throw new HomeSessionUnavailableError();
  },
  async send() {
    throw new HomeSessionUnavailableError();
  },
  async confirm() {
    throw new HomeSessionUnavailableError();
  },
  async cancel() {
    throw new HomeSessionUnavailableError();
  },
  subscribe() {
    return () => {};
  },
};

export function homeSessionAdapter(): HomeSessionAdapter {
  return pendingHomeSessionAdapter;
}
