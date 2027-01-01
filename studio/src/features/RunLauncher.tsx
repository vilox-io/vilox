import { PreflightReport, ReviewRunHistory } from "./PreflightReport";
import { useEffect, useMemo, useRef, useState } from "react";
import { Search, ShieldCheck } from "lucide-react";
import { useStudio } from "../StudioContext";
import {
  type CaseSummary,
  type DeviceLike,
  caseAppliesToDevice,
  caseFileName,
  caseRunSelector,
  deviceName,
  listCases,
  useRunSubmission,
} from "../run-submission";
import {
  deviceKindLabel,
  deviceStatus,
  deviceSummaryLine,
  platformLabel,
} from "../device-display";
import { Badge, Button, Drawer, EmptyState, Field, Input, Select, Skeleton, StatusDot } from "../ui";

import "../styles/runs.css";

interface RunLauncherProps {
  initialDeviceId?: string;
  open: boolean;
  onClose: () => void;
  onStarted?: () => void;
  onPrepare: (deviceId: string) => void;
}

const ALL_APPS = "all";
const PLATFORM_OPTIONS = ["android", "ios", "harmony"] as const;

function caseIdentity(item: CaseSummary) {
  return `${caseOwnerKey(item)}\u0000${caseAppKey(item)}\u0000${item.path}\u0000${item.testId ?? ""}`;
}

function caseOwnerKey(item: CaseSummary) {
  return item.workspaceId?.trim() ?? "";
}

function caseAppKey(item: CaseSummary) {
  return item.appId?.trim() || item.workspaceId?.trim() || "";
}

function caseAppName(item: CaseSummary) {
  return item.appName?.trim() || "未命名应用";
}

function caseSupportsPlatform(item: CaseSummary, platform: string) {
  const platforms = item.platforms ?? [];
  return !platform || platforms.length === 0 || platforms.includes(platform);
}

function caseConstraintLabel(item: CaseSummary) {
  const platforms = item.platforms ?? [];
  const runtimeKinds = item.runtimeKinds ?? [];
  const platformText = platforms.length
    ? platforms.map(platformLabel).join(" / ")
    : "全部平台";
  const runtimeText = runtimeKinds.length
    ? runtimeKinds.map(deviceKindLabel).join(" / ")
    : "不限设备类型";
  return `${platformText} · ${runtimeText}`;
}

function deviceCompatibilityReason(cases: CaseSummary[], device: DeviceLike) {
  if (!cases.length || cases.some(item => caseAppliesToDevice(item, device))) return "";
  const platformMatches = cases.some(item => {
    const platforms = item.platforms ?? [];
    return platforms.length === 0 || platforms.includes(device.platform);
  });
  if (!platformMatches) return `所选用例不支持 ${platformLabel(device.platform)}`;
  return device.kind === "unknown"
    ? "所选用例不适用于当前设备类型"
    : `所选用例不适用于${deviceKindLabel(device.kind)}`;
}

function caseDeviceCompatibilityReason(item: CaseSummary, devices: DeviceLike[]) {
  if (!devices.length || devices.some(device => caseAppliesToDevice(item, device))) return "";
  const platforms = item.platforms ?? [];
  const platformMatches = devices.some(device =>
    platforms.length === 0 || platforms.includes(device.platform)
  );
  return platformMatches
    ? "不适用于已选设备的类型"
    : "不适用于已选设备的平台";
}

export function RunLauncher({
  open,
  initialDeviceId,
  onClose,
  onStarted,
  onPrepare,
}: RunLauncherProps) {
  const { devices, online, navigate, workspace, workspaces, refreshRuns, page } = useStudio();
  const [cases, setCases] = useState<CaseSummary[]>([]);
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [appFilter, setAppFilter] = useState(ALL_APPS);
  const [platformFilter, setPlatformFilter] = useState("");
  const [query, setQuery] = useState("");
  const [selectedCases, setSelectedCases] = useState<string[]>([]);
  const [selectedDevices, setSelectedDevices] = useState(() => initialDeviceId
    ? [{ id: initialDeviceId, platform: devices.find(device => device.deviceId === initialDeviceId)?.platform }]
    : []);
  const [repeat, setRepeat] = useState("1");
  const [order, setOrder] = useState<"sequential" | "random">("sequential");
  const [seed, setSeed] = useState("");
  const [scene, setScene] = useState("");
  const [replayMode, setReplayMode] = useState<"inherit" | "on" | "off">("inherit");
  const [replayWindow, setReplayWindow] = useState("12");
  const [advanced, setAdvanced] = useState(false);
  const deviceList = devices;

  const caseByKey = useMemo(
    () => new Map(cases.map(item => [caseIdentity(item), item])),
    [cases],
  );
  const selectedKeys = useMemo(() => new Set(selectedCases), [selectedCases]);
  const selectedCaseItems = useMemo(
    () => selectedCases
      .map(key => caseByKey.get(key))
      .filter((item): item is CaseSummary => Boolean(item)),
    [caseByKey, selectedCases],
  );
  const selectedScopes = useMemo(
    () => new Set(selectedCaseItems.map(item => `${caseOwnerKey(item)}\u0000${caseAppKey(item)}`)),
    [selectedCaseItems],
  );
  const sameRunScope = selectedCaseItems.length > 0
    && selectedCaseItems.every(item => Boolean(caseOwnerKey(item)))
    && selectedScopes.size === 1;
  const selectedWorkspaceId = sameRunScope ? caseOwnerKey(selectedCaseItems[0]) : "";

  const appOptions = useMemo(() => {
    const apps = new Map<string, string>();
    for (const item of cases) {
      const key = caseAppKey(item);
      if (!key || apps.has(key)) continue;
      apps.set(key, caseAppName(item));
    }
    return [...apps.entries()]
      .map(([id, label]) => ({ id, label }))
      .sort((left, right) => left.label.localeCompare(right.label, "zh-Hans-CN"));
  }, [cases]);

  const filteredCases = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return cases.filter(item => {
      if (appFilter !== ALL_APPS && caseAppKey(item) !== appFilter) return false;
      if (!caseSupportsPlatform(item, platformFilter)) return false;
      return !needle
        || [item.title, item.path, item.appName, item.testId,
          ...(item.visualChecks ?? []).flatMap(check => [check.reference, check.obligationId]),
        ].join(" ").toLowerCase().includes(needle);
    });
  }, [appFilter, cases, platformFilter, query]);

  const visibleDevices = useMemo(
    () => platformFilter
      ? deviceList.filter(device => device.platform === platformFilter)
      : deviceList,
    [deviceList, platformFilter],
  );
  const selectedDeviceItems = useMemo(
    () => visibleDevices.filter(device => selectedDevices.some(item => item.id === device.deviceId)),
    [visibleDevices, selectedDevices],
  );

  const { cells, uncoveredCases, uncoveredDevices } = useMemo(() => {
    const covered = new Set<string>();
    let cells = 0;
    let uncoveredCases = 0;
    for (const item of selectedCaseItems) {
      const before = cells;
      for (const device of selectedDeviceItems) {
        if (!caseAppliesToDevice(item, device)) continue;
        covered.add(device.deviceId);
        cells++;
      }
      if (cells === before) uncoveredCases++;
    }
    return { cells, uncoveredCases, uncoveredDevices: selectedDeviceItems.length - covered.size };
  }, [selectedCaseItems, selectedDeviceItems]);

  useEffect(() => {
    if (!open || !online) {
      setCases([]);
      setLoading(false);
      setLoadError("");
      return;
    }
    let active = true;
    setLoading(true);
    setLoadError("");
    void listCases(workspace, { collect: true })
      .then(value => {
        if (!active) return;
        setCases(value);
        setAppFilter(current => value.some(item => caseAppKey(item) === current) ? current : ALL_APPS);
      })
      .catch(reason => active && setLoadError(reason instanceof Error ? reason.message : "用例列表读取失败"))
      .finally(() => active && setLoading(false));
    return () => {
      active = false;
    };
  }, [open, online, workspace]);

  const seedText = seed.trim();
  const seedValue = /^\d+$/.test(seedText) ? Number.parseInt(seedText, 10) : undefined;
  const seedInvalid = order === "random" && seedText !== "" && (!Number.isSafeInteger(seedValue) || (seedValue ?? -1) < 0);
  const replayWindowValue = Number(replayWindow);
  const replayWindowInvalid = replayMode === "on"
    && (!Number.isSafeInteger(replayWindowValue) || replayWindowValue < 3 || replayWindowValue > 60);
  const selectedWorkspaceInfo = workspaces.find(item => item.workspaceId === (selectedWorkspaceId || workspace));
  const workspaceReplayDefault = selectedWorkspaceInfo?.failureReplay?.enabled
    ? `已开启 · ${selectedWorkspaceInfo.failureReplay.windowSeconds ?? 12}s`
    : "已关闭";
  const count = Number(repeat);
  const invalidRepeat = !Number.isSafeInteger(count) || count < 1 || count > 20;
  const missingCases = selectedCases.length - selectedCaseItems.length;
  const missingDevices = selectedDevices.filter(item => !selectedDeviceItems.some(device => device.deviceId === item.id));
  const unready = selectedDeviceItems.filter(device => !deviceStatus(device).selectable);
  const unavailable = !online
    ? "引擎未连接"
    : invalidRepeat ? "重复次数应为 1 到 20 的整数" : seedInvalid
      ? "随机种子要是非负整数"
      : replayWindowInvalid
        ? "失败回溯窗口需在 3–60 秒之间"
        : missingCases ? "请核对已变更的用例"
        : missingDevices.length ? "请核对缺失的设备"
        : !selectedCaseItems.length
        ? "先选用例"
        : !sameRunScope
          ? "所选用例无法确定所属应用，请刷新后重试"
          : !selectedDeviceItems.length
            ? "先选设备"
            : uncoveredCases ? `有 ${uncoveredCases} 条用例没有适用设备`
            : uncoveredDevices ? `有 ${uncoveredDevices} 台设备没有适用用例` : "";

  function pruneDevicesForCases(items: CaseSummary[], filter = platformFilter) {
    setSelectedDevices(current => current.filter(({ id, platform }) => {
      const device = deviceList.find(entry => entry.deviceId === id);
      // Filtering is an explicit edit even if discovery lost a selected device.
      const selectedPlatform = device?.platform ?? platform;
      if (filter && selectedPlatform && selectedPlatform !== filter) return false;
      return !items.length || !device || items.some(item => caseAppliesToDevice(item, device));
    }));
  }

  function caseBlockReason(item: CaseSummary) {
    if (!caseOwnerKey(item)) return "无法确定用例所属应用，请刷新后重试";
    if (selectedCaseItems.length) {
      const first = selectedCaseItems[0];
      if (caseAppKey(item) !== caseAppKey(first)) return "一次运行只能选择同一应用的用例";
      if (caseOwnerKey(item) !== caseOwnerKey(first)) return "不能与已选用例在同一运行中执行";
    }
    if (selectedDeviceItems.length) {
      return caseDeviceCompatibilityReason(item, selectedDeviceItems);
    }
    return "";
  }

  const selectable = filteredCases.filter(item => !caseBlockReason(item));

  function selectionReason(items: CaseSummary[]) {
    if (!items.length) return "没有符合条件的用例";
    const first = items[0];
    if (items.some(item => caseOwnerKey(item) !== caseOwnerKey(first) || caseAppKey(item) !== caseAppKey(first))) {
      return "筛选结果包含多个应用或工作区，请先选择一条用例确定范围";
    }
  }

  function selectVisible(items: CaseSummary[]) {
    if (selectionReason(items)) return;
    setAppFilter(caseAppKey(items[0]));
    setSelectedCases(items.map(caseIdentity));
    pruneDevicesForCases(items);
  }

  function toggleCase(key: string, checked: boolean) {
    const item = caseByKey.get(key);
    if (!item) return;
    if (checked) {
      if (selectedCases.includes(key) || caseBlockReason(item)) return;
      const isFirst = selectedCaseItems.length === 0;
      setSelectedCases(current => [...current, key]);
      if (isFirst && appFilter === ALL_APPS) {
        const appKey = caseAppKey(item);
        if (appKey) setAppFilter(appKey);
      }
      return;
    }
    const nextCaseItems = selectedCaseItems.filter(candidate => caseIdentity(candidate) !== key);
    setSelectedCases(nextCaseItems.map(caseIdentity));
    pruneDevicesForCases(nextCaseItems);
  }

  function toggleDevice(id: string, checked: boolean) {
    if (!checked) {
      setSelectedDevices(current => current.filter(value => value.id !== id));
      return;
    }
    const device = deviceList.find(item => item.deviceId === id);
    if (!device || !deviceStatus(device).selectable) return;
    if (deviceCompatibilityReason(selectedCaseItems, device)) return;
    setSelectedDevices(current => current.some(item => item.id === id) ? current : [...current, { id, platform: device.platform }]);
  }

  function changeAppFilter(next: string) {
    setAppFilter(next);
    const nextCaseItems = next === ALL_APPS
      ? selectedCaseItems
      : selectedCaseItems.filter(item => caseAppKey(item) === next);
    setSelectedCases(nextCaseItems.map(caseIdentity));
    pruneDevicesForCases(nextCaseItems);
  }

  function changePlatformFilter(next: string) {
    setPlatformFilter(next);
    const nextCaseItems = selectedCaseItems.filter(item => caseSupportsPlatform(item, next));
    setSelectedCases(nextCaseItems.map(caseIdentity));
    pruneDevicesForCases(nextCaseItems, next);
  }

  const submission = useRunSubmission(selectedWorkspaceId, open && !unavailable ? {
    kind: "run",
    cases: selectedCaseItems.map(caseRunSelector),
    deviceIds: selectedDeviceItems.map(device => device.deviceId),
    appId: selectedCaseItems[0]?.appId,
    ...(scene.trim() ? { scene: scene.trim() } : {}),
    ...(replayMode === "inherit" ? {} : {
      failureReplay: replayMode === "on" ? { enabled: true, windowSeconds: replayWindowValue } : { enabled: false },
    }),
    ...(count > 1 ? { repeat: count } : {}),
    ...(order === "random" ? { order, seed: seedValue } : {}),
  } : null, runId => {
    onStarted?.();
    onClose();
    if (page === "runs" && selectedWorkspaceId === workspace) void refreshRuns();
    navigate("runs", { workspaceId: selectedWorkspaceId, runId });
  });
  const { preflight, checking, starting, busy, choice, readyCount, submit, error } = submission;
  const resultPanel = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (preflight || error) resultPanel.current?.scrollIntoView({ block: "nearest" });
  }, [preflight, error]);

  const readyLabel = choice.checked ? "运行所选项" : "仅运行就绪项";
  const primaryDisabledReason = unavailable
    || (!preflight && unready.length ? "请先检查未就绪的设备" : "")
    || (checking ? "正在检查" : "")
    || (preflight && readyCount === 0 ? "没有就绪格" : "");

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title="新建运行"
      closeDisabledReason={starting ? "正在提交运行" : undefined}
      width={640}
      footer={
        <>
          <Button variant="ghost" disabled={starting} onClick={onClose}>取消</Button>
          <Button
            variant="secondary"
            icon={<ShieldCheck size={14} strokeWidth={1.75} aria-hidden="true" />}
            disabled={busy || Boolean(submission.unconfirmed)}
            disabledReason={unavailable || undefined}
            onClick={() => void submit("check")}
          >
            {checking ? "检查中…" : "运行前检查"}
          </Button>
          {submission.unconfirmed ? (
            <ReviewRunHistory notice={submission.unconfirmed} onClose={() => {
              onStarted?.();
              onClose();
            }} />
          ) : <Button
            variant="primary"
            disabled={busy}
            disabledReason={primaryDisabledReason || undefined}
            onClick={() => void submit()}
          >
            {starting ? "提交中…" : preflight ? `${readyLabel}（${readyCount}）` : `运行全部（${cells} 格）`}
          </Button>}
        </>
      }
    >
      <div className="s4-launcher" inert={busy}>
        <label className="s4-search">
          <Search size={14} strokeWidth={1.75} aria-hidden="true" />
          <input
            value={query}
            onChange={event => setQuery(event.target.value)}
            placeholder="搜索用例"
            aria-label="搜索用例"
          />
        </label>

        <div style={{
          display: "grid",
          gridTemplateColumns: "repeat(2, minmax(0, 1fr))",
          gap: "var(--s2)",
        }}>
          <Field label="应用">
            <Select
              aria-label="按应用过滤"
              value={appFilter}
              onChange={event => changeAppFilter(event.target.value)}
            >
              <option value={ALL_APPS}>全部应用</option>
              {appOptions.map(option => (
                <option key={option.id} value={option.id}>{option.label}</option>
              ))}
            </Select>
          </Field>
          <Field label="平台">
            <Select
              aria-label="按平台过滤"
              value={platformFilter}
              onChange={event => changePlatformFilter(event.target.value)}
            >
              <option value="">全部平台</option>
              {PLATFORM_OPTIONS.map(platform => (
                <option key={platform} value={platform}>{platformLabel(platform)}</option>
              ))}
            </Select>
          </Field>
        </div>

        {selectedCaseItems.length > 0 && (
          <p style={{
            margin: 0,
            color: "var(--text-muted)",
            fontSize: "var(--fs-sm)",
            fontVariantNumeric: "tabular-nums",
          }}>
            已选 {selectedCaseItems.length} 条用例 · {selectedDevices.length} 台设备 · {cells} 格
            {missingDevices.length + unready.length > 0 && ` · ${missingDevices.length + unready.length} 台暂不可用`}
          </p>
        )}

        <section className="s4-launcher-section">
          <div className="s4-launcher-heading">
            <h3>用例</h3>
            <span>{selectedCaseItems.length} 已选</span>
            <Button size="sm" variant="ghost" onClick={() => selectVisible(selectable)}
              disabledReason={selectionReason(selectable)} title="用当前筛选结果替换已选用例">全选筛选结果</Button>
            <Button size="sm" variant="ghost" disabled={!selectedCases.length}
              onClick={() => setSelectedCases([])}>清空</Button>
          </div>
          {!loading && !loadError && missingCases > 0 && (
            <p className="s4-inline-error" role="alert">
              {missingCases} 条用例已移除或变更所属应用。
              <Button size="sm" onClick={() => setSelectedCases(selectedCaseItems.map(caseIdentity))}>移除失效选择</Button>
            </p>
          )}
          {loading ? (
            <Skeleton lines={5} />
          ) : loadError ? (
            <p className="s4-inline-error" role="alert">{loadError}</p>
          ) : filteredCases.length ? (
            <div className="s4-pick-list">
              {filteredCases.map(item => {
                const key = caseIdentity(item);
                const checked = selectedKeys.has(key);
                const blockReason = checked ? "" : caseBlockReason(item);
                const disabled = Boolean(blockReason);
                const detail = [
                  caseConstraintLabel(item),
                  appFilter === ALL_APPS ? caseAppName(item) : "",
                  item.path,
                ].filter(Boolean).join(" · ");
                return (
                  <label
                    className={"s4-pick-row" + (disabled ? " is-disabled" : "")}
                    key={key}
                  >
                    <input
                      type="checkbox"
                      checked={checked}
                      disabled={disabled}
                      onChange={event => toggleCase(key, event.target.checked)}
                    />
                    <span className="s4-pick-copy">
                      <strong>{item.title || caseFileName(item.path)}</strong>
                      <small>{detail}</small>
                      {item.diagnostic && (
                        <small className="s4-pick-reason">第 {item.diagnostic.line} 行 · {item.diagnostic.message}</small>
                      )}
                      {blockReason && <small className="s4-pick-reason">{blockReason}</small>}
                    </span>
                    {item.verified && <Badge tone="ok">已验证</Badge>}
                  </label>
                );
              })}
            </div>
          ) : (
            <EmptyState
              title={cases.length ? "没有匹配的用例" : "没有可运行用例"}
              description={cases.length
                ? "调整应用、平台或搜索条件后再选。"
                : "先添加应用并在用例页保存可收集的 .vilox.ts 用例。"}
            />
          )}
        </section>

        <section className="s4-launcher-section">
          <div className="s4-launcher-heading">
            <h3>设备</h3>
            <span>{selectedDevices.length} 已选</span>
          </div>
          {missingDevices.map(({ id }) => (
            <p key={id} className="s4-inline-error" role="alert">
              暂时找不到已选设备 {id}。
              <Button size="sm" aria-label={`移除设备 ${id}`} onClick={() => toggleDevice(id, false)}>移除设备</Button>
            </p>
          ))}
          {unready.length > 0 && (
            <p className="s4-inline-error" role="alert">
              {unready.map(device => deviceName(device.deviceId, devices)).join("、")} 尚未就绪，请点击“运行前检查”或移除设备。
            </p>
          )}
          {visibleDevices.length ? (
            <div className="s4-pick-list">
              {visibleDevices.map(device => {
                const state = deviceStatus(device);
                const checked = selectedDevices.some(item => item.id === device.deviceId);
                const compatibilityReason = deviceCompatibilityReason(selectedCaseItems, device);
                const reason = [state.reason, compatibilityReason].filter(Boolean).join("；");
                const disabled = !checked && (!state.selectable || Boolean(compatibilityReason));
                if (!compatibilityReason && device.state === "needsPrepare" && device.connection !== "offline") {
                  return (
                    <div className="s4-pick-row" key={device.deviceId}>
                      {checked && (
                        <input type="checkbox" checked aria-label={deviceName(device.deviceId, deviceList)}
                          onChange={() => toggleDevice(device.deviceId, false)} />
                      )}
                      <span className="s4-pick-copy">
                        <strong>{deviceName(device.deviceId, deviceList)}</strong>
                        <small>{deviceSummaryLine(device)}</small>
                      </span>
                      <Button variant="secondary" size="sm" onClick={() => onPrepare(device.deviceId)}>
                        前往准备设备
                      </Button>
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
                      checked={checked}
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
              title={platformFilter ? `${platformLabel(platformFilter)} 没有在线设备` : "没有在线设备"}
              description="连接手机或启动模拟器后会出现在这里。"
            />
          )}
        </section>

        <details className="s4-advanced" open={advanced} onToggle={event => setAdvanced(event.currentTarget.open)}>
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
            <Field label="失败视频回溯（实验性）" hint="仅对支持 H.264 画面流的设备生效，JPEG 设备不处理。">
              <Select
                aria-label="失败视频回溯"
                value={replayMode}
                onChange={event => setReplayMode(event.target.value as "inherit" | "on" | "off")}
              >
                <option value="inherit">跟随工作区默认（{workspaceReplayDefault}）</option>
                <option value="on">本次开启</option>
                <option value="off">本次关闭</option>
              </Select>
            </Field>
            {replayMode === "on" && (
              <Field label="回溯窗口（秒）" hint="默认 12 秒，范围 3–60 秒。">
                <Input
                  type="number"
                  min={3}
                  max={60}
                  value={replayWindow}
                  onChange={event => setReplayWindow(event.target.value)}
                />
              </Field>
            )}
          </div>
        </details>

        <PreflightReport submission={submission} deviceList={deviceList} resultPanel={resultPanel} allowDebug />
        {error && <div ref={resultPanel} className="s4-inline-error" role="alert">{error}</div>}
      </div>
    </Drawer>
  );
}
