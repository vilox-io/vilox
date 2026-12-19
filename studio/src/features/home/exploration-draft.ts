import type {
  AgentDraftActionProvenance,
  AgentDraftCheckProvenance,
  AgentDraftObservationProvenance,
  AgentDraftProvenance,
  AgentDraftRequest,
} from "../../generated/protocol";

export type ExplorationCheckCondition = "text" | "inputValue" | "checked" | "visual";
export type ExplorationObservationSource = "native" | "web";

export interface ExplorationCheck {
  observationId: string;
  nodeRef?: number;
  condition: ExplorationCheckCondition;
  expected: string | boolean;
}

export interface ExplorationDraft {
  source: string;
  verified: false;
  checkCount: number;
  provenance: AgentDraftProvenance;
  // Original agent.draft inputs captured when this preview was generated.
  // Saving passes them back so Engine can attach the session provenance and
  // tell the generated baseline apart from edits made in the review drawer.
  draftRequest?: AgentDraftRequest;
}

export interface ExplorationVisualCheckInput {
  id: string;
  expectation: string;
}

export interface ExplorationCheckInput {
  selected: boolean;
  expected?: string;
  expectedChecked?: boolean;
}

export interface ExplorationNodeChoice {
  ref: number;
  editable?: boolean;
  checked?: boolean;
}

export interface ExplorationObservationChoice {
  observationId: string;
  source: ExplorationObservationSource;
  nodes: ExplorationNodeChoice[];
}

export interface ExplorationLocalStep {
  observationId: string;
  module: string;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return Boolean(value) && typeof value === "object" && !Array.isArray(value);
}

function isText(value: unknown): value is string {
  return typeof value === "string" && value.trim().length > 0;
}

function isStep(value: unknown): value is number {
  return Number.isInteger(value) && (value as number) >= 0;
}

function isRef(value: unknown): value is number {
  return Number.isInteger(value) && (value as number) >= 1;
}

function stringList(value: unknown): string[] | undefined {
  if (!Array.isArray(value) || !value.every(item => typeof item === "string")) return undefined;
  return value as string[];
}

function parseAction(raw: unknown): AgentDraftActionProvenance | undefined {
  if (!isRecord(raw) || !isStep(raw.step) || !isText(raw.operation) || !isText(raw.callId)) return undefined;
  if (raw.observationId !== undefined && !isText(raw.observationId)) return undefined;
  if (raw.nodeRef !== undefined && !isRef(raw.nodeRef)) return undefined;
  return raw as unknown as AgentDraftActionProvenance;
}

function parseObservation(raw: unknown): AgentDraftObservationProvenance | undefined {
  if (!isRecord(raw) || !isText(raw.observationId) || !stringList(raw.evidenceRefs)) return undefined;
  if (raw.method !== "device.observe" && raw.method !== "web.observe") return undefined;
  return raw as unknown as AgentDraftObservationProvenance;
}

function parseCheck(raw: unknown): AgentDraftCheckProvenance | undefined {
  if (!isRecord(raw) || !isStep(raw.step) || !isText(raw.obligationId) || !isText(raw.observationId) ||
      raw.authorSource !== "author" || !stringList(raw.evidenceRefs) ||
      !["text", "inputValue", "checked", "visual"].includes(String(raw.condition))) return undefined;
  if (raw.condition === "visual") {
    if (raw.nodeRef !== undefined) return undefined;
  } else if (!isRef(raw.nodeRef)) {
    return undefined;
  }
  return raw as unknown as AgentDraftCheckProvenance;
}

export function parseExplorationDraft(raw: unknown): ExplorationDraft {
  if (!isRecord(raw) || !isText(raw.source) || raw.verified !== false ||
      !isStep(raw.checkCount) || !isRecord(raw.provenance)) {
    throw new Error("动作草稿结果格式无效");
  }
  const rawProvenance = raw.provenance;
  if (!isText(rawProvenance.sessionId) || !Array.isArray(rawProvenance.actions) ||
      !Array.isArray(rawProvenance.observations) || !Array.isArray(rawProvenance.checks)) {
    throw new Error("动作草稿来源格式无效");
  }
  const actions = rawProvenance.actions.map(parseAction);
  const observations = rawProvenance.observations.map(parseObservation);
  const checks = rawProvenance.checks.map(parseCheck);
  if (actions.some(item => !item) || observations.some(item => !item) || checks.some(item => !item) ||
      checks.length !== raw.checkCount) {
    throw new Error("动作草稿来源格式无效");
  }
  return {
    source: raw.source,
    verified: false,
    checkCount: raw.checkCount,
    provenance: {
      sessionId: rawProvenance.sessionId,
      actions: actions as AgentDraftActionProvenance[],
      observations: observations as AgentDraftObservationProvenance[],
      checks: checks as AgentDraftCheckProvenance[],
    },
  };
}

export function explorationNodeCondition(
  observation: Pick<ExplorationObservationChoice, "source">,
  node: ExplorationNodeChoice,
): Exclude<ExplorationCheckCondition, "visual"> {
  if (observation.source !== "native") return "text";
  if (typeof node.checked === "boolean") return "checked";
  if (node.editable === true) return "inputValue";
  return "text";
}

export function buildExplorationDraftRequest(
  observations: ExplorationObservationChoice[],
  checkInputs: Record<string, Record<number, ExplorationCheckInput>>,
  visualChecks: Record<string, ExplorationVisualCheckInput[]>,
  localStepInputs: Record<string, string>,
): {
  checks: ExplorationCheck[];
  localSteps: ExplorationLocalStep[];
  hasUnfilledCheck: boolean;
} {
  const checks: ExplorationCheck[] = [];
  const localSteps: ExplorationLocalStep[] = [];
  let hasUnfilledCheck = false;
  for (const observation of observations) {
    const module = localStepInputs[observation.observationId]?.trim() ?? "";
    if (module) localSteps.push({ observationId: observation.observationId, module });
    for (const node of observation.nodes) {
      const input = checkInputs[observation.observationId]?.[node.ref];
      if (!input?.selected) continue;
      const condition = explorationNodeCondition(observation, node);
      const expected = condition === "checked" ? input.expectedChecked : input.expected;
      if (expected === undefined) {
        hasUnfilledCheck = true;
        continue;
      }
      checks.push({ observationId: observation.observationId, nodeRef: node.ref, condition, expected });
    }
    for (const visual of visualChecks[observation.observationId] ?? []) {
      const expectation = visual.expectation.trim();
      if (!expectation) {
        hasUnfilledCheck = true;
        continue;
      }
      checks.push({ observationId: observation.observationId, condition: "visual", expected: expectation });
    }
  }
  return { checks, localSteps, hasUnfilledCheck };
}

export function explorationDraftUsesVision(draft?: ExplorationDraft) {
  return Boolean(draft?.provenance.checks.some(check => check.condition === "visual"));
}
