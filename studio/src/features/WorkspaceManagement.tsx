import { useState } from "react";
import { call } from "../bridge";
import { deviceKindLabel, deviceName, deviceStatus, deviceSummaryLine } from "../device-display";
import { useStudio } from "../StudioContext";
import type { WorkspaceView } from "../studio-state";
import { Button, Dialog, Field, Input, Select, toast } from "../ui";
import { CaptureHosts } from "./settings/CaptureHosts";

const PLATFORMS = [
  { id: "android", label: "Android 包名" },
  { id: "ios", label: "iOS Bundle ID" },
  { id: "harmony", label: "HarmonyOS 包名" },
] as const;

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
    <div className="settings-form">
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
        {selected && (
          <p className="settings-note">
            {prepare ? "在设备页点「准备设备」，再按需从「App」面板安装应用。" : "在设备页的「App」面板查看或安装应用，在「我的用例」导入或运行用例。"}
          </p>
        )}
      </div>
    </div>
  );
}

function WorkspaceForm({ info }: { info: WorkspaceView }) {
  const { online, busy, navigate, workspaces, workspace, chooseWorkspace, refreshWorkspaces } = useStudio();
  const [draftName, setDraftName] = useState<string>();
  const [edits, setEdits] = useState<Record<string, string>>({});
  const [saving, setSaving] = useState(false);
  const [removing, setRemoving] = useState(false);
  const [removeBusy, setRemoveBusy] = useState(false);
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
  const removable = workspaces.length > 1;

  async function removeWorkspace() {
    if (!online || removeBusy || !removable) return;
    setRemoveBusy(true);
    setError("");
    try {
      await call("workspace.remove", "", { workspaceId: info.workspaceId });
      const remaining = workspaces.filter(item => item.workspaceId !== info.workspaceId);
      if (workspace === info.workspaceId && remaining[0]) chooseWorkspace(remaining[0].workspaceId);
      await refreshWorkspaces();
      setRemoving(false);
      toast(`已移除工作区「${info.name}」`, "ok");
    } catch (reason) {
      const message = reason instanceof Error ? reason.message : String(reason);
      setError(message.includes("WORKSPACE_BUSY") ? "请先结束当前工作区的运行、抓包、录制或任务。" : `移除工作区失败 · ${message}`);
    } finally {
      setRemoveBusy(false);
    }
  }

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
      const message = reason instanceof Error ? reason.message : String(reason);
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
    <section className="settings-section" aria-label="工作区">
      <h3>工作区</h3>
      {info.exampleCase && (
        <p className="settings-note">当前是示例工作区。测试自己的 App 时，请从左上角选择或新建工作区。</p>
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
        <Field label="目录" hint="用例、Mock 和运行记录保存在此目录。">
          <Input value={info.root} readOnly />
        </Field>
        <div className="settings-section-head">
          <div>
            <h3>被测 App</h3>
            <p className="settings-note">只填写要测试的平台。已安装应用的 ID 可在设备页的「App」面板查看。</p>
          </div>
        </div>
        {PLATFORMS.map(platform => appField(platform.id, platform.label))}
        {overrides.length > 0 && (
          <>
            <p className="settings-note">以下设备类型优先使用单独设置的 ID，留空后使用平台默认值。</p>
            {overrides}
          </>
        )}
        {error && <span className="ui-field-error" role="alert">{error}</span>}
        <div className="settings-actions">
          <Button type="submit" variant={dirty ? "primary" : "secondary"} disabled={!canSave}>
            {saving ? "保存中…" : "保存工作区"}
          </Button>
          <Button
            type="button"
            variant="danger"
            disabled={!online || saving || removeBusy || !removable}
            disabledReason={!removable ? "至少保留一个工作区" : undefined}
            onClick={() => { setError(""); setRemoving(true); }}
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
      <Dialog
        open={removing}
        onClose={() => { if (!removeBusy) setRemoving(false); }}
        title="移除工作区"
        footer={
          <>
            <Button variant="secondary" disabled={removeBusy} onClick={() => setRemoving(false)}>取消</Button>
            <Button variant="danger" disabled={removeBusy} onClick={() => void removeWorkspace()}>
              {removeBusy ? "移除中…" : "移除"}
            </Button>
          </>
        }
      >
        {error && <p role="alert">{error}</p>}
        <p>移除工作区“{info.name}”的 Vilox 配置和会话状态？项目目录、用例、Mock 和运行记录会保留在 {info.root}。</p>
      </Dialog>
    </section>
  );
}

export function WorkspaceManagement() {
  const { online, workspaceInfo } = useStudio();
  if (!workspaceInfo) {
    return (
      <section className="settings-section">
        <p className="settings-note">{online ? "请从左上角选择或新建工作区。" : "连接引擎后可设置工作区。"}</p>
      </section>
    );
  }
  return (
    <>
      <WorkspaceForm key={workspaceInfo.workspaceId} info={workspaceInfo} />
      <CaptureHosts />
    </>
  );
}
