import { useEffect, useMemo, useState } from "react";
import { Search } from "lucide-react";
import { useStudio } from "../StudioContext";
import {
  type CaseSummary,
  type DeviceLike,
  caseFileName,
  deviceName,
  listCases,
  useRunStarter,
} from "../run-submission";
import { deviceStatus, deviceSummaryLine, platformLabel } from "../device-display";
import { Badge, Button, Drawer, EmptyState, Field, Input, Select, Skeleton, StatusDot } from "../ui";

interface RunLauncherProps {
  open: boolean;
  onClose: () => void;
  onStarted?: (runId: string) => void;
}

function casePlatforms(caseItem: CaseSummary) {
  return (caseItem.platforms ?? []).map(value => value.split(/[.:]/)[0]);
}

export function RunLauncher({
  open,
  onClose,
  onStarted,
}: RunLauncherProps) {
  const { workspace, devices, online, setPage, navigate } = useStudio();
  const [cases, setCases] = useState<CaseSummary[]>([]);
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [query, setQuery] = useState("");
  const [selectedCases, setSelectedCases] = useState<string[]>([]);
  const [selectedDevices, setSelectedDevices] = useState<string[]>([]);
  const [repeat, setRepeat] = useState("1");
  const [order, setOrder] = useState<"sequential" | "random">("sequential");
  const [seed, setSeed] = useState("");
  const [scene, setScene] = useState("");
  const starter = useRunStarter(workspace, runId => {
    onStarted?.(runId);
    onClose();
    setPage("runs");
  });
  const deviceList = devices as unknown as DeviceLike[];

  useEffect(() => {
    if (!open || !workspace || !online) return;
    let active = true;
    setLoading(true);
    setLoadError("");
    void listCases(workspace)
      .then(value => active && setCases(value))
      .catch(reason => active && setLoadError(reason instanceof Error ? reason.message : "用例列表读取失败"))
      .finally(() => active && setLoading(false));
    return () => {
      active = false;
    };
  }, [open, workspace, online]);

  useEffect(() => {
    if (!open) return;
    setQuery("");
    starter.clearError();
    setSelectedCases([]);
    setSelectedDevices([]);
    setRepeat("1");
    setOrder("sequential");
    setSeed("");
    setScene("");
  }, [open]);

  const selectedCaseItems = useMemo(
    () => cases.filter(item => selectedCases.includes(item.path)),
    [cases, selectedCases],
  );
  const requiredPlatforms = useMemo(
    () => [...new Set(selectedCaseItems.flatMap(casePlatforms))],
    [selectedCaseItems],
  );
  const filteredCases = cases.filter(item => {
    const needle = query.trim().toLowerCase();
    return !needle || (item.title + " " + item.path).toLowerCase().includes(needle);
  });
  const selectedDeviceItems = deviceList.filter(device => selectedDevices.includes(device.deviceId));
  const seedText = seed.trim();
  const seedValue = /^\d+$/.test(seedText) ? Number.parseInt(seedText, 10) : undefined;
  const seedInvalid = order === "random" && seedText !== "" && (!Number.isSafeInteger(seedValue) || (seedValue ?? -1) < 0);
  const unavailable = !workspace
    ? "先选择工作区"
    : !online
      ? "引擎未连接"
      : starter.busy
        ? "正在提交"
        : seedInvalid
          ? "随机种子要是非负整数"
          : !selectedCaseItems.length
            ? "先选用例"
            : !selectedDeviceItems.length
              ? "先选设备"
              : "";

  function toggleCase(path: string, checked: boolean) {
    const next = checked
      ? [...selectedCases, path]
      : selectedCases.filter(value => value !== path);
    setSelectedCases(next);
    const nextCases = cases.filter(item => next.includes(item.path));
    const platforms = [...new Set(nextCases.flatMap(casePlatforms))];
    if (platforms.length) {
      setSelectedDevices(current => current.filter(id => {
        const device = deviceList.find(item => item.deviceId === id);
        return !!device && platforms.includes(device.platform ?? "");
      }));
    }
  }

  function toggleDevice(id: string, checked: boolean) {
    setSelectedDevices(current => checked
      ? [...current, id]
      : current.filter(value => value !== id));
  }

  function start() {
    if (unavailable) return;
    const count = Number.parseInt(repeat, 10);
    void starter.start({
      cases: selectedCases,
      deviceIds: selectedDevices,
      kind: "run",
      ...(Number.isSafeInteger(count) && count > 1 ? { repeat: count } : {}),
      ...(order === "random" ? { order } : {}),
      ...(order === "random" && seedValue !== undefined ? { seed: seedValue } : {}),
      ...(scene.trim() ? { scene: scene.trim() } : {}),
    });
  }

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title="新建运行"
      width={640}
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>取消</Button>
          <Button
            variant="primary"
            disabled={starter.busy}
            disabledReason={unavailable || undefined}
            onClick={start}
          >
            {starter.busy ? "…" : `开始运行（${selectedCaseItems.length} 个用例 × ${selectedDeviceItems.length} 台设备）`}
          </Button>
        </>
      }
    >
      <div className="s4-launcher">
        <label className="s4-search">
          <Search size={14} strokeWidth={1.75} aria-hidden="true" />
          <input
            value={query}
            onChange={event => setQuery(event.target.value)}
            placeholder="搜索用例"
            aria-label="搜索用例"
          />
        </label>

        <section className="s4-launcher-section">
          <div className="s4-launcher-heading">
            <h3>用例</h3>
            <span>{selectedCases.length} 已选</span>
          </div>
          {loading ? (
            <Skeleton lines={5} />
          ) : loadError ? (
            <p className="s4-inline-error" role="alert">{loadError}</p>
          ) : filteredCases.length ? (
            <div className="s4-pick-list">
              {filteredCases.map(item => (
                <label className="s4-pick-row" key={item.path}>
                  <input
                    type="checkbox"
                    checked={selectedCases.includes(item.path)}
                    onChange={event => toggleCase(item.path, event.target.checked)}
                  />
                  <span className="s4-pick-copy">
                    <strong>{item.title || caseFileName(item.path)}</strong>
                    <small>{item.path}</small>
                  </span>
                  {item.verified && <Badge tone="ok">已验证</Badge>}
                </label>
              ))}
            </div>
          ) : (
            <EmptyState
              title="没有用例"
              description="在用例页新建或导入一条 .vilox.ts 用例。"
            />
          )}
        </section>

        <section className="s4-launcher-section">
          <div className="s4-launcher-heading">
            <h3>设备</h3>
            <span>{selectedDevices.length} 已选</span>
          </div>
          {deviceList.length ? (
            <div className="s4-pick-list">
              {deviceList.map(device => {
                const state = deviceStatus(device);
                const platformMismatch = requiredPlatforms.length > 0 && !requiredPlatforms.includes(device.platform ?? "");
                const reason = state.reason || (platformMismatch ? `所选用例只跑 ${requiredPlatforms.map(platformLabel).join(" / ")}` : "");
                const disabled = !state.selectable || platformMismatch;
                if (!platformMismatch && device.state === "needsPrepare" && device.connection !== "offline") {
                  return (
                    <div className="s4-pick-row" key={device.deviceId}>
                      <span className="s4-pick-copy">
                        <strong>{deviceName(device.deviceId, deviceList)}</strong>
                        <small>{deviceSummaryLine(device)}</small>
                      </span>
                      <Button variant="secondary" size="sm" onClick={() => {
                        onClose();
                        navigate("devices", { deviceId: device.deviceId });
                      }}>前往准备设备</Button>
                    </div>
                  );
                }
                return (
                  <label
                    className={"s4-pick-row" + (disabled ? " is-disabled" : "")}
                    key={device.deviceId}
                  >
                    <input
                      type="checkbox"
                      checked={selectedDevices.includes(device.deviceId)}
                      disabled={disabled}
                      onChange={event => toggleDevice(device.deviceId, event.target.checked)}
                    />
                    <span className="s4-pick-copy">
                      <strong>{deviceName(device.deviceId, deviceList)}</strong>
                      <small>
                        {deviceSummaryLine(device)}
                        {device.occupiedBy ? ` · ${device.occupiedBy}` : ""}
                      </small>
                      {reason && <small className="s4-pick-reason">{reason}</small>}
                    </span>
                    <StatusDot tone={state.tone} label={state.label} />
                  </label>
                );
              })}
            </div>
          ) : (
            <EmptyState
              title="没有在线设备"
              description="连接手机或启动模拟器后会出现在这里。"
            />
          )}
        </section>

        <details className="s4-advanced">
          <summary>高级选项</summary>
          <div className="s4-advanced-grid">
            <Field label="重复次数" hint="同一运行内每条用例重复执行的次数。">
              <Input
                type="number"
                min={1}
                max={20}
                value={repeat}
                onChange={event => setRepeat(event.target.value)}
              />
            </Field>
            <Field label="用例顺序" hint="每台设备按自己的队列执行，设备之间并发；随机只打乱设备内先后。">
              <Select value={order} onChange={event => setOrder(event.target.value as "sequential" | "random")}>
                <option value="sequential">设备内顺序</option>
                <option value="random">设备内随机</option>
              </Select>
            </Field>
            {order === "random" && (
              <Field label="随机种子" hint="留空自动用运行 ID 派生。">
                <Input
                  type="number"
                  min={0}
                  value={seed}
                  onChange={event => setSeed(event.target.value)}
                  placeholder="自动"
                />
              </Field>
            )}
            <Field label="Mock 场景" hint="留空使用当前场景。">
              <Input
                value={scene}
                onChange={event => setScene(event.target.value)}
                placeholder="当前场景"
              />
            </Field>
          </div>
        </details>

        {starter.error && <p className="s4-inline-error" role="alert">{starter.error}</p>}
      </div>
    </Drawer>
  );
}
