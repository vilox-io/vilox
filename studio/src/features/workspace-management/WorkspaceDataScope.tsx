import { useState } from "react";
import { ShieldCheck, ShieldX } from "lucide-react";
import { call, StudioError } from "../../bridge";
import type { AutomationScope } from "../../generated/protocol";
import type { WorkspaceView } from "../../studio-state";
import { Badge, Button, Dialog, toast } from "../../ui";
import { friendlyError, type WorkspaceApplication } from "./app-management";
import { ApplicationTargetsView } from "./ApplicationSummary";

type ScopeControlProps = {
  workspace: WorkspaceView;
  application: WorkspaceApplication;
  online: boolean;
  refreshWorkspaces: () => Promise<void>;
};

export function ApplicationScopeControl(props: ScopeControlProps) {
  const { workspace, application } = props;
  const scope = workspace.automationScopes?.find(item => item.appId === application.id);
  // Discard an open confirmation with its checkbox when the reviewed scope
  // changes, even when both the old and new declarations are stale.
  return (
    <ScopeControl
      key={JSON.stringify([workspace.workspaceId, application.id, scope?.fingerprint, scope?.status])}
      {...props}
      scope={scope}
    />
  );
}

function ScopeControl({
  workspace,
  application,
  online,
  refreshWorkspaces,
  scope,
}: ScopeControlProps & { scope?: AutomationScope }) {
  const [dialogOpen, setDialogOpen] = useState(false);
  const [acknowledged, setAcknowledged] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const appId = application.id.trim();
  const appName = application.name || appId || "未命名应用";
  const status = scope?.status;
  const stale = status === "stale";
  const enabled = status === "active" || stale;
  const packagesConfigured = Object.values(application.targets).some(value => Boolean(value?.trim()));
  const origins = workspace.backendOrigins ?? [];
  const environmentText = workspace.networkEnvironment
    ? workspace.networkEnvironmentSelection?.environment
      ? workspace.networkEnvironmentSelection.environment.toUpperCase()
      : "已配置环境"
    : "默认网络";

  function openDialog() {
    setError("");
    setAcknowledged(false);
    setDialogOpen(true);
  }

  function closeDialog() {
    if (busy) return;
    setDialogOpen(false);
    setError("");
  }

  async function refreshAfter(success: string) {
    let refreshed = true;
    try {
      await refreshWorkspaces();
    } catch {
      refreshed = false;
    }
    toast(
      refreshed ? success : `${success}，但列表刷新失败，请点击刷新`,
      refreshed ? "ok" : "info",
    );
  }

  async function writeScope(flag: boolean, success: string): Promise<boolean> {
    if (!scope) return false;
    setBusy(true);
    setError("");
    try {
      await call("workspace.setDataScope", workspace.workspaceId, {
        application: flag
          ? { appId, enabled: true, fingerprint: scope.fingerprint }
          : { appId, enabled: false },
      });
      await refreshAfter(success);
      return true;
    } catch (reason) {
      if (reason instanceof StudioError && reason.code === "WORKSPACE_DATA_SCOPE_CHANGED") {
        setDialogOpen(false);
        try {
          await refreshWorkspaces();
          toast("绑定范围已变化，请重新核对后确认。", "info");
        } catch {
          toast("绑定范围已变化，列表刷新失败，请点击刷新。", "err");
        }
        return false;
      }
      const message = friendlyError(reason, "操作失败，请稍后重试。");
      if (dialogOpen) setError(message);
      else toast(message, "err");
      return false;
    } finally {
      setBusy(false);
    }
  }

  async function confirmEnable() {
    const success = stale
      ? `已重新确认应用「${appName}」的自主探索范围`
      : `已为应用「${appName}」开启自主探索`;
    if (await writeScope(true, success)) setDialogOpen(false);
  }

  function disable() {
    if (busy) return;
    void writeScope(false, `已关闭应用「${appName}」的自主探索，写入操作恢复逐项确认`);
  }

  return (
    <div className="wm-app-scope">
      <div className="wm-app-scope-line">
        <span className="wm-app-scope-label">自主探索</span>
        {status === "active" && <Badge tone="ok">已开启</Badge>}
        {stale && <Badge tone="warn">已失效</Badge>}
        {!status && <Badge tone="muted">未开启</Badge>}
        {stale && <small className="wm-app-scope-note">绑定内容已变化，写入操作恢复逐项确认</small>}
      </div>
      <div className="wm-app-scope-actions">
        {stale ? (
          <Button
            size="sm"
            variant="primary"
            icon={<ShieldCheck size={14} strokeWidth={1.8} />}
            disabled={busy || !online || !packagesConfigured || !scope?.fingerprint}
            onClick={openDialog}
          >
            重新确认
          </Button>
        ) : !status ? (
          <Button
            size="sm"
            variant="secondary"
            icon={<ShieldCheck size={14} strokeWidth={1.8} />}
            disabled={busy || !online || !appId || !packagesConfigured || !scope?.fingerprint}
            disabledReason={
              !online
                ? "引擎未连接"
                : !appId
                  ? "请先为应用设置应用标识"
                  : !packagesConfigured
                    ? "请先配置至少一个平台包名"
                    : undefined
            }
            onClick={openDialog}
          >
            开启
          </Button>
        ) : null}
        {enabled && (
          <Button
            size="sm"
            variant="ghost"
            icon={<ShieldX size={14} strokeWidth={1.8} />}
            disabled={busy || !online}
            disabledReason={online ? undefined : "引擎未连接"}
            onClick={disable}
          >
            {busy && !dialogOpen ? "处理中…" : "关闭"}
          </Button>
        )}
      </div>

      <Dialog
        open={dialogOpen}
        onClose={closeDialog}
        title={`${stale ? "重新确认" : "开启"}「${appName}」的自主探索`}
        footer={
          <>
            <Button variant="secondary" disabled={busy} onClick={closeDialog}>取消</Button>
            <Button
              variant="primary"
              disabled={busy || !online || !scope?.fingerprint || (stale && !acknowledged)}
              disabledReason={stale && !acknowledged ? "请先勾选确认知晓" : undefined}
              onClick={() => void confirmEnable()}
            >
              {busy ? "处理中…" : stale ? "重新确认" : "开启"}
            </Button>
          </>
        }
      >
        <div className="wm-app-scope-dialog">
          {stale && (
            <p className="wm-datascope-stale-note" role="alert">
              授权已失效：包名映射、后端来源或网络环境与上次确认时不一致。引擎在此期间不会放行免确认操作。
            </p>
          )}
          <div className="wm-app-scope-facts">
            <h4>本次绑定的范围</h4>
            <ApplicationTargetsView targets={application.targets} />
            <div className="wm-datascope-meta">
              <div className="wm-datascope-meta-row">
                <span>后端来源</span>
                {origins.length > 0 ? (
                  <div className="wm-datascope-origins">
                    {origins.map(origin => (
                      <code key={origin} title={origin}>{origin}</code>
                    ))}
                  </div>
                ) : (
                  <em>未配置，网页输入不在范围内</em>
                )}
              </div>
              <div className="wm-datascope-meta-row">
                <span>网络环境</span>
                <em>{environmentText}</em>
              </div>
            </div>
          </div>
          <p className="wm-app-scope-note-text">
            开启后，首页会话在该应用包名与上述后端来源内的写入操作不再逐项弹确认；范围外的操作仍需逐项确认。
            包名映射、后端来源或网络环境任一变化都会使授权立即失效，届时需要在此重新确认。
          </p>
          {stale && (
            <label className="wm-datascope-acknowledge">
              <input
                type="checkbox"
                checked={acknowledged}
                disabled={busy}
                onChange={event => setAcknowledged(event.target.checked)}
              />
              <span>我已核对上方当前绑定内容，确认为「{appName}」恢复自主探索</span>
            </label>
          )}
          {error && <p className="wm-remove-error" role="alert">{error}</p>}
        </div>
      </Dialog>
    </div>
  );
}
