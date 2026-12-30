import { Fragment, useEffect, useRef, useState } from "react";
import {
  Boxes,
  Copy,
  FolderOpen,
  HardDrive,
  RefreshCw,
  Trash2,
} from "lucide-react";
import { call } from "../../bridge";
import type { Application } from "../../generated/protocol";
import { useStudio } from "../../StudioContext";
import type { WorkspaceView } from "../../studio-state";
import { Badge, Button, Dialog, toast } from "../../ui";
import { RunManagement } from "../RunManagement";
import { ApplicationDialog, type ApplicationDialogMode } from "./ApplicationDialog";
import { WorkspaceApplicationSummary } from "./ApplicationSummary";
import { ApplicationTransfer } from "./ApplicationTransfer";
import { WorkspaceAgent } from "./WorkspaceAgent";
import { WorkspaceCaptureHosts } from "./WorkspaceCaptureHosts";
import { WorkspaceFailureReplay } from "./WorkspaceFailureReplay";
import { WorkspaceApplicationList } from "./WorkspaceApplicationList";
import {
  byteText,
  countText,
  friendlyError,
  readableBytes,
  readPreview,
  readPreviews,
  type RemoveMode,
  type WorkspaceApplication,
  type WorkspacePreview,
} from "./app-management";
import "./WorkspaceManagementPanel.css";

type ApplicationDialogState =
  | { kind: "add"; workspaceId: string }
  | { kind: "primary"; workspaceId: string }
  | { kind: "additional"; workspaceId: string; applicationId: string };

type PendingApplicationRemoval = {
  workspaceId: string;
  application: Application;
};

export function WorkspaceManagementPanel() {
  const {
    online,
    workspace,
    workspaceInfo,
    workspaces,
    chooseWorkspace,
    navigate,
    refreshWorkspaces,
  } = useStudio();
  const [previews, setPreviews] = useState<Record<string, WorkspacePreview>>({});
  const [previewErrors, setPreviewErrors] = useState<Record<string, string>>({});
  const [previewsLoading, setPreviewsLoading] = useState(false);
  const [storageTarget, setStorageTarget] = useState<WorkspaceView>();
  const [applicationDialog, setApplicationDialog] = useState<ApplicationDialogState>();
  const [pendingApplicationRemoval, setPendingApplicationRemoval] = useState<PendingApplicationRemoval>();
  const [removingApplication, setRemovingApplication] = useState(false);
  const [applicationRemoveError, setApplicationRemoveError] = useState("");
  const [removing, setRemoving] = useState(false);
  const [removeTarget, setRemoveTarget] = useState<WorkspaceView>();
  const [removePreview, setRemovePreview] = useState<WorkspacePreview>();
  const [removePreviewFresh, setRemovePreviewFresh] = useState(false);
  const [removePreviewLoading, setRemovePreviewLoading] = useState(false);
  const [removeMode, setRemoveMode] = useState<RemoveMode>("detach");
  const [removeError, setRemoveError] = useState("");
  const [deleting, setDeleting] = useState(false);
  const previewRequest = useRef(0);
  const removeSession = useRef(0);
  const currentWorkspace = useRef(workspace);
  currentWorkspace.current = workspace;
  const openedWorkspace = useRef(workspace);
  const workspaceKey = workspaces.map(item => item.workspaceId).join("\n");
  const removable = workspaces.length > 1 || Boolean(workspaces[0]?.exampleCase);

  let dialogMode: ApplicationDialogMode | undefined;
  if (applicationDialog) {
    const targetWorkspace = workspaces.find(item =>
      item.workspaceId === applicationDialog.workspaceId,
    );
    if (targetWorkspace) {
      if (applicationDialog.kind === "additional") {
        const application = (targetWorkspace.applications ?? []).find(item =>
          item.id === applicationDialog.applicationId,
        );
        if (application) {
          dialogMode = { kind: "additional", workspace: targetWorkspace, application };
        }
      } else {
        dialogMode = { kind: applicationDialog.kind, workspace: targetWorkspace };
      }
    }
  }
  const dialogKey = dialogMode
    ? dialogMode.kind === "additional"
      ? `${dialogMode.workspace.workspaceId}:additional:${dialogMode.application.id}`
      : `${dialogMode.workspace.workspaceId}:${dialogMode.kind}`
    : "";
  const pendingRemovalWorkspace = pendingApplicationRemoval
    ? workspaces.find(item => item.workspaceId === pendingApplicationRemoval.workspaceId)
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
    const ids = workspaces.map(item => item.workspaceId);
    if (ids.length === 0) {
      previewRequest.current++;
      setPreviews({});
      setPreviewErrors({});
      setPreviewsLoading(false);
      return;
    }
    const request = ++previewRequest.current;
    setPreviewsLoading(true);
    try {
      const results = await readPreviews(ids);
      if (request !== previewRequest.current) return;
      applyPreviewResults(results);
    } finally {
      if (request === previewRequest.current) setPreviewsLoading(false);
    }
  }

  // The manual refresh covers both halves of this panel: workspace.list feeds
  // the application rows and automation scope badges, while the previews feed
  // the occupancy inventory. Refreshing workspaces first keeps the two in
  // step; the workspaceKey effect below refetches previews once the reloaded
  // list lands, and the direct preview read covers the unchanged-id case.
  async function refreshPanel() {
    if (!online) return;
    try {
      await refreshWorkspaces();
    } catch {
      toast("工作区列表刷新失败，请检查引擎连接", "err");
      return;
    }
    await refreshPreviewList();
  }

  useEffect(() => {
    if (!online || !workspaceKey) {
      previewRequest.current++;
      setPreviews({});
      setPreviewErrors({});
      setPreviewsLoading(false);
      return;
    }
    const ids = workspaces.map(item => item.workspaceId);
    const request = ++previewRequest.current;
    setPreviewsLoading(true);
    void readPreviews(ids).then(results => {
      if (request !== previewRequest.current) return;
      applyPreviewResults(results);
    }).finally(() => {
      if (request === previewRequest.current) setPreviewsLoading(false);
    });
    return () => {
      if (request === previewRequest.current) previewRequest.current++;
    };
  }, [online, workspaceKey]);

  useEffect(() => {
    if (!removing || deleting) return;
    if (workspace !== openedWorkspace.current) closeRemoveDialog();
  }, [workspace, removing, deleting]);

  function switchWorkspace(target: WorkspaceView) {
    if (target.workspaceId === workspace) return;
    chooseWorkspace(target.workspaceId);
  }

  function revealWorkspace(target: WorkspaceView) {
    if (!online) return;
    void call("workspace.reveal", "", { workspaceId: target.workspaceId })
      .catch(reason => toast(friendlyError(reason, "无法打开工作区目录。"), "err"));
  }

  function openAddApplication() {
    if (!online || !workspaceInfo) return;
    setApplicationDialog({ kind: "add", workspaceId: workspaceInfo.workspaceId });
  }

  function openPrimaryApplication() {
    if (!online || !workspaceInfo) return;
    setApplicationDialog({ kind: "primary", workspaceId: workspaceInfo.workspaceId });
  }

  function openEditApplication(application: WorkspaceApplication) {
    if (!online || !workspaceInfo) return;
    if (application.kind === "primary") {
      setApplicationDialog({ kind: "primary", workspaceId: workspaceInfo.workspaceId });
      return;
    }
    setApplicationDialog({
      kind: "additional",
      workspaceId: workspaceInfo.workspaceId,
      applicationId: application.id,
    });
  }

  function openExistingApplication(
    targetWorkspace: WorkspaceView,
    application: WorkspaceApplication,
  ) {
    if (targetWorkspace.workspaceId !== workspace) {
      chooseWorkspace(targetWorkspace.workspaceId);
      setApplicationDialog(undefined);
      return;
    }
    if (application.kind === "primary") {
      setApplicationDialog({ kind: "primary", workspaceId: targetWorkspace.workspaceId });
      return;
    }
    setApplicationDialog({
      kind: "additional",
      workspaceId: targetWorkspace.workspaceId,
      applicationId: application.id,
    });
  }

  function requestRemoveApplication(application: WorkspaceApplication) {
    if (!online || !workspaceInfo || application.kind !== "additional") return;
    setApplicationRemoveError("");
    setPendingApplicationRemoval({
      workspaceId: workspaceInfo.workspaceId,
      application: { id: application.id, name: application.name, targets: application.targets },
    });
  }

  function closeRemoveApplication() {
    if (removingApplication) return;
    setPendingApplicationRemoval(undefined);
    setApplicationRemoveError("");
  }

  async function removeAdditionalApplication() {
    if (!online || !pendingApplicationRemoval || removingApplication) return;
    const targetWorkspace = pendingRemovalWorkspace;
    if (!targetWorkspace) {
      setApplicationRemoveError("工作区已不存在，请刷新后重试。");
      return;
    }
    const before = pendingApplicationRemoval.application;
    if (!targetWorkspace.applications?.some(item => item.id === before.id)) {
      setApplicationRemoveError("该应用已不存在，请刷新后重试。");
      return;
    }
    const applicationName = before.name || "未命名应用";
    setRemovingApplication(true);
    setApplicationRemoveError("");
    try {
      await call("workspace.update", "", {
        workspaceId: targetWorkspace.workspaceId,
        applicationChange: { before },
      });
      let refreshed = true;
      try {
        await refreshWorkspaces();
      } catch {
        refreshed = false;
      }
      toast(
        refreshed
          ? `已从工作区「${targetWorkspace.name}」移除应用「${applicationName}」`
          : `已移除应用「${applicationName}」，但列表刷新失败，请点击刷新`,
        refreshed ? "ok" : "info",
      );
      setPendingApplicationRemoval(undefined);
    } catch (reason) {
      setApplicationRemoveError(`移除应用失败 · ${friendlyError(reason, "请稍后重试。")}`);
    } finally {
      setRemovingApplication(false);
    }
  }

  async function openRemoveWorkspace(target: WorkspaceView) {
    if (!online || !removable || removing || deleting || previews[target.workspaceId]?.busy) return;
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
      if (removeSession.current !== session) return;
      if (fresh.workspaceId !== target.workspaceId) {
        setRemoveError("数据清单与目标工作区不一致，请关闭后重新打开。");
        return;
      }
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
      setRemoveError(`无法读取工作区占用和数据清单 · ${friendlyError(reason, "请稍后重试。")}`);
    } finally {
      if (removeSession.current === session) setRemovePreviewLoading(false);
    }
  }

  function resetRemoveDialog() {
    removeSession.current++;
    setRemoving(false);
    setRemoveTarget(undefined);
    setRemovePreview(undefined);
    setRemovePreviewFresh(false);
    setRemovePreviewLoading(false);
    setRemoveError("");
    setRemoveMode("detach");
    setDeleting(false);
  }

  function closeRemoveDialog() {
    if (deleting) return;
    resetRemoveDialog();
  }

  async function removeWorkspace() {
    if (
      !online
      || !removeTarget
      || !removePreview
      || !removePreviewFresh
      || removePreview.busy
      || !removable
      || deleting
    ) return;
    if (removeMode === "delete" && !removePreview.managed) return;
    if (removePreview.workspaceId !== removeTarget.workspaceId) {
      setRemoveError("数据清单与目标工作区不一致，请关闭后重新打开。");
      return;
    }
    const targetId = removeTarget.workspaceId;
    const targetName = removeTarget.name;
    const mode = removeMode;
    setDeleting(true);
    setRemoveError("");
    try {
      await call("workspace.remove", "", {
        workspaceId: targetId,
        deleteFiles: mode === "delete",
      });
      const remaining = workspaces.filter(item => item.workspaceId !== targetId);
      if (storageTarget?.workspaceId === targetId) setStorageTarget(undefined);
      let refreshed = true;
      try {
        await refreshWorkspaces();
        if (currentWorkspace.current === targetId) {
          if (remaining[0]) chooseWorkspace(remaining[0].workspaceId);
          else navigate("overview", { workspaceId: "" });
        }
      } catch {
        refreshed = false;
      }
      toast(
        refreshed
          ? mode === "delete"
            ? `已删除托管工作区「${targetName}」及其目录`
            : `已移除工作区「${targetName}」，目录文件已保留`
          : `已处理工作区「${targetName}」，但列表刷新失败，请点击刷新`,
        refreshed ? "ok" : "info",
      );
      resetRemoveDialog();
    } catch (reason) {
      setRemoveError(`移除工作区失败 · ${friendlyError(reason, "请稍后重试。")}`);
      setDeleting(false);
    }
  }

  function copyText(value: string, message: string) {
    void navigator.clipboard.writeText(value)
      .then(() => toast(message, "ok"))
      .catch(() => toast("复制失败", "err"));
  }

  const removeBlocked = !online
    || !removePreview
    || !removePreviewFresh
    || removePreview.busy
    || !removable
    || removePreviewLoading
    || deleting
    || removePreview.workspaceId !== removeTarget?.workspaceId
    || (removeMode === "delete" && !removePreview.managed);
  let removeDisabledReason: string | undefined;
  if (!online) removeDisabledReason = "引擎未连接";
  else if (!removable) removeDisabledReason = "至少保留一个工作区";
  else if (removePreview?.busy) removeDisabledReason = "工作区正在使用中";
  else if (removePreviewLoading) removeDisabledReason = "正在读取最新占用和数据清单";
  else if (removeError && !removePreviewFresh) removeDisabledReason = "无法读取最新数据清单，请关闭后重试";
  else if (!removePreviewFresh) removeDisabledReason = "正在核对最新占用和数据清单";

  return (
    <>
      <section className="settings-section wm-overview" aria-labelledby="wm-overview-title">
        <div className="settings-section-head wm-section-head">
          <div>
            <h3 id="wm-overview-title">工作区</h3>
            <p className="settings-note">
              每个工作区有独立目录、应用和数据。切换工作区后，在下方为当前工作区添加或编辑应用。
            </p>
          </div>
          <Button
            variant="ghost"
            size="sm"
            icon={<RefreshCw size={15} strokeWidth={1.8} />}
            disabled={!online || previewsLoading}
            disabledReason={online ? undefined : "引擎未连接"}
            onClick={() => void refreshPanel()}
          >
            {previewsLoading ? "读取中…" : "刷新"}
          </Button>
        </div>
        {!online ? (
          <p className="settings-offline-note">连接引擎后可管理工作区和应用。</p>
        ) : workspaces.length === 0 ? (
          <div className="wm-empty">
            <span className="wm-empty-icon" aria-hidden="true">
              <Boxes size={22} strokeWidth={1.7} />
            </span>
            <div className="wm-empty-copy">
              <strong>还没有工作区</strong>
              <span>请先通过左上角工作区菜单新建工作区，再在此为它添加应用。</span>
            </div>
          </div>
        ) : (
          <div className="wm-list" role="list" aria-label="全部工作区">
            {workspaces.map(item => {
              const preview = previews[item.workspaceId];
              const previewError = previewErrors[item.workspaceId];
              const current = item.workspaceId === workspace;
              const managed = preview?.managed ?? item.managed;
              const root = preview?.root ?? item.root;
              const removeReason = !online
                ? "引擎未连接"
                : !removable
                  ? "至少保留一个工作区"
                  : preview?.busy
                    ? "工作区正在运行、抓包、录制或执行任务"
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
                        <Boxes size={17} strokeWidth={1.7} />
                      </span>
                      <div className="wm-card-title-group">
                        <div className="wm-card-title">
                          <strong>{item.name || "未命名工作区"}</strong>
                          {current && <Badge tone="ok">当前工作区</Badge>}
                          {managed && <Badge tone="info">托管</Badge>}
                          {preview?.busy && <Badge tone="warn">使用中</Badge>}
                        </div>
                        <code className="wm-card-path" title={root}>{root || "—"}</code>
                      </div>
                    </div>
                    <div className="wm-card-actions">
                      <Button
                        size="sm"
                        variant="ghost"
                        title="在 Finder 中打开"
                        aria-label={`在 Finder 中打开 ${item.name}`}
                        icon={<FolderOpen size={14} />}
                        disabled={!online}
                        disabledReason={online ? undefined : "引擎未连接"}
                        onClick={() => revealWorkspace(item)}
                      />
                      <Button
                        size="sm"
                        variant="ghost"
                        title="管理运行与存储"
                        aria-label={`管理 ${item.name} 的运行与存储`}
                        icon={<HardDrive size={14} />}
                        disabled={!online}
                        disabledReason={online ? undefined : "引擎未连接"}
                        onClick={() => setStorageTarget(item)}
                      />
                      {!current && (
                        <Button
                          size="sm"
                          variant="secondary"
                          disabled={!online}
                          disabledReason={online ? undefined : "引擎未连接"}
                          onClick={() => switchWorkspace(item)}
                        >
                          切换
                        </Button>
                      )}
                      <Button
                        size="sm"
                        variant="ghost"
                        className="wm-danger-icon"
                        aria-label={`移除工作区 ${item.name}`}
                        title={removeReason ?? `移除工作区 ${item.name}`}
                        disabled={Boolean(removeReason)}
                        disabledReason={removeReason}
                        icon={<Trash2 size={15} strokeWidth={1.8} />}
                        onClick={() => void openRemoveWorkspace(item)}
                      />
                    </div>
                  </div>
                  <WorkspaceApplicationSummary workspace={item} />
                  <dl className="wm-stats" aria-label={`${item.name} 的文件与记录数量`}>
                    <div>
                      <dt>用例</dt>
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
                      占用统计读取失败 · {friendlyError(previewError, "请刷新重试。")}
                    </p>
                  )}
                </article>
              );
            })}
          </div>
        )}
      </section>

      {workspaceInfo && (
        <Fragment key={workspaceInfo.workspaceId}>
          <WorkspaceAgent
            workspace={workspaceInfo}
            online={online}
            refreshWorkspaces={refreshWorkspaces}
          />
          <WorkspaceApplicationList
            workspace={workspaceInfo}
            online={online}
            refreshWorkspaces={refreshWorkspaces}
            onAdd={openAddApplication}
            onConfigurePrimary={openPrimaryApplication}
            onEdit={openEditApplication}
            onRemove={requestRemoveApplication}
          />
          <ApplicationTransfer workspace={workspaceInfo} online={online} />
          <WorkspaceCaptureHosts
            workspaceId={workspaceInfo.workspaceId}
            workspaceName={workspaceInfo.name}
            online={online}
          />
          <WorkspaceFailureReplay
            workspace={workspaceInfo}
            online={online}
            refreshWorkspaces={refreshWorkspaces}
          />
        </Fragment>
      )}

      {dialogMode && (
        <ApplicationDialog
          key={dialogKey}
          mode={dialogMode}
          online={online}
          onClose={() => setApplicationDialog(undefined)}
          onSaved={message => {
            setApplicationDialog(undefined);
            toast(message, "ok");
          }}
          onOpenExisting={openExistingApplication}
          refreshWorkspaces={refreshWorkspaces}
        />
      )}

      {storageTarget && (
        <RunManagement
          key={storageTarget.workspaceId}
          open
          workspaceId={storageTarget.workspaceId}
          workspaceName={storageTarget.name}
          online={online}
          onClose={() => setStorageTarget(undefined)}
          onChanged={() => void refreshPreviewList()}
        />
      )}

      <Dialog
        open={Boolean(pendingApplicationRemoval)}
        onClose={closeRemoveApplication}
        title={`移除应用「${pendingApplicationRemoval?.application.name || "未命名应用"}」`}
        footer={
          <>
            <Button variant="secondary" disabled={removingApplication} onClick={closeRemoveApplication}>
              取消
            </Button>
            <Button
              variant="danger"
              disabled={!online || removingApplication || !pendingApplicationRemoval}
              disabledReason={online ? undefined : "引擎未连接"}
              onClick={() => void removeAdditionalApplication()}
            >
              {removingApplication ? "处理中…" : "移除应用"}
            </Button>
          </>
        }
      >
        <div className="wm-remove-dialog">
          {pendingApplicationRemoval && (
            <>
              <div className="wm-remove-summary">
                <div>
                  <span>应用标识</span>
                  <code>{pendingApplicationRemoval.application.id || "未设置"}</code>
                </div>
                <div className="wm-remove-badges">
                  <Badge tone="muted">附加应用</Badge>
                </div>
              </div>
              {applicationRemoveError && (
                <p className="wm-remove-error" role="alert">{applicationRemoveError}</p>
              )}
              <p className="wm-remove-note">
                仅从工作区「{pendingRemovalWorkspace?.name ?? "当前工作区"}」的应用列表中移除该应用。
                工作区本身、项目目录、用例、Mock、运行记录、插件和工作区抓包范围都会保留，其他应用不受影响。
              </p>
            </>
          )}
        </div>
      </Dialog>

      <Dialog
        open={removing}
        onClose={closeRemoveDialog}
        title={`移除工作区「${removeTarget?.name ?? ""}」`}
        footer={
          <>
            <Button variant="secondary" disabled={deleting} onClick={closeRemoveDialog}>取消</Button>
            <Button
              variant="danger"
              disabled={removeBlocked}
              disabledReason={removeDisabledReason}
              onClick={() => void removeWorkspace()}
            >
              {deleting
                ? "处理中…"
                : removeMode === "delete"
                  ? `删除目录并回收 ${readableBytes(removePreview?.bytes)}`
                  : "移除工作区"}
            </Button>
          </>
        }
      >
        <div className="wm-remove-dialog">
          {removePreviewLoading && <p className="wm-remove-loading">正在读取最新占用和数据清单…</p>}
          {removeError && <p className="wm-remove-error" role="alert">{removeError}</p>}
          {removePreview && (
            <>
              <div className="wm-remove-summary">
                <div>
                  <span>工作区目录</span>
                  <code title={removePreview.root}>{removePreview.root}</code>
                </div>
                <div className="wm-remove-badges">
                  <Badge tone={removePreview.managed ? "info" : "muted"}>
                    {removePreview.managed ? "Vilox 托管" : "本地目录"}
                  </Badge>
                  <Badge tone={removePreview.busy ? "warn" : "ok"}>
                    {removePreview.busy ? "正在使用" : "可以移除"}
                  </Badge>
                  <Button
                    size="sm"
                    variant="ghost"
                    icon={<Copy size={13} strokeWidth={1.8} />}
                    onClick={() => copyText(removePreview.root, "目录路径已复制")}
                  >
                    复制路径
                  </Button>
                </div>
              </div>
              <dl className="wm-remove-inventory" aria-label="移除工作区影响清单">
                <div><dt>用例</dt><dd>{countText(removePreview.cases)}</dd></div>
                <div><dt>Mock</dt><dd>{countText(removePreview.mocks)}</dd></div>
                <div><dt>运行记录</dt><dd>{countText(removePreview.runs)}</dd></div>
                <div><dt>实时请求</dt><dd>{countText(removePreview.flows)}</dd></div>
                <div>
                  <dt>占用</dt>
                  <dd title={`${byteText(removePreview.bytes)} B`}>{readableBytes(removePreview.bytes)}</dd>
                </div>
              </dl>
              <p className="wm-remove-note">
                移除工作区会清除其应用配置、插件选择与设置、模型连接和凭据、目录源、会话、环境与抓包配置，以及实时请求。
                本机共享插件账号和其他工作区保留，设备执行器不会被卸载。
              </p>
              <div className="wm-remove-modes">
                <label className={"wm-remove-mode" + (removeMode === "detach" ? " is-selected" : "")}>
                  <input
                    type="radio"
                    name="workspace-remove-mode"
                    checked={removeMode === "detach"}
                    disabled={deleting}
                    onChange={() => setRemoveMode("detach")}
                  />
                  <span>
                    <strong>移除工作区登记，保留目录文件</strong>
                    <small>
                      {removePreview.root} 中的项目、用例、Mock 和运行归档保留在原处，并停止自动清理。
                    </small>
                  </span>
                </label>
                {removePreview.managed ? (
                  <label className={"wm-remove-mode is-danger" + (removeMode === "delete" ? " is-selected" : "")}>
                    <input
                      type="radio"
                      name="workspace-remove-mode"
                      checked={removeMode === "delete"}
                      disabled={deleting}
                      onChange={() => setRemoveMode("delete")}
                    />
                    <span>
                      <strong>删除托管目录和全部数据</strong>
                      <small>
                        删除 {removePreview.root} 及其中的用例、Mock、运行归档（包括已收藏的运行）等全部文件，
                        预计回收 {readableBytes(removePreview.bytes)}。此操作不可恢复。
                      </small>
                    </span>
                  </label>
                ) : (
                  <p className="wm-remove-note">
                    该目录由你管理，Vilox 不会删除项目文件。如只需清理运行记录，可先关闭此窗口，在“运行与存储”中处理。
                  </p>
                )}
              </div>
              {removePreview.busy && (
                <p className="wm-remove-warning">
                  工作区正在运行、抓包、录制或执行任务。结束后再移除，应用配置和文件不会发生变化。
                </p>
              )}
              {!removable && (
                <p className="wm-remove-warning">这是最后一个工作区，至少保留一个工作区。</p>
              )}
            </>
          )}
        </div>
      </Dialog>
    </>
  );
}
