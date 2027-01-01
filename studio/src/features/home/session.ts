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
  availability?: "available" | "expired" | "missing";
  label: string;
  ref?: string;
  runId?: string;
  /**
   * Session identity stamped by the agent adapter for evidence-store backed
   * items. The on-demand preview fetches through exactly this pair, never
   * through the workspace or session the UI happens to have selected.
   */
  workspaceId?: string;
  sessionId?: string;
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

export interface HomeApprovalPreviewInput {
  replace?: boolean;
  present?: boolean;
  length?: number;
  redacted?: boolean;
  preview?: string;
}

export interface HomeApprovalPreviewSurface {
  kind?: string;
  appId?: string;
  title?: string;
  url?: string;
}

export interface HomeApprovalPreview {
  durationMs?: number;
  action?: string;
  primitive?: string;
  scope?: string;
  reason?: string;
  deviceId?: string;
  appId?: string;
  package?: string;
  surface?: HomeApprovalPreviewSurface;
  target?: Record<string, unknown>;
  input?: HomeApprovalPreviewInput;
  impact?: string;
}

export interface HomeConfirmEntry {
  preview?: HomeApprovalPreview;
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
  inputProtection?: string;
  localInputAvailable?: boolean;
  localInputReason?: string;
  localInputLabel?: string;
}

export function canDemonstrateNode(node: HomeScreenNode) {
  if (!node.enabled || node.protected === true) return false;
  if (node.editable && node.inputProtection !== "public") return false;
  if (node.id) return true;
  if (node.text && !node.editable && !node.text.endsWith("…")) return true;
  return Boolean(node.label && !node.label.endsWith("…"));
}

export function canLocalInputNode(node: HomeScreenNode) {
  return node.localInputAvailable === true;
}

export interface HomeScreenSnapshot {
  observationId: string;
  nodes: HomeScreenNode[];
  truncated?: boolean;
  protected?: boolean;
  valuesRedacted?: boolean;
}

export interface HomeLocalInputTarget {
  observationId: string;
  nodeRef: number;
}

export interface HomeDemonstration {
  pendingId: string;
  screen: HomeScreenSnapshot;
  localInputTarget?: HomeLocalInputTarget;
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

export type HomeSessionIntent = "library" | "explore" | "task";

export interface HomeSessionContext {
  intent: HomeSessionIntent;
  workspaceId: string;
  deviceId?: string;
  /** Logical application ID shared by every platform target. */
  appId?: string;
  /** Platform package / bundle ID for the fixed session target. */
  app?: string;
}

export interface HomeSessionSummary {
  id: string;
  title: string;
  status: string;
  updatedAt: string;
  deviceId?: string;
  pending?: boolean;
  waitingForInput?: boolean;
}

export function sessionIsRunning(session?: { status?: string; waitingForInput?: boolean }) {
  return Boolean(session && !session.waitingForInput &&
    ["input", "planning", "observing", "tool_call"].includes(session.status ?? ""));
}
