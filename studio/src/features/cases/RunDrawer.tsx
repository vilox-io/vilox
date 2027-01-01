import { useState } from "react";
import { Play, ShieldCheck } from "lucide-react";
import { Button, Drawer } from "../../ui";
import type { CasePlatform, DeviceLite } from "./api";
import { PreflightReport, ReviewRunHistory } from "../PreflightReport";
import { caseRunSelector, useRunSubmission } from "../../run-submission";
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

  const qualify = mode === "qualify";
  const submission = useRunSubmission(workspace, online && eligible.length ? {
    cases: [qualify ? path : caseRunSelector({ path, testId })],
    deviceIds: eligible,
    kind: mode,
  } : null, runId => {
    onStarted(runId);
    onClose();
  });
  const { preflight, busy, error, readyCount, submit } = submission;
  const disabledReason = !online ? "引擎未连接"
    : !eligible.length ? "先选择设备"
    : qualify && submission.qualificationBlocked ? "验证需要整个文件在所选设备上就绪"
    : preflight && !readyCount ? "没有就绪格" : undefined;

  return (
    <Drawer
      open
      onClose={onClose}
      closeDisabledReason={submission.starting ? "正在提交" : undefined}
      title={mode === "qualify" ? "验证用例" : "运行用例"}
      width={480}
      footer={
        <>
          <span className="case-footer-hint">{eligible.length ? `${eligible.length} 台设备` : "选择设备"}</span>
          <Button variant="secondary" disabled={submission.starting} onClick={onClose}>取消</Button>
          {submission.unconfirmedWorkspace ? (
            <ReviewRunHistory workspace={submission.unconfirmedWorkspace} onClose={onClose} />
          ) : <Button
            variant="primary"
            icon={mode === "qualify" ? <ShieldCheck size={16} strokeWidth={1.75} /> : <Play size={16} strokeWidth={1.75} />}
            disabled={busy}
            disabledReason={disabledReason}
            onClick={() => void submit(qualify ? "qualify" : "ready")}
          >
            {busy ? "处理中…" : qualify ? "验证" : preflight ? `运行所选项（${readyCount}）` : "开始运行"}
          </Button>}
        </>
      }
    >
      <div className="case-drawer-stack" inert={busy}>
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
        <PreflightReport submission={submission} deviceList={devices} allowDebug={!qualify} />
        {error && <p className="case-error-text" role="alert">{error}</p>}
      </div>
    </Drawer>
  );
}
