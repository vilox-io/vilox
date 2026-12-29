import { useEffect, useRef, useState } from "react";
import { Play, ShieldCheck } from "lucide-react";
import { Button, Drawer } from "../../ui";
import { caseApi, type CasePlatform, type DeviceLite } from "./api";
import { caseRunSelector, startRun } from "../../run-submission";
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
  mode: "run" | "qualify";
  onStarted: (runId: string) => void;
}) {
  const [selected, setSelected] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const submitVisit = useRef(0);

  useEffect(() => {
    submitVisit.current++;
    if (!open) return;
    setSelected([]);
    setError("");
    setBusy(false);
    return () => {
      submitVisit.current++;
    };
  }, [open, workspace, path, testId, mode]);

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
  const eligible = selected.filter(deviceId => selectableIds.has(deviceId));
  const compatibleDevices = devices.filter(device =>
    singleScope
      ? deviceScopesAllow(device, [{ runtimeKinds: singleScope.runtimeKinds }])
      : deviceScopesAllow(device, activeScopes, requireAllScopes)
  );

  async function submit() {
    if (!eligible.length || busy) return;
    setBusy(true);
    setError("");
    const visit = ++submitVisit.current;
    try {
      const result = mode === "qualify"
        ? await caseApi.qualify(workspace, path, eligible)
        : await startRun(workspace, { cases: [caseRunSelector({ path, testId })], deviceIds: eligible });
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

  return (
    <Drawer
      open={open}
      onClose={onClose}
      title={mode === "qualify" ? "验证用例" : "运行用例"}
      width={480}
      footer={
        <>
          <span className="case-footer-hint">{eligible.length ? `${eligible.length} 台设备` : "选择设备"}</span>
          <Button variant="secondary" onClick={onClose}>取消</Button>
          <Button
            variant="primary"
            icon={mode === "qualify" ? <ShieldCheck size={16} strokeWidth={1.75} /> : <Play size={16} strokeWidth={1.75} />}
            disabled={!online || !eligible.length || busy}
            disabledReason={!online ? "引擎未连接" : !eligible.length ? "先选择设备" : undefined}
            onClick={() => void submit()}
          >
            {busy ? "处理中…" : mode === "qualify" ? "验证" : "开始运行"}
          </Button>
        </>
      }
    >
      <div className="case-drawer-stack">
        <p className="case-drawer-copy">
          {mode === "qualify"
            ? "验证会在所选设备上连续运行整个文件两遍；每个测试都通过，文件才标为已验证。"
            : testId
              ? "只运行当前选中的测试，按用例声明的平台和设备执行。"
              : "运行会执行当前文件中的全部测试，按各用例声明的平台和设备执行。"}
        </p>
        <DeviceGroups
          devices={compatibleDevices}
          selected={eligible}
          platforms={singleScope?.platforms as CasePlatform[] | undefined}
          onApply={deviceIds => setSelected(deviceIds.filter(deviceId => selectableIds.has(deviceId)))}
        />
        <DeviceChoices
          devices={devices}
          selected={selected}
          platforms={platforms}
          runtimeKinds={runtimeKinds}
          scopes={activeScopes}
          requireAllScopes={requireAllScopes}
          onChange={setSelected}
        />
        {error && <p className="case-error-text" role="alert">{error}</p>}
      </div>
    </Drawer>
  );
}
