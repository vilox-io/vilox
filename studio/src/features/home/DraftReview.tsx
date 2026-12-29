import { useEffect, useRef, useState } from "react";
import { CheckCircle2, ShieldCheck, Sparkles } from "lucide-react";
import { call, StudioError } from "../../bridge";
import { useStudio } from "../../StudioContext";
import { Badge, Button, Drawer, Field, Input, Skeleton, toast } from "../../ui";
import { caseApi, type CaseCheck, type CasePlatform } from "../cases/api";
import {
  ExplorationCheckEditor,
  ExplorationDraftPreview,
  ExplorationLaunchFixtureField,
  ExplorationProxyOptionalField,
  launchFixtureError,
  parseExplorationSession,
  useExplorationChecks,
  useExplorationDraft,
  type ExplorationSession,
} from "../cases/AiTaskDrawer";
import { explorationDraftUsesVision } from "./exploration-draft";
import { preflightRun, startRun } from "../../run-submission";
import { PreflightReport, usePreflightSelection } from "../PreflightReport";
import type { RunPreflight, RunPreflightSelection } from "../../generated/protocol";
import { DeviceChoices } from "../cases/DeviceChoices";
import "../cases/cases.css";

function defaultCasePath() {
  const now = new Date();
  const pad = (value: number) => String(value).padStart(2, "0");
  const stamp = `${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}-${pad(now.getHours())}${pad(now.getMinutes())}${pad(now.getSeconds())}`;
  return `cases/exploration-${stamp}.vilox.ts`;
}

function casePathError(value: string) {
  const path = value.trim();
  if (!path) return "先填写新用例路径";
  if (!path.endsWith(".vilox.ts") || path.startsWith("/") || path.includes("\\")) {
    return "路径需为工作区内的 .vilox.ts 文件";
  }
  if (path.split("/").some(segment => segment === "" || segment === "." || segment === "..")) {
    return "路径需为工作区内的 .vilox.ts 文件";
  }
  return "";
}

function messageOf(cause: unknown, fallback: string) {
  return cause instanceof Error && cause.message.trim() ? cause.message : fallback;
}

function parseCaseCheck(raw: unknown): CaseCheck {
  if (!raw || typeof raw !== "object" || Array.isArray(raw)) {
    throw new Error("用例检查结果格式无效");
  }
  const value = raw as Record<string, unknown>;
  if (typeof value.ok !== "boolean" || !Array.isArray(value.errors)) {
    throw new Error("用例检查结果格式无效");
  }
  const errors: CaseCheck["errors"] = [];
  for (const rawError of value.errors) {
    if (!rawError || typeof rawError !== "object" || Array.isArray(rawError)) continue;
    const item = rawError as Record<string, unknown>;
    if (typeof item.message !== "string") continue;
    errors.push({
      line: typeof item.line === "number" && Number.isInteger(item.line) && item.line > 0
        ? item.line
        : 1,
      message: item.message,
    });
  }
  return {
    ok: value.ok,
    errors,
    usesVision: typeof value.usesVision === "boolean" ? value.usesVision : undefined,
  };
}

async function inspectSavedCase(workspace: string, path: string) {
  const check = parseCaseCheck(await call("case.check", workspace, { path }));
  let platforms: CasePlatform[] = [];
  if (check.ok) {
    try {
      const cases = await call("case.list", workspace, { path });
      const entry = Array.isArray(cases) ? cases.find(item => item.path === path) : undefined;
      platforms = Array.isArray(entry?.platforms) ? entry.platforms as CasePlatform[] : [];
    } catch {
      platforms = [];
    }
  }
  return { check, platforms };
}

export function DraftReview({
  workspace,
  sessionId,
  onClose,
}: {
  workspace: string;
  sessionId: string;
  onClose: () => void;
}) {
  const studio = useStudio();
  const explorationDraft = useExplorationDraft();
  const [session, setSession] = useState<ExplorationSession>();
  const [sessionLoading, setSessionLoading] = useState(true);
  const [sessionError, setSessionError] = useState("");
  const [reloadSession, setReloadSession] = useState(0);
  const [path, setPath] = useState(() => defaultCasePath());
  const [source, setSource] = useState("");
  const [savedPath, setSavedPath] = useState("");
  const [check, setCheck] = useState<CaseCheck>();
  const [platforms, setPlatforms] = useState<CasePlatform[]>([]);
  const [selectedDevices, setSelectedDevices] = useState<string[]>([]);
  const [saving, setSaving] = useState(false);
  const [checking, setChecking] = useState(false);
  const [qualifying, setQualifying] = useState(false);
  const [preflight, setPreflight] = useState<RunPreflight>();
  const [inspecting, setInspecting] = useState(false);
  const [launchFixture, setLaunchFixture] = useState("");
  const [proxyOptional, setProxyOptional] = useState(false);
  const [error, setError] = useState("");
  const actionVisit = useRef(0);
  const sessionVisit = useRef(0);
  const { selection: debugSelection, choice } = usePreflightSelection(preflight);
  const readyCount = debugSelection?.cells.length ?? 0;
  const contextKey = `${workspace}\u0000${sessionId}\u0000${studio.online ? "1" : "0"}`;
  const contextRef = useRef(contextKey);
  contextRef.current = contextKey;

  function clearDeviceSelection() {
    setSelectedDevices([]);
    setPreflight(undefined);
    setInspecting(false);
  }

  function invalidateDraftReview() {
    actionVisit.current++;
    explorationDraft.invalidate();
    setSource("");
    setSavedPath("");
    setCheck(undefined);
    setPlatforms([]);
    clearDeviceSelection();
    setSaving(false);
    setChecking(false);
    setQualifying(false);
    setError("");
  }

  const explorationChecks = useExplorationChecks(session, invalidateDraftReview);

  function changeLaunchFixture(value: string) {
    setLaunchFixture(value);
    invalidateDraftReview();
  }

  function changeProxyOptional(checked: boolean) {
    setProxyOptional(checked);
    invalidateDraftReview();
  }

  useEffect(() => {
    sessionVisit.current++;
    actionVisit.current++;
    explorationDraft.reset();
    explorationChecks.clear();
    setSession(undefined);
    setSessionError("");
    setSessionLoading(false);
    setPath(defaultCasePath());
    setSource("");
    setSavedPath("");
    setCheck(undefined);
    setPlatforms([]);
    clearDeviceSelection();
    setSaving(false);
    setChecking(false);
    setQualifying(false);
    setLaunchFixture("");
    setProxyOptional(false);
    setError("");
    if (!workspace || !sessionId || !studio.online) {
      if (studio.online && !workspace) setSessionError("缺少工作区。");
      else if (studio.online && !sessionId) setSessionError("缺少探索会话标识。");
      return;
    }
    let active = true;
    const visit = sessionVisit.current;
    setSessionLoading(true);
    void (async () => {
      try {
        const value = await call("agent.get", workspace, { sessionId });
        if (!active || visit !== sessionVisit.current) return;
        const next = parseExplorationSession(value);
        const valueWorkspace = value && typeof value === "object" && !Array.isArray(value)
          ? (value as Record<string, unknown>).workspaceId
          : undefined;
        if (!next || next.id !== sessionId) {
          throw new Error("未找到当前工作区的这条探索会话。");
        }
        if (typeof valueWorkspace === "string" && valueWorkspace && valueWorkspace !== workspace) {
          throw new Error("探索会话不属于当前工作区。");
        }
        setSession(next);
      } catch (cause) {
        if (!active || visit !== sessionVisit.current) return;
        setSession(undefined);
        setSessionError(messageOf(cause, "读取探索会话失败"));
      } finally {
        if (active && visit === sessionVisit.current) setSessionLoading(false);
      }
    })();
    return () => {
      active = false;
      sessionVisit.current++;
    };
  }, [workspace, sessionId, studio.online, reloadSession]);

  async function generateDraft() {
    if (!workspace || !session || session.id !== sessionId || !studio.online ||
        explorationDraft.drafting || saving || checking || qualifying ||
        explorationChecks.localStepIssue) return;
    const context = contextRef.current;
    const fixture = session.hasLaunch ? launchFixture.trim() : "";
    const generated = await explorationDraft.generate(
      workspace,
      studio.online,
      sessionId,
      explorationChecks.draftChecks,
      fixture,
      explorationChecks.draftLocalSteps,
      proxyOptional,
    );
    if (!generated || context !== contextRef.current) return;
    actionVisit.current++;
    setSource(generated.source);
    setSavedPath("");
    setCheck(undefined);
    setPlatforms([]);
    clearDeviceSelection();
    setError("");
  }

  async function saveAndCheck() {
    if (!workspace || !studio.online || !explorationDraft.preview || savedPath ||
        saving || checking || qualifying) return;
    const pathIssue = casePathError(path);
    if (pathIssue) {
      setError(pathIssue);
      return;
    }
    if (!source.trim()) {
      setError("源码不能为空。");
      return;
    }
    const target = path.trim();
    const context = contextRef.current;
    const visit = ++actionVisit.current;
    setSaving(true);
    setError("");
    setCheck(undefined);
    setPlatforms([]);
    clearDeviceSelection();
    try {
      await caseApi.saveSource(workspace, target, source, {
        createOnly: true,
        draftRequest: explorationDraft.preview.draftRequest,
      });
      if (context !== contextRef.current || visit !== actionVisit.current) return;
      setSavedPath(target);
      setSaving(false);
      setChecking(true);
      try {
        const inspection = await inspectSavedCase(workspace, target);
        if (context !== contextRef.current || visit !== actionVisit.current) return;
        setPlatforms(inspection.platforms);
        setCheck(inspection.check);
      } catch (cause) {
        if (context !== contextRef.current || visit !== actionVisit.current) return;
        setError(`${messageOf(cause, "检查用例失败")}（文件已保存，可重新检查。）`);
      } finally {
        if (context === contextRef.current && visit === actionVisit.current) setChecking(false);
      }
    } catch (cause) {
      if (context !== contextRef.current || visit !== actionVisit.current) return;
      if (cause instanceof StudioError && cause.code === "CASE_ALREADY_EXISTS") {
        setError("目标文件已存在，请修改新用例路径后再保存。");
      } else {
        setError(messageOf(cause, "保存用例失败"));
      }
    } finally {
      if (context === contextRef.current && visit === actionVisit.current) setSaving(false);
    }
  }

  async function recheckSaved() {
    if (!workspace || !studio.online || !savedPath || saving || checking || qualifying) return;
    const target = savedPath;
    const context = contextRef.current;
    const visit = ++actionVisit.current;
    setChecking(true);
    setError("");
    setCheck(undefined);
    setPlatforms([]);
    clearDeviceSelection();
    try {
      const inspection = await inspectSavedCase(workspace, target);
      if (context !== contextRef.current || visit !== actionVisit.current) return;
      setPlatforms(inspection.platforms);
      setCheck(inspection.check);
    } catch (cause) {
      if (context !== contextRef.current || visit !== actionVisit.current) return;
      setError(`${messageOf(cause, "检查用例失败")}（文件已保存，可重新检查。）`);
    } finally {
      if (context === contextRef.current && visit === actionVisit.current) setChecking(false);
    }
  }

  async function inspectDevices() {
    const context = contextRef.current;
    const visit = ++actionVisit.current;
    setInspecting(true);
    setPreflight(undefined);
    setError("");
    try {
      const report = await preflightRun(workspace, { appId: session?.appId, cases: [savedPath], deviceIds: selectedDevices });
      if (context === contextRef.current && visit === actionVisit.current) setPreflight(report);
    } catch (cause) {
      if (context === contextRef.current && visit === actionVisit.current) setError(messageOf(cause, "运行前检查失败"));
    } finally {
      if (context === contextRef.current && visit === actionVisit.current) setInspecting(false);
    }
  }

  async function startVerification(vision: boolean, selection?: RunPreflightSelection) {
    if (!workspace || !studio.online || !savedPath || !check?.ok || !selectedDevices.length || busy) return;
    if (selection && !selection.cells.length) return;
    const context = contextRef.current;
    const visit = ++actionVisit.current;
    setQualifying(true);
    setError("");
    try {
      const result = vision || selection
        ? await startRun(workspace, {
          ...(selection ?? { cases: [savedPath], deviceIds: selectedDevices }),
          appId: session?.appId, requireDevicesIdle: true,
        })
        : await caseApi.qualify(workspace, savedPath, selectedDevices, session?.appId);
      if (context !== contextRef.current || visit !== actionVisit.current) return;
      const runId = typeof result?.runId === "string" ? result.runId.trim() : "";
      if (!runId) throw new Error("验证运行 ID 无效");
      toast(vision || selection ? "运行已开始" : "验证已开始", "ok");
      if (studio.workspace === workspace) void studio.refreshRuns();
      studio.navigate("runs", { workspaceId: workspace, runId });
      onClose();
    } catch (cause) {
      if (context !== contextRef.current || visit !== actionVisit.current) return;
      setError(messageOf(cause, vision || selection ? "启动运行失败" : "启动验证失败"));
    } finally {
      if (context === contextRef.current && visit === actionVisit.current) setQualifying(false);
    }
  }

  const busy = saving || checking || qualifying || inspecting;
  const pathIssue = casePathError(path);
  const preview = explorationDraft.preview;
  const includesVision = check?.usesVision ??
    (source === preview?.source ? explorationDraftUsesVision(preview) : undefined);
  const launchFixtureIssue = session?.hasLaunch ? launchFixtureError(launchFixture) : "";
  const localStepIssue = explorationChecks.localStepIssue;
  const draftDisabledReason = !studio.online
    ? "引擎未连接"
    : sessionLoading
      ? "正在读取探索会话"
      : !session
        ? "探索会话不可用"
        : localStepIssue
          ? localStepIssue
          : launchFixtureIssue
            ? launchFixtureIssue
            : explorationChecks.hasUnfilledCheck
              ? "请为选中的检查项指定预期"
              : busy || explorationDraft.drafting
                ? "正在处理当前操作"
                : undefined;
  const saveDisabledReason = !studio.online
    ? "引擎未连接"
    : !explorationDraft.preview
      ? "先生成动作草稿"
      : saving || checking
        ? "正在保存或检查"
        : pathIssue || (!source.trim() ? "源码不能为空" : undefined);
  const qualifyDisabledReason = !studio.online
    ? "引擎未连接"
    : !selectedDevices.length
      ? "先选择至少一台设备"
      : undefined;

  function verificationButton(vision: boolean) {
    return (
      <Button
        variant={includesVision === undefined ? "secondary" : "primary"}
        icon={<ShieldCheck size={16} strokeWidth={1.75} />}
        disabled={!studio.online || !selectedDevices.length || busy}
        disabledReason={qualifyDisabledReason}
        onClick={() => void startVerification(vision)}
      >{qualifying ? "启动中…" : vision ? "运行并审查视觉" : "验证并查看运行"}</Button>
    );
  }

  return (
    <Drawer
      open
      onClose={onClose}
      title="审阅动作草稿"
      width={640}
      footer={
        <>
          <span className="case-footer-hint">{savedPath || path || sessionId}</span>
          <Button variant="secondary" onClick={onClose}>{savedPath ? "关闭" : "取消"}</Button>
          {savedPath ? (
            check?.ok ? (
              <>
                {includesVision !== false && verificationButton(true)}
                {includesVision !== true && verificationButton(false)}
              </>
            ) : (
              <Button
                variant="primary"
                disabled={!studio.online || busy}
                disabledReason={!studio.online ? "引擎未连接" : checking ? "正在检查" : undefined}
                onClick={() => void recheckSaved()}
              >{checking ? "检查中…" : "重新检查"}</Button>
            )
          ) : (
            <Button
              variant="primary"
              icon={<Sparkles size={16} strokeWidth={1.75} />}
              disabled={!studio.online || !explorationDraft.preview || !source.trim() || busy || Boolean(pathIssue)}
              disabledReason={saveDisabledReason}
              onClick={() => void saveAndCheck()}
            >{saving ? "保存中…" : checking ? "检查中…" : "保存并检查"}</Button>
          )}
        </>
      }
    >
      <div className="case-drawer-stack">
        {!studio.online && (
          <p className="case-muted-line">引擎未连接，暂不能读取、保存或验证探索草稿。</p>
        )}
        {studio.online && sessionError && (
          <>
            <p className="case-error-text" role="alert">{sessionError}</p>
            <div>
              <Button size="sm" variant="secondary" onClick={() => setReloadSession(value => value + 1)}>
                重新读取
              </Button>
            </div>
          </>
        )}
        {studio.online && sessionLoading && <Skeleton lines={6} />}
        {studio.online && !sessionLoading && !sessionError && !session && (
          <p className="case-muted-line">当前没有可审阅的探索会话。</p>
        )}
        {session && !sessionLoading && (
          <>
            <div className="case-plan-head">
              <strong>{session.title}</strong>
              <Badge tone="muted">未验证</Badge>
              <span className="case-muted-line">会话 {session.id.slice(-6)}</span>
            </div>
            <p className="case-muted-line">
              仅使用这条探索会话。节点按动作顺序排列，切换时点会保留已选检查及预期。
            </p>
            <ExplorationCheckEditor
              checks={explorationChecks}
              disabled={explorationDraft.drafting || busy || Boolean(savedPath)}
            />
            {session.hasLaunch && (
              <ExplorationLaunchFixtureField
                value={launchFixture}
                disabled={explorationDraft.drafting || busy || Boolean(savedPath)}
                onChange={changeLaunchFixture}
              />
            )}
            <ExplorationProxyOptionalField
              checked={proxyOptional}
              disabled={explorationDraft.drafting || busy || Boolean(savedPath)}
              onChange={changeProxyOptional}
            />
            {!savedPath && (
              <div>
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={explorationDraft.drafting || busy}
                  disabledReason={draftDisabledReason}
                  onClick={() => void generateDraft()}
                >{explorationDraft.drafting ? "生成中…" : explorationDraft.preview ? "更新预览" : "生成动作草稿"}</Button>
                {explorationChecks.draftChecks.length === 0 && !explorationChecks.hasUnfilledCheck && (
                  <p className="case-warning-text" role="status">
                    未选择任何检查，生成的草稿将不含任何断言，只能回放动作。
                  </p>
                )}
              </div>
            )}
            {explorationDraft.error && (
              <p className="case-error-text" role="alert">{explorationDraft.error}</p>
            )}
            {explorationDraft.preview && (
              <>
                <ExplorationDraftPreview
                  draft={explorationDraft.preview}
                  source={source}
                  editable={!savedPath && !busy}
                  onChange={value => {
                    setSource(value);
                    setError("");
                  }}
                  ariaLabel="可编辑动作草稿源码"
                />
                {!savedPath ? (
                  <Field
                    label="新用例路径"
                    hint="只创建新文件，不会覆盖已有用例。"
                    error={pathIssue || undefined}
                  >
                    <Input
                      value={path}
                      disabled={busy}
                      placeholder="cases/exploration.vilox.ts"
                      autoComplete="off"
                      onChange={event => {
                        setPath(event.target.value);
                        setError("");
                      }}
                    />
                  </Field>
                ) : (
                  <div style={{ display: "grid", gap: 8 }}>
                    <div className="case-plan-head">
                      <Badge tone="info">已保存为新文件</Badge>
                      <code style={{ overflowWrap: "anywhere" }}>{savedPath}</code>
                      <Button size="sm" variant="ghost" disabled={busy} onClick={() => {
                        studio.navigate("cases", { workspaceId: workspace, casesTab: "mine", casePath: savedPath });
                        onClose();
                      }}>在编辑器中打开</Button>
                    </div>
                    {checking && <p className="case-muted-line">正在检查已保存用例…</p>}
                    {check?.ok && (
                      <p className="case-ok-text">
                        <CheckCircle2 size={16} strokeWidth={1.75} />
                        用例检查通过
                      </p>
                    )}
                    {check && !check.ok && (
                      <>
                        <p className="case-error-text" role="alert">用例检查未通过：</p>
                        {check.errors.length > 0 && (
                          <ul className="case-check-errors">
                            {check.errors.map((item, index) => (
                              <li key={index}>
                                <span>第 {item.line} 行</span>
                                <code>{item.message}</code>
                              </li>
                            ))}
                          </ul>
                        )}
                      </>
                    )}
                  </div>
                )}
                {check?.ok && savedPath && (
                  <section style={{ display: "grid", gap: 12, paddingTop: 16, borderTop: "1px solid var(--border)" }}>
                    {includesVision === undefined ? (
                      <p className="case-muted-line">
                        无法确定已保存的用例是否需要模型。含视觉审查或模型定位时，选择「运行并审查视觉」，每台设备运行一次，不计入验证资格。纯确定性用例选择「验证并查看运行」，每台设备连跑两次。
                      </p>
                    ) : (
                      <>
                        <div className="case-plan-head">
                          <strong>{includesVision ? "运行并执行视觉审查" : "在设备上验证"}</strong>
                          <span className="case-muted-line">
                            {includesVision ? "普通运行 · 每台设备一次" : "每台设备连跑两次"}
                          </span>
                        </div>
                        <p className="case-muted-line">
                          {includesVision
                            ? "此用例需要模型参与，普通运行不计入验证资格。模型不可用或证据不足时，视觉审查保持未验证。"
                            : "验证会重置状态后连续运行两次，最近一次验证全部通过才算已验证。"}
                        </p>
                      </>
                    )}
                    {studio.devicesStatus === "loading" && !studio.devices.length
                      ? <Skeleton lines={3} />
                      : (
                        <DeviceChoices
                          devices={studio.devices}
                          selected={selectedDevices}
                          platforms={platforms}
                          onChange={deviceIds => {
                            if (busy) return;
                            setPreflight(undefined);
                            setSelectedDevices(deviceIds);
                            setError("");
                          }}
                        />
                      )}
                    <div>
                      <Button size="sm" variant="secondary" disabled={busy}
                        disabledReason={qualifyDisabledReason} onClick={() => void inspectDevices()}>
                        {inspecting ? "检查中…" : "调试前检查"}
                      </Button>
                      {readyCount > 0 && debugSelection && (
                        <Button size="sm" variant="secondary"
                          disabled={!studio.online || !selectedDevices.length || busy}
                          disabledReason={qualifyDisabledReason}
                          onClick={() => void startVerification(false, debugSelection)}>
                          单次调试（{readyCount} 格）
                        </Button>
                      )}
                      {preflight && (
                        <PreflightReport preflight={preflight} deviceList={studio.devices}
                          caChoice={{ ...choice, disabled: busy }} />
                      )}
                      {readyCount ? (
                        <p className="case-muted-line">单次调试所选 {readyCount} 格。验证资格需要整份用例连续通过两次。</p>
                      ) : null}
                    </div>
                  </section>
                )}
              </>
            )}
            {error && <p className="case-error-text" role="alert">{error}</p>}
          </>
        )}
      </div>
    </Drawer>
  );
}
