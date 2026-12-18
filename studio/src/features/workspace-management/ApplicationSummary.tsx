import type { WorkspaceView } from "../../studio-state";
import { Badge } from "../../ui";
import {
  applicationKey,
  DEVICE_KINDS,
  isManagedLabWorkspace,
  listWorkspaceApplications,
  PLATFORMS,
} from "./app-management";

export function ApplicationTargetsView({
  targets,
  compact = false,
}: {
  targets: Record<string, string>;
  compact?: boolean;
}) {
  return (
    <dl className={"wm-platforms" + (compact ? " is-compact" : "")} aria-label="三端包名">
      {PLATFORMS.map(platform => {
        const main = targets[platform.id]?.trim();
        const overrides = DEVICE_KINDS.flatMap(kind => {
          const value = targets[`${platform.id}:${kind.id}`]?.trim();
          return value ? [{ id: kind.id, label: kind.label, value }] : [];
        });
        return (
          <div key={platform.id}>
            <dt>{platform.label}</dt>
            <dd>
              {main && <code title={main}>{main}</code>}
              {overrides.map(item => (
                <code className="wm-platform-override" key={item.id} title={`${item.label}：${item.value}`}>
                  {item.label} · {item.value}
                </code>
              ))}
              {!main && overrides.length === 0 && (
                <span className="wm-platform-unset">{compact ? "—" : "未配置"}</span>
              )}
            </dd>
          </div>
        );
      })}
    </dl>
  );
}

export function WorkspaceApplicationSummary({ workspace }: { workspace: WorkspaceView }) {
  const applications = listWorkspaceApplications(workspace);
  const labManaged = isManagedLabWorkspace(workspace);
  return (
    <div className="wm-workspace-apps" aria-label={`${workspace.name} 的应用`}>
      <div className="wm-workspace-apps-head">
        <span>应用</span>
        <small>{applications.length > 0 ? `${applications.length} 个` : "暂无"}</small>
      </div>
      {applications.length > 0 ? (
        <div className="wm-workspace-apps-list">
          {applications.map(application => (
            <div className="wm-workspace-app-summary" key={applicationKey(application)}>
              <div className="wm-workspace-app-line">
                <strong>{application.name || "未命名应用"}</strong>
                <Badge tone={application.kind === "primary" ? "info" : "muted"}>
                  {application.kind === "primary" ? "主应用" : "附加应用"}
                </Badge>
                {labManaged && application.kind === "primary" && (
                  <Badge tone="muted" title="由 Lab 安装自动维护">只读映射</Badge>
                )}
                {application.id ? (
                  <code className="wm-logical-id" title={`应用标识：${application.id}`}>{application.id}</code>
                ) : (
                  <span className="wm-id-unset">未设置应用标识</span>
                )}
              </div>
              <ApplicationTargetsView targets={application.targets} compact />
            </div>
          ))}
        </div>
      ) : (
        <p className="settings-note">还没有应用。</p>
      )}
    </div>
  );
}
