import { useEffect, useMemo, useRef, useState } from "react";
import { call, requestReference, StudioError, type StudioRequestReference } from "../bridge";
import type { AppInspection, AppInventory, AppOperation, Device, MethodParams } from "../generated/protocol";
import { Modal } from "../components/ui";

type Action = AppOperation["action"];
type Invoke = typeof call;
type ActionArgs = { [A in Action]: [action: A, params: Omit<MethodParams<`device.app.${A}`>, "deviceId">, confirmedUninstall?: boolean] }[Action];
type Context = { deviceId: string; online: boolean };
export interface AppLocator {
  deviceId: string; action: Action; appId?: string;
  request: StudioRequestReference; operationId?: string;
  admissionRejected?: true; errorCode?: string;
}
export interface AppManagementView {
  deviceId: string; busy: boolean; inventory?: AppInventory;
  locator?: AppLocator; operation?: AppOperation; error: string; storageUnconfirmed?: boolean;
}
type Storage = Pick<globalThis.Storage, "getItem" | "setItem">;
const actions: Action[] = ["install", "launch", "terminate", "uninstall", "open-url"];
const resolvedOperationLabels: Record<string, string> = {
  terminal_ok: "已核实完成",
  terminal_error: "已核实失败",
  not_dispatched: "已核实未派发",
  retired_effects_unknown: "执行已结束，结果仍未知",
  manually_released: "占用已释放，结果仍未知",
};
const terminal = (operation?: AppOperation) => !!operation && (["settled_ok", "settled_error", "rejected_before_effect"].includes(operation.state) ||
  operation.state === "unknown" && !!operation.receiptId && Object.hasOwn(resolvedOperationLabels, operation.resolution ?? ""));
const text = (value: unknown): value is string => typeof value === "string" && !!value && value.length <= 4096 && !/[\x00-\x1f\x7f]/.test(value);
export const terminalLocator = (value?: AppLocator, operation?: AppOperation) =>
  !!value && (value.admissionRejected === true && !value.operationId && text(value.errorCode) || terminal(operation));
function locator(value: unknown, deviceId: string): AppLocator {
  const item = value as AppLocator;
  if (!item || item.deviceId !== deviceId || !actions.includes(item.action) || !item.request ||
      item.request.workspaceId !== "" || item.request.method !== "device.app." + item.action ||
      !text(item.request.requestId) || item.operationId !== undefined && !text(item.operationId) ||
      item.appId !== undefined && !text(item.appId) ||
      item.admissionRejected !== undefined && (item.admissionRejected !== true || item.operationId !== undefined || !text(item.errorCode)) ||
      item.errorCode !== undefined && !text(item.errorCode)) throw new Error("本机原 App 操作定位符无效；请保留记录并核查，尚未重新派发。");
  return item;
}
function operation(value: AppOperation, owner: AppLocator) {
  if (owner.admissionRejected || !value || value.deviceId !== owner.deviceId || value.workspaceId !== "" || value.action !== owner.action ||
      !text(value.operationId) || owner.operationId && value.operationId !== owner.operationId ||
      owner.appId && value.appId !== owner.appId ||
      !["preparing", "dispatching", "settled_ok", "settled_error", "rejected_before_effect", "unknown"].includes(value.state))
    throw new Error("App 操作回执与所选设备或原请求不一致。");
  return value;
}
function failureLocator(original: AppLocator, code: string, data: unknown): AppLocator {
  if (!data || typeof data !== "object" || Array.isArray(data)) return original;
  const facts = data as { appAdmission?: unknown; operationId?: unknown };
  if (facts.appAdmission === "rejected_before_effect") {
    if (Object.hasOwn(facts, "operationId") || original.operationId)
      throw new Error("原请求同时声明未派发和 App 操作身份，回执矛盾；没有解除操作限制。");
    if (!text(code)) throw new Error("原请求缺少有效的准入拒绝原因。");
    return { ...original, admissionRejected: true, errorCode: code };
  }
  if (text(facts.operationId)) {
    if (original.admissionRejected) throw new Error("原请求的派发状态与已保存的准入拒绝矛盾。");
    return { ...original, operationId: facts.operationId };
  }
  return original;
}
const message = (error: unknown) => error instanceof Error ? error.message : "App 管理响应未确认，请查询原操作。";

// This client retains only an exact request/operation locator. Recovery reads
// never resubmit an install, launch, terminate or uninstall after response loss.
export function createAppManagement(context: () => Context, notify: (view: AppManagementView) => void,
  storage: Storage, invoke: Invoke = call) {
  let revision = 0;
  let view: AppManagementView = { deviceId: "", busy: false, error: "" };
  const update = (patch: Partial<AppManagementView>) => { view = { ...view, ...patch }; notify(view); };
  const key = (deviceId: string) => "vilox:app-operation:" + deviceId;
  function persist(value: AppLocator) { storage.setItem(key(value.deviceId), JSON.stringify(value)); }
  function select() {
    revision++;
    const deviceId = context().deviceId;
    view = { deviceId, busy: false, error: "" };
    try { const saved = deviceId && storage.getItem(key(deviceId)); if (saved) view.locator = locator(JSON.parse(saved), deviceId); }
    catch (error) { view.error = message(error); view.storageUnconfirmed = true; }
    notify(view);
  }
  function owner() {
    const selected = { ...context() }, at = revision;
    return { selected, current: () => at === revision && context().deviceId === selected.deviceId && context().online };
  }
  async function list() {
    if (!context().online || !context().deviceId || view.busy) return;
    const { selected, current } = owner(); update({ busy: true, error: "" });
    try {
      const value = await invoke("device.app.list", "", { deviceId: selected.deviceId });
      if (!current()) return;
      if (!value || value.deviceId !== selected.deviceId || !Array.isArray(value.apps) ||
          typeof value.complete !== "boolean" || !text(value.scope) || !text(value.source) || !text(value.observedAt) ||
          value.apps.some(app => !text(app.appId))) throw new Error("已安装 App 清单身份或完整性无效。");
      update({ inventory: value });
    } catch (error) { if (current()) update({ error: message(error) }); }
    finally { if (current()) update({ busy: false }); }
  }
  function adopt(value: AppOperation, original: AppLocator) {
    const result = operation(value, original), saved = { ...original, operationId: result.operationId };
    persist(saved); update({ locator: saved, operation: result, error: "" });
    return result;
  }
  async function execute(...[action, params, confirmedUninstall = false]: ActionArgs) {
    if (!context().online || !context().deviceId || view.busy) return;
    if (view.storageUnconfirmed) throw new Error("本机原操作记录尚未核对，不能覆盖或派发新操作。");
    if (view.locator && !terminalLocator(view.locator, view.operation)) throw new Error("原 App 操作尚未确认结束，请先查询原操作；不会重新派发。");
    if (!actions.includes(action) || action === "uninstall" && !confirmedUninstall) throw new Error("卸载须先明确确认所选 App 及本地数据删除。");
    if (action === "install" ? !text(params.file) || !params.file.startsWith("/") || !/\.(apk|ipa|hap)$/i.test(params.file)
        : !text(params.appId)) throw new Error(action === "install" ? "请输入这台 Mac 上 APK、IPA 或 HAP 的绝对路径。" : "请输入准确的 App ID。");
    const { selected, current } = owner();
    const original: AppLocator = { deviceId: selected.deviceId, action, ...("appId" in params ? { appId: params.appId } : {}),
      request: requestReference("device.app." + action, "") };
    // Persist before dispatch. An unavailable local store cannot erase the only
    // request locator if the UI or its transport disappears during an effect.
    persist(original); update({ busy: true, locator: original, operation: undefined, error: "" });
    try {
      const deviceId = original.deviceId, requestId = original.request.requestId;
      const value = action === "install" ? await invoke("device.app.install", "", { ...params, deviceId }, requestId)
        : action === "launch" ? await invoke("device.app.launch", "", { ...params, deviceId }, requestId)
        : action === "terminate" ? await invoke("device.app.terminate", "", { ...params, deviceId }, requestId)
        : action === "uninstall" ? await invoke("device.app.uninstall", "", { ...params, deviceId }, requestId)
        : await invoke("device.app.open-url", "", { ...params, deviceId }, requestId);
      if (current()) adopt(value, original);
    } catch (error) {
      if (!current()) return;
      let saved = original;
      if (error instanceof StudioError) {
        saved = failureLocator(original, error.code, error.data);
        if (saved !== original) persist(saved);
      }
      update({ locator: saved, error: message(error) + (saved.admissionRejected ? " 本次未派发，可调整后重新操作。" : " 请查询原操作；不会自动重试。") });
    } finally { if (current()) update({ busy: false }); }
  }
  async function readOriginal() {
    if (!context().online || view.busy || !view.locator) return;
    const { current } = owner(), original = { ...view.locator }; update({ busy: true, error: "" });
    try {
      let saved = original;
      if (!saved.operationId) {
        const receipt = await invoke("request.status", "", {
          method: saved.request.method, requestId: saved.request.requestId,
        });
        if (!current()) return;
        if (receipt.status !== "complete" || !receipt.result) throw new Error("原请求尚无完整回执；保持原定位符，不会重新派发。");
        const result = receipt.result;
        if (!result.error?.code) { adopt(result.result as AppOperation, saved); return; }
        saved = failureLocator(saved, result.error.code, result.error.data);
        if (saved.admissionRejected) {
          persist(saved); update({ locator: saved, operation: undefined, error: `${result.error.code}: ${result.error.message}；本次未派发，可调整后重新操作。` });
          return;
        }
        if (!saved.operationId) throw new Error(`${result.error.code}: ${result.error.message}；原请求未返回可核查的 App 操作身份。`);
        persist(saved); update({ locator: saved });
      }
      const value = await invoke("device.operation.get", "", { operationId: saved.operationId });
      if (current()) adopt(value.result as AppOperation, saved);
    } catch (error) { if (current()) update({ error: message(error) }); }
    finally { if (current()) update({ busy: false }); }
  }
  async function releaseUnknown(confirmedOperationId: string) {
    if (!context().online || view.busy) return;
    const original = view.locator, result = view.operation;
    if (!original || !result || result.operationId !== confirmedOperationId || result.state !== "unknown" || result.resolution !== "unresolved")
      throw new Error("待释放的原操作已变化，请重新查询；没有释放占用。");
    const { current } = owner(); update({ busy: true, error: "" });
    try {
      const value = await invoke("device.app.releaseUnknown", "", { operationId: confirmedOperationId });
      if (current()) adopt(value, original);
    } catch (error) { if (current()) update({ error: message(error) + " 请查询原操作，释放请求不会自动重试。" }); }
    finally { if (current()) update({ busy: false }); }
  }
  return { select, list, execute, readOriginal, releaseUnknown, invalidate: () => { revision++; } };
}

export function AppManagement({ devices, online }: { devices: Device[]; online: boolean }) {
  const [deviceId, setDeviceId] = useState(devices[0]?.deviceId ?? "");
  const [view, setView] = useState<AppManagementView>({ deviceId: "", busy: false, error: "" });
  const [appId, setAppId] = useState("");
  const [file, setFile] = useState("");
  const [inspection, setInspection] = useState<{ owner: string; revision: number; busy: boolean; value?: AppInspection }>();
  const [target, setTarget] = useState("");
  const inspectionRevision = useRef(0);
  const [confirm, setConfirm] = useState<{ deviceId: string; appId: string }>();
  const [release, setRelease] = useState<{ deviceId: string; operationId: string }>();
  const [formError, setFormError] = useState("");
  const [picking, setPicking] = useState(false);
  const context = useRef({ deviceId, online }); context.current = { deviceId, online };
  const selected = devices.find(device => device.deviceId === deviceId);
  const inspectionKey = JSON.stringify([deviceId, appId, online, selected?.platform, selected?.platformIdentityRef,
    selected?.epoch, selected?.connectionGeneration]);
  const inspectionOwner = useRef(inspectionKey); inspectionOwner.current = inspectionKey;
  const native = typeof window !== "undefined" && "__TAURI_INTERNALS__" in window;
  const controller = useMemo(() => createAppManagement(() => context.current, setView, {
    getItem: key => localStorage.getItem(key), setItem: (key, value) => localStorage.setItem(key, value),
  }), []);
  useEffect(() => { if (!devices.some(device => device.deviceId === deviceId)) setDeviceId(devices[0]?.deviceId ?? ""); }, [devices, deviceId]);
  useEffect(() => { setAppId(""); setConfirm(undefined); setRelease(undefined); setFormError(""); controller.select(); return controller.invalidate; }, [controller, deviceId, online]);
  useEffect(() => {
    clearInspection();
    return () => { inspectionRevision.current++; };
  }, [deviceId, online, selected?.platform, selected?.platformIdentityRef, selected?.epoch, selected?.connectionGeneration]);
  const owns = view.deviceId === deviceId;
  const blocked = !online || !selected || !owns || view.busy || picking || view.storageUnconfirmed || !!view.locator && !terminalLocator(view.locator, view.operation);
  const currentInspection = inspection?.owner === inspectionKey && inspection.revision === inspectionRevision.current ? inspection : undefined;
  const launchTarget = target === "" ? undefined : currentInspection?.value?.launchTargets?.[Number(target)];
  const effectBlocked = blocked || !!currentInspection?.busy;
  function clearInspection() {
    inspectionRevision.current++; setInspection(undefined); setTarget("");
  }
  function selectApp(value: string) {
    clearInspection(); setAppId(value); setFormError("");
  }
  async function inspectApp() {
    if (blocked || currentInspection?.busy || selected?.platform !== "harmony" || !text(appId)) return;
    const owner = inspectionKey, revision = ++inspectionRevision.current;
    const current = () => revision === inspectionRevision.current && inspectionOwner.current === owner && context.current.online;
    setInspection({ owner, revision, busy: true }); setTarget(""); setFormError("");
    try {
      const value = await call("device.app.inspect", "", { deviceId, appId });
      if (!current()) return;
      if (!value || value.deviceId !== deviceId || value.platform !== "harmony" || value.app?.appId !== appId ||
          value.app.name !== undefined && typeof value.app.name !== "string" || value.app.version !== undefined && typeof value.app.version !== "string" ||
          !text(value.source) || !text(value.observedAt) || value.launchTargets !== undefined &&
          (!Array.isArray(value.launchTargets) || value.launchTargets.some(entry => !entry || !text(entry.ability) || !text(entry.module))))
        throw new Error("App 入口响应的设备、App 或组件信息无效；没有选择或启动任何入口。");
      setInspection({ owner, revision, busy: false, value });
    } catch (error) {
      if (current()) { setInspection(undefined); setFormError(error instanceof Error ? error.message : "读取 App 入口失败；没有启动任何入口。"); }
    }
  }
  async function perform(action: () => Promise<unknown>) {
    setFormError(""); try { await action(); } catch (error) { setFormError(message(error)); }
  }
  async function pick() {
    const owner = deviceId; setPicking(true); setFormError("");
    try {
      const { invoke } = await import("@tauri-apps/api/core");
      const paths = await invoke<string[] | null>("studio_pick", { request: { mode: "package" } });
      if (owner !== context.current.deviceId || !context.current.online || paths === null) return;
      if (paths.length !== 1 || !text(paths[0]) || !paths[0].startsWith("/") || !/\.(apk|ipa|hap)$/i.test(paths[0])) throw new Error("所选安装包无效。");
      setFile(paths[0]);
    } catch (error) { if (owner === context.current.deviceId) setFormError(message(error)); }
    finally { setPicking(false); }
  }
  const labels: Record<AppOperation["state"], string> = { preparing: "准备中", dispatching: "已派发", settled_ok: "已完成", settled_error: "已结束，操作失败", rejected_before_effect: "未派发", unknown: "结果未知" };
  const resolvedLabel = view.operation?.state === "unknown" && terminal(view.operation)
    ? resolvedOperationLabels[view.operation.resolution ?? ""] : undefined;
  return <section className="panel" aria-label="App 管理">
    <h2>App 管理</h2><p>可独立查看、安装和管理 App，无需创建测试工作区或接入界面执行器。</p>
    <label>设备<select value={deviceId} disabled={!online || view.busy || picking} onChange={event => { clearInspection(); setDeviceId(event.target.value); }}>
      {!devices.length && <option value="">尚无设备</option>}
      {devices.map(device => <option key={device.deviceId} value={device.deviceId}>{device.alias || device.model || device.deviceId} · {device.platform}</option>)}
    </select></label>
    <button disabled={!online || !selected || view.busy} onClick={() => void controller.list()}>读取已安装 App</button>
    {owns && view.inventory && <details open><summary>已安装 {view.inventory.apps.length} 个 · {view.inventory.complete ? "完整清单" : "平台可见范围"} · {view.inventory.scope}</summary>
      <select aria-label="选择已安装 App" value={appId} onChange={event => selectApp(event.target.value)} disabled={blocked}>
        <option value="">选择 App</option>{view.inventory.apps.map(app => <option value={app.appId} key={app.appId}>{app.name || app.appId}{app.version ? " · " + app.version : ""}</option>)}
      </select><p className="muted">{view.inventory.source} · {view.inventory.observedAt}</p>
    </details>}
    <form onSubmit={event => { event.preventDefault(); void perform(() => controller.execute("install", { file })); }}>
      <label>安装包本地绝对路径<input aria-label="安装包本地绝对路径" value={file} disabled={effectBlocked} onChange={event => setFile(event.target.value)} placeholder="/Users/…/app.apk / app.ipa / app.hap" /></label>
      {native ? <button type="button" disabled={effectBlocked} onClick={() => void pick()}>{picking ? "正在选择…" : "选择安装包"}</button>
        : <p className="muted">填写 Vilox Engine 所在 Mac 的文件路径；网页不会上传浏览器文件或使用 fakepath。</p>}
      <button type="submit" disabled={effectBlocked || !file}>安装 App</button>
    </form>
    <label>App ID<input value={appId} disabled={blocked} onChange={event => selectApp(event.target.value)} placeholder="dev.example.app" /></label>
    {selected?.platform === "harmony" && <div>
      <button disabled={blocked || currentInspection?.busy || !appId} onClick={() => void inspectApp()}>{currentInspection?.busy ? "正在读取 App 入口…" : "读取 App 入口"}</button>
      {currentInspection?.value && <>
        <p>{currentInspection.value.app.name || currentInspection.value.app.appId}{currentInspection.value.app.version ? " · " + currentInspection.value.app.version : ""}</p>
        {currentInspection.value.launchTargets?.length ? <label>启动入口<select aria-label="选择 App 启动入口" value={target} disabled={blocked} onChange={event => setTarget(event.target.value)}>
          <option value="">选择已声明的入口</option>
          {currentInspection.value.launchTargets.map((entry, index) => <option key={index} value={String(index)}>{entry.module} / {entry.ability}</option>)}
        </select></label> : <p role="status">系统未声明可直接选择的主界面入口；无法从这里启动。</p>}
        <p className="muted">{currentInspection.value.source} · {currentInspection.value.observedAt}</p>
      </>}
      {!currentInspection?.value && !currentInspection?.busy && <p className="muted">读取系统为所选 App 声明的主界面入口，再选择 Module / Ability。</p>}
    </div>}
    <div className="actions">
      <button disabled={effectBlocked || !appId || selected?.platform === "harmony" && !launchTarget} onClick={() => void perform(() => controller.execute("launch", { appId, ...(selected?.platform === "harmony" ? launchTarget : {}) }))}>启动 App</button>
      <button disabled={effectBlocked || !appId} onClick={() => void perform(() => controller.execute("terminate", { appId }))}>关闭 App</button>
      <button disabled={effectBlocked || !appId} onClick={() => setConfirm({ deviceId, appId })}>卸载 App…</button>
    </div>
    {owns && view.locator && <div role="status"><p>{view.locator.admissionRejected ? "未派发" : view.operation ? resolvedLabel ?? labels[view.operation.state] : "响应未确认"} · {view.locator.action} · {view.locator.operationId || view.locator.request.requestId}</p>
      {view.locator.admissionRejected && <p>{view.locator.errorCode}</p>}
      {view.operation?.errorCode && <p>{resolvedLabel ? "原操作记录：" : ""}{view.operation.errorCode === "HARMONY_INSTALL_INSUFFICIENT_DISK_SPACE" ? "鸿蒙设备存储空间不足。请释放设备空间后重新安装。" : view.operation.errorCode}</p>}
      <button disabled={!online || view.busy} onClick={() => void controller.readOriginal()}>查询原操作</button>
      {view.operation?.state === "unknown" && view.operation.resolution === "unresolved" && <button disabled={!online || view.busy}
        onClick={() => setRelease({ deviceId, operationId: view.operation!.operationId })}>人工释放占用…</button>}
      {!terminalLocator(view.locator, view.operation) && <p>只读取这次操作的状态，不会重复安装或重新执行。</p>}
    </div>}
    {(view.error || formError) && <p role="alert">{formError || view.error}</p>}
    {view.storageUnconfirmed && <p role="alert">原 App 操作的本机定位符尚未核查，新的 App 操作已暂停。</p>}
    {release && <Modal title="人工释放未知操作的占用" close={() => setRelease(undefined)}>
      <p>原操作 {release.operationId} 的结果仍未知。引擎会核实本地执行源和子进程已经关闭，再记录人工决定并释放设备占用。</p>
      <p>这不会证明手机上的操作已完成或停止，也不会重放原操作。若平台记录了独立安装事务，须先按该事务的正式恢复流程处理。</p>
      <button disabled={!online || view.busy || release.deviceId !== deviceId} onClick={() => {
        const confirmed = release; setRelease(undefined);
        if (context.current.deviceId !== confirmed.deviceId) { setFormError("所选设备已变化，没有释放占用。"); return; }
        void perform(() => controller.releaseUnknown(confirmed.operationId));
      }}>保留未知结果并释放占用</button>
    </Modal>}
    {confirm && <Modal title="确认卸载 App" close={() => setConfirm(undefined)}><p>将从 {devices.find(device => device.deviceId === confirm.deviceId)?.model || confirm.deviceId} 卸载 <strong>{confirm.appId}</strong> 并删除这个 App 的本地数据。</p>
      <button disabled={effectBlocked || confirm.deviceId !== deviceId} onClick={() => {
        const confirmed = confirm; setConfirm(undefined);
        if (context.current.deviceId !== confirmed.deviceId) { setFormError("所选设备已变化，没有卸载 App。"); return; }
        void perform(() => controller.execute("uninstall", { appId: confirmed.appId }, true));
      }}>确认卸载并删除其本地数据</button>
    </Modal>}
  </section>;
}
