import { useEffect, useState } from "react";
import { ChevronRight } from "lucide-react";
import type { CaseVersion, Device, RunCoverageTarget } from "../generated/protocol";
import { useStudio } from "../StudioContext";
import { useRunSubmission } from "../run-submission";
import { deviceLabel, deviceState } from "../device-state";
import { Badge, Banner, Button, Drawer, EmptyState, Field } from "../ui";
import { coverageTargetLabel } from "./Forms";

const coverageChoices: RunCoverageTarget[] = [
  { platform: "android", runtimeKind: "physical" },
  { platform: "android", runtimeKind: "simulator" },
  { platform: "ios", runtimeKind: "physical" },
  { platform: "ios", runtimeKind: "simulator" },
  { platform: "harmony", runtimeKind: "physical" },
  { platform: "harmony", runtimeKind: "simulator" },
];

const platformLabel = { android: "Android", ios: "iOS", harmony: "HarmonyOS" } as const;
const kindLabel = { physical: "真机", simulator: "模拟器", unknown: "类别待确认" } as const;

function targetKey(target: RunCoverageTarget) {
  return target.platform + ":" + target.runtimeKind;
}

function matchesCoverage(device: Device, target: RunCoverageTarget) {
  return device.platform === target.platform && device.kind === target.runtimeKind &&
    (!target.requiredDeviceId || target.requiredDeviceId === device.deviceId);
}

function newestVersions(versions: CaseVersion[]) {
  const latest = new Map<string, CaseVersion>();
  for (const version of versions) {
    const previous = latest.get(version.caseId);
    if (!previous || version.version > previous.version) latest.set(version.caseId, version);
  }
  return [...latest.values()].sort((left, right) => left.title.localeCompare(right.title, "zh-CN"));
}

function coverageForDevices(devices: Device[]) {
  const targets = new Map<string, RunCoverageTarget>();
  for (const device of devices) {
    if (device.kind === "unknown") continue;
    const target = { platform: device.platform, runtimeKind: device.kind };
    targets.set(targetKey(target), target);
  }
  return [...targets.values()];
}

function deviceAvailability(device: Device, targets: RunCoverageTarget[]) {
  if (device.presence?.status === "absent") {
    return { reason: "设备离线", tone: "muted" as const, label: "离线" };
  }
  if (device.kind === "unknown") {
    return { reason: "设备类别待确认", tone: "warn" as const, label: "需要准备" };
  }
  if (targets.length && !targets.some(target => matchesCoverage(device, target))) {
    return { reason: "所选用例的平台或设备类别不包含这台设备", tone: "muted" as const, label: "不适用" };
  }
  if (device.holdId || device.activeInputId) {
    return { reason: "设备正在使用", tone: "info" as const, label: "运行中" };
  }
  if (device.control?.status === "needs_attention") {
    return { reason: "执行器需要处理", tone: "err" as const, label: "出错" };
  }
  const state = deviceState(device);
  if (state.status === "unprepared") {
    return { reason: "设备需要准备", tone: "warn" as const, label: "需要准备" };
  }
  if (state.status === "busy") {
    return { reason: "设备正在使用", tone: "info" as const, label: "运行中" };
  }
  return { reason: "", tone: "ok" as const, label: "空闲" };
}

export interface RunLauncherProps {
  open: boolean;
  onClose: () => void;
  caseIds?: string[];
  deviceIds?: string[];
}

export function RunLauncher({ open, onClose, caseIds, deviceIds }: RunLauncherProps) {
  const studio = useStudio();
  const {
    workspace,
    versions,
    devices,
    online,
    perform,
    workbenchDefinition,
    workbenchDevices,
    selectedDeviceId,
    setWorkbenchDefinition,
    setWorkbenchDevices,
    setSelectedRun,
    setReport,
    setPage,
  } = studio;
  const submission = useRunSubmission(workspace, perform, run => {
    setWorkbenchDefinition(run.definitionHash);
    setWorkbenchDevices(run.deviceIds);
    setSelectedRun(run);
    setReport(null);
    onClose();
    setPage("runs");
  });
  const [query, setQuery] = useState("");
  const [selectedCaseIds, setSelectedCaseIds] = useState<string[]>([]);
  const [selectedDeviceIds, setSelectedDeviceIds] = useState<string[]>([]);
  const [allowFlaky, setAllowFlaky] = useState(false);
  const [debug, setDebug] = useState(false);
  const [limitPlatforms, setLimitPlatforms] = useState(false);
  const [selectedTargets, setSelectedTargets] = useState<RunCoverageTarget[]>([]);

  const frozen = versions.filter(version => !version.draft && version.workspaceId === workspace);
  const latest = newestVersions(frozen);
  const caseKey = (caseIds ?? []).join("\u0000");
  const deviceKey = (deviceIds ?? []).join("\u0000");

  useEffect(() => {
    if (!open) return;
    const requestedCases = caseIds?.length
      ? new Set(caseIds)
      : workbenchDefinition
        ? new Set(frozen.filter(version => version.definitionHash === workbenchDefinition).map(version => version.caseId))
        : new Set<string>();
    const nextCases = latest.filter(version => requestedCases.has(version.caseId)).map(version => version.caseId);
    const preferredDevices = deviceIds?.length
      ? deviceIds
      : workbenchDevices.length
        ? workbenchDevices
        : selectedDeviceId
          ? [selectedDeviceId]
          : [];
    const nextDeviceIds = preferredDevices.filter(id => devices.some(device => device.deviceId === id));
    setQuery("");
    setSelectedCaseIds(nextCases);
    setSelectedDeviceIds(nextDeviceIds);
    setAllowFlaky(false);
    setDebug(false);
    setLimitPlatforms(false);
    setSelectedTargets(coverageForDevices(devices.filter(device => nextDeviceIds.includes(device.deviceId))));
  }, [open, caseKey, deviceKey]);

  const selectedVersions = latest.filter(version => selectedCaseIds.includes(version.caseId));
  const selectedDevices = devices.filter(device => selectedDeviceIds.includes(device.deviceId));
  const definitionHashes = new Set(selectedVersions.map(version => version.definitionHash));
  const definitionHash = definitionHashes.size === 1 ? selectedVersions[0]?.definitionHash ?? "" : "";
  const defaultTargets = coverageForDevices(selectedDevices);
  const coverageTargets = limitPlatforms ? selectedTargets : defaultTargets;
  const incompatibleDevices = selectedDevices.filter(device =>
    coverageTargets.length > 0 && !coverageTargets.some(target => matchesCoverage(device, target)));
  const unavailableReason = !online
    ? "引擎未连接"
    : !frozen.length
      ? "没有可运行的用例版本"
      : !selectedVersions.length
        ? "先选用例"
        : !definitionHash
          ? "所选用例来自不同版本，请分批运行"
          : !selectedDevices.length
            ? "先选设备"
            : incompatibleDevices.length
              ? "有设备不适用于所选平台"
            : !coverageTargets.length
              ? "至少选择一个平台"
              : submission.busy
                ? "正在提交"
                : "";
  const filtered = latest.filter(version =>
    (version.title + " " + version.caseId).toLowerCase().includes(query.trim().toLowerCase()),
  );

  function toggleCase(caseId: string, checked: boolean) {
    setSelectedCaseIds(current => checked
      ? [...current.filter(id => id !== caseId), caseId]
      : current.filter(id => id !== caseId));
  }

  function toggleDevice(device: Device, checked: boolean) {
    setSelectedDeviceIds(current => checked
      ? [...current.filter(id => id !== device.deviceId), device.deviceId]
      : current.filter(id => id !== device.deviceId));
    if (checked && limitPlatforms && !selectedTargets.length && device.kind !== "unknown") {
      setSelectedTargets([{ platform: device.platform, runtimeKind: device.kind }]);
    }
  }

  function toggleTarget(target: RunCoverageTarget, checked: boolean) {
    setSelectedTargets(current => checked
      ? [...current.filter(item => targetKey(item) !== targetKey(target)), target]
      : current.filter(item => targetKey(item) !== targetKey(target)));
  }

  function start() {
    if (unavailableReason || !definitionHash) return;
    void submission.submit({
      definitionHash,
      coverageTargets,
      deviceIds: selectedDevices.map(device => device.deviceId),
      kind: "regression",
      allowFlaky,
      debug,
    });
  }

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title="新建运行"
      width={640}
      footer={<>
        <Button variant="ghost" onClick={onClose}>取消</Button>
        <Button
          variant="primary"
          disabledReason={unavailableReason}
          onClick={start}
        >
          {submission.busy
            ? "正在提交…"
            : `开始运行（${selectedVersions.length} 个用例 × ${selectedDevices.length} 台设备）`}
        </Button>
      </>}
    >
      <div className="run-launcher">
        {!online && <Banner tone="warn">引擎未连接，设备和运行暂不可用。</Banner>}

        <section className="run-launcher-section" aria-labelledby="run-launcher-cases">
          <div className="run-launcher-section-head">
            <div>
              <h3 id="run-launcher-cases">选用例</h3>
              <p>选择本次要运行的用例版本。</p>
            </div>
            <Badge tone="muted">{selectedVersions.length} 个已选</Badge>
          </div>
          <Field label="搜索用例">
            <input
              type="search"
              value={query}
              placeholder="输入名称或用例 ID"
              onChange={event => setQuery(event.target.value)}
            />
          </Field>
          {filtered.length ? (
            <div className="run-launcher-choices">
              {filtered.map(version => {
                const checked = selectedCaseIds.includes(version.caseId);
                return (
                  <label className={"run-launcher-choice" + (checked ? " is-selected" : "")} key={version.caseId}>
                    <input
                      type="checkbox"
                      checked={checked}
                      onChange={event => toggleCase(version.caseId, event.target.checked)}
                    />
                    <span className="run-launcher-choice-copy">
                      <strong>{version.title}</strong>
                      <small>{version.caseId} · v{version.version}</small>
                    </span>
                  </label>
                );
              })}
            </div>
          ) : (
            <EmptyState
              title={frozen.length ? "没有匹配的用例" : "还没有可运行的用例版本"}
              description={frozen.length ? "换个名称或用例 ID 再试。" : "先到用例页生成一个可用版本。"}
              action={!frozen.length && (
                <Button size="sm" onClick={() => { onClose(); setPage("cases"); }}>到用例页</Button>
              )}
            />
          )}
        </section>

        <section className="run-launcher-section" aria-labelledby="run-launcher-devices">
          <div className="run-launcher-section-head">
            <div>
              <h3 id="run-launcher-devices">选设备</h3>
              <p>选择在线设备；不适用于本次平台的设备不可勾选。</p>
            </div>
            <Badge tone="muted">{selectedDevices.length} 台已选</Badge>
          </div>
          {devices.length ? (
            <div className="run-launcher-choices">
              {devices.map(device => {
                const availability = deviceAvailability(device, coverageTargets);
                const checked = selectedDeviceIds.includes(device.deviceId);
                return (
                  <label
                    key={device.deviceId}
                    className={[
                      "run-launcher-choice",
                      checked ? "is-selected" : "",
                      availability.reason && !checked ? "is-disabled" : "",
                    ].filter(Boolean).join(" ")}
                    title={availability.reason || undefined}
                  >
                    <input
                      type="checkbox"
                      checked={checked}
                      disabled={Boolean(availability.reason) && !checked}
                      onChange={event => toggleDevice(device, event.target.checked)}
                    />
                    <span className="run-launcher-choice-copy">
                      <strong>{deviceLabel(device)}</strong>
                      <small>
                        {platformLabel[device.platform]} · {kindLabel[device.kind]}
                        {availability.reason ? ` · ${availability.reason}` : ""}
                      </small>
                    </span>
                    <Badge tone={availability.tone}>{availability.label}</Badge>
                  </label>
                );
              })}
            </div>
          ) : (
            <EmptyState
              title="还没有设备"
              description="接入并准备设备后，会在这里出现。"
              action={<Button size="sm" onClick={() => { onClose(); setPage("devices"); }}>打开设备</Button>}
            />
          )}
        </section>

        <details className="run-launcher-advanced">
          <summary><ChevronRight className="run-launcher-chevron" size={16} strokeWidth={1.75} />高级选项</summary>
          <div className="run-launcher-advanced-body">
            <label className="run-launcher-check">
              <input type="checkbox" checked={allowFlaky} onChange={event => setAllowFlaky(event.target.checked)} />
              允许不稳定
            </label>
            <label className="run-launcher-check">
              <input type="checkbox" checked={debug} onChange={event => setDebug(event.target.checked)} />
              调试模式
            </label>
            <label className="run-launcher-check">
              <input
                type="checkbox"
                checked={limitPlatforms}
                onChange={event => {
                  setLimitPlatforms(event.target.checked);
                  if (event.target.checked) setSelectedTargets(defaultTargets);
                }}
              />
              只跑部分平台
            </label>
            {limitPlatforms && (
              <div className="run-launcher-targets" aria-label="选择运行平台">
                {coverageChoices.map(target => (
                  <label className="run-launcher-check" key={targetKey(target)}>
                    <input
                      type="checkbox"
                      checked={selectedTargets.some(item => targetKey(item) === targetKey(target))}
                      onChange={event => toggleTarget(target, event.target.checked)}
                    />
                    {coverageTargetLabel(target)}
                  </label>
                ))}
              </div>
            )}
          </div>
        </details>

        {!definitionHash && selectedVersions.length > 1 && (
          <Banner tone="warn">所选用例来自不同版本，需要在同一次运行中使用同一版本。</Banner>
        )}
        {submission.error && <Banner tone="err">{submission.error}</Banner>}
      </div>
    </Drawer>
  );
}
