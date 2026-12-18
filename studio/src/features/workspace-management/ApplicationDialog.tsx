import { useState, type FormEvent } from "react";
import { ChevronDown, Lock } from "lucide-react";
import { call } from "../../bridge";
import type { Application } from "../../generated/protocol";
import { deviceKindLabel } from "../../device-display";
import type { WorkspaceView } from "../../studio-state";
import { Button, Dialog, Field, Input } from "../../ui";
import { ApplicationTargetsView } from "./ApplicationSummary";
import {
  applicationKey,
  DEVICE_KINDS,
  DEVICE_OVERRIDE_KEYS,
  friendlyError,
  hasPrimaryApplication,
  idConflict,
  isApplicationId,
  isManagedLabWorkspace,
  normalizedTargets,
  PLATFORMS,
  targetConflicts,
  type ApplicationExclusion,
  type WorkspaceApplication,
} from "./app-management";

export type ApplicationDialogMode =
  | { kind: "add"; workspace: WorkspaceView }
  | { kind: "primary"; workspace: WorkspaceView }
  | { kind: "additional"; workspace: WorkspaceView; application: Application };

type ApplicationDialogProps = {
  mode: ApplicationDialogMode;
  online: boolean;
  onClose: () => void;
  onSaved: (message: string) => void;
  onOpenExisting: (workspace: WorkspaceView, application: WorkspaceApplication) => void;
  refreshWorkspaces: () => Promise<void>;
};

function LockedLabApplicationDialog({
  workspace,
  onClose,
}: {
  workspace: WorkspaceView;
  onClose: () => void;
}) {
  return (
    <Dialog
      open
      onClose={onClose}
      title="主应用映射只读"
      footer={<Button variant="secondary" onClick={onClose}>关闭</Button>}
    >
      <div className="wm-readonly-dialog">
        <div className="wm-callout wm-readonly-note" role="note">
          <Lock size={15} strokeWidth={1.8} aria-hidden="true" />
          <span>
            这是托管 Lab 工作区。主应用「{workspace.name}」的应用标识与各平台映射由 Lab 安装自动维护，
            Studio 不允许手动修改。需要安装或更新平台时，请回到 Lab 首页操作。
          </span>
        </div>
        <dl className="wm-readonly-fields">
          <div>
            <dt>应用名称</dt>
            <dd>{workspace.name}</dd>
          </div>
          <div>
            <dt>应用标识</dt>
            <dd><code>{workspace.appId?.trim() || "—"}</code></dd>
          </div>
        </dl>
        <ApplicationTargetsView targets={normalizedTargets(workspace.apps ?? {})} />
      </div>
    </Dialog>
  );
}

export function ApplicationDialog(props: ApplicationDialogProps) {
  if (props.mode.kind === "primary" && isManagedLabWorkspace(props.mode.workspace)) {
    return <LockedLabApplicationDialog workspace={props.mode.workspace} onClose={props.onClose} />;
  }
  return <EditableApplicationDialog {...props} />;
}

function EditableApplicationDialog({
  mode,
  online,
  onClose,
  onSaved,
  onOpenExisting,
  refreshWorkspaces,
}: ApplicationDialogProps) {
  const workspace = mode.workspace;
  const isAdd = mode.kind === "add";
  const isPrimary = mode.kind === "primary";
  const primaryExists = isPrimary && hasPrimaryApplication(workspace);
  const currentApplication = mode.kind === "additional" ? mode.application : undefined;
  const baseTargets = isPrimary
    ? workspace.apps ?? {}
    : currentApplication?.targets ?? {};
  const [name, setName] = useState(
    isAdd ? "" : isPrimary ? workspace.name : currentApplication?.name ?? "",
  );
  const [applicationId, setApplicationId] = useState(
    isAdd ? "" : isPrimary ? workspace.appId ?? "" : currentApplication?.id ?? "",
  );
  const [targetsDraft, setTargetsDraft] = useState<Record<string, string>>(() => ({ ...baseTargets }));
  const [showOverrides, setShowOverrides] = useState(
    () => DEVICE_OVERRIDE_KEYS.some(key => Boolean(baseTargets[key]?.trim())),
  );
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");
  const exclusion: ApplicationExclusion | undefined = isPrimary
    ? { kind: "primary" }
    : currentApplication
      ? { kind: "additional", id: currentApplication.id }
      : undefined;
  const normalizedId = applicationId.trim();
  const targets = normalizedTargets(targetsDraft);
  const idInvalid = Boolean(normalizedId) && !isApplicationId(normalizedId);
  const duplicateId = idConflict(workspace, normalizedId, exclusion);
  const conflicts = targetConflicts(workspace, targets, exclusion);
  const conflictingApplications = [...new Map(
    [
      ...(duplicateId ? [duplicateId] : []),
      ...conflicts.map(conflict => conflict.application),
    ].map(application => [applicationKey(application), application]),
  ).values()];
  const requiresId = !isPrimary;
  const targetsEmpty = Object.keys(targets).length === 0;
  const requiresTargets = !isPrimary;
  const overrideCount = DEVICE_OVERRIDE_KEYS.filter(key => Boolean(targetsDraft[key]?.trim())).length;
  const canSubmit = online
    && !submitting
    && Boolean(name.trim())
    && (!requiresTargets || !targetsEmpty)
    && !idInvalid
    && (!requiresId || Boolean(normalizedId))
    && !duplicateId
    && conflicts.length === 0;
  const disabledReason = !online
    ? "引擎未连接"
    : submitting
      ? "正在保存"
      : !name.trim()
        ? "请填写应用名称"
        : requiresId && !normalizedId
          ? "请填写应用标识"
          : idInvalid
            ? "应用标识格式无效"
            : duplicateId
              ? "应用标识已被当前工作区使用"
              : requiresTargets && targetsEmpty
                ? "请至少填写一个平台包名"
                : conflicts.length > 0
                  ? "包名已被当前工作区的其他应用注册"
                  : undefined;
  const title = isAdd
    ? "添加应用"
    : isPrimary
      ? primaryExists ? "编辑主应用" : "配置主应用"
      : "编辑应用";
  const submitLabel = isAdd
    ? "添加应用"
    : isPrimary && !primaryExists
      ? "保存主应用"
      : "保存更改";

  function close() {
    if (!submitting) onClose();
  }

  function targetField(key: string, label: string) {
    return (
      <Field label={label} key={key}>
        <Input
          value={targetsDraft[key] ?? ""}
          placeholder="com.example.app"
          spellCheck={false}
          autoCapitalize="none"
          disabled={!online || submitting}
          onChange={event => {
            const value = event.target.value;
            setTargetsDraft(current => ({ ...current, [key]: value }));
            setError("");
          }}
        />
      </Field>
    );
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!canSubmit) return;
    setSubmitting(true);
    setError("");
    let updated = false;
    try {
      if (mode.kind === "add") {
        await call("workspace.update", "", {
          workspaceId: workspace.workspaceId,
          applications: [
            ...(workspace.applications ?? []),
            { id: normalizedId, name: name.trim(), targets },
          ],
        });
      } else if (mode.kind === "additional") {
        const nextApplications = [...(workspace.applications ?? [])];
        const index = nextApplications.findIndex(item => item.id === mode.application.id);
        if (index < 0) throw new Error("APPLICATION_NOT_FOUND");
        nextApplications[index] = { id: normalizedId, name: name.trim(), targets };
        await call("workspace.update", "", {
          workspaceId: workspace.workspaceId,
          applications: nextApplications,
        });
      } else {
        await call("workspace.update", "", {
          workspaceId: workspace.workspaceId,
          name: name.trim(),
          appId: normalizedId,
          apps: targets,
        });
      }
      updated = true;
      await refreshWorkspaces();
      onSaved(
        isAdd
          ? `已向工作区「${workspace.name}」添加应用「${name.trim()}」`
          : isPrimary
            ? `已保存主应用「${name.trim()}」`
            : `已保存应用「${name.trim()}」`,
      );
    } catch (reason) {
      setError(updated
        ? "应用已保存，但列表刷新失败，请关闭后点击刷新。"
        : `保存应用失败 · ${friendlyError(reason, "请检查应用配置。")}`);
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <Dialog
      open
      onClose={close}
      title={title}
      footer={
        <>
          <Button variant="secondary" disabled={submitting} onClick={close}>取消</Button>
          <Button
            variant="primary"
            type="submit"
            form="application-dialog-form"
            disabled={Boolean(disabledReason)}
            disabledReason={disabledReason}
          >
            {submitting ? "保存中…" : submitLabel}
          </Button>
        </>
      }
    >
      <form
        id="application-dialog-form"
        className="settings-form wm-app-dialog"
        onSubmit={event => void submit(event)}
      >
        <p className="wm-callout">
          所属工作区「{workspace.name}」· 目录 <code>{workspace.root}</code>。
          {isAdd
            ? "新应用会追加到当前工作区的应用列表，不会新建工作区或移动目录。"
            : "应用配置不会移动工作区目录。"}
        </p>
        <Field
          label="应用名称"
          hint={isPrimary
            ? "主应用显示名称与工作区名称同步，保存后会一起更新。"
            : "用于应用清单、用例和运行记录。"}
        >
          <Input
            value={name}
            placeholder="例如：商城"
            disabled={!online || submitting}
            autoFocus
            onChange={event => {
              setName(event.target.value);
              setError("");
            }}
          />
        </Field>
        <Field
          label="应用标识"
          hint={isPrimary
            ? "可选。简短稳定的逻辑标识，用于用例包与跨平台引用，不会用包名代替。支持小写字母、数字、点、短横线和下划线。"
            : "必填。简短稳定的逻辑标识，用于用例包与跨平台引用，不会用包名代替。支持小写字母、数字、点、短横线和下划线。"}
          error={idInvalid ? "仅支持小写字母、数字、点、短横线和下划线，并以字母或数字开头。" : undefined}
        >
          <Input
            value={applicationId}
            placeholder="例如：shop"
            spellCheck={false}
            autoCapitalize="none"
            disabled={!online || submitting}
            invalid={idInvalid}
            onChange={event => {
              setApplicationId(event.target.value);
              setError("");
            }}
          />
        </Field>
        <div className="wm-subsection-head">
          <div>
            <h4>三端包名</h4>
            <p className="settings-note">
              {isPrimary
                ? "按平台填写默认包名或 Bundle ID，可先留空稍后配置；设备类型覆盖优先于平台默认值。"
                : "按平台填写包名或 Bundle ID，至少填写一个平台；设备类型覆盖优先于平台默认值。"}
            </p>
          </div>
        </div>
        {PLATFORMS.map(platform => targetField(platform.id, platform.fieldLabel))}
        <div className="wm-overrides">
          <button
            type="button"
            className="wm-overrides-toggle"
            aria-expanded={showOverrides}
            onClick={() => setShowOverrides(current => !current)}
          >
            <ChevronDown size={15} strokeWidth={1.8} className={showOverrides ? "is-open" : ""} aria-hidden="true" />
            <span>设备类型覆盖</span>
            <small>{overrideCount > 0 ? `已配置 ${overrideCount} 项` : "真机与模拟器使用不同包名时展开设置"}</small>
          </button>
          {showOverrides && (
            <div className="wm-overrides-body">
              <p className="settings-note">设备类型单独设置优先于平台默认值，留空后回退到平台默认值。</p>
              <div className="wm-overrides-grid">
                {PLATFORMS.flatMap(platform =>
                  DEVICE_KINDS.map(kind =>
                    targetField(
                      `${platform.id}:${kind.id}`,
                      `${platform.label}（${deviceKindLabel(kind.id)}）`,
                    ),
                  ),
                )}
              </div>
            </div>
          )}
        </div>
        {conflictingApplications.length > 0 && (
          <div className="wm-duplicate" role="status">
            <div className="wm-duplicate-copy">
              <strong>
                {duplicateId && conflicts.length > 0
                  ? "应用标识或包名已在本工作区使用"
                  : duplicateId
                    ? "应用标识已在本工作区使用"
                    : "包名已在本工作区使用"}
              </strong>
              <p>同一工作区内按逻辑标识和平台包名区分应用。请直接编辑已有应用，或修改后继续。</p>
              <ul>
                {duplicateId && (
                  <li>
                    应用标识 <code>{normalizedId}</code> 已属于「{duplicateId.name || "未命名应用"}」
                  </li>
                )}
                {conflicts.map(conflict => (
                  <li key={`${applicationKey(conflict.application)}:${conflict.platform}:${conflict.targetKey}:${conflict.value}`}>
                    {PLATFORMS.find(platform => platform.id === conflict.platform)?.label ?? conflict.platform}
                    {" · "}
                    <code>{conflict.value}</code> 已属于「{conflict.application.name || "未命名应用"}」
                  </li>
                ))}
              </ul>
            </div>
            <div className="wm-duplicate-actions">
              {conflictingApplications.map((application, index) => (
                <Button
                  key={applicationKey(application)}
                  type="button"
                  variant={index === 0 ? "primary" : "secondary"}
                  onClick={() => onOpenExisting(workspace, application)}
                >
                  打开「{application.name || "未命名应用"}」
                </Button>
              ))}
            </div>
          </div>
        )}
        {error && <span className="ui-field-error" role="alert">{error}</span>}
      </form>
    </Dialog>
  );
}
