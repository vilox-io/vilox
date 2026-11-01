import { call, requestReference, StudioError, type StudioRequestReference } from "../bridge";
import type { AppOperation, AppRecoveryPlan, PreparationRecord } from "../generated/protocol";

export type RecoveryContext = { workspace: string; deviceId: string; online: boolean };
export type Preparation = PreparationRecord;
type Target = { kind: "preparation"; preparationId: string; confirmedSnapshotSHA256: string } | { kind: "app"; operationId: string; planId: string };
export type RecoveryConfirmation =
  | { kind: "preparation"; preparation: Preparation; dependencies?: Preparation[] }
  | { kind: "app"; operation: AppOperation; plan: AppRecoveryPlan };
export interface RecoveryLocator {
  version: 2; workspace: string; deviceId: string; request: StudioRequestReference;
  target: Target; settled: boolean; error?: string;
}
export interface RecoveryView extends RecoveryContext {
  busy: boolean; preparations: Preparation[]; operation?: AppOperation; plan?: AppRecoveryPlan;
  confirmation?: RecoveryConfirmation; locator?: RecoveryLocator; error: string; storageError?: string;
}
type Storage = Pick<globalThis.Storage, "getItem" | "setItem">;
const object = (value: unknown): value is Record<string, unknown> => !!value && typeof value === "object" && !Array.isArray(value);
const text = (value: unknown): value is string => typeof value === "string" && value.length > 0;
const optionalText = (value: unknown) => value === undefined || typeof value === "string";
const member = <T extends string>(value: unknown, choices: readonly T[]): value is T => typeof value === "string" && choices.includes(value as T);
const message = (error: unknown) => error instanceof StudioError ? `${error.code}: ${error.message}` : error instanceof Error ? error.message : "原请求响应未确认。";
const key = (owner: Pick<RecoveryContext, "workspace" | "deviceId">) => "vilox:device-recovery:" + JSON.stringify([owner.workspace, owner.deviceId]);
function canonical(value: unknown): string {
  return JSON.stringify(value, (_key, entry) => object(entry) ? Object.fromEntries(Object.keys(entry).sort().map(name => [name, entry[name]])) : entry);
}
function preparation(value: PreparationRecord, owner: RecoveryContext, id?: string): Preparation {
  if (!value || value.workspaceId !== owner.workspace || value.deviceId !== owner.deviceId || id !== undefined && value.preparationId !== id)
    throw Error("接入记录与所选设备、项目或原记录 ID 不一致。");
  return value;
}
function app(value: AppOperation, owner: RecoveryContext, workspace: string, id: string): AppOperation {
  if (!value || value.operationId !== id || value.deviceId !== owner.deviceId || value.workspaceId !== workspace)
    throw Error("原 App 操作与所选设备、原项目或操作 ID 不一致。");
  return value;
}
function dependencyRecords(root: Preparation, records: Preparation[]): Preparation[] {
  const found = new Map(records.map(value => [value.preparationId, value])), visited = new Set([root.preparationId]), output: Preparation[] = [];
  const visit = (record: Preparation, ancestors: Set<string>) => {
    for (const id of record.dependencies) {
      if (ancestors.has(id)) throw Error("原接入依赖存在循环，尚不能确认关闭范围。");
      if (visited.has(id)) continue;
      const dependency = found.get(id);
      if (!dependency) throw Error(`缺少原依赖记录 ${id}，尚不能核对完整关闭范围；未派发关闭。`);
      visited.add(id); output.push(dependency); visit(dependency, new Set([...ancestors, id]));
    }
  };
  visit(root, new Set([root.preparationId]));
  return output;
}
function requireUnclosedPreparation(record: Preparation) {
  if (record.state === "resources_closed" || record.state === "superseded")
    throw Error("原接入已关闭或已被替代；没有派发新的关闭动作。");
}
async function confirmedSnapshotSHA256(records: Preparation[]) {
  // Only PreparationRecord.updatedAt is audit-only here. Keep every other
  // field, including step timestamps, source/owner, resource/proof identities,
  // carrier parameters and the complete dependency records. Persist only the
  // digest, never potentially sensitive preparation parameters.
  const source = canonical(records.map(({ updatedAt: _auditTime, ...record }) => record));
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(source));
  return Array.from(new Uint8Array(digest), byte => byte.toString(16).padStart(2, "0")).join("");
}
function planIdentity(plan: AppRecoveryPlan, operation: AppOperation) {
  if (!plan || !text(plan.planId) || plan.operationId !== operation.operationId || plan.deviceId !== operation.deviceId || plan.workspaceId !== operation.workspaceId || plan.sourceId !== operation.sourceId ||
      !Number.isSafeInteger(plan.operationRevision) || plan.operationRevision < 1 || !member(plan.status, ["reconcilable", "closable_before_dispatch", "retirable_transaction", "unresolved", "already_closed"]))
    throw Error("恢复计划与原 App 操作身份不一致。");
  return plan;
}
function parseLocator(value: unknown, owner: RecoveryContext): RecoveryLocator {
  if (object(value) && value.version !== 2) throw Error("不支持本机原恢复定位符版本；保留原记录，不派发恢复。");
  if (!object(value) || value.version !== 2 || value.workspace !== owner.workspace || value.deviceId !== owner.deviceId ||
      typeof value.settled !== "boolean" || !object(value.request) || !object(value.target) || !optionalText(value.error) ||
      typeof value.request.workspaceId !== "string" || !text(value.request.requestId) || !/^\d+:[A-Za-z0-9_-]{16,}$/.test(value.request.requestId))
    throw Error("本机原请求定位符无效；保留原文件，未派发恢复。");
  const { request, target } = value;
  let parsedTarget: Target;
  if (target.kind === "preparation") {
    if (request.method !== "device.closePreparationResources" || request.workspaceId !== owner.workspace || !text(target.preparationId) || typeof target.confirmedSnapshotSHA256 !== "string" || !/^[a-f0-9]{64}$/.test(target.confirmedSnapshotSHA256))
      throw Error("原接入关闭请求作用域不一致。");
    parsedTarget = { kind: "preparation", preparationId: target.preparationId, confirmedSnapshotSHA256: target.confirmedSnapshotSHA256 };
  } else if (target.kind === "app") {
    if (!member(request.method, ["device.app.reconcile", "device.app.recovery.execute"]) || !text(target.operationId) || !text(target.planId) ||
        request.workspaceId !== "" && request.workspaceId !== owner.workspace) throw Error("原 App 恢复请求作用域不一致。");
    parsedTarget = { kind: "app", operationId: target.operationId, planId: target.planId };
  } else throw Error("原请求类型无效。");
  return { version: 2, workspace: owner.workspace, deviceId: owner.deviceId,
    request: { method: String(request.method), workspaceId: request.workspaceId, requestId: String(request.requestId) },
    target: parsedTarget, settled: value.settled, error: typeof value.error === "string" ? value.error : undefined };
}
export function createDeviceRecovery(context: () => RecoveryContext, notify: (view: RecoveryView) => void, storage: Storage, invoke: typeof call = call) {
  let epoch = 0, saved: string | null = null;
  let view: RecoveryView = { ...context(), busy: false, preparations: [], error: "" };
  const update = (patch: Partial<RecoveryView>) => { view = { ...view, ...patch }; notify(view); };
  const current = (ticket: number, owner: RecoveryContext) => ticket === epoch && context().workspace === owner.workspace && context().deviceId === owner.deviceId && context().online;
  function select() {
    epoch++;
    const owner = context();
    const sameOwner = view.workspace === owner.workspace && view.deviceId === owner.deviceId;
    view = { ...owner, busy: false, preparations: sameOwner ? view.preparations : [],
      operation: sameOwner ? view.operation : undefined, plan: sameOwner ? view.plan : undefined, error: sameOwner ? view.error : "" };
    try {
      saved = storage.getItem(key(owner));
      if (saved !== null) view.locator = parseLocator(JSON.parse(saved), owner);
    } catch (error) { view.storageError = message(error); }
    notify(view);
  }
  function persist(locator: RecoveryLocator) {
    if (storage.getItem(key(locator)) !== saved) throw Error("本机原请求记录已变化；没有覆盖或再次派发，请重新打开面板。");
    const raw = JSON.stringify(locator);
    storage.setItem(key(locator), raw);
    saved = raw;
  }
  function available() {
    if (!context().online || !context().deviceId || !context().workspace) throw Error("请先选择在线设备和项目。");
    if (view.workspace !== context().workspace || view.deviceId !== context().deviceId) throw Error("所选设备或项目已变化，请重新读取原记录。");
    if (view.busy) throw Error("正在读取原记录，请等待当前请求返回。");
  }
  async function run(work: (owner: RecoveryContext, ticket: number) => Promise<void>) {
    try { available(); } catch (error) { update({ error: message(error) }); return; }
    const owner = { ...context() }, ticket = epoch;
    update({ busy: true, error: "" });
    try { await work(owner, ticket); }
    catch (error) { if (current(ticket, owner)) update({ error: message(error), confirmation: undefined }); }
    finally { if (current(ticket, owner)) update({ busy: false }); }
  }
  async function preparations(owner: RecoveryContext) {
    const values = await invoke("device.preparations", owner.workspace, { deviceId: owner.deviceId });
    return values.map(value => preparation(value, owner));
  }
  async function original(owner: RecoveryContext, workspace: string, id: string) {
    const value = await invoke("device.operation.get", workspace, { operationId: id });
    if (value.kind !== "app" || value.deviceId !== owner.deviceId || value.workspaceId !== workspace || value.operationId !== id)
      throw Error("查询结果不是所选设备、作用域下的原 App 操作。");
    if (!("action" in value.result) || !("principalId" in value.result)) throw Error("原操作缺少 App 管理身份。");
    return app(value.result, owner, workspace, id);
  }
  const readPreparations = () => run(async (owner, ticket) => {
    const values = await preparations(owner);
    if (current(ticket, owner)) update({ preparations: values, confirmation: undefined });
  });
  const readApp = (id: string, workspace: string) => run(async (owner, ticket) => {
    if (!text(id.trim()) || workspace !== "" && workspace !== owner.workspace) throw Error("请填写已有操作 ID 并选择其原项目作用域。");
    const operation = await original(owner, workspace, id.trim());
    if (!current(ticket, owner)) return;
    const plan = planIdentity(await invoke("device.app.recovery.plan", workspace, { operationId: operation.operationId }), operation);
    if (current(ticket, owner)) update({ operation, plan, confirmation: undefined });
  });
  function review(confirmation: RecoveryConfirmation) {
    try {
      available();
      if (view.storageError || view.locator && !view.locator.settled) throw Error("原请求仍未确认；只能查询原请求状态。");
      if (confirmation.kind === "preparation") {
        requireUnclosedPreparation(confirmation.preparation);
        if (!view.preparations.some(value => value.preparationId === confirmation.preparation.preparationId && canonical(value) === canonical(confirmation.preparation))) throw Error("原接入记录已变化。");
      } else if (!view.operation || !view.plan || canonical(view.operation) !== canonical(confirmation.operation) || canonical(view.plan) !== canonical(confirmation.plan) ||
          !["reconcilable", "closable_before_dispatch", "retirable_transaction"].includes(confirmation.plan.status)) throw Error("当前计划没有可执行的原操作恢复。");
      update({ confirmation: structuredClone(confirmation.kind === "preparation"
        ? { ...confirmation, dependencies: dependencyRecords(confirmation.preparation, view.preparations) } : confirmation), error: "" });
    } catch (error) { update({ error: message(error), confirmation: undefined }); }
  }
  function preparationPatch(result: PreparationRecord, owner: RecoveryContext, id: string) {
    preparation(result, owner, id);
    return { preparations: view.preparations.some(item => item.preparationId === id)
      ? view.preparations.map(item => item.preparationId === id ? result : item) : [...view.preparations, result] };
  }
  const confirm = () => run(async (owner, ticket) => {
    const confirmation = view.confirmation;
    if (!confirmation || view.storageError || view.locator && !view.locator.settled) throw Error("缺少当前身份的最终确认，或原请求仍未确认。");
    let request: StudioRequestReference, target: Target;
    if (confirmation.kind === "preparation") {
      const values = await preparations(owner), prior = confirmation.preparation;
      if (!current(ticket, owner)) return;
      update({ preparations: values });
      const latest = values.find(value => value.preparationId === prior.preparationId);
      if (canonical(latest) !== canonical(prior) || !latest || canonical(dependencyRecords(latest, values)) !== canonical(confirmation.dependencies))
        throw Error("原接入记录身份、依赖或资源状态已变化，请重新查看并确认；未派发关闭。");
      requireUnclosedPreparation(latest);
      target = { kind: "preparation", preparationId: prior.preparationId,
        confirmedSnapshotSHA256: await confirmedSnapshotSHA256([latest, ...dependencyRecords(latest, values)]) };
      request = requestReference("device.closePreparationResources", owner.workspace);
    } else {
      const prior = confirmation.operation, operation = await original(owner, prior.workspaceId, prior.operationId);
      if (!current(ticket, owner)) return;
      const plan = planIdentity(await invoke("device.app.recovery.plan", prior.workspaceId, { operationId: prior.operationId }), operation);
      if (!current(ticket, owner)) return;
      update({ operation, plan });
      if (canonical(operation) !== canonical(prior) || canonical(plan) !== canonical(confirmation.plan)) throw Error("原操作或恢复计划已变化，请重新查看并确认；未派发恢复。");
      target = { kind: "app", operationId: prior.operationId, planId: plan.planId };
      request = requestReference(plan.status === "reconcilable" ? "device.app.reconcile" : "device.app.recovery.execute", prior.workspaceId);
    }
    if (!current(ticket, owner)) return;
    const previous = view.locator;
    if (previous && target.kind === "preparation" && previous.target.kind === "preparation" && previous.target.preparationId === target.preparationId) {
      if (previous.target.confirmedSnapshotSHA256 === target.confirmedSnapshotSHA256)
        throw Error("原关闭请求已派发，确认范围未变化；不会重复执行。请先读取真实变化的未闭合范围。");
      if (confirmation.kind !== "preparation" || ![confirmation.preparation, ...(confirmation.dependencies ?? [])].some(record => record.resources.some(resource => resource.status !== "closed")))
        throw Error("新读取的范围没有未闭合资源；没有派发新的关闭动作。");
      // The pending fence above, fresh source read and a new explicit final
      // confirmation are all required. The digest only prevents resubmission
      // of an unchanged range; it never grants authority to close resources.
    } else if (previous && canonical(previous.target) === canonical(target)) throw Error("本面板已派发该原记录，请查询原请求；不会重复执行。");
    const locator: RecoveryLocator = { version: 2, workspace: owner.workspace, deviceId: owner.deviceId, request, target, settled: false };
    persist(locator); // A storage failure must precede (and prevent) mutation admission.
    update({ locator, confirmation: undefined });
    try {
      let patch: Partial<RecoveryView>;
      if (target.kind === "preparation") {
        const result = await invoke("device.closePreparationResources", request.workspaceId, { preparationId: target.preparationId }, request.requestId);
        patch = preparationPatch(result, owner, target.preparationId);
      } else {
        const result = request.method === "device.app.reconcile"
          ? await invoke("device.app.reconcile", request.workspaceId, { operationId: target.operationId }, request.requestId)
          : await invoke("device.app.recovery.execute", request.workspaceId, { planId: target.planId }, request.requestId);
        patch = { operation: app(result, owner, request.workspaceId, target.operationId), plan: undefined };
      }
      // A switch preserves the old pending locator for exact request readback.
      const settled = { ...locator, settled: true };
      if (ticket === epoch) { persist(settled); if (current(ticket, owner)) update({ ...patch, locator: settled }); }
    } catch (error) {
      // Even a known error need not prove resource closure. Only request.status
      // settles this locator, and no transport/error path resubmits a mutation.
      if (current(ticket, owner)) update({ error: message(error) });
    }
  });
  const readRequest = () => run(async (owner, ticket) => {
    const locator = view.locator;
    if (!locator || view.storageError) throw Error("没有有效的原请求定位符。");
    const status = await invoke("request.status", locator.request.workspaceId, { method: locator.request.method, requestId: locator.request.requestId });
    if (!current(ticket, owner)) return;
    if (status.status !== "complete" || !status.result) {
      update({ error: `原请求 ${locator.request.requestId} 状态：${status.status}；结果仍未确认，不会再次执行。` }); return;
    }
    const response = status.result;
    let patch: Partial<RecoveryView> = {};
    if (!response.error) {
      // A status envelope has no method-specific result type. Check its identity
      // and read the typed original record rather than casting arbitrary JSON.
      const value = response.result, target = locator.target;
      if (!object(value) || value.deviceId !== owner.deviceId || value.workspaceId !== locator.request.workspaceId ||
          (target.kind === "preparation" ? value.preparationId !== target.preparationId : value.operationId !== target.operationId))
        throw Error("原请求回执与设备、项目或原记录 ID 不一致。");
      if (target.kind === "preparation") {
        const values = await preparations(owner);
        if (!values.some(item => item.preparationId === target.preparationId)) throw Error("原接入记录缺失；保留原请求定位符。");
        patch = { preparations: values };
      } else patch = { operation: await original(owner, locator.request.workspaceId, target.operationId), plan: undefined };
      if (!current(ticket, owner)) return;
    }
    const settled = { ...locator, settled: true, error: response.error ? `${response.error.code}: ${response.error.message}` : undefined };
    persist(settled);
    update({ ...patch, locator: settled, error: settled.error ?? "" });
  });
  return { select, dispose: () => { epoch++; }, readPreparations, readApp, review, confirm, readRequest,
    dismiss: () => update({ confirmation: undefined }) };
}
