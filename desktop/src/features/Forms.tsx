import { deviceLabel, deviceState } from "../device-state";
import { TaskNetworkPreparation } from "./NetworkCapture";
import { useRunSubmission } from "../run-submission";
import { useEffect, useState } from "react";
import { call } from "../bridge";
import { APP_PLATFORMS, workspaceApps } from "../workspace-apps";
import { PathPicker } from "../native-picker";
import type { Perform, Draft, Session } from "../types";
import type {
  Device,
  Workspace,
  Run,
  Hold,
  Observation,
  UINode,
  Attempt,
  CaseVersion,
  Flow,
  EvidenceItem,
  MethodParams,
} from "../generated/protocol";
import {
  Badge,
  Empty,
  Modal,
  date,
  json,
  names,
} from "../components/ui";

export type RunCoverageTarget = MethodParams<"run.start">["coverageTargets"][number];
export function coverageTargetLabel(target: RunCoverageTarget) {
  return { android: "Android", ios: "iOS", harmony: "HarmonyOS" }[target.platform] + " · " +
    (target.runtimeKind === "physical" ? "真机" : "模拟器");
}

export function CoverageTargetChoices({ targets, onChange, devices, candidateIds, disabled = false, legend = "覆盖目标" }: {
  targets: RunCoverageTarget[]; onChange: (targets: RunCoverageTarget[]) => void;
  devices: Device[]; candidateIds: string[]; disabled?: boolean; legend?: string;
}) {
  return <fieldset className="run-coverage">
    <legend>{legend}</legend>
    <p className="muted">先明确本次要覆盖的平台和设备类别，再选择候选设备。同一类别增加候选设备不会增加覆盖目标数。</p>
    <div className="run-coverage-grid">{APP_PLATFORMS.flatMap(platform => (["physical", "simulator"] as const).map(runtimeKind => {
      const target = { platform, runtimeKind };
      const selected = targets.some(item => item.platform === platform && item.runtimeKind === runtimeKind);
      const candidates = devices.filter(device => candidateIds.includes(device.deviceId) && device.platform === platform && device.kind === runtimeKind).length;
      return <label className="check-label" key={platform + ":" + runtimeKind}>
        <input type="checkbox" checked={selected} disabled={disabled} onChange={event => onChange(event.target.checked
          ? [...targets, target]
          : targets.filter(item => item.platform !== platform || item.runtimeKind !== runtimeKind))} />
        {coverageTargetLabel(target)} · 已选 {candidates} 台候选设备
      </label>;
    }))}</div>
    <p>已选 {targets.length} 个覆盖目标。每个适用用例按这些目标统计；没有匹配候选的目标仍保留在本次覆盖范围中。</p>
  </fieldset>;
}
export function WorkspaceForm({
  submit,
}: {
  submit: (v: MethodParams<"workspace.create">) => Promise<void>;
}) {
  const [root, setRoot] = useState("");
  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        const f = new FormData(e.currentTarget);
        void submit({
          name: String(f.get("name") ?? ""),
          root: String(f.get("root") ?? ""),
          apps: workspaceApps(f),
          backendOrigins: [],
        });
      }}
    >
      <label>
        工作区名称
        <input name="name" required placeholder="例如：商城三端回归" />
      </label>
      <label>
        作者项目目录
        <input name="root" required placeholder="Engine 所在电脑项目的绝对路径" value={root} onChange={(event) => setRoot(event.target.value)} />
      </label>
      <PathPicker mode="workspace" scope="new-workspace" enabled onPick={(paths) => setRoot(paths[0])}>选择项目目录</PathPicker>
      <p className="muted">这是 Engine 所在电脑已有的项目目录；填写路径不会上传或复制文件。</p>
      <div className="form-grid">
        {APP_PLATFORMS.map((p) => (
          <label key={p}>
            {p === "android"
              ? "Android 包名"
              : p === "ios"
                ? "iOS Bundle ID"
                : "Harmony Bundle Name"}
            <input name={p} />
          </label>
        ))}
      </div>
      <button className="primary">创建工作区</button>
    </form>
  );
}
export function RunForm({
  workspace, devices, versions, sessions, online, perform, deviceApps,
  initialDefinition = "", initialDevices = [], initialNetworkSessions = {}, sourceRunId, onStarted,
}: {
  workspace: string; devices: Device[]; versions: CaseVersion[]; sessions: Session[];
  online: boolean; perform: Perform; deviceApps: Record<string, string>;
  initialDefinition?: string; initialDevices?: string[]; initialNetworkSessions?: Record<string, string>;
  sourceRunId?: string;
  onStarted: (run: Run) => void;
}) {
  const [definitionHash, setDefinitionHash] = useState(initialDefinition);
  const [deviceIds, setDeviceIds] = useState(initialDevices);
  const [coverageTargets, setCoverageTargets] = useState<RunCoverageTarget[]>([]);
  const [networkSessions, setNetworkSessions] = useState<Record<string, string>>(initialNetworkSessions);
  const [networkReady, setNetworkReady] = useState(false);
  const [partialReady, setPartialReady] = useState(false);
  const [error, setError] = useState("");
  const submission = useRunSubmission(workspace, perform, onStarted);
  const selectedNetworks = Object.fromEntries(deviceIds.flatMap(deviceId => networkSessions[deviceId] ? [[deviceId, networkSessions[deviceId]]] : []));
  const needsNetworkApproval = Object.keys(selectedNetworks).length > 0;
  return <form onChange={event => {
    const next = new FormData(event.currentTarget).getAll("devices").map(String);
    if (next.join("\n") !== deviceIds.join("\n")) { setDeviceIds(next); setNetworkReady(false); }
  }} onSubmit={event => {
    event.preventDefault();
    const form = new FormData(event.currentTarget);
    const selectedDevices = form.getAll("devices").map(String);
    if (!coverageTargets.length) { setError("请明确选择本次覆盖的平台和设备类别。"); return; }
    if (needsNetworkApproval && !networkReady || !definitionHash || submission.blocked) return;
    void submission.submit({ definitionHash, coverageTargets, deviceIds: selectedDevices, kind: "regression",
      ...(sourceRunId ? { sourceRunId } : {}),
      allowFlaky: form.get("flaky") === "on", debug: form.get("debug") === "on", networkSessions: selectedNetworks });
  }}>
    {sourceRunId && <p>本次运行来源：<code>{sourceRunId}</code>。原报告保持封存；请核对本次版本、设备和网络授权。</p>}
    <label>已冻结版本
      <select name="definition" required value={definitionHash} disabled={!online} onChange={event => {
        setDefinitionHash(event.target.value); setNetworkReady(false); setError("");
      }}>
        <option value="">选择冻结版本</option>
        {initialDefinition && !versions.some(version => version.definitionHash === initialDefinition) && <option value={initialDefinition}>原冻结版本 · {initialDefinition.slice(0, 16)}</option>}
        {versions.map(version => <option key={version.caseId + version.version} value={version.definitionHash}>{version.title} · v{version.version}</option>)}
      </select>
    </label>
    {!versions.length && !initialDefinition && <p className="muted">先在用例页保存、校验并冻结一个版本。</p>}
    <p className="muted">运行使用所选冻结定义。网络授权中的 App 是当前项目建议，批准前请核对；引擎会按真正冻结的 App 和设备身份校验，不会用当前编辑器改写旧版本。</p>
    <CoverageTargetChoices targets={coverageTargets} onChange={targets => { setCoverageTargets(targets); setError(""); }}
      devices={devices} candidateIds={deviceIds} disabled={!online || submission.busy} />
    <fieldset>
      <legend>候选设备池</legend>
      <p className="muted">引擎从候选池为覆盖目标分配设备。同类候选可以替换或分担任务，不会各自新增一份覆盖。</p>
      {!deviceIds.length && <p role="status">尚未选择候选。可以先创建任务；覆盖目标会等待后续分配设备。</p>}
      {devices.map(device => <label className="check-label" key={device.deviceId}>
        <input name="devices" type="checkbox" value={device.deviceId} defaultChecked={deviceIds.includes(device.deviceId)} disabled={!online || submission.busy} />
        {deviceLabel(device)} · {device.platform} · {device.kind === "unknown" ? "类别待确认" : device.kind === "physical" ? "真机" : "模拟器"} · {deviceState(device).label}
      </label>)}
      {deviceIds.filter(id => !devices.some(device => device.deviceId === id)).map(id => <label className="check-label" key={id}>
        <input name="devices" type="checkbox" value={id} defaultChecked disabled={!online || submission.busy} />
        {deviceLabel(undefined, id)} · 未出现在当前设备清单中；可保留候选或明确取消。
      </label>)}
    </fieldset>
    {definitionHash && <TaskNetworkPreparation key={workspace + ":" + definitionHash} workspace={workspace} definitionHash={definitionHash}
      devices={devices} deviceIds={deviceIds} sessions={sessions} selected={networkSessions}
      emptyDeviceHint="候选池为空，可以先创建任务并等待后续分配设备。选择设备后，再按需准备网络会话；未选择会话不需要网络授权。"
      online={online} perform={perform} deviceApps={deviceApps} onReady={(ready, partial) => { setNetworkReady(ready); setPartialReady(partial); }}
      onSelect={(deviceId, sessionId) => { setNetworkSessions(before => ({ ...before, [deviceId]: sessionId })); setNetworkReady(false); }} />}
    <label className="check-label"><input name="debug" type="checkbox" />在每项 SDK 操作前暂停，使用调试页逐步放行</label>
    <label className="check-label"><input name="flaky" type="checkbox" />允许不稳定结果使用退出码 0（仍标为不稳定）</label>
    {(error || submission.error) && <p role="alert">{error || submission.error}</p>}
    {submission.pending && <p role="status">原运行提交尚未确认；设备与网络归属由引擎核对。<button type="button" disabled={!online || submission.busy} onClick={() => void submission.readback()}>读回原运行提交</button></p>}
    <button className="primary" disabled={!online || submission.blocked || !definitionHash || !coverageTargets.length || needsNetworkApproval && !networkReady}>{!deviceIds.length ? "创建任务并等待分配" : partialReady ? "运行并记录未就绪候选" : "发起回归"}</button>
  </form>;
}
