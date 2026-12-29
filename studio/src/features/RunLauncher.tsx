import { caseMissingPlatforms } from "./cases/VisualChecks";
import { PreflightReport } from "./PreflightReport";
import { useEffect, useMemo, useRef, useState } from "react";
import { Search, ShieldCheck } from "lucide-react";
import { useStudio } from "../StudioContext";
import type { RunPreflight } from "../generated/protocol";
import {
  type CaseSummary,
  type DeviceLike,
  caseAppliesToDevice,
  caseFileName,
  caseRunSelector,
  deviceName,
  listCases,
  preflightRun,
  useRunStarter,
} from "../run-submission";
import {
  deviceKindLabel,
  deviceStatus,
  deviceSummaryLine,
  platformLabel,
} from "../device-display";
import { Badge, Button, Drawer, EmptyState, Field, Input, Select, Skeleton, StatusDot } from "../ui";

interface RunLauncherProps {
  open: boolean;
  onClose: () => void;
  onStarted?: (runId: string) => void;
}

const ALL_APPS = "all";
const PLATFORM_OPTIONS = ["android", "ios", "harmony"] as const;

function caseIdentity(item: CaseSummary) {
  return `${item.workspaceId ?? ""}\u0000${item.path}\u0000${item.testId ?? ""}`;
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
  onClose,
  onStarted,
}: RunLauncherProps) {
  const { devices, online, navigate, workspace } = useStudio();
  const [cases, setCases] = useState<CaseSummary[]>([]);
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [appFilter, setAppFilter] = useState(ALL_APPS);
  const [platformFilter, setPlatformFilter] = useState("");
  const [query, setQuery] = useState("");
  const [selectedCases, setSelectedCases] = useState<string[]>([]);
  const [selectedDevices, setSelectedDevices] = useState<string[]>([]);
  const [repeat, setRepeat] = useState("1");
  const [order, setOrder] = useState<"sequential" | "random">("sequential");
  const [seed, setSeed] = useState("");
  const [scene, setScene] = useState("");
  const [referenceChoice, setReferenceChoice] = useState<{ workspace: string; deviceId: string } | null>(null);
  const [checking, setChecking] = useState(false);
  const [preflight, setPreflight] = useState<RunPreflight | null>(null);
  const [preflightError, setPreflightError] = useState("");
  const [checkedSignature, setCheckedSignature] = useState("");
  const deviceList = devices as unknown as DeviceLike[];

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
  const selectedDeviceItems = useMemo(
    () => deviceList.filter(device => selectedDevices.includes(device.deviceId)),
    [deviceList, selectedDevices],
  );
  const authoringDeviceId = referenceChoice?.workspace === workspace
    && selectedDeviceItems.some(device => device.deviceId === referenceChoice.deviceId)
    ? referenceChoice.deviceId
    : "";
  const selectedScopes = useMemo(
    () => new Set(selectedCaseItems.map(item => `${caseOwnerKey(item)}\u0000${caseAppKey(item)}`)),
    [selectedCaseItems],
  );
  const sameRunScope = selectedCaseItems.length > 0
    && selectedCaseItems.every(item => Boolean(caseOwnerKey(item)))
    && selectedScopes.size === 1;
  const selectedWorkspaceId = sameRunScope ? caseOwnerKey(selectedCaseItems[0]) : "";
  const starter = useRunStarter(selectedWorkspaceId, runId => {
    onStarted?.(runId);
    onClose();
    navigate("runs", { workspaceId: selectedWorkspaceId, runId });
  });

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

  const executableCellCount = useMemo(
    () => selectedDeviceItems.reduce(
      (count, device) => count + selectedCaseItems.filter(item => caseAppliesToDevice(item, device)).length,
      0,
    ),
    [selectedCaseItems, selectedDeviceItems],
  );
  const uncoveredCaseItems = useMemo(
    () => selectedDeviceItems.length
      ? selectedCaseItems.filter(item =>
          !selectedDeviceItems.some(device => caseAppliesToDevice(item, device))
        )
      : [],
    [selectedCaseItems, selectedDeviceItems],
  );
  const uncoveredDeviceItems = useMemo(
    () => selectedCaseItems.length
      ? selectedDeviceItems.filter(device =>
          !selectedCaseItems.some(item => caseAppliesToDevice(item, device))
        )
      : [],
    [selectedCaseItems, selectedDeviceItems],
  );

  useEffect(() => {
    if (!open) return;
    setCases([]);
    setLoading(false);
    setLoadError("");
    setQuery("");
    setAppFilter(ALL_APPS);
    setPlatformFilter("");
    starter.clearError();
    setSelectedCases([]);
    setSelectedDevices([]);
    setRepeat("1");
    setOrder("sequential");
    setSeed("");
    setScene("");
    setReferenceChoice(null);
    setChecking(false);
    setPreflight(null);
    setPreflightError("");
  }, [open]);

  useEffect(() => {
    setReferenceChoice(null);
  }, [workspace]);

  useEffect(() => {
    setReferenceChoice(current => (
      current && selectedDeviceItems.some(device => device.deviceId === current.deviceId) ? current : null
    ));
  }, [selectedDeviceItems]);

  useEffect(() => {
    if (!open) return;
    if (!online) {
      setCases([]);
      setLoading(false);
      setLoadError("");
      return;
    }
    let active = true;
    setLoading(true);
    setLoadError("");
    void listCases(workspace, { collect: true })
      .then(value => active && setCases(value))
      .catch(reason => active && setLoadError(reason instanceof Error ? reason.message : "用例列表读取失败"))
      .finally(() => active && setLoading(false));
    return () => {
      active = false;
    };
  }, [open, online, workspace]);

  const seedText = seed.trim();
  const seedValue = /^\d+$/.test(seedText) ? Number.parseInt(seedText, 10) : undefined;
  const seedInvalid = order === "random" && seedText !== "" && (!Number.isSafeInteger(seedValue) || (seedValue ?? -1) < 0);
  const unavailable = !online
    ? "引擎未连接"
    : seedInvalid
      ? "随机种子要是非负整数"
      : !selectedCaseItems.length
        ? "先选用例"
        : !sameRunScope
          ? "所选用例无法确定所属应用，请刷新后重试"
          : !selectedDeviceItems.length
            ? "先选设备"
            : uncoveredCaseItems.length
              ? `有 ${uncoveredCaseItems.length} 条用例没有适用设备`
              : uncoveredDeviceItems.length
                ? `有 ${uncoveredDeviceItems.length} 台设备没有适用用例`
                : !executableCellCount
                  ? "所选用例与设备不适用"
                  : "";

  const resultPanel = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (preflight || preflightError) resultPanel.current?.scrollIntoView({ block: "nearest" });
  }, [preflight, preflightError]);

  const currentCheck = useRef<Promise<RunPreflight> | null>(null);
  useEffect(() => {
    currentCheck.current = null;
    setChecking(false);
    setPreflight(null);
    setPreflightError("");
  }, [open, selectedCases, selectedDevices, selectedWorkspaceId, repeat, scene, authoringDeviceId]);

  function pruneDevicesForCases(items: CaseSummary[]) {
    if (!items.length) return;
    setSelectedDevices(current => current.filter(id => {
      const device = deviceList.find(entry => entry.deviceId === id);
      return Boolean(device && items.some(item => caseAppliesToDevice(item, device)));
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
  const authoringPlatform = selectedDeviceItems.find(item => item.deviceId === authoringDeviceId)?.platform;
  const missing = selectable.filter(item => caseMissingPlatforms(item).some(platform =>
    (!platformFilter || platform === platformFilter) && (!authoringPlatform || platform === authoringPlatform)
    && (!selectedDeviceItems.length || selectedDeviceItems.some(device => device.platform === platform && caseAppliesToDevice(item, device))),
  ));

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
      setSelectedDevices(current => current.filter(value => value !== id));
      setReferenceChoice(current => current?.deviceId === id ? null : current);
      return;
    }
    const device = deviceList.find(item => item.deviceId === id);
    if (!device || !deviceStatus(device).selectable) return;
    if (deviceCompatibilityReason(selectedCaseItems, device)) return;
    setSelectedDevices(current => current.includes(id) ? current : [...current, id]);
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
    setSelectedDevices(current => current.filter(id => {
      const device = deviceList.find(item => item.deviceId === id);
      if (!device) return false;
      if (next && device.platform !== next) return false;
      if (!nextCaseItems.length) return true;
      return nextCaseItems.some(item => caseAppliesToDevice(item, device));
    }));
  }

  function runParams() {
    const count = Number.parseInt(repeat, 10);
    return {
      cases: selectedCaseItems.map(caseRunSelector),
      ...(scene.trim() ? { scene: scene.trim() } : {}),
      deviceIds: selectedDeviceItems.map(device => device.deviceId),
      ...(Number.isSafeInteger(count) && count > 1 ? { repeat: count } : {}),
      ...(authoringDeviceId ? { referenceDeviceId: authoringDeviceId } : {}),
    };
  }

  const launchExtras = useMemo(() => ({
    kind: "run" as const,
    ...(order === "random" ? { order } : {}),
    ...(order === "random" && seedValue !== undefined ? { seed: seedValue } : {}),
  }), [order, seedValue]);

  const runParamsSignature = useMemo(
    () => JSON.stringify({ ...runParams(), ...launchExtras }),
    [launchExtras, selectedCaseItems, selectedDeviceItems, repeat, scene, authoringDeviceId],
  );

  function start() {
    if (unavailable) return;
    void starter.start({ ...runParams(), ...launchExtras });
  }

  function startSelection(kind: "ready" | "authoring") {
    if (!preflight || checkedSignature !== runParamsSignature || starter.busy) return;
    const selection = kind === "ready" ? preflight.ready : preflight.authoring;
    if (!selection || selection.cells.length === 0
      || selection.cases.length === 0 || selection.deviceIds.length === 0) return;
    const { referenceDeviceId, ...base } = runParams();
    void starter.start({
      ...base,
      ...launchExtras,
      cases: selection.cases,
      deviceIds: selection.deviceIds,
      cells: selection.cells,
      ...(kind === "authoring" && referenceDeviceId ? { referenceDeviceId } : {}),
    });
  }

  async function check() {
    if (unavailable || checking || !selectedWorkspaceId) return;
    setChecking(true);
    setPreflight(null);
    setPreflightError("");
    const signature = runParamsSignature;
    const request = preflightRun(selectedWorkspaceId, runParams());
    currentCheck.current = request;
    try {
      const result = await request;
      if (currentCheck.current === request) {
        setPreflight(result);
        setCheckedSignature(signature);
      }
    } catch (reason) {
      if (currentCheck.current === request) {
        setPreflightError(reason instanceof Error ? reason.message : "运行前检查失败");
      }
    } finally {
      if (currentCheck.current === request) setChecking(false);
    }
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
            variant="secondary"
            icon={<ShieldCheck size={14} strokeWidth={1.75} aria-hidden="true" />}
            disabled={checking}
            disabledReason={unavailable || undefined}
            onClick={check}
          >
            {checking ? "检查中…" : "运行前检查"}
          </Button>
          <Button
            variant="primary"
            disabled={starter.busy}
            disabledReason={unavailable || undefined}
            onClick={start}
          >
            {starter.busy ? "…" : `运行全部（${executableCellCount} 格）`}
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
            已选 {selectedCaseItems.length} 条用例 · {selectedDeviceItems.length} 台设备 · {executableCellCount} 格
          </p>
        )}

        <section className="s4-launcher-section">
          <div className="s4-launcher-heading">
            <h3>用例</h3>
            <span>{selectedCaseItems.length} 已选</span>
            <Button size="sm" variant="ghost" onClick={() => selectVisible(selectable)}
              disabledReason={selectionReason(selectable)} title="用当前筛选结果替换已选用例">全选筛选结果</Button>
            <Button size="sm" variant="ghost" onClick={() => selectVisible(missing)}
              disabledReason={selectionReason(missing)} title="仅选择当前筛选范围内缺少参考图的用例">仅选缺图用例</Button>
            <Button size="sm" variant="ghost" disabled={!selectedCases.length}
              onClick={() => setSelectedCases([])}>清空</Button>
          </div>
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
            <span>{selectedDeviceItems.length} 已选</span>
          </div>
          {visibleDevices.length ? (
            <div className="s4-pick-list">
              {visibleDevices.map(device => {
                const state = deviceStatus(device);
                const checked = selectedDevices.includes(device.deviceId);
                const compatibilityReason = deviceCompatibilityReason(selectedCaseItems, device);
                const reason = [state.reason, compatibilityReason].filter(Boolean).join("；");
                const disabled = !checked && (!state.selectable || Boolean(compatibilityReason));
                if (!compatibilityReason && device.state === "needsPrepare" && device.connection !== "offline") {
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
            <Field label="本地创作参考设备">
              <Select
                aria-label="本地创作参考设备"
                value={authoringDeviceId}
                disabled={!selectedDeviceItems.length}
                onChange={event => setReferenceChoice(
                  event.target.value ? { workspace, deviceId: event.target.value } : null
                )}
              >
                <option value="">关闭</option>
                {selectedDeviceItems.map(device => (
                  <option key={device.deviceId} value={device.deviceId}>
                    {deviceName(device.deviceId, deviceList)}
                  </option>
                ))}
              </Select>
            </Field>
          </div>
        </details>

        {preflightError && <div ref={resultPanel} className="s4-inline-error" role="alert">{preflightError}</div>}

        {preflight && checkedSignature === runParamsSignature && (
          <PreflightReport
            resultPanel={resultPanel}
            preflight={preflight}
            deviceList={deviceList}
            launching={starter.busy}
            authoringReady={Boolean(authoringDeviceId)}
            authoringHint="先在高级选项指定参考设备"
            onStartSelection={startSelection}
          />
        )}

        {starter.error && <p className="s4-inline-error" role="alert">{starter.error}</p>}
      </div>
    </Drawer>
  );
}
