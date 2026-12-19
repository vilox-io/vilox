import { AppWindow, Lock, Pencil, Plus, Trash2 } from "lucide-react";
import type { WorkspaceView } from "../../studio-state";
import { Badge, Button } from "../../ui";
import {
  applicationKey,
  hasPrimaryApplication,
  isManagedLabWorkspace,
  listWorkspaceApplications,
  type WorkspaceApplication,
} from "./app-management";
import { ApplicationTargetsView } from "./ApplicationSummary";
import { ApplicationScopeControl } from "./WorkspaceDataScope";

export function WorkspaceApplicationList({
  workspace,
  online,
  refreshWorkspaces,
  onAdd,
  onConfigurePrimary,
  onEdit,
  onRemove,
}: {
  workspace: WorkspaceView;
  online: boolean;
  refreshWorkspaces: () => Promise<void>;
  onAdd: () => void;
  onConfigurePrimary?: () => void;
  onEdit: (application: WorkspaceApplication) => void;
  onRemove: (application: WorkspaceApplication) => void;
}) {
  const applications = listWorkspaceApplications(workspace);
  const labManaged = isManagedLabWorkspace(workspace);
  const configurePrimaryButton = onConfigurePrimary && !labManaged && !hasPrimaryApplication(workspace) ? (
    <Button
      variant="secondary"
      size="sm"
      disabled={!online}
      disabledReason={online ? undefined : "引擎未连接"}
      onClick={onConfigurePrimary}
    >
      配置主应用
    </Button>
  ) : null;
  const addButton = (
    <Button
      variant="primary"
      size="sm"
      icon={<Plus size={15} strokeWidth={1.9} />}
      disabled={!online}
      disabledReason={online ? undefined : "引擎未连接"}
      onClick={onAdd}
    >
      添加应用
    </Button>
  );

  return (
    <section className="settings-section wm-apps" aria-labelledby="wm-apps-title">
      <div className="settings-section-head wm-section-head">
        <div>
          <h3 id="wm-apps-title">当前工作区的应用</h3>
          <p className="settings-note">
            「{workspace.name}」可包含多个逻辑应用，共用当前项目目录。添加应用只会更新当前工作区，不会新建工作区或移动目录。
          </p>
        </div>
        {applications.length > 0 && (
          <div className="wm-section-actions">
            {configurePrimaryButton}
            {addButton}
          </div>
        )}
      </div>
      {workspace.exampleCase && !labManaged && (
        <p className="wm-callout">
          这是示例工作区。测试自己的 App 时，可在此添加应用并配置包名，或通过左上角工作区菜单新建工作区。
        </p>
      )}
      {labManaged && (
        <div className="wm-callout wm-readonly-note" role="note">
          <Lock size={15} strokeWidth={1.8} aria-hidden="true" />
          <span>
            托管 Lab 的主应用「{workspace.name}」、应用标识和各平台映射由 Lab 安装自动维护，不能在这里编辑。
            需要安装或更新平台时，请回到 Lab 首页操作；这里仍可添加自己的附加应用。
          </span>
        </div>
      )}
      {applications.length === 0 ? (
        <div className="wm-empty">
          <span className="wm-empty-icon" aria-hidden="true">
            <AppWindow size={22} strokeWidth={1.7} />
          </span>
          <div className="wm-empty-copy">
            <strong>当前工作区还没有应用</strong>
            <span>“添加应用”会把应用加入当前工作区的应用列表，不会新建工作区。</span>
          </div>
          <div className="wm-empty-actions">
            {configurePrimaryButton}
            {addButton}
          </div>
        </div>
      ) : (
        <div className="wm-app-list" role="list" aria-label={`${workspace.name} 的应用`}>
          {applications.map(application => (
            <article className="wm-app-card" role="listitem" key={applicationKey(application)}>
              <div className="wm-app-head">
                <div className="wm-app-identity">
                  <span className="wm-app-icon" aria-hidden="true">
                    <AppWindow size={17} strokeWidth={1.7} />
                  </span>
                  <div className="wm-app-title-group">
                    <div className="wm-app-title">
                      <strong>{application.name || "未命名应用"}</strong>
                      <Badge tone={application.kind === "primary" ? "info" : "muted"}>
                        {application.kind === "primary" ? "主应用" : "附加应用"}
                      </Badge>
                    </div>
                    <div className="wm-app-id-row">
                      <span>应用标识</span>
                      {application.id ? (
                        <code title={application.id}>{application.id}</code>
                      ) : (
                        <Badge tone="warn">未设置应用标识</Badge>
                      )}
                    </div>
                  </div>
                </div>
                <div className="wm-card-actions">
                  {labManaged && application.kind === "primary" ? (
                    <span
                      className="wm-readonly-action"
                      title="托管 Lab 的主应用映射由 Lab 安装自动维护"
                    >
                      <Lock size={13} strokeWidth={1.8} aria-hidden="true" />
                      主应用映射只读
                    </span>
                  ) : (
                    <Button
                      size="sm"
                      variant="secondary"
                      icon={<Pencil size={14} strokeWidth={1.8} />}
                      disabled={!online}
                      disabledReason={online ? undefined : "引擎未连接"}
                      onClick={() => onEdit(application)}
                    >
                      {application.kind === "primary" ? "编辑主应用" : "编辑"}
                    </Button>
                  )}
                  {application.kind === "additional" && (
                    <Button
                      size="sm"
                      variant="ghost"
                      className="wm-danger-icon"
                      icon={<Trash2 size={15} strokeWidth={1.8} />}
                      disabled={!online}
                      disabledReason={online ? undefined : "引擎未连接"}
                      onClick={() => onRemove(application)}
                    >
                      移除
                    </Button>
                  )}
                </div>
              </div>
              <ApplicationTargetsView targets={application.targets} />
              <ApplicationScopeControl
                workspace={workspace}
                application={application}
                online={online}
                refreshWorkspaces={refreshWorkspaces}
              />
            </article>
          ))}
        </div>
      )}
    </section>
  );
}
