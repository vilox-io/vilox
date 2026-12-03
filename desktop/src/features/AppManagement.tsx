import { useEffect, useMemo, useRef, useState } from "react";
import { call, StudioError } from "../bridge";
import type { AppInspection, AppInventory, AppOperation, Device, MethodParams } from "../generated/protocol";
import { Badge, Banner, Button, Dialog, Field } from "../ui";

type Action = AppOperation["action"];
type Invoke = typeof call;
type ActionArgs = { [A in Action]: [action: A, params: Omit<MethodParams<`device.app.${A}`>, "deviceId">, confirmedUninstall?: boolean] }[Action];
type Context = { deviceId: string; online: boolean };
export interface AppManagementView {
  deviceId: string; busy: boolean; inventory?: AppInventory;
  operation?: AppOperation; error: string;
}
const actions: Action[] = ["install", "launch", "terminate", "uninstall", "open-url"];
const text = (value: unknown): value is string => typeof value === "string" && !!value && value.length <= 4096 && !/[\x00-\x1f\x7f]/.test(value);
function operation(value: AppOperation, deviceId: string, action: Action) {
  if (!value || value.deviceId !== deviceId || value.workspaceId !== "" || value.action !== action ||
      !text(value.operationId) ||
      !["preparing", "dispatching", "settled_ok", "settled_error", "rejected_before_effect", "failed"].includes(value.state))
    throw new Error("App 操作结果与所选设备或原请求不一致。");
  return value;
}
const message = (error: unknown) => error instanceof StudioError ? `${error.code}: ${error.message}`
  : error instanceof Error ? error.message : "App 管理请求失败。";

export function createAppManagement(context: () => Context, notify: (view: AppManagementView) => void,
  invoke: Invoke = call) {
  let revision = 0;
  let view: AppManagementView = { deviceId: "", busy: false, error: "" };
  const update = (patch: Partial<AppManagementView>) => { view = { ...view, ...patch }; notify(view); };
  function select() {
    revision++;
    const deviceId = context().deviceId;
    view = { deviceId, busy: false, error: "" };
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
  function adopt(value: AppOperation, deviceId: string, action: Action) {
    const result = operation(value, deviceId, action);
    update({ operation: result, error: "" });
    return result;
  }
  async function execute(...[action, params, confirmedUninstall = false]: ActionArgs) {
    if (!context().online || !context().deviceId || view.busy) return;
    if (!actions.includes(action) || action === "uninstall" && !confirmedUninstall) throw new Error("卸载须先明确确认所选 App 及本地数据删除。");
    if (action === "install" ? !text(params.file) || !params.file.startsWith("/") || !/\.(apk|ipa|hap)$/i.test(params.file)
        : !text(params.appId)) throw new Error(action === "install" ? "请输入这台 Mac 上 APK、IPA 或 HAP 的绝对路径。" : "请输入准确的 App ID。");
    const { selected, current } = owner();
    update({ busy: true, operation: undefined, error: "" });
    try {
      const deviceId = selected.deviceId;
      const value = action === "install" ? await invoke("device.app.install", "", { ...params, deviceId })
        : action === "launch" ? await invoke("device.app.launch", "", { ...params, deviceId })
        : action === "terminate" ? await invoke("device.app.terminate", "", { ...params, deviceId })
        : action === "uninstall" ? await invoke("device.app.uninstall", "", { ...params, deviceId })
        : await invoke("device.app.open-url", "", { ...params, deviceId });
      if (current()) adopt(value, deviceId, action);
    } catch (error) {
      if (!current()) return;
      const rejected = error instanceof StudioError && (error.data as { appAdmission?: unknown } | undefined)?.appAdmission === "rejected_before_effect";
      update({ error: message(error) + (rejected ? " 本次未派发，可调整后重新操作。" : "") });
    } finally { if (current()) update({ busy: false }); }
  }
  return { select, list, execute, invalidate: () => { revision++; } };
}

export function AppManagement({ device: selected, online }: { device: Device; online: boolean }) {
  const deviceId = selected.deviceId;
  const [view, setView] = useState<AppManagementView>({ deviceId: "", busy: false, error: "" });
  const [appId, setAppId] = useState("");
  const [file, setFile] = useState("");
  const [inspection, setInspection] = useState<{ owner: string; revision: number; busy: boolean; value?: AppInspection }>();
  const [target, setTarget] = useState("");
  const inspectionRevision = useRef(0);
  const [confirm, setConfirm] = useState<{ deviceId: string; appId: string }>();
  const [formError, setFormError] = useState("");
  const [picking, setPicking] = useState(false);
  const context = useRef({ deviceId, online }); context.current = { deviceId, online };
  const inspectionKey = JSON.stringify([deviceId, appId, online, selected?.platform, selected?.platformIdentityRef,
    selected?.epoch]);
  const inspectionOwner = useRef(inspectionKey); inspectionOwner.current = inspectionKey;
  const native = typeof window !== "undefined" && "__TAURI_INTERNALS__" in window;
  const controller = useMemo(() => createAppManagement(() => context.current, setView), []);
  useEffect(() => { setAppId(""); setConfirm(undefined); setFormError(""); controller.select(); return controller.invalidate; }, [controller, deviceId, online]);
  useEffect(() => {
    clearInspection();
    return () => { inspectionRevision.current++; };
  }, [deviceId, online, selected?.platform, selected?.platformIdentityRef, selected?.epoch]);
  const owns = view.deviceId === deviceId;
  const blocked = !online || !owns || view.busy || picking;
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
  const labels: Partial<Record<AppOperation["state"], string>> = { preparing: "准备中", dispatching: "已派发", settled_ok: "已完成", settled_error: "已结束，操作失败", rejected_before_effect: "未派发", failed: "操作失败" };
  const inventory = owns ? view.inventory : undefined;
  return <section className="devices-app-panel" aria-label="App 管理">
    <div className="devices-section-head">
      <div>
        <h3>已安装 App</h3>
        <p>{inventory
          ? `${inventory.apps.length} 个 · ${inventory.complete ? "完整清单" : "平台可见范围"}`
          : "从设备读取已安装的 App。"}</p>
      </div>
      <Button size="sm" disabled={!online || view.busy} onClick={() => void controller.list()}>
        {view.busy ? "正在读取" : "刷新"}
      </Button>
    </div>
    {inventory && <div className="devices-app-list-wrap">
      {inventory.apps.length
        ? <ul className="devices-app-list">
            {inventory.apps.map(app => <li key={app.appId}>
              <button type="button" className={"devices-app-row" + (appId === app.appId ? " is-selected" : "")}
                disabled={blocked} onClick={() => selectApp(app.appId)}>
                <span>{app.name || app.appId}</span>
                <small>{app.version || app.appId}</small>
              </button>
            </li>)}
          </ul>
        : <p className="devices-note">设备上没有可列出的 App。</p>}
    </div>}
    {inventory && <p className="devices-note">{inventory.source} · {inventory.observedAt} · {inventory.scope}</p>}

    <div className="devices-app-section">
      <div className="devices-app-section-head">
        <h4>安装 App</h4>
        {native && <Button size="sm" disabled={effectBlocked} onClick={() => void pick()}>{picking ? "正在选择…" : "选择安装包"}</Button>}
      </div>
      <div className="devices-install-row">
        <input className="devices-control" aria-label="安装包本地绝对路径" value={file} disabled={effectBlocked}
          onChange={event => setFile(event.target.value)} placeholder="/Users/me/app.apk、app.ipa 或 app.hap" />
        <Button size="sm" variant="secondary" disabled={effectBlocked || !file}
          onClick={() => void perform(() => controller.execute("install", { file }))}>安装</Button>
      </div>
      {!native && <p className="devices-note">填写 Vilox Engine 所在 Mac 的文件路径；网页不会上传浏览器文件。</p>}
    </div>

    <div className="devices-app-section">
      <Field label="App ID">
        <input className="devices-control" value={appId} disabled={blocked}
          onChange={event => selectApp(event.target.value)} placeholder="dev.example.app" />
      </Field>
      <div className="devices-app-actions">
        <Button size="sm" disabled={effectBlocked || !appId || selected?.platform === "harmony" && !launchTarget}
          onClick={() => void perform(() => controller.execute("launch", { appId, ...(selected?.platform === "harmony" ? launchTarget : {}) }))}>启动</Button>
        <Button size="sm" disabled={effectBlocked || !appId}
          onClick={() => void perform(() => controller.execute("terminate", { appId }))}>关闭</Button>
        <Button size="sm" variant="danger" disabled={effectBlocked || !appId}
          onClick={() => setConfirm({ deviceId, appId })}>卸载…</Button>
        {selected?.platform === "harmony" && <Button size="sm" disabled={blocked || currentInspection?.busy || !appId}
          onClick={() => void inspectApp()}>{currentInspection?.busy ? "正在读取" : "读取启动入口"}</Button>}
      </div>
      {selected?.platform === "harmony" && currentInspection?.value && <>
        {currentInspection.value.launchTargets?.length ? <Field label="启动入口">
          <select className="devices-control" value={target} disabled={blocked} onChange={event => setTarget(event.target.value)}>
            <option value="">选择已声明的入口</option>
            {currentInspection.value.launchTargets.map((entry, index) =>
              <option key={index} value={String(index)}>{entry.module} / {entry.ability}</option>)}
          </select>
        </Field> : <p className="devices-note">系统未声明可直接选择的主界面入口，无法从这里启动。</p>}
      </>}
    </div>

    {owns && view.operation && <div className="devices-app-operation" role="status">
      <Badge tone={view.operation.state === "settled_ok" ? "ok" : view.operation.state === "failed" || view.operation.state === "settled_error" ? "err" : "info"}>
        {labels[view.operation.state] ?? view.operation.state}
      </Badge>
      <code>{view.operation.operationId}</code>
      {view.operation.errorCode && <span>{view.operation.errorCode === "HARMONY_INSTALL_INSUFFICIENT_DISK_SPACE"
        ? "鸿蒙设备存储空间不足。" : view.operation.errorCode}</span>}
    </div>}
    {(view.error || formError) && <Banner tone="err">{formError || view.error}</Banner>}
    <Dialog open={!!confirm} onClose={() => setConfirm(undefined)} title="卸载 App"
      footer={<>
        <Button size="sm" onClick={() => setConfirm(undefined)}>取消</Button>
        <Button size="sm" variant="danger" disabled={effectBlocked || !confirm || confirm.deviceId !== deviceId}
          onClick={() => {
            const confirmed = confirm; setConfirm(undefined);
            if (!confirmed || context.current.deviceId !== confirmed.deviceId) { setFormError("所选设备已变化，没有卸载 App。"); return; }
            void perform(() => controller.execute("uninstall", { appId: confirmed.appId }, true));
          }}>卸载并删除数据</Button>
      </>}>
      <p>将从 {selected.model || deviceId} 卸载 <strong>{confirm?.appId}</strong>，并删除这个 App 的本地数据。</p>
    </Dialog>
  </section>;
}
