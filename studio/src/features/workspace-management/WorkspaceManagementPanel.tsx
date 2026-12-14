import { useEffect, useRef, useState } from "react";
import {
  ArrowRight,
  Check,
  Copy,
  HardDrive,
  Download,
  FolderOpen,
  RefreshCw,
  Trash2,
  Upload,
} from "lucide-react";
import { call } from "../../bridge";
import { deviceKindLabel, deviceName, deviceStatus, deviceSummaryLine } from "../../device-display";
import { useStudio } from "../../StudioContext";
import type { MethodResultByName } from "../../generated/protocol";
import type { WorkspaceView } from "../../studio-state";
import { Badge, Button, Dialog, Field, Input, Select, toast } from "../../ui";
import { RunManagement } from "../RunManagement";
import { CaptureHosts } from "../settings/CaptureHosts";
import "./WorkspaceManagementPanel.css";

const PLATFORMS = [
  { id: "android", label: "Android 包名" },
  { id: "ios", label: "iOS Bundle ID" },
  { id: "harmony", label: "HarmonyOS 包名" },
] as const;

type RemoveMode = "detach" | "delete";
type WorkspacePreview = MethodResultByName["workspace.preview"];

function messageOf(reason: unknown) {
  return reason instanceof Error ? reason.message : String(reason);
}

function integer(value: number | undefined) {
  if (value === undefined || !Number.isFinite(value)) return undefined;
  return Math.max(0, Math.trunc(value));
}

function countText(value: number | undefined) {
  return integer(value)?.toLocaleString("en-US") ?? "—";
}

function byteText(value: number | undefined) {
  return integer(value)?.toLocaleString("en-US") ?? "—";
}

function readableBytes(value: number | undefined) {
  const bytes = integer(value);
  if (bytes === undefined) return "—";
  if (bytes >= 1024 ** 3) return `${(bytes / 1024 ** 3).toFixed(bytes >= 10 * 1024 ** 3 ? 1 : 2)} GB`;
  if (bytes >= 1024 ** 2) return `${(bytes / 1024 ** 2).toFixed(1)} MB`;
  if (bytes >= 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${bytes} B`;
}

async function readPreview(workspaceId: string) {
  return await call("workspace.preview", "", { workspaceId }) as WorkspacePreview;
}

async function readPreviews(workspaceIds: string[]) {
  return await Promise.all(workspaceIds.map(async workspaceId => {
    try {
      return { workspaceId, preview: await readPreview(workspaceId), error: "" };
    } catch (reason) {
      return { workspaceId, preview: undefined, error: messageOf(reason) };
    }
  }));
}

function WorkspaceTargets({ apps }: { apps: WorkspaceView["apps"] }) {
  const { devices, navigate } = useStudio();
  const [choice, setChoice] = useState("");
  const targets = devices.filter(device =>
    device.connection !== "offline" && (apps[`${device.platform}:${device.kind}`] || apps[device.platform]),
  );
  const selected = choice ? targets.find(device => device.deviceId === choice) : targets[0];
  const ready = selected?.state === "idle" && selected.ready && deviceStatus(selected).selectable;
  const prepare = selected?.state === "needsPrepare" || (selected?.state === "idle" && !selected.ready);

  return (
    <div className="settings-form wm-targets">
      {targets.length > 0 ? (
        <Field label="测试设备">
          <Select value={selected?.deviceId ?? ""} onChange={event => setChoice(event.target.value)}>
            {!selected && <option value="" disabled>所选设备已断开，请重新选择</option>}
            {targets.map(device => (
              <option key={device.deviceId} value={device.deviceId}>
                {deviceSummaryLine(device)} · {deviceName(device)} · {deviceStatus(device).label}
              </option>
            ))}
          </Select>
        </Field>
      ) : (
        <p className="settings-note">未发现匹配的设备。请连接真机或启动对应平台的模拟器。</p>
      )}
      {targets.length > 0 && (
        <>
          <p className="settings-note">
            {prepare
              ? "先在设备页完成准备，再从 App 面板按需安装应用。"
              : "可查看设备状态、安装应用，或前往我的用例开始运行。"}
          </p>
          <div className="settings-actions">
            <Button
              variant={ready ? "secondary" : "primary"}
              disabledReason={!selected && targets.length ? "请重新选择设备" : undefined}
              onClick={() => navigate("devices", { deviceId: selected?.deviceId })}
            >
              {prepare ? "前往准备设备" : "查看设备"}
            </Button>
            <Button variant={ready ? "primary" : "secondary"} onClick={() => navigate("cases", { casesTab: "mine" })}>
              我的用例
            </Button>
          </div>
        </>
      )}
    </div>
  );
}

function WorkspaceForm({
  info,
  preview,
  removeReason,
  onRequestRemove,
}: {
  info: WorkspaceView;
  preview?: WorkspacePreview;
  removeReason?: string;
  onRequestRemove: () => void;
}) {
  const { online, busy, navigate, refreshWorkspaces } = useStudio();
  const [draftName, setDraftName] = useState<string>();
  const [edits, setEdits] = useState<Record<string, string>>({});
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const name = draftName ?? info.name;
  const apps = { ...info.apps };
  let appsChanged = false;
  for (const [key, input] of Object.entries(edits)) {
    const value = input.trim();
    if (value === (apps[key] ?? "")) continue;
    if (value) apps[key] = value;
    else delete apps[key];
    appsChanged = true;
  }
  const nameChanged = name.trim() !== info.name;
  const dirty = appsChanged || nameChanged;
  const canSave = online && !saving && !busy && dirty && Boolean(name.trim());

  async function save() {
    if (!canSave) return;
    setSaving(true);
    setError("");
    let saved = false;
    try {
      await call("workspace.update", "", {
        workspaceId: info.workspaceId,
        ...(nameChanged && { name: name.trim() }),
        ...(appsChanged && { apps }),
      });
      saved = true;
      await refreshWorkspaces();
      setDraftName(undefined);
      setEdits({});
      toast(`已保存工作区「${name.trim()}」`, "ok");
    } catch (reason) {
      const message = messageOf(reason);
      setError(`${saved ? "工作区已保存，刷新失败" : "保存工作区失败"} · ${message}`);
    } finally {
      setSaving(false);
    }
  }

  function appField(key: string, label: string) {
    return (
      <Field label={label} key={key}>
        <Input
          value={edits[key] ?? apps[key] ?? ""}
          placeholder="com.example.app"
          spellCheck={false}
          autoCapitalize="none"
          disabled={!online || saving}
          onChange={event => {
            const value = event.target.value;
            setEdits(current => ({ ...current, [key]: value }));
          }}
        />
      </Field>
    );
  }

  const overrides = PLATFORMS.flatMap(platform =>
    ["physical", "simulator"].flatMap(kind => {
      const key = `${platform.id}:${kind}`;
      return info.apps?.[key] ? [appField(key, `${platform.label}（${deviceKindLabel(kind)}）`)] : [];
    }),
  );
  const configured = overrides.length > 0 || PLATFORMS.some(platform => apps[platform.id]);

  return (
    <section className="settings-section wm-detail" aria-labelledby="wm-current-title">
      <div className="settings-section-head wm-section-head">
        <div>
          <div className="wm-heading-line">
            <h3 id="wm-current-title">当前工作区</h3>
            {preview?.managed && <Badge tone="info">托管</Badge>}
            {preview?.busy && <Badge tone="warn">使用中</Badge>}
          </div>
          <p className="settings-note">重命名只修改 Vilox 中的显示名称，不会移动项目目录。</p>
        </div>
      </div>
      {info.exampleCase && (
        <p className="wm-callout">这是示例工作区。测试自己的 App 时，请切换到已有工作区或导入新的工作区配置。</p>
      )}
      <form
        className="settings-form"
        onChange={() => setError("")}
        onSubmit={event => {
          event.preventDefault();
          void save();
        }}
      >
        <Field label="工作区名称">
          <Input value={name} onChange={event => setDraftName(event.target.value)} disabled={!online || saving} required />
        </Field>
        <Field label="项目目录" hint="工作区注册指向这个目录。重命名不会修改路径。">
          <Input value={info.root} readOnly title={info.root} />
        </Field>
        <div className="wm-subsection-head">
          <div>
            <h4>被测 App</h4>
            <p className="settings-note">已安装应用的 ID 可在设备页的 App 面板查看。</p>
          </div>
        </div>
        {PLATFORMS.map(platform => appField(platform.id, platform.label))}
        {overrides.length > 0 && (
          <>
            <p className="settings-note">设备类型单独设置优先于平台默认值，留空后回退到平台默认值。</p>
            {overrides}
          </>
        )}
        {error && <span className="ui-field-error" role="alert">{error}</span>}
        <div className="settings-actions wm-detail-actions">
          <Button type="submit" variant={dirty ? "primary" : "secondary"} disabled={!canSave}>
            {saving ? "保存中…" : "保存更改"}
          </Button>
          <Button
            type="button"
            variant="danger"
            disabled={Boolean(removeReason)}
            disabledReason={removeReason}
            onClick={onRequestRemove}
          >
            移除工作区
          </Button>
          {dirty && !name.trim() && <p className="settings-note">请填写工作区名称。</p>}
          {appsChanged && configured && name.trim() && <p className="settings-note">保存后按平台匹配设备。</p>}
          {online && !dirty && !configured && (
            <Button type="button" onClick={() => navigate("devices")}>查看设备</Button>
          )}
        </div>
      </form>
      {online && !dirty && configured && <WorkspaceTargets apps={apps} />}
    </section>
  );
}

export function WorkspaceManagementPanel() {
  const {
    online,
    workspace,
    workspaceInfo,
    workspaces,
    chooseWorkspace,
    refreshWorkspaces,
  } = useStudio();
  const [storage, setStorage] = useState<WorkspaceView>();
  const [previews, setPreviews] = useState<Record<string, WorkspacePreview>>({});
  const [previewErrors, setPreviewErrors] = useState<Record<string, string>>({});
  const [previewsLoading, setPreviewsLoading] = useState(false);
  const [exporting, setExporting] = useState(false);
  const [exportedPath, setExportedPath] = useState("");
  const [importPath, setImportPath] = useState("");
  const [importName, setImportName] = useState("");
  const [importing, setImporting] = useState(false);
  const [transferError, setTransferError] = useState("");
  const [removing, setRemoving] = useState(false);
  const [removeTarget, setRemoveTarget] = useState<WorkspaceView>();
  const [removePreview, setRemovePreview] = useState<WorkspacePreview>();
  const [removePreviewFresh, setRemovePreviewFresh] = useState(false);
  const [removePreviewLoading, setRemovePreviewLoading] = useState(false);
  const [removeMode, setRemoveMode] = useState<RemoveMode>("detach");
  const [removeError, setRemoveError] = useState("");
  const [deleting, setDeleting] = useState(false);
  // The remove dialog is a session scoped to one target captured at open
  // time. Both the asynchronous preview load and the confirm action must
  // prove they still belong to that session: a slow preview may land after
  // the dialog closed or reopened for another workspace, and the current
  // workspace may change while the dialog is open. The ref mirrors the live
  // current-workspace id so the post-delete fallback never reads a stale
  // render closure.
  const removeSession = useRef(0);
  const currentWorkspace = useRef(workspace);
  currentWorkspace.current = workspace;
  // Snapshot of the current workspace captured when the remove dialog
  // opens; any later switch invalidates the dialog's context.
  const openedWorkspace = useRef(workspace);
  const workspaceKey = workspaces.map(item => item.workspaceId).join("\n");
  const removable = workspaces.length > 1;
  const activePreview = previews[workspace];
  const activeRemoveReason = !removable
    ? "至少保留一个工作区"
    : activePreview?.busy
      ? "当前工作区正在运行、抓包、录制或任务中"
      : undefined;

  function applyPreviewResults(results: Awaited<ReturnType<typeof readPreviews>>) {
    const nextPreviews: Record<string, WorkspacePreview> = {};
    const nextErrors: Record<string, string> = {};
    for (const result of results) {
      if (result.preview) nextPreviews[result.workspaceId] = result.preview;
      else nextErrors[result.workspaceId] = result.error;
    }
    setPreviews(nextPreviews);
    setPreviewErrors(nextErrors);
  }

  async function refreshPreviewList() {
    if (!online) return;
    const ids = workspaceKey ? workspaceKey.split("\n") : [];
    if (ids.length === 0) {
      setPreviews({});
      setPreviewErrors({});
      return;
    }
    setPreviewsLoading(true);
    try {
      applyPreviewResults(await readPreviews(ids));
    } finally {
      setPreviewsLoading(false);
    }
  }

  useEffect(() => {
    if (!online || !workspaceKey) {
      setPreviews({});
      setPreviewErrors({});
      return;
    }
    let active = true;
    setPreviewsLoading(true);
    void readPreviews(workspaceKey.split("\n")).then(results => {
      if (!active) return;
      applyPreviewResults(results);
    }).finally(() => {
      if (active) setPreviewsLoading(false);
    });
    return () => { active = false; };
  }, [online, workspaceKey]);

  // The dialog's inventory, busy state and post-delete fallback are all
  // scoped to the context captured when it opened. Switching the current
  // workspace underneath it invalidates that context, so the dialog closes
  // rather than confirming against a workspace the user is no longer
  // looking at. The switch performed after a successful removal cannot
  // retrigger this: by then the dialog has already closed.
  useEffect(() => {
    if (!removing || deleting) return;
    if (workspace !== openedWorkspace.current) {
      closeRemove();
    }
  }, [workspace, removing, deleting]);

  function switchWorkspace(target: WorkspaceView) {
    if (target.workspaceId === workspace) return;
    chooseWorkspace(target.workspaceId);
    setExportedPath("");
    setTransferError("");
    toast(`已切换到工作区「${target.name}」`, "ok");
  }

  async function exportCurrent() {
    if (!workspaceInfo || exporting) return;
    setExporting(true);
    setTransferError("");
    setExportedPath("");
    try {
      const result = await call("workspace.export", "", { workspaceId: workspaceInfo.workspaceId });
      setExportedPath(result.path);
      toast("工作区配置和用例已导出", "ok");
    } catch (reason) {
      setTransferError(`导出失败 · ${messageOf(reason)}`);
    } finally {
      setExporting(false);
    }
  }

  async function importWorkspace() {
    const path = importPath.trim();
    if (!path || importing) return;
    setImporting(true);
    setTransferError("");
    try {
      const imported = await call("workspace.import", "", {
        path,
        ...(importName.trim() && { name: importName.trim() }),
      });
      await refreshWorkspaces();
      chooseWorkspace(imported.workspaceId);
      setImportPath("");
      setImportName("");
      setExportedPath("");
      toast(`已导入工作区「${imported.name}」`, "ok");
    } catch (reason) {
      setTransferError(`导入失败 · ${messageOf(reason)}`);
    } finally {
      setImporting(false);
    }
  }

  async function openRemove(target: WorkspaceView) {
    if (!removable || removing || previews[target.workspaceId]?.busy) return;
    const session = ++removeSession.current;
    openedWorkspace.current = workspace;
    setRemoveTarget(target);
    setRemovePreview(previews[target.workspaceId]);
    setRemovePreviewFresh(false);
    setRemoveMode("detach");
    setRemoveError("");
    setRemoving(true);
    setRemovePreviewLoading(true);
    try {
      const fresh = await readPreview(target.workspaceId);
      // A slow read may resolve after the dialog was cancelled or reopened
      // for another workspace. Only the session that requested it may apply
      // the result, and only while it still targets the same workspace.
      if (removeSession.current !== session) return;
      setRemovePreview(fresh);
      setRemovePreviewFresh(true);
      setPreviews(current => ({ ...current, [target.workspaceId]: fresh }));
      setPreviewErrors(current => {
        const next = { ...current };
        delete next[target.workspaceId];
        return next;
      });
    } catch (reason) {
      if (removeSession.current !== session) return;
      setRemoveError(`无法读取工作区占用和删除清单 · ${messageOf(reason)}`);
    } finally {
      if (removeSession.current === session) setRemovePreviewLoading(false);
    }
  }

  function closeRemove() {
    if (deleting) return;
    removeSession.current++;
    setRemoving(false);
    setRemoveTarget(undefined);
    setRemovePreview(undefined);
    setRemovePreviewFresh(false);
    setRemovePreviewLoading(false);
    setRemoveError("");
    setRemoveMode("detach");
  }

  async function removeWorkspace() {
    if (!removeTarget || !removePreview || !removePreviewFresh || removePreview.busy || workspaces.length <= 1 || deleting) return;
    if (removeMode === "delete" && !removePreview.managed) return;
    // The confirm button must act on exactly the workspace whose inventory
    // is on screen. A session mix-up or a stale preview can otherwise delete
    // a different workspace than the one the user reviewed.
    if (removePreview.workspaceId !== removeTarget.workspaceId) {
      setRemoveError("删除清单与目标工作区不一致，请关闭后重新打开。");
      return;
    }
    setDeleting(true);
    setRemoveError("");
    try {
      await call("workspace.remove", "", {
        workspaceId: removeTarget.workspaceId,
        deleteFiles: removeMode === "delete",
      });
      const remaining = workspaces.filter(item => item.workspaceId !== removeTarget.workspaceId);
      // The current-workspace comparison uses the live id rather than the
      // render closure: the user may have switched workspaces while this
      // dialog was open, and that later choice must not be overridden.
      if (currentWorkspace.current === removeTarget.workspaceId && remaining[0]) {
        chooseWorkspace(remaining[0].workspaceId);
      }
      await refreshWorkspaces();
      toast(
        removeMode === "delete"
          ? `已彻底删除托管工作区「${removeTarget.name}」`
          : `已移除工作区登记「${removeTarget.name}」，项目文件已保留`,
        "ok",
      );
      setDeleting(false);
      closeRemove();
    } catch (reason) {
      const message = messageOf(reason);
      setRemoveError(
        message.includes("WORKSPACE_BUSY")
          ? "工作区正在运行、抓包、录制或任务中，结束后再移除。"
          : message.includes("WORKSPACE_LAST")
            ? "至少保留一个工作区。"
            : `移除工作区失败 · ${message}`,
      );
      setDeleting(false);
    }
  }

  function copyExportPath() {
    void navigator.clipboard.writeText(exportedPath)
      .then(() => toast("导出路径已复制", "ok"))
      .catch(() => toast("复制失败", "err"));
  }

  const removeBlocked = !removePreview
    || !removePreviewFresh
    || removePreview.busy
    || workspaces.length <= 1
    || removePreviewLoading
    || removePreview?.workspaceId !== removeTarget?.workspaceId;

  return (
    <>
      <section className="settings-section wm-overview" aria-labelledby="wm-overview-title">
        <div className="settings-section-head wm-section-head">
          <div>
            <h3 id="wm-overview-title">工作区</h3>
            <p className="settings-note">选择要管理的项目。托管目录可彻底删除，外部项目可移除登记。</p>
          </div>
          <Button
            variant="ghost"
            size="sm"
            icon={<RefreshCw size={15} strokeWidth={1.8} />}
            disabled={!online || previewsLoading}
            onClick={() => void refreshPreviewList()}
          >
            {previewsLoading ? "读取中…" : "刷新"}
          </Button>
        </div>
        {!online ? (
          <p className="settings-offline-note">连接引擎后可管理工作区。</p>
        ) : workspaces.length === 0 ? (
          <p className="settings-offline-note">暂无工作区。</p>
        ) : (
          <div className="wm-list" role="list" aria-label="全部工作区">
            {workspaces.map(item => {
              const preview = previews[item.workspaceId];
              const previewError = previewErrors[item.workspaceId];
              const current = item.workspaceId === workspace;
              const removeReason = !removable
                ? "至少保留一个工作区"
                : preview?.busy
                  ? "工作区正在运行、抓包、录制或任务中"
                  : undefined;
              return (
                <article
                  className={"wm-card" + (current ? " is-current" : "")}
                  role="listitem"
                  key={item.workspaceId}
                >
                  <div className="wm-card-head">
                    <div className="wm-card-identity">
                      <span className="wm-card-icon" aria-hidden="true">
                        <FolderOpen size={17} strokeWidth={1.7} />
                      </span>
                      <div className="wm-card-title-group">
                        <div className="wm-card-title">
                          <strong>{item.name}</strong>
                          {current && <Badge tone="ok">当前</Badge>}
                          {preview?.managed && <Badge tone="info">托管</Badge>}
                          {preview?.busy && <Badge tone="warn">使用中</Badge>}
                        </div>
                        <code className="wm-card-path" title={preview?.root ?? item.root}>
                          {preview?.root ?? item.root}
                        </code>
                      </div>
                    </div>
                    <div className="wm-card-actions">
                      <Button size="sm" variant="ghost" title="在 Finder 中打开" aria-label={`在 Finder 中打开 ${item.name}`}
                        icon={<FolderOpen size={14} />} onClick={() => void call("workspace.reveal", "", {workspaceId: item.workspaceId})
                          .catch(reason => toast(messageOf(reason), "err"))} />
                      <Button size="sm" variant="ghost" title="管理运行与存储" aria-label={`管理 ${item.name} 的运行记录`}
                        icon={<HardDrive size={14} />} onClick={() => setStorage(item)} />
                      <Button
                        size="sm"
                        variant={current ? "secondary" : "primary"}
                        disabled={current}
                        icon={current ? <Check size={14} strokeWidth={1.9} /> : <ArrowRight size={14} strokeWidth={1.9} />}
                        onClick={() => switchWorkspace(item)}
                      >
                        {current ? "正在使用" : "切换"}
                      </Button>
                      <Button
                        size="sm"
                        variant="ghost"
                        aria-label={`移除工作区 ${item.name}`}
                        title={removeReason ?? `移除工作区 ${item.name}`}
                        disabled={Boolean(removeReason)}
                        disabledReason={removeReason}
                        icon={<Trash2 size={15} strokeWidth={1.8} />}
                        onClick={() => void openRemove(item)}
                      />
                    </div>
                  </div>
                  <dl className="wm-stats" aria-label={`${item.name} 的文件与记录数量`}>
                    <div>
                      <dt>用例文件</dt>
                      <dd>{countText(preview?.cases)}</dd>
                    </div>
                    <div>
                      <dt>Mock</dt>
                      <dd>{countText(preview?.mocks)}</dd>
                    </div>
                    <div>
                      <dt>运行</dt>
                      <dd>{countText(preview?.runs)}</dd>
                    </div>
                    <div>
                      <dt>实时请求</dt>
                      <dd>{countText(preview?.flows)}</dd>
                    </div>
                    <div>
                      <dt>占用</dt>
                      <dd title={preview ? `${byteText(preview.bytes)} B` : undefined}>
                        {readableBytes(preview?.bytes)}
                      </dd>
                    </div>
                  </dl>
                  {previewError && (
                    <p className="wm-card-error" role="status">
                      占用统计读取失败 · {previewError}
                    </p>
                  )}
                </article>
              );
            })}
          </div>
        )}
      </section>

      {workspaceInfo && (
        <WorkspaceForm
          key={workspaceInfo.workspaceId}
          info={workspaceInfo}
          preview={activePreview}
          removeReason={activeRemoveReason}
          onRequestRemove={() => void openRemove(workspaceInfo)}
        />
      )}

      <section className="settings-section wm-transfer" aria-labelledby="wm-transfer-title">
        <div className="settings-section-head wm-section-head">
          <div>
            <h3 id="wm-transfer-title">导入与导出</h3>
            <p className="settings-note">导出当前工作区的配置和用例。导入会创建新的工作区，不覆盖现有工作区。</p>
          </div>
        </div>
        {!online || !workspaceInfo ? (
          <p className="settings-offline-note">连接引擎并选择工作区后可导入或导出。</p>
        ) : (
          <div className="settings-form wm-transfer-form">
            <div className="wm-setting-row">
              <div className="wm-setting-copy">
                <strong>导出配置与用例</strong>
                <span>生成工作区包并返回本机路径，便于备份或迁移到另一台电脑。</span>
              </div>
              <Button
                variant="secondary"
                icon={<Download size={15} strokeWidth={1.8} />}
                disabled={exporting || importing}
                onClick={() => void exportCurrent()}
              >
                {exporting ? "导出中…" : "导出"}
              </Button>
            </div>
            {exportedPath && (
              <div className="wm-export-path" role="status">
                <code title={exportedPath}>{exportedPath}</code>
                <Button
                  size="sm"
                  variant="ghost"
                  icon={<Copy size={14} strokeWidth={1.8} />}
                  onClick={copyExportPath}
                >
                  复制路径
                </Button>
              </div>
            )}
            <div className="wm-transfer-divider" />
            <Field label="工作区包路径" hint="填写本机上的工作区包路径。">
              <Input
                value={importPath}
                placeholder="/Users/you/Downloads/workspace.vilox.zip"
                spellCheck={false}
                autoCapitalize="none"
                disabled={importing || exporting}
                onChange={event => {
                  setImportPath(event.target.value);
                  setTransferError("");
                }}
              />
            </Field>
            <Field label="导入后名称" hint="可选。留空时使用工作区包内的名称。">
              <Input
                value={importName}
                placeholder="例如 检查更新"
                disabled={importing || exporting}
                onChange={event => {
                  setImportName(event.target.value);
                  setTransferError("");
                }}
              />
            </Field>
            {transferError && <span className="ui-field-error" role="alert">{transferError}</span>}
            <div className="settings-actions">
              <Button
                variant="primary"
                icon={<Upload size={15} strokeWidth={1.8} />}
                disabled={!importPath.trim() || importing || exporting}
                onClick={() => void importWorkspace()}
              >
                {importing ? "导入中…" : "导入工作区"}
              </Button>
            </div>
          </div>
        )}
      </section>

      <CaptureHosts />
      {storage && <RunManagement key={storage.workspaceId} open workspaceId={storage.workspaceId}
        workspaceName={storage.name} online={online} onClose={() => setStorage(undefined)}
        onChanged={() => void refreshPreviewList()} />}

      <Dialog
        open={removing}
        onClose={closeRemove}
        title={`移除工作区「${removeTarget?.name ?? ""}」`}
        footer={
          <>
            <Button variant="secondary" disabled={deleting} onClick={closeRemove}>取消</Button>
            <Button
              variant="danger"
              disabled={removeBlocked || deleting || Boolean(removeError && !removePreview)}
              disabledReason={
                workspaces.length <= 1
                  ? "至少保留一个工作区"
                  : removePreview?.busy
                    ? "工作区使用中"
                    : undefined
              }
              onClick={() => void removeWorkspace()}
            >
              {deleting
                ? "处理中…"
                : removeMode === "delete"
                  ? `彻底删除并回收 ${readableBytes(removePreview?.bytes)}`
                  : "移除登记"}
            </Button>
          </>
        }
      >
        <div className="wm-remove-dialog">
          {removePreviewLoading && <p className="wm-remove-loading">正在读取最新占用和删除清单…</p>}
          {removeError && <p className="wm-remove-error" role="alert">{removeError}</p>}
          {removePreview && (
            <>
              <div className="wm-remove-summary">
                <div>
                  <span>工作区路径</span>
                  <code title={removePreview.root}>{removePreview.root}</code>
                </div>
                <div className="wm-remove-badges">
                  <Badge tone={removePreview.managed ? "info" : "muted"}>
                    {removePreview.managed ? "Vilox 托管" : "用户目录"}
                  </Badge>
                  <Badge tone={removePreview.busy ? "warn" : "ok"}>
                    {removePreview.busy ? "正在使用" : "可移除"}
                  </Badge>
                </div>
              </div>
              <dl className="wm-remove-inventory" aria-label="删除清单">
                <div><dt>用例文件</dt><dd>{countText(removePreview.cases)}</dd></div>
                <div><dt>Mock</dt><dd>{countText(removePreview.mocks)}</dd></div>
                <div><dt>运行</dt><dd>{countText(removePreview.runs)}</dd></div>
                <div><dt>实时请求</dt><dd>{countText(removePreview.flows)}</dd></div>
                <div>
                  <dt>文件</dt>
                  <dd title={`${byteText(removePreview.bytes)} B`}>{readableBytes(removePreview.bytes)}</dd>
                </div>
              </dl>
              <div className="wm-remove-modes">
                <label className={"wm-remove-mode" + (removeMode === "detach" ? " is-selected" : "")}>
                  <input
                    type="radio"
                    name="workspace-remove-mode"
                    checked={removeMode === "detach"}
                    onChange={() => setRemoveMode("detach")}
                  />
                  <span>
                    <strong>仅从 Vilox 移除</strong>
                    <small>
                      清除工作区登记、私有配置和实时抓包。{removePreview.root} 中的项目、用例、Mock
                      和运行归档全部保留在原目录并退出自动清理，此后 Vilox 不再管理这些文件。
                    </small>
                  </span>
                </label>
                {removePreview.managed ? (
                  <label className={"wm-remove-mode is-danger" + (removeMode === "delete" ? " is-selected" : "")}>
                    <input
                      type="radio"
                      name="workspace-remove-mode"
                      checked={removeMode === "delete"}
                      onChange={() => setRemoveMode("delete")}
                    />
                    <span>
                      <strong>删除托管目录及全部文件</strong>
                      <small>
                        删除 {removePreview.root} 以及清单中的全部用例、Mock、运行归档和抓包文件，已收藏的运行一并删除。
                        预计回收 {readableBytes(removePreview.bytes)}。此操作不可恢复。
                      </small>
                    </span>
                  </label>
                ) : (
                  <p className="wm-remove-note">
                    项目目录由你管理。移除前可在运行历史中清理所选归档。
                  </p>
                )}
              </div>
              {removePreview.busy && (
                <p className="wm-remove-warning">工作区正在运行、抓包、录制或执行任务。结束后再移除，文件和登记都没有改动。</p>
              )}
              {workspaces.length <= 1 && (
                <p className="wm-remove-warning">这是最后一个工作区，Vilox 至少保留一个工作区。</p>
              )}
            </>
          )}
        </div>
      </Dialog>
    </>
  );
}
