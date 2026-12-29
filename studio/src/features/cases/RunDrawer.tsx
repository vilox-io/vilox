import { useEffect, useRef, useState } from "react";
import { ImagePlus, Play, ShieldCheck } from "lucide-react";
import { Button, Drawer } from "../../ui";
import { caseApi, type CasePlatform, type DeviceLite } from "./api";
import { PreflightReport } from "../PreflightReport";
import { caseRunSelector, preflightRun } from "../../run-submission";
import type { RunPreflight } from "../../generated/protocol";
import {
  DeviceChoices,
  deviceScopeChoiceReason,
  deviceScopesAllow,
  type DeviceScope,
} from "./DeviceChoices";
import { DeviceGroups } from "../device/DeviceGroups";

function scopeKey(scope: DeviceScope) {
  const values = (source?: string[]) =>
    [...new Set((source ?? []).map(value => value.trim()).filter(Boolean))].sort();
  return JSON.stringify([values(scope.platforms), values(scope.runtimeKinds)]);
}

export function RunDrawer({
  open,
  onClose,
  workspace,
  path,
  testId,
  platforms,
  runtimeKinds,
  scopes,
  devices,
  online,
  mode,
  onStarted,
}: {
  open: boolean;
  onClose: () => void;
  workspace: string;
  path: string;
  testId?: string;
  platforms: CasePlatform[];
  runtimeKinds?: string[];
  scopes?: DeviceScope[];
  devices: DeviceLite[];
  online: boolean;
  mode: "run" | "qualify" | "authoring";
  onStarted: (runId: string) => void;
}) {
  const [selected, setSelected] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [preflight, setPreflight] = useState<RunPreflight>();
  const [preflightError, setPreflightError] = useState("");
  const [checking, setChecking] = useState(false);
  const [checkedDevice, setCheckedDevice] = useState("");
  const submitVisit = useRef(0);

  useEffect(() => {
    submitVisit.current++;
    if (!open) return;
    setSelected([]);
    setError("");
    setBusy(false);
    setPreflight(undefined);
    setPreflightError("");
    setChecking(false);
    setCheckedDevice("");
    return () => {
      submitVisit.current++;
    };
  }, [open, workspace, path, testId, mode]);

  const authoring = mode === "authoring";
  const activeScopes: DeviceScope[] = scopes?.length
    ? scopes
    : [{ platforms, runtimeKinds }];
  const requireAllScopes = mode === "qualify";
  const uniqueScopes = activeScopes.filter((scope, index, all) =>
    all.findIndex(other => scopeKey(other) === scopeKey(scope)) === index
  );
  const singleScope = uniqueScopes.length === 1 ? uniqueScopes[0] : undefined;
  const selectableIds = new Set(
    devices
      .filter(device => !deviceScopeChoiceReason(device, activeScopes, requireAllScopes))
      .map(device => device.deviceId),
  );
  const eligible = selected.filter(deviceId => selectableIds.has(deviceId))
    .slice(0, authoring ? 1 : undefined);
  const compatibleDevices = devices.filter(device =>
    singleScope
      ? deviceScopesAllow(device, [{ runtimeKinds: singleScope.runtimeKinds }])
      : deviceScopesAllow(device, activeScopes, requireAllScopes)
  );
  const authoringSelection = checkedDevice === eligible[0] ? preflight?.authoring : undefined;
  const authoringCount = authoringSelection?.cells.length ?? 0;
  const authoringReason = !authoring || authoringCount
    ? undefined
    : authoringSelection ? "该平台没有待建图的格" : "先检查待建图的用例";

  async function submit() {
    if (!eligible.length || busy || checking || authoringReason) return;
    setBusy(true);
    setError("");
    const visit = ++submitVisit.current;
    try {
      const result = authoring && authoringSelection
        ? await caseApi.runStart(workspace, caseRunSelector({path, testId}), authoringSelection.deviceIds, {
            cells: authoringSelection.cells,
            cases: authoringSelection.cases,
            referenceDeviceId: eligible[0],
          })
        : mode === "qualify"
          ? await caseApi.qualify(workspace, path, eligible)
          : await caseApi.runStart(workspace, caseRunSelector({path, testId}), eligible);
      if (visit !== submitVisit.current) return;
      onStarted(result.runId);
      onClose();
    } catch (cause) {
      if (visit === submitVisit.current) {
        setError(cause instanceof Error ? cause.message : "启动失败");
      }
    } finally {
      if (visit === submitVisit.current) setBusy(false);
    }
  }

  async function checkAuthoring() {
    const referenceDeviceId = eligible[0];
    if (checking || busy || !referenceDeviceId) return;
    setChecking(true);
    setPreflight(undefined);
    setPreflightError("");
    const visit = ++submitVisit.current;
    try {
      const result = await preflightRun(workspace, {
        cases: [caseRunSelector({path, testId})],
        deviceIds: [referenceDeviceId],
        referenceDeviceId,
      });
      if (visit !== submitVisit.current) return;
      setPreflight(result);
      setCheckedDevice(referenceDeviceId);
    } catch (cause) {
      if (visit === submitVisit.current) {
        setPreflightError(cause instanceof Error ? cause.message : "运行前检查失败");
      }
    } finally {
      if (visit === submitVisit.current) setChecking(false);
    }
  }

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={authoring ? "建参考图" : mode === "qualify" ? "验证用例" : "运行用例"}
      width={480}
      footer={
        <>
          <span className="case-footer-hint">{eligible.length ? `${eligible.length} 台设备` : "选择设备"}</span>
          <Button variant="secondary" onClick={onClose}>取消</Button>
          <Button
            variant="primary"
            icon={authoring
              ? <ImagePlus size={16} strokeWidth={1.75} />
              : mode === "qualify" ? <ShieldCheck size={16} strokeWidth={1.75} /> : <Play size={16} strokeWidth={1.75} />}
            disabled={!online || !eligible.length || busy || checking}
            disabledReason={!online
              ? "引擎未连接"
              : !eligible.length
                ? "先选择设备"
                : authoringReason}
            onClick={() => void submit()}
          >
            {busy ? "处理中…" : authoring ? "开始建图" : mode === "qualify" ? "验证" : "开始运行"}
          </Button>
        </>
      }
    >
      <div className="case-drawer-stack">
        <p className="case-drawer-copy">
          {authoring
            ? "用一台设备运行当前测试；视觉检查通过后把缺少的参考图写入本地用例包。已有图片不会被覆盖，目录安装的包不能建图。"
            : mode === "qualify"
            ? "验证会在所选设备上连续运行整个文件两遍；每个测试都通过，文件才标为已验证。"
            : testId
              ? "只运行当前选中的测试，按用例声明的平台和设备执行。"
              : "运行会执行当前文件中的全部测试，按各用例声明的平台和设备执行。"}
        </p>
        {!authoring && (
          <DeviceGroups
            devices={compatibleDevices}
            selected={eligible}
            platforms={singleScope?.platforms as CasePlatform[] | undefined}
            onApply={deviceIds => setSelected(deviceIds.filter(deviceId => selectableIds.has(deviceId)))}
          />
        )}
        <DeviceChoices
          devices={devices}
          selected={selected}
          platforms={platforms}
          runtimeKinds={runtimeKinds}
          scopes={activeScopes}
          requireAllScopes={requireAllScopes}
          multiple={!authoring}
          onChange={values => {
            if (busy) return;
            setSelected(authoring ? values.slice(-1) : values);
            if (authoring) {
              submitVisit.current++;
              setChecking(false);
              setPreflight(undefined);
              setPreflightError("");
            }
          }}
        />
        {authoring && eligible.length > 0 && (
          <div className="case-authoring-check">
            <Button
              size="sm"
              variant="secondary"
              disabled={!online || checking || busy}
              disabledReason={!online ? "引擎未连接" : undefined}
              onClick={() => void checkAuthoring()}
            >
              {checking ? "检查中…" : "检查待建图"}
            </Button>
            {preflight && (
              <span className="case-footer-hint">
                {authoringCount
                  ? `待建图 ${authoringCount} 格`
                  : "该平台没有待建图的格"}
              </span>
            )}
          </div>
        )}
        {authoring && preflightError && <p className="case-error-text" role="alert">{preflightError}</p>}
        {authoring && preflight && (
          <PreflightReport
            preflight={preflight}
            deviceList={devices}
            authoringReady={Boolean(eligible[0])}
          />
        )}
        {error && <p className="case-error-text" role="alert">{error}</p>}
      </div>
    </Drawer>
  );
}
