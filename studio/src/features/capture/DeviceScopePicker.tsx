import { useEffect, useRef, useState } from "react";
import { ChevronDown, MonitorSmartphone, X } from "lucide-react";
import type { DeviceView } from "../../studio-state";
import { captureCALabel, connectionLabel, deviceKindLabel, deviceName, deviceStatus, platformLabel } from "../../device-display";
import { StatusDot, toast } from "../../ui";

const PLATFORM_ORDER = ["android", "ios", "harmony"];

type Props = {
  devices: DeviceView[];
  selectedId: string;
  sessions: Record<string, string>;
  errors: Record<string, string>;
  busyDeviceIds: string[];
  captureReady: boolean;
  onSelect: (deviceId: string) => void;
  onStart: (deviceIds: string[]) => void;
  onStop: (deviceIds: string[]) => void;
};

function groups(devices: DeviceView[]) {
  const known = PLATFORM_ORDER
    .map(platform => ({
      platform,
      label: platformLabel(platform),
      devices: devices.filter(device => device.platform === platform),
    }))
    .filter(group => group.devices.length);
  const other = devices.filter(device => !PLATFORM_ORDER.includes(device.platform));
  if (other.length) known.push({ platform: "", label: "其他", devices: other });
  return known;
}

export function DeviceScopePicker({
  devices,
  selectedId,
  sessions,
  errors,
  busyDeviceIds,
  captureReady,
  onSelect,
  onStart,
  onStop,
}: Props) {
  const [open, setOpen] = useState(false);
  const root = useRef<HTMLDivElement>(null);
  const selected = devices.find(device => device.deviceId === selectedId);
  const activeCount = devices.filter(device => sessions[device.deviceId]).length;
  const onlineCount = devices.filter(device => device.connection !== "offline").length;
  const selectedProxy = selected ? sessions[selected.deviceId] : "";
  const selectedState = selected ? deviceStatus(selected) : null;
  const triggerTone = selectedProxy ? "info" : selectedState?.tone ?? "muted";
  const triggerLabel = selected ? deviceName(selected) : "全部设备";
  const triggerDetail = selected
    ? selectedProxy
      ? `抓包中 ${selectedProxy}`
      : `${platformLabel(selected.platform)} · ${deviceKindLabel(selected.kind)} · ${connectionLabel(selected.connection)}`
    : `${onlineCount} 台在线 · ${activeCount} 台抓包中`;

  useEffect(() => {
    if (!open) return;
    function closeOnPointer(event: PointerEvent) {
      if (!root.current?.contains(event.target as Node)) setOpen(false);
    }
    function closeOnEscape(event: KeyboardEvent) {
      if (event.key === "Escape") setOpen(false);
    }
    document.addEventListener("pointerdown", closeOnPointer);
    document.addEventListener("keydown", closeOnEscape);
    return () => {
      document.removeEventListener("pointerdown", closeOnPointer);
      document.removeEventListener("keydown", closeOnEscape);
    };
  }, [open]);

  function choose(deviceId: string) {
    onSelect(deviceId);
    setOpen(false);
  }

  function copyProxy(proxy: string) {
    void navigator.clipboard.writeText(proxy).then(
      () => toast("已复制代理地址", "ok"),
      () => toast("复制失败", "err"),
    );
  }

  return (
    <div className="capture-scope" ref={root}>
      <button
        type="button"
        className={"capture-scope-trigger" + (selected ? " is-selected" : "")}
        aria-haspopup="dialog"
        aria-expanded={open}
        onClick={() => setOpen(value => !value)}
      >
        <MonitorSmartphone size={14} strokeWidth={1.75} />
        <span className="capture-scope-trigger-copy">
          <strong>{triggerLabel}</strong>
          <small>{triggerDetail}</small>
        </span>
        <StatusDot tone={triggerTone} label={selectedProxy ? "抓包中" : selectedState?.label ?? "范围"} />
        <ChevronDown size={13} strokeWidth={1.75} />
      </button>
      {open && (
        <div className="capture-scope-popover" role="dialog" aria-label="设备范围">
          <header>
            <div>
              <strong>设备范围</strong>
              <span>筛选只影响列表；开始或停止才改变设备抓包。</span>
            </div>
            <button type="button" className="mock-icon-button" aria-label="关闭设备范围" onClick={() => setOpen(false)}>
              <X size={14} strokeWidth={1.75} />
            </button>
          </header>
          <button
            type="button"
            className={"capture-scope-all" + (!selected ? " is-selected" : "")}
            aria-pressed={!selected}
            onClick={() => choose("")}
          >
            <span>
              <strong>全部设备</strong>
              <small>{onlineCount} 台在线 · {activeCount} 台抓包中</small>
            </span>
            <span className="capture-scope-count">{devices.length}</span>
          </button>
          {groups(devices).map(group => (
            <section className="capture-scope-group" key={group.platform || "other"}>
              <h3>{group.label}</h3>
              {group.devices.map(device => {
                const status = deviceStatus(device);
                const proxy = sessions[device.deviceId];
                const error = errors[device.deviceId];
                const busy = busyDeviceIds.includes(device.deviceId);
                const online = device.connection !== "offline";
                return (
                  <div className={"capture-scope-device" + (device.deviceId === selectedId ? " is-selected" : "")} key={device.deviceId}>
                    <button
                      type="button"
                      className="capture-scope-select"
                      aria-pressed={device.deviceId === selectedId}
                      onClick={() => choose(device.deviceId)}
                    >
                      <StatusDot
                        tone={proxy ? "info" : status.tone}
                        label={proxy ? "抓包中" : status.label}
                        title={proxy ? `抓包中 ${proxy}` : status.detail}
                      />
                      <span className="capture-scope-device-copy">
                        <strong>{deviceName(device)}</strong>
                        <small>
                          {deviceKindLabel(device.kind)} · {connectionLabel(device.connection)} · CA {captureCALabel(device.ca)}
                        </small>
                        {status.detail && status.selectable === false ? <small>{status.detail}</small> : null}
                      </span>
                    </button>
                    <div className="capture-scope-actions">
                      {proxy ? (
                        <button type="button" className="mock-proxy-chip" title="复制代理地址" onClick={() => copyProxy(proxy)}>
                          {proxy}
                        </button>
                      ) : null}
                      {proxy || online ? (
                        <button
                          type="button"
                          className="capture-device-action"
                          disabled={busy || !captureReady}
                          onClick={() => proxy ? onStop([device.deviceId]) : onStart([device.deviceId])}
                        >
                          {busy ? "处理中..." : proxy ? "停止" : "开始"}
                        </button>
                      ) : null}
                    </div>
                    {error ? <p className="capture-scope-error" role="alert">{error}</p> : null}
                  </div>
                );
              })}
            </section>
          ))}
          {!devices.length ? <p className="capture-scope-empty">还没有可用设备。</p> : null}
        </div>
      )}
    </div>
  );
}
