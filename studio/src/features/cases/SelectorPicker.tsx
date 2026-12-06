import { useEffect, useState } from "react";
import { Crosshair, RefreshCw } from "lucide-react";
import { Badge, Button, Drawer, Field, Skeleton } from "../../ui";
import { observeDevice, type DeviceObservation } from "../device/contracts";
import { deviceName } from "../../device-display";
import type { DeviceLite } from "./api";
import { DeviceShot } from "./DeviceShot";
import { nodeLabel, observedNodes, selectorJSON, type ObservedNode } from "./tree";

export function SelectorPicker({
  open,
  onClose,
  workspace,
  online,
  devices,
  stepLabel,
  onSelect,
}: {
  open: boolean;
  onClose: () => void;
  workspace: string;
  online: boolean;
  devices: DeviceLite[];
  stepLabel: string;
  onSelect: (target: string) => void;
}) {
  const [deviceId, setDeviceId] = useState(devices[0]?.deviceId ?? "");
  const [observation, setObservation] = useState<DeviceObservation>();
  const [selected, setSelected] = useState<ObservedNode>();
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!open) return;
    setSelected(undefined);
    setObservation(undefined);
    setError("");
    setDeviceId(current => devices.some(device => device.deviceId === current)
      ? current
      : devices[0]?.deviceId ?? "");
  }, [open, devices]);

  async function observe() {
    if (!deviceId || !workspace || !online || loading) return;
    setLoading(true);
    setError("");
    setSelected(undefined);
    try {
      setObservation(await observeDevice(workspace, deviceId, true));
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "读取界面失败");
      setObservation(undefined);
    } finally {
      setLoading(false);
    }
  }

  const nodes = observedNodes(observation?.tree);
  const target = selected ? selectorJSON(selected) : null;

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title="更换选择器"
      width={560}
      footer={
        <>
          <span className="case-footer-hint">{selected ? nodeLabel(selected) : stepLabel}</span>
          <Button variant="secondary" onClick={onClose}>取消</Button>
          <Button
            variant="primary"
            disabled={!target}
            disabledReason={!target ? "先点选一个元素" : undefined}
            onClick={() => {
              if (!target) return;
              onSelect(target);
              onClose();
            }}
          >使用该选择器</Button>
        </>
      }
    >
      <div className="case-drawer-stack">
        {devices.length ? (
          <Field label="设备">
            <select value={deviceId} onChange={event => setDeviceId(event.target.value)}>
              {devices.map(device => <option key={device.deviceId} value={device.deviceId}>{deviceName(device)}</option>)}
            </select>
          </Field>
        ) : <p className="case-muted-line">没有可用设备。请先在设备页连接或准备设备。</p>}
        <div className="case-inline-actions">
          <Button
            size="sm"
            variant="secondary"
            icon={<RefreshCw size={16} strokeWidth={1.75} />}
            disabled={!online || !deviceId || loading}
            disabledReason={!online ? "引擎未连接" : !deviceId ? "先选择设备" : undefined}
            onClick={() => void observe()}
          >{loading ? "读取中…" : "读取界面"}</Button>
          {observation?.appId && <Badge tone="muted">{observation.appId}</Badge>}
        </div>
        {error && <p className="case-error-text" role="alert">{error}</p>}
        {loading && <Skeleton lines={8} />}
        {!loading && observation && (
          <DeviceShot
            screenshot={observation.screenshot}
            appId={observation.appId}
            nodes={nodes}
            onPick={setSelected}
          />
        )}
        {!loading && !observation && !error && (
          <div className="case-picker-placeholder">
            <Crosshair size={24} strokeWidth={1.75} />
            <strong>读取设备画面后点选元素</strong>
            <p>点选后按 id 或文字生成。</p>
          </div>
        )}
        {selected && target && (
          <div className="case-selector-preview">
            <span>选择器</span>
            <code>{target}</code>
          </div>
        )}
      </div>
    </Drawer>
  );
}
