import { useEffect, useMemo, useState } from "react";
import { Pencil, Play, Plus, RefreshCw, Trash2 } from "lucide-react";
import { Badge, Banner, Button, Dialog, Field } from "../../ui";
import { deviceName, deviceStatus } from "../../device-display";
import type { CasePlatform, DeviceLite } from "../cases/api";
import { deviceChoiceReason } from "../cases/DeviceChoices";
import {
  listDeviceGroups,
  removeDeviceGroup,
  saveDeviceGroup,
  type DeviceGroup,
} from "./device-groups";
import "./device-groups.css";

interface DeviceGroupsProps {
  devices: DeviceLite[];
  selected?: string[];
  platforms?: CasePlatform[];
  onApply?: (deviceIds: string[]) => void;
  className?: string;
  showHeading?: boolean;
}

interface AppliedGroup {
  name: string;
  deviceIds: string[];
  skipped: number;
}

function sameDeviceSet(left: string[], right: string[]) {
  if (left.length !== right.length) return false;
  const values = new Set(left);
  return right.every((deviceId) => values.has(deviceId));
}

function shortDeviceId(deviceId: string) {
  return deviceId.length > 14 ? `…${deviceId.slice(-12)}` : deviceId;
}

function groupError(cause: unknown) {
  return cause instanceof Error ? cause.message : "设备组合操作失败。";
}

export function DeviceGroups({
  devices,
  selected = [],
  platforms,
  onApply,
  className = "",
  showHeading = true,
}: DeviceGroupsProps) {
  const [groups, setGroups] = useState<DeviceGroup[]>([]);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [saveOpen, setSaveOpen] = useState(false);
  const [draftName, setDraftName] = useState("");
  const [draftIds, setDraftIds] = useState<string[]>([]);
  const [editingName, setEditingName] = useState("");
  const [draftError, setDraftError] = useState("");
  const [deleteTarget, setDeleteTarget] = useState<DeviceGroup>();
  const [deleteError, setDeleteError] = useState("");
  const [applied, setApplied] = useState<AppliedGroup>();

  const devicesById = useMemo(
    () => new Map(devices.map((device) => [device.deviceId, device])),
    [devices],
  );

  useEffect(() => {
    void load();
  }, []);

  async function load() {
    setLoading(true);
    setError("");
    try {
      setGroups(await listDeviceGroups());
    } catch (cause) {
      setError(groupError(cause));
    } finally {
      setLoading(false);
    }
  }

  function availability(group: DeviceGroup) {
    const present = group.deviceIds.flatMap((deviceId) => {
      const device = devicesById.get(deviceId);
      return device ? [{ deviceId, device }] : [];
    });
    const missing = group.deviceIds.filter(
      (deviceId) => !devicesById.has(deviceId),
    );
    const usable = present.filter(
      ({ device }) => !deviceChoiceReason(device, platforms),
    );
    const blocked = present.filter(({ device }) =>
      Boolean(deviceChoiceReason(device, platforms)),
    );
    return {
      usableIds: usable.map(({ deviceId }) => deviceId),
      blocked,
      missing,
    };
  }

  function openSave(group?: DeviceGroup) {
    setEditingName(group?.name ?? "");
    setDraftName(group?.name ?? "");
    const original = group?.deviceIds ?? selected;
    setDraftIds(original.filter((deviceId) => devicesById.has(deviceId)));
    setDraftError("");
    setSaveOpen(true);
  }

  async function save() {
    const name = draftName.trim();
    if (!name) {
      setDraftError("请填写组合名称。");
      return;
    }
    if (!draftIds.length) {
      setDraftError("至少选择一台设备。");
      return;
    }
    setBusy(true);
    setDraftError("");
    try {
      setGroups(await saveDeviceGroup(name, draftIds));
      setSaveOpen(false);
      setNotice(`已保存组合「${name}」。`);
      if (applied?.name === editingName || applied?.name === name)
        setApplied(undefined);
    } catch (cause) {
      setDraftError(groupError(cause));
    } finally {
      setBusy(false);
    }
  }

  async function remove() {
    if (!deleteTarget || busy) return;
    setBusy(true);
    setError("");
    try {
      const removedName = deleteTarget.name;
      setGroups(await removeDeviceGroup(removedName));
      setDeleteTarget(undefined);
      setNotice(`已删除组合「${removedName}」。`);
      if (applied?.name === removedName) setApplied(undefined);
    } catch (cause) {
      setDeleteError(groupError(cause));
    } finally {
      setBusy(false);
    }
  }

  function apply(group: DeviceGroup) {
    if (!onApply) return;
    const next = availability(group);
    onApply(next.usableIds);
    setApplied({
      name: group.name,
      deviceIds: next.usableIds,
      skipped: next.blocked.length + next.missing.length,
    });
    setNotice("");
  }

  const currentlyApplied =
    applied && sameDeviceSet(selected, applied.deviceIds) ? applied : undefined;
  const editingMissing = editingName
    ? (groups
        .find((group) => group.name === editingName)
        ?.deviceIds.filter((deviceId) => !devicesById.has(deviceId)).length ??
      0)
    : 0;

  return (
    <section
      className={["device-groups", className].filter(Boolean).join(" ")}
      aria-label="设备组合"
    >
      <header className="device-groups-head">
        {showHeading ? (
          <div>
            <strong>常用设备组合</strong>
            <span>一次选择同一组设备，离线或缺失的设备会保留在组合中。</span>
          </div>
        ) : (
          <span />
        )}
        <div className="device-groups-head-actions">
          <Button
            size="sm"
            variant="ghost"
            icon={<RefreshCw size={15} strokeWidth={1.75} />}
            aria-label="刷新设备组合"
            title="刷新设备组合"
            disabled={loading || busy}
            onClick={() => void load()}
          />
          <Button
            size="sm"
            variant="secondary"
            icon={<Plus size={15} strokeWidth={1.75} />}
            disabled={busy}
            onClick={() => openSave()}
          >
            {selected.length ? "保存当前选择" : "新建组合"}
          </Button>
        </div>
      </header>

      {error && (
        <Banner tone="err">
          <span>{error}</span>
          <button
            type="button"
            className="device-groups-inline-action"
            onClick={() => void load()}
          >
            重试
          </button>
        </Banner>
      )}
      {notice && <Banner tone="ok">{notice}</Banner>}
      {currentlyApplied && (
        <p className="device-groups-applied" role="status">
          已应用「{currentlyApplied.name}」· {currentlyApplied.deviceIds.length}{" "}
          台
          {currentlyApplied.skipped
            ? `，跳过 ${currentlyApplied.skipped} 台当前不可用或未发现的设备`
            : ""}
        </p>
      )}

      {loading ? (
        <p className="device-groups-muted">正在读取设备组合…</p>
      ) : groups.length === 0 ? (
        <div className="device-groups-empty">
          <strong>还没有常用组合</strong>
          <span>选择多台设备后保存，下次运行可直接应用。</span>
        </div>
      ) : (
        <div className="device-groups-list">
          {groups.map((group) => {
            const state = availability(group);
            const unavailableCount =
              state.blocked.length + state.missing.length;
            return (
              <article className="device-group-card" key={group.name}>
                <div className="device-group-summary">
                  <div className="device-group-title">
                    <strong>{group.name}</strong>
                    <span>{group.deviceIds.length} 台设备</span>
                  </div>
                  <Badge tone={state.usableIds.length ? "ok" : "warn"}>
                    {state.usableIds.length
                      ? `可执行 ${state.usableIds.length}/${group.deviceIds.length}`
                      : "当前不可执行"}
                  </Badge>
                </div>

                {unavailableCount > 0 && (
                  <div className="device-group-unavailable">
                    <strong>当前不可用 {unavailableCount} 台</strong>
                    <span>
                      设备可能离线、未授权、未准备或已从设备清单移除。
                    </span>
                    <ul>
                      {state.blocked.slice(0, 3).map(({ deviceId, device }) => (
                        <li key={deviceId} title={deviceId}>
                          <code>{deviceName(device, deviceId)}</code>
                          <span>
                            {deviceChoiceReason(device, platforms) ||
                              deviceStatus(device).label}
                          </span>
                        </li>
                      ))}
                      {state.missing
                        .slice(0, Math.max(0, 3 - state.blocked.length))
                        .map((deviceId) => (
                          <li key={deviceId} title={deviceId}>
                            <code>{shortDeviceId(deviceId)}</code>
                            <span>未发现</span>
                          </li>
                        ))}
                    </ul>
                    {unavailableCount > 3 && (
                      <small>另有 {unavailableCount - 3} 台未展开</small>
                    )}
                  </div>
                )}

                <div className="device-group-actions">
                  {onApply && (
                    <Button
                      size="sm"
                      variant="secondary"
                      icon={<Play size={14} strokeWidth={1.75} />}
                      disabled={busy || state.usableIds.length === 0}
                      disabledReason={
                        state.usableIds.length
                          ? undefined
                          : "组合内没有当前可执行设备"
                      }
                      onClick={() => apply(group)}
                    >
                      应用
                    </Button>
                  )}
                  <Button
                    size="sm"
                    variant="ghost"
                    icon={<Pencil size={14} strokeWidth={1.75} />}
                    disabled={busy}
                    onClick={() => openSave(group)}
                  >
                    编辑
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    icon={<Trash2 size={14} strokeWidth={1.75} />}
                    disabled={busy}
                    onClick={() => {
                      setDeleteError("");
                      setDeleteTarget(group);
                    }}
                  >
                    删除
                  </Button>
                </div>
              </article>
            );
          })}
        </div>
      )}

      <Dialog
        open={saveOpen}
        onClose={() => {
          if (!busy) setSaveOpen(false);
        }}
        title={editingName ? "编辑设备组合" : "新建设备组合"}
        footer={
          <>
            <Button
              size="sm"
              disabled={busy}
              onClick={() => setSaveOpen(false)}
            >
              取消
            </Button>
            <Button
              size="sm"
              variant="primary"
              disabled={busy}
              onClick={() => void save()}
            >
              {busy ? "保存中…" : "保存"}
            </Button>
          </>
        }
      >
        <div className="device-group-form">
          <Field
            label="组合名称"
            hint={editingName ? "编辑时保留原名称。如需改名，请新建组合后删除旧组合。" : undefined}
            error={draftError}
          >
            <input
              className="device-group-input"
              value={draftName}
              maxLength={60}
              readOnly={Boolean(editingName)}
              autoFocus
              onChange={(event) => setDraftName(event.target.value)}
            />
          </Field>
          {editingMissing > 0 && (
            <Banner tone="warn">
              原组合中有 {editingMissing}{" "}
              台设备当前未发现。保存编辑后会从组合中移除这些设备。
            </Banner>
          )}
          <div className="device-group-device-field">
            <span>组合设备 · 已选 {draftIds.length} 台</span>
            {devices.length === 0 ? (
              <p className="device-groups-muted">当前没有可加入组合的设备。</p>
            ) : (
              <div className="device-group-device-list">
                {devices.map((device) => {
                  const checked = draftIds.includes(device.deviceId);
                  const state = deviceStatus(device);
                  return (
                    <label
                      className={
                        "device-group-device" + (checked ? " is-selected" : "")
                      }
                      key={device.deviceId}
                    >
                      <input
                        type="checkbox"
                        checked={checked}
                        onChange={() =>
                          setDraftIds((current) =>
                            checked
                              ? current.filter(
                                  (deviceId) => deviceId !== device.deviceId,
                                )
                              : [...current, device.deviceId],
                          )
                        }
                      />
                      <span>
                        <strong>{deviceName(device, device.deviceId)}</strong>
                        <small>{device.deviceId}</small>
                      </span>
                      <Badge tone={state.tone}>{state.label}</Badge>
                    </label>
                  );
                })}
              </div>
            )}
          </div>
        </div>
      </Dialog>

      <Dialog
        open={Boolean(deleteTarget)}
        onClose={() => {
          if (!busy) setDeleteTarget(undefined);
        }}
        title="删除设备组合"
        footer={
          <>
            <Button
              size="sm"
              disabled={busy}
              onClick={() => setDeleteTarget(undefined)}
            >
              取消
            </Button>
            <Button
              size="sm"
              variant="danger"
              disabled={busy}
              onClick={() => void remove()}
            >
              {busy ? "删除中…" : "删除"}
            </Button>
          </>
        }
      >
        <p className="device-groups-confirm">
          删除「{deleteTarget?.name}
          」？这只会移除组合，不会移除设备、工作区或运行记录。
        </p>
        {deleteError && <Banner tone="err">{deleteError}</Banner>}
      </Dialog>
    </section>
  );
}
