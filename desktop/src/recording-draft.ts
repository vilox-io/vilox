import type { CaseDraft, UINode, MethodParams } from "./generated/protocol";
import type { call, StudioRequestReference } from "./bridge";
import { recordStep, type RecordedStep } from "./recording.ts";

const title = "录制草稿";
const cacheKey = "vilox:recording-save-requests";
const maxPendingSaves = 32;

export type RecordingSaveLocator = {
  request: StudioRequestReference;
  deviceId: string;
  caseId?: string;
  expectedRevision?: number;
  stepCount: number;
};
export type RecordingDraftView = {
  sessionKey: string;
  state: "idle" | "starting" | "recording" | "stopped" | "failed";
  saving: boolean;
  savedSteps: number;
  caseId?: string;
  revision?: number;
  message: string;
};
type Invoke = typeof call;
export type RecordingDraftIO = {
  invoke: Invoke;
  reference: (method: string, workspace: string) => StudioRequestReference;
  retain: (locator: RecordingSaveLocator) => void;
  forget: (locator: RecordingSaveLocator) => void;
};

function sameRequest(left: RecordingSaveLocator, right: RecordingSaveLocator) {
  return left.request.method === right.request.method && left.request.workspaceId === right.request.workspaceId &&
    left.request.requestId === right.request.requestId && left.deviceId === right.deviceId;
}
function isLocator(value: unknown): value is RecordingSaveLocator {
  if (!value || typeof value !== "object") return false;
  const locator = value as RecordingSaveLocator;
  return Object.keys(locator).every((key) => ["request", "deviceId", "caseId", "expectedRevision", "stepCount"].includes(key)) &&
    !!locator.request && Object.keys(locator.request).every((key) => ["method", "workspaceId", "requestId"].includes(key)) &&
    locator.request.method === "case.save" && boundedId(locator.request.workspaceId) &&
    boundedId(locator.request.requestId) && boundedId(locator.deviceId) &&
    Number.isSafeInteger(locator.stepCount) && locator.stepCount >= 0 && locator.stepCount <= 1000 &&
    (locator.caseId === undefined && locator.expectedRevision === undefined ||
      boundedId(locator.caseId) && Number.isSafeInteger(locator.expectedRevision) && locator.expectedRevision! >= 1);
}
function boundedId(value: unknown): value is string { return typeof value === "string" && value.length > 0 && value.length <= 512; }

// Only outstanding RPC locators live here. The source, steps and their values
// remain exclusively in the Engine's ordinary CaseDraft.
export function recordingSaveCache(storage: Pick<Storage, "getItem" | "setItem">) {
  function all(): RecordingSaveLocator[] {
    const raw = storage.getItem(cacheKey);
    const value: unknown = raw === null ? [] : JSON.parse(raw);
    if (!Array.isArray(value) || value.length > maxPendingSaves || value.some((item) => !isLocator(item)))
      throw new Error("录制保存定位符不可读取；未覆盖原记录。");
    return value;
  }
  return {
    list: (workspace: string, deviceId: string) => all().filter((item) => item.request.workspaceId === workspace && item.deviceId === deviceId),
    retain(locator: RecordingSaveLocator) {
      if (!isLocator(locator)) throw new Error("录制保存定位符无效。");
      const values = all();
      if (values.some((item) => sameRequest(item, locator))) return;
      if (values.length >= maxPendingSaves) throw new Error("未确认的录制保存已达上限；请先读回原请求状态。");
      storage.setItem(cacheKey, JSON.stringify([...values, locator]));
    },
    forget(locator: RecordingSaveLocator) {
      storage.setItem(cacheKey, JSON.stringify(all().filter((item) => !sameRequest(item, locator))));
    },
  };
}

export function recordingSource(steps: readonly RecordedStep[]): string {
  const literal = (value: unknown) => JSON.stringify(value);
  const statements = steps.map((step) => {
    switch (step.operation) {
      case "launch": case "terminate": return `await context.app.${step.operation}(${literal(step.params)});`;
      case "key": return `await context.ui.key(${literal(step.params.key)});`;
      case "swipe": return `await context.ui.swipe(${literal(step.params)});`;
      case "tap": return `await context.ui.locator(${literal(step.params.selector)}).click();`;
      case "type": return `await context.ui.locator(${literal(step.params.selector)}).type(${literal(step.params.text)}, {replace: ${literal(step.params.replace)}});`;
    }
  });
  return `import { test } from '@vilox/test';\n\ntest(${literal(title)}, { requires: {} }, async context => {\n${statements.map((statement) => "  " + statement).join("\n")}\n});\n`;
}

function savedDraft(receipt: unknown, locator: RecordingSaveLocator, source?: string): CaseDraft {
  const value = receipt as CaseDraft | undefined;
  if (!value || value.workspaceId !== locator.request.workspaceId || !boundedId(value.caseId) || value.sourceKind !== "typescript" || value.draft !== true ||
      !Number.isSafeInteger(value.revision) || value.revision < 1 || typeof value.source !== "string" ||
      (locator.caseId !== undefined && (value.caseId !== locator.caseId || value.revision !== locator.expectedRevision! + 1)) ||
      (locator.caseId === undefined && value.revision !== 1) || (source !== undefined && value.source !== source))
    throw new Error("录制保存回执与原工作区、草稿或版本不匹配；请核查原请求。");
  return value;
}

export async function readRecordingSave(locator: RecordingSaveLocator, invoke: Invoke): Promise<
  { state: "unconfirmed"; message: string } | { state: "failed"; message: string } | { state: "saved"; draft: CaseDraft; message: string }
> {
  if (!isLocator(locator)) throw new Error("录制保存定位符无效。");
  const result = await invoke("request.status", locator.request.workspaceId, { method: locator.request.method, requestId: locator.request.requestId });
  if (result.status !== "complete" || !result.result)
    return { state: "unconfirmed", message: "原保存请求仍未确认；不会重新提交草稿或重放设备操作。" };
  if (result.result.error?.code) return { state: "failed", message: `原保存请求已失败：${result.result.error.code}。已保存的旧草稿仍可在用例页查看。` };
  const draft = savedDraft(result.result.result!, locator);
  return { state: "saved", draft, message: `已核实旧录制草稿 ${draft.caseId} · revision ${draft.revision}；请在用例页查看。当前录制不会被替换。` };
}

type RecordingOutcome = { settlement: string } | { notAdmitted: true };
type Admission = { inputId: string; step: RecordedStep | null; settle: (outcome: RecordingOutcome) => void; completed: boolean; saved: Promise<void> };

// This controller owns only a UI artifact append queue, never device execution.
// An admitted callback can finish after its view detaches, writing solely to
// the original workspace/case. Detaching prevents all future admissions.
export function createRecordingDraft(owner: { workspaceId: string; deviceId: string; sessionKey: string }, io: RecordingDraftIO,
  changed: (view: RecordingDraftView) => void) {
  let view: RecordingDraftView = { sessionKey: owner.sessionKey, state: "idle", saving: false, savedSteps: 0, message: "" };
  let attached = true, healthy = true, draft: CaseDraft | undefined;
  let steps: RecordedStep[] = [], tail = Promise.resolve();
  const admissions = new Map<string, Admission>();
  const update = (patch: Partial<RecordingDraftView>) => { view = { ...view, ...patch }; if (attached) changed(view); };
  async function save(proposed: RecordedStep[]): Promise<boolean> {
    const source = recordingSource(proposed);
    let locator: RecordingSaveLocator;
    update({ saving: true });
    try {
      locator = { request: io.reference("case.save", owner.workspaceId), deviceId: owner.deviceId,
        ...(draft ? { caseId: draft.caseId, expectedRevision: draft.revision } : {}), stepCount: proposed.length };
      if (!isLocator(locator) || locator.request.workspaceId !== owner.workspaceId) throw new Error("RECORDING_REQUEST_IDENTITY_INVALID");
      io.retain(locator);
    }
    catch {
      healthy = false;
      update({ state: "failed", saving: false, message: "无法保存录制请求定位符，本次草稿保存未派发。设备已结算的操作不会重放；请检查本机存储。" });
      return false;
    }
    try {
      const content = { title, sourceKind: "typescript" as const, source };
      const params: MethodParams<"case.save"> = draft
        ? { ...content, caseId: draft.caseId, expectedRevision: draft.revision }
        : content;
      const value = await io.invoke("case.save", owner.workspaceId, params, locator.request.requestId);
      draft = savedDraft(value, locator, source);
      steps = proposed;
    } catch (error) {
      healthy = false;
      const code = error && typeof error === "object" && "code" in error ? String(error.code) : "SAVE_UNCONFIRMED";
      update({ state: "failed", saving: false, message: `录制草稿保存未确认或失败（${code}）。设备操作结果不变，不会重放；请按原请求读回状态。` });
      return false;
    }
    let warning = "";
    try { io.forget(locator); }
    catch { warning = "保存定位符尚未清除，可按原请求只读核查。"; }
    update({ saving: false, caseId: draft.caseId, revision: draft.revision, savedSteps: steps.length,
      message: `已保存 ${steps.length} 步 · revision ${draft.revision}。${warning}` });
    return true;
  }
  function stop(message = "录制已停止，已保存步骤保留在用例草稿中。") {
    if (view.state !== "failed") update({ state: "stopped", message });
  }
  return {
    snapshot: () => view,
    attach() { attached = true; },
    async start() {
      if (!attached || !healthy || view.saving || view.state === "recording") return;
      update({ state: "starting", message: "正在建立录制草稿；收到保存回执后才开始录制。" });
      if (!draft && !await save([])) return;
      if (attached && healthy && view.state === "starting") update({ state: "recording" });
    },
    stop,
    detach() { stop(); attached = false; },
    admit(inputId: string, operation: string, params: Record<string, unknown>, nodes: UINode[]): Admission | null {
      if (!attached || !healthy || view.state !== "recording" || !inputId) return null;
      const existing = admissions.get(inputId);
      if (existing) return existing;
      const step = recordStep(operation, params, nodes);
      let settle!: (outcome: RecordingOutcome) => void;
      const completion = new Promise<RecordingOutcome>((resolve) => { settle = resolve; });
      const admission: Admission = { inputId, step: step === null ? null : structuredClone(step), settle, completed: false, saved: Promise.resolve() };
      admission.saved = tail = tail.then(async () => {
        const outcome = await completion;
        if ("notAdmitted" in outcome) return;
        if (!healthy) return;
        if (outcome.settlement !== "settled_ok" || admission.step === null) {
          healthy = false;
          update({ state: "failed", message: outcome.settlement !== "settled_ok" ? "设备操作未成功结算；录制已停止，本步未写入，先前草稿保留。" :
            "此操作无法唯一定位或表示为可回放步骤；录制已停止，本步未写入，先前草稿保留。" });
          return;
        }
        if (steps.length >= 1000) { healthy = false; update({ state: "failed", message: "录制已达 1000 步；已保存草稿保留，本步未写入。" }); return; }
        await save([...steps, admission.step]);
      });
      admissions.set(inputId, admission);
      return admission;
    },
    async complete(admission: Admission | null, outcome: string) {
      if (!admission || admissions.get(admission.inputId) !== admission) return;
      if (!admission.completed) { admission.completed = true; admission.settle({ settlement: outcome }); }
      await admission.saved;
    },
    async notAdmitted(admission: Admission | null) {
      if (!admission || admissions.get(admission.inputId) !== admission) return;
      if (!admission.completed) { admission.completed = true; admission.settle({ notAdmitted: true }); }
      await admission.saved;
    },
  };
}
