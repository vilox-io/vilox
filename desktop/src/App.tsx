import { useCallback, useEffect, useRef, useState } from "react";
import { call, StudioError, subscribe, startEngine } from "./bridge";
import { cacheReport, cachedReport, cachedReports, ReportCacheWriteError, type Report } from "./cache";
import {SCHEMA_HASH} from "./generated/protocol";
import type { PreparationSummary, DiscoveryCandidate, Device, Workspace, Run, CaseVersion, Hold, CaseDraftBase } from "./generated/protocol";
import type { Draft, Session } from "./types";
import { Badge, Empty, Modal, DeviceChoices, json } from "./components/ui";
import { WorkspaceForm, RunForm } from "./features/Forms";
import { DeviceCard } from "./features/Devices";
import { CaseEditor, type CaseDraftOpenRequest } from "./features/Cases";
import { RunTable, ReportView } from "./features/Runs";
import { NetworkPage } from "./features/Network";
import { Settings } from "./features/Settings";
import { LiveRun } from "./features/LiveRun";
import { BootRecovery } from "./features/BootRecovery";
import { downloadMessage, retainDownloadFeedback, subscribeNativeDownloads, type DownloadFeedback } from "./native-download";
import { createSnapshotRefreshCoordinator, snapshotViewForEvent, type SnapshotRefreshCoordinator, type SnapshotView } from "./snapshot-refresh";
type Page = "工作台" | "设备" | "用例" | "运行" | "网络" | "设置";
type StudioLiveSnapshot = {
  schemaHash: string; asOf: string; preparations: PreparationSummary[];
  workspaces: Workspace[]; devices: Device[]; candidates: DiscoveryCandidate[]; manualHolds: Hold[];
};
type StudioHistorySnapshot = { runs: Run[]; drafts: Draft[]; versions: CaseVersion[]; sessions: Session[] };
type StudioSnapshot = StudioLiveSnapshot & Partial<StudioHistorySnapshot>;
export async function openCurrentReport({ workspace, runId, online, current, opened, unavailable, cacheUnavailable }: {
  workspace: string; runId: string; online: boolean; current: () => boolean;
  opened: (report: Report) => void; unavailable: (message: string) => void; cacheUnavailable: (message: string) => void;
}, io = {
  read: (workspace: string, runId: string) => call<Report>("report.get", workspace, { runId }),
  remember: cacheReport,
  cached: cachedReport,
}) {
  if (!current()) return;
  try {
    let cacheWarning = "";
    let value = online ? await io.read(workspace, runId) : await io.cached(runId);
    if (!current()) return;
    if (value.workspaceId !== workspace || value.run.workspaceId !== workspace || value.run.runId !== runId)
      throw new Error("报告身份与当前运行或工作区不一致");
    if (online) {
      try {
        value = await io.remember(value);
      } catch (error) {
        if (!(error instanceof ReportCacheWriteError)) throw error;
        value = error.report;
        cacheWarning = error.message;
      }
      if (!current()) return;
      if (value.workspaceId !== workspace || value.run.workspaceId !== workspace || value.run.runId !== runId)
        throw new Error("已校验报告身份与当前运行或工作区不一致");
    }
    if (current()) opened(value);
    if (cacheWarning && current()) cacheUnavailable(cacheWarning);
  } catch (error) {
    if (current()) unavailable(error instanceof Error ? error.message : "报告不可用");
  }
}
export function App() {
  const [page, setPage] = useState<Page>("工作台");
  const [workspaces, setWorkspaces] = useState<Workspace[]>([]);
  const [workspace, setWorkspace] = useState(
    localStorage.getItem("vilox:selected-workspace") ?? "",
  );
  const [devices, setDevices] = useState<Device[]>([]);
  const [candidates, setCandidates] = useState<DiscoveryCandidate[]>([]);
  const [manualHolds, setManualHolds] = useState<Hold[]>([]);
  const [preparations,setPreparations]=useState<PreparationSummary[]>([]);
  const [runs, setRuns] = useState<Run[]>([]);
  const [drafts, setDrafts] = useState<Draft[]>([]);
  const [draftOpenRequest, setDraftOpenRequest] = useState<CaseDraftOpenRequest>();
  const draftOpenSequence = useRef(0);
  const [versions, setVersions] = useState<CaseVersion[]>([]);
  const [sessions, setSessions] = useState<Session[]>([]);
  const [online, setOnline] = useState(false);
  const connectionOnline = useRef(online);
  connectionOnline.current = online;
  const [snapshotAsOf, setSnapshotAsOf] = useState("0");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [reportCacheWarning, setReportCacheWarning] = useState("");
  const [notice, setNotice] = useState("");
  const [downloads, setDownloads] = useState<DownloadFeedback[]>([]);
  useEffect(() => subscribeNativeDownloads("__TAURI_INTERNALS__" in window, (feedback) => {
    setDownloads((current) => retainDownloadFeedback(current, feedback));
  }), []);
  const [dialog, setDialog] = useState<"workspace" | "run" | "explore" | null>(
    null,
  );
  const [report, setReport] = useState<Report | null>(null);

  const [selectedRun, setSelectedRun] = useState<Run | null>(null);
  const [attention, setAttention] = useState<Device | null>(null);
  const recoveryDevice = attention
    ? devices.find((device) => device.deviceId === attention.deviceId)
    : undefined;
  useEffect(() => {
    if (!attention) return;
    const current = devices.find((device) => device.deviceId === attention.deviceId);
    if (current !== attention) setAttention(current ?? null);
  }, [devices, attention]);
  const [search, setSearch] = useState(false);
  const [connectionRevision, setConnectionRevision] = useState(0);
  const selectedWorkspace = useRef(workspace);
  selectedWorkspace.current = workspace;
  const mounted = useRef(true);
  const workspaceVisit = useRef(0);
  const refreshOwner = useRef<{ key: string; coordinator: SnapshotRefreshCoordinator } | null>(null);
  const reportRequest = useRef(0);
  const visit = workspaceVisit.current;
  const operations = useRef(new Map<number, number>());
  function openDraft(sourceWorkspace: string, reference: CaseDraftBase) {
    if (!mounted.current || selectedWorkspace.current !== workspace || workspaceVisit.current !== visit) return;
    if (sourceWorkspace !== workspace || !reference || typeof reference.caseId !== "string" || !reference.caseId ||
        !Number.isSafeInteger(reference.revision) || reference.revision < 1) {
      setError("草稿来源身份与当前工作区不一致，未打开草稿。");
      return;
    }
    if (!connectionOnline.current) {
      setError("执行引擎离线，暂时无法核对并打开当前草稿。");
      return;
    }
    setDraftOpenRequest({ caseId: reference.caseId, revision: reference.revision, workspaceId: sourceWorkspace, request: ++draftOpenSequence.current });
    setReport(null); setPage("用例");
  }
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      refreshOwner.current?.coordinator.dispose();
      refreshOwner.current = null;
    };
  }, []);
  const chooseWorkspace = useCallback((next: string) => {
    if (selectedWorkspace.current !== next) {
      workspaceVisit.current++;
      refreshOwner.current?.coordinator.dispose();
      refreshOwner.current = null;
    }
    selectedWorkspace.current = next;
    setWorkspace(next);
    setManualHolds([]); setDevices([]); setPreparations([]); setCandidates([]);
    setReport(null); setSelectedRun(null); setAttention(null);
    setDraftOpenRequest(undefined);
    setSnapshotAsOf("0");
    setError(""); setNotice(""); setReportCacheWarning("");
    setBusy((operations.current.get(workspaceVisit.current) ?? 0) > 0);
    if (next) localStorage.setItem("vilox:selected-workspace", next);
    else localStorage.removeItem("vilox:selected-workspace");
  }, []);
  const refresh = useCallback((view: SnapshotView = "full"): Promise<boolean> => {
    const current = () => mounted.current && selectedWorkspace.current === workspace && workspaceVisit.current === visit;
    if (!current()) return Promise.resolve(false);
    const key = visit + ":" + workspace;
    if (refreshOwner.current?.key !== key) {
      refreshOwner.current?.coordinator.dispose();
      const coordinator = createSnapshotRefreshCoordinator<StudioSnapshot>({
        current,
        read: (requested) => call<StudioSnapshot>("studio.snapshot", workspace, requested === "live" ? { view: "live" } : {}),
        publish(snapshot, requested) {
          if(snapshot.schemaHash!==SCHEMA_HASH)throw new StudioError("PROTOCOL_SCHEMA_MISMATCH","执行引擎与客户端版本不一致，请启动与当前客户端匹配的执行引擎。");
          const fields = requested === "live"
            ? [snapshot.workspaces, snapshot.devices, snapshot.candidates, snapshot.manualHolds, snapshot.preparations]
            : [snapshot.workspaces, snapshot.devices, snapshot.candidates, snapshot.manualHolds, snapshot.preparations, snapshot.runs, snapshot.drafts, snapshot.versions, snapshot.sessions];
          if (typeof snapshot.asOf !== "string" || fields.some((value) => !Array.isArray(value)))
            throw new StudioError("STUDIO_SNAPSHOT_INVALID", "执行引擎的工作区事实不完整，请启动当前版本执行引擎。");
          setOnline(true);
          setWorkspaces(snapshot.workspaces);
          if (!workspace && snapshot.workspaces.length) {
            chooseWorkspace(snapshot.workspaces[0].workspaceId);
            return false;
          }
          setDevices(snapshot.devices);
          setCandidates(snapshot.candidates);
          setManualHolds(snapshot.manualHolds);
          setPreparations(snapshot.preparations);
          if (requested === "full") {
            const complete = snapshot as StudioLiveSnapshot & StudioHistorySnapshot;
            setRuns([...complete.runs].reverse());
            setDrafts(complete.drafts);
            setVersions(complete.versions);
            setSessions(complete.sessions);
            // A live cursor covers only live facts, never CaseEditor/Verification
            // prerequisites or their full snapshot revision.
            setSnapshotAsOf(snapshot.asOf);
          }
          return true;
        },
        async failed(e, requested) {
          if (e instanceof StudioError && ["PROTOCOL_SCHEMA_MISMATCH", "STUDIO_SNAPSHOT_INVALID"].includes(e.code)) setError(e.message);
          if (e instanceof StudioError && e.code === "NOT_FOUND" && workspace) {
            chooseWorkspace("");
            setOnline(true);
            return;
          }
          setOnline(false);
          setDevices([]);setManualHolds([]);setPreparations([]);setCandidates([]);
          if (requested === "live") return;
          const saved = await cachedReports(workspace || undefined).catch(
            () => [],
          );
          if (current() && refreshOwner.current?.coordinator === coordinator)
            setRuns(saved.map((r) => r.run).reverse());
        },
      });
      refreshOwner.current = { key, coordinator };
    }
    return refreshOwner.current.coordinator.request(view);
  }, [workspace, visit, chooseWorkspace]);
  useEffect(() => {
    let disposed = false;
    let disconnected = false;
    let stop: (() => void) | undefined;
    const current = () => !disposed && mounted.current && selectedWorkspace.current === workspace && workspaceVisit.current === visit;
    function offline() {
      if (!current() || disconnected) return;
      disconnected = true;
      refreshOwner.current?.coordinator.dispose();
      refreshOwner.current = null;
      stop?.();
      stop = undefined;
      setOnline(false);
      setDevices([]);setManualHolds([]);setPreparations([]);setCandidates([]);
      void cachedReports(workspace || undefined).then((saved) => {
        // A new refresh owns any later result. Do not let an older offline
        // cache read replace the history it has just published.
        if (current() && !refreshOwner.current) setRuns(saved.map((r) => r.run).reverse());
      }).catch(() => {});
    }
    void (async () => {
      const ready = await refresh("full");
      if (disposed || !ready) return;
      const dispose = await subscribe(
        workspace,
        (event) => {
          if (!current() || disconnected) return;
          // Every subscription starts after a full read establishes this owner.
          void refreshOwner.current?.coordinator.invalidate(snapshotViewForEvent(event?.kind));
        },
        offline,
      );
      if (disposed || disconnected) dispose();
      else stop = dispose;
    })().catch(offline);
    return () => {
      disposed = true;
      stop?.();
    };
  }, [refresh, workspace, visit, connectionRevision]);
  const perform = useCallback(
    async <T,>(fn: () => Promise<T>, message?: string): Promise<T | undefined> => {
      const current = () => mounted.current && selectedWorkspace.current === workspace && workspaceVisit.current === visit;
      if (!current()) return undefined;
      operations.current.set(visit, (operations.current.get(visit) ?? 0) + 1);
      setBusy(true); setError("");
      try {
        const value = await fn();
        if (!current()) return undefined;
        const refreshed = await refresh();
        if (!refreshed || !current()) return undefined;
        if (message) setNotice(message);
        return value;
      } catch (error) {
        if (current()) {
          setError(error instanceof Error ? error.message : "操作失败");
          // A failed input can have changed durable fence/ownership facts.
          await refresh();
        }
        return undefined;
      } finally {
        const remaining = Math.max(0, (operations.current.get(visit) ?? 1) - 1);
        if (remaining) operations.current.set(visit, remaining);
        else operations.current.delete(visit);
        if (current()) setBusy(remaining > 0);
      }
    }, [refresh, workspace, visit],
  );
  async function openReport(id: string) {
    const request = ++reportRequest.current;
    await openCurrentReport({ workspace, runId: id, online,
      current: () => mounted.current && selectedWorkspace.current === workspace && workspaceVisit.current === visit && reportRequest.current === request,
      opened: (value) => { setError(""); setReportCacheWarning(""); setReport(value); setPage("运行"); },
      unavailable: setError,
      cacheUnavailable: setReportCacheWarning,
    });
  }
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if (e.metaKey && e.key === "k") {
        e.preventDefault();
        setSearch(true);
      }
      if (e.metaKey && /^[1-5]$/.test(e.key)) {
        e.preventDefault();
        setPage(
          (["工作台", "设备", "用例", "运行", "网络"] as Page[])[
            Number(e.key) - 1
          ],
        );
      }
      if (e.key === "Escape") {
        setDialog(null);
        setAttention(null);
        setSearch(false);
      }
      if (
        e.metaKey &&
        e.key === "." &&
        selectedRun &&
        !selectedRun.sealedAt &&
        online
      ) {
        e.preventDefault();
        void perform(
          () => call("run.cancel", workspace, { runId: selectedRun.runId }),
          "停止请求已登记；设备停止另行确认。",
        );
      }
    };
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  }, [selectedRun, online, workspace, perform]);
  const activeWorkspace = workspaces.find((w) => w.workspaceId === workspace);
  const problem = devices.filter((d) => d.fenced);
  return (
    <div className="app">
      <aside className="sidebar">
        <div className="brand">
          <img className="brand-icon" src="/vilox-icon.png" alt="" />
          <span>Vilox Studio</span>
        </div>
        <div className="workspace-label">当前工作区</div>
        <select
          aria-label="选择工作区"
          value={workspace}
          disabled={!online}
          onChange={(e) => {
            chooseWorkspace(e.target.value);
          }}
        >
          <option value="">选择工作区</option>
          {workspaces.map((w) => (
            <option key={w.workspaceId} value={w.workspaceId}>
              {w.name}
            </option>
          ))}
        </select>
        <button
          className="subtle"
          disabled={!online}
          onClick={() => setDialog("workspace")}
        >
          ＋ 新建工作区
        </button>
        <nav aria-label="主要导航">
          {(["工作台", "设备", "用例", "运行", "网络"] as Page[]).map(
            (name, i) => (
              <button
                key={name}
                aria-label={name}
                className={page === name ? "selected" : ""}
                aria-current={page === name ? "page" : undefined}
                onClick={() => {
                  setPage(name);
                  if (name !== "运行") setReport(null);
                }}
              >
                <span>{["⌂", "▣", "≡", "▶", "⌁"][i]}</span>
                <span>{name}</span>
                <kbd>⌘{i + 1}</kbd>
              </button>
            ),
          )}
        </nav>
        <div className="sidebar-bottom">
          <button
            className={page === "设置" ? "selected" : ""}
            onClick={() => setPage("设置")}
          >
            ⚙ 设置
          </button>
          <p>一份事实，三端证据。</p>
        </div>
      </aside>
      <section className="shell">
        <header className="topbar">
          <div>
            <span className={"status-dot " + (online ? "ready" : "offline")} />
            {online ? "这台 Mac · 执行引擎在线" : "执行引擎离线 · 已保存报告只读"}
          </div>
          <div className="top-actions">
            <button className="subtle" onClick={() => setSearch(true)}>
              搜索 <kbd>⌘K</kbd>
            </button>
            <button
              className={problem.length ? "attention-button" : "subtle"}
              disabled={!problem.length}
              onClick={() => setAttention(problem[0])}
            >
              ! 需要处理 {problem.length}
            </button>
          </div>
        </header>
        {!online && (
          <div className="offline-banner" role="status">
            Vilox 服务未运行。仅显示本机已保存并校验的报告；执行操作不可用。
            <button
              disabled={busy}
              onClick={() =>
                void perform(async () => {
                  await startEngine();
                  setConnectionRevision((v) => v + 1);
                }, "已启动本机新服务。")
              }
            >
              启动本机服务
            </button>
            <button onClick={() => setConnectionRevision((v) => v + 1)}>
              重新连接
            </button>
          </div>
        )}
        {error && (
          <div className="error-banner" role="alert">
            ✕ {error}
            <button aria-label="关闭错误" onClick={() => setError("")}>
              ×
            </button>
          </div>
        )}
        {notice && (
          <div className="notice" role="status">
            {notice}
            <button aria-label="关闭提示" onClick={() => setNotice("")}>
              ×
            </button>
          </div>
        )}
        {reportCacheWarning && <div className="notice" role="alert">
          {reportCacheWarning}
          <button aria-label="关闭离线缓存提示" onClick={() => setReportCacheWarning("")}>×</button>
        </div>}
        {downloads.map((download) => (
          <div key={download.downloadId}
            className={download.status === "failed" || download.status === "rejected" ? "error-banner" : "notice"}
            role={download.status === "failed" || download.status === "rejected" ? "alert" : "status"}>
            {downloadMessage(download)}
            <button aria-label="关闭下载提示" onClick={() => setDownloads((current) => current.filter((item) => item.downloadId !== download.downloadId))}>×</button>
          </div>
        ))}
        <main>
          <div className="page-title">
            <div>
              <p className="eyebrow">{activeWorkspace?.name ?? "VILOX"}</p>
              <h1>{report ? "诊断报告" : page}</h1>
            </div>
            <div className="actions">
              {page === "设备" && (
                <button
                  disabled={!online || busy}
                  onClick={() =>
                    void perform(
                      () => call("device.list", workspace, { refresh: true }),
                      "设备连接已刷新。",
                    )
                  }
                >
                  ＋ 接入设备
                </button>
              )}
              {page === "工作台" && (
                <>
                  <button
                    disabled={!online || !workspace}
                    onClick={() => setDialog("explore")}
                  >
                    ◇ 自然语言探索
                  </button>
                  <button
                    className="primary"
                    disabled={!online || !workspace}
                    onClick={() => setDialog("run")}
                  >
                    新建运行
                  </button>
                </>
              )}
              {page === "运行" && !report && (
                <button
                  className="primary"
                  disabled={!online || !workspace}
                  onClick={() => setDialog("run")}
                >
                  新建运行
                </button>
              )}
            </div>
          </div>
          {!workspace && online && (
            <Empty
              title="建立第一个工作区"
              detail="为同一个被测产品声明三端 App、用例和证据策略。"
            >
              <button
                className="primary"
                onClick={() => setDialog("workspace")}
              >
                新建工作区
              </button>
            </Empty>
          )}
          {page === "设备" && workspace && (
            <>
              <p className="page-description">
                连接设备、观察画面并运行任务。抓包和 Mock 可按需开启。
              </p>
              {candidates.length>0 && <details className="warning-text"><summary>有 {candidates.length} 个发现来源或连接尚未确认</summary><ul>{candidates.map(c=><li key={c.candidateId}>{c.platform} · {c.debugTarget || "平台清单"} · {c.kind === "simulator" ? "模拟器" : c.kind === "physical" ? "真机" : "环境待确认"} · {c.code}</li>)}</ul><p>这些记录尚不具备可操作的设备身份。</p></details>}
              <div className="device-grid">
                {devices.map((d) => (
                  <DeviceCard
                    key={workspace + ":" + d.deviceId}
                    device={d}
                    preparation={preparations.find(p=>p.preparationId===d.preparationId)}
                    manualHold={manualHolds.find(h=>h.workspaceId===workspace && h.deviceId===d.deviceId && h.holdId===d.holdId)}
                    workspace={workspace}
                    online={online}
                    perform={perform}
                    attention={() => setAttention(d)}
                    onDraft={openDraft}
                  />
                ))}
              </div>
              {devices.length === 0 && (
                <Empty
                  title={online ? "还没有接入设备" : "设备状态不可用"}
                  detail={
                    online
                      ? "首次接入需要 USB 授权，之后按平台向导验证无线能力。"
                      : "执行引擎离线时不会显示缓存的设备状态或接收控制命令。"
                  }
                />
              )}
            </>
          )}
          {page === "工作台" && workspace && (
            <>
              <div className="summary-grid">
                <div className="summary-card">
                  <span>设备</span>
                  <strong>{devices.length}</strong>
                  <small>连接后即可准备测试</small>
                </div>
                <div className="summary-card">
                  <span>最近运行</span>
                  <strong>{runs.length}</strong>
                  <small>
                    {online ? "执行引擎持有的记录" : "本机已保存的封存版本"}
                  </small>
                </div>
                <div className="summary-card">
                  <span>待补检查项</span>
                  <strong>{drafts.length}</strong>
                  <small>录制与探索只生成草稿</small>
                </div>
              </div>
              <div className="panel">
                <div className="panel-heading">
                  <h2>最近运行</h2>
                  <button className="subtle" onClick={() => setPage("运行")}>
                    查看全部 →
                  </button>
                </div>
                <RunTable
                  runs={runs.slice(0, 8)}
                  open={(r) => {
                    setSelectedRun(r);
                    if (r.sealedAt) void openReport(r.runId);
                    else setPage("运行");
                  }}
                />
              </div>
              <div className="workspace-note">
                ◇
                在设备画布中录制流程，再补充检查项并冻结版本。探索完成不代表测试通过。
              </div>
            </>
          )}
          {page === "用例" && workspace && (
            <CaseEditor
              key={workspace}
              workspace={workspace}
              workspaceRoot={activeWorkspace?.root ?? ""}
              devices={devices}
              drafts={drafts}
              versions={versions}
              online={online}
              perform={perform}
              asOf={snapshotAsOf}
              openRun={(run) => { setReport(null); setSelectedRun(run); setPage("运行"); }}
              openReport={(runId) => void openReport(runId)}
              openRequest={draftOpenRequest}
            />
          )}
          {page === "运行" &&
            workspace &&
            (report ? (
              <ReportView
                key={report.run.runId}
                report={report}
                online={online}
                workspace={workspace}
                perform={perform}
                back={() => setReport(null)}
                openDraft={openDraft}
              />
            ) : (
              <>
                {selectedRun && !selectedRun.sealedAt && (
                  <LiveRun
                    key={workspace + ":" + selectedRun.runId}
                    run={
                      runs.find((run) => run.runId === selectedRun.runId) ??
                      selectedRun
                    }
                    devices={devices}
                    workspace={workspace}
                    online={online}
                    perform={perform}
                    openReport={(id) => void openReport(id)}
                  />
                )}
                <RunTable
                  runs={runs}
                  open={(r) => {
                    setSelectedRun(r);
                    if (r.sealedAt) void openReport(r.runId);
                  }}
                />
              </>
            ))}
          {page === "网络" && workspace && (
            <NetworkPage
              key={workspace}
              workspace={workspace}
              devices={devices}
              sessions={sessions}
              online={online}
              perform={perform}
            />
          )}
          {page === "设置" && workspace && (
            <Settings
              key={workspace}
              workspace={workspace}
              current={activeWorkspace}
              online={online}
              perform={perform}
            />
          )}
        </main>
        <footer>
          <span>{online ? "由本机执行引擎管理" : "只读缓存"}</span>
          <span aria-live="polite">
            {busy ? "正在处理…" : "预览、回执和业务检查分别记录"}
          </span>
        </footer>
      </section>
      {dialog && (
        <Modal
          title={
            dialog === "workspace"
              ? "新建工作区"
              : dialog === "run"
                ? "发起冻结版本回归"
                : "自然语言探索"
          }
          close={() => setDialog(null)}
        >
          {dialog === "workspace" ? (
            <WorkspaceForm
              submit={async (values) => {
                const w = await perform(() =>
                  call<Workspace>("workspace.create", "", values),
                );
                if (w) {
                  chooseWorkspace(w.workspaceId);
                  setDialog(null);
                }
              }}
            />
          ) : dialog === "run" ? (
            <RunForm
              devices={devices}
              versions={versions}
              sessions={sessions}
              submit={async (params) => {
                const r = await perform(() =>
                  call<Run>("run.start", workspace, params),
                );
                if (r) {
                  setDialog(null);
                  setSelectedRun(r);
                  setReport(null);
                  setPage("运行");
                }
              }}
            />
          ) : (
            <form
              onSubmit={(e) => {
                e.preventDefault();
                const form = new FormData(e.currentTarget);
                void perform(() =>
                  call("explore.start", workspace, {
                    goal: form.get("goal"),
                    deviceIds: form.getAll("devices"),
                    budget: {},
                  }),
                ).then((value) => {
                  if (value) {
                    setDialog(null);
                    setPage("运行");
                  }
                });
              }}
            >
              <label>
                探索目标
                <textarea
                  name="goal"
                  required
                  placeholder="例如：探索登录后的资料编辑流程，并记录异常。"
                />
              </label>
              <DeviceChoices devices={devices} />
              <p className="muted">
                模型必须已配置。所有动作经过相同输入准入；只生成草稿与发现。
              </p>
              <button className="primary" disabled={busy}>
                开始探索
              </button>
            </form>
          )}
        </Modal>
      )}
      {attention && (
        <Modal
          title={attention.alias ?? attention.model ?? "设备需要处理"}
          close={() => setAttention(null)}
        >
          <p>后续输入已拦截。画面和人工核对记录都不能代替原生终止证明。</p>
          <div className="recovery-option">
            <b>1　重新连接并核对</b>
            <p>读取可信设备日志，核对同一实例和已持久化的围栏。</p>
            <button
              disabled={!online}
              onClick={() =>
                void perform(
                  () =>
                    call("input.reconcile", workspace, {
                      deviceId: attention.deviceId,
                    }),
                  "核对结果已登记。",
                )
              }
            >
              重新连接并核对
            </button>
          </div>
          {recoveryDevice ? (
            <BootRecovery device={recoveryDevice} workspace={workspace} online={online} perform={perform} />
          ) : (
            <p role="status">所选设备当前不可用，请重新选择设备后恢复。</p>
          )}
          <form
            onSubmit={(e) => {
              e.preventDefault();
              const note = new FormData(e.currentTarget).get("note");
              void perform(
                () =>
                  call("input.attest", workspace, {
                    deviceId: attention.deviceId,
                    choices: ["人工查看设备"],
                    note,
                  }),
                "人工核对已记录；设备仍隔离。",
              );
            }}
          >
            <label>
              3　记录人工核对
              <textarea
                name="note"
                required
                placeholder="记录看到的情况；这不会解除隔离。"
              />
            </label>
            <button disabled={!online}>保存记录</button>
          </form>
          <details>
            <summary>诊断详情</summary>
            <pre>
              {json({
                deviceId: attention.deviceId,
                epoch: attention.epoch,
                providerInstance: attention.providerInstance,
                journalInstanceId: attention.journalInstanceId,
              })}
            </pre>
          </details>
        </Modal>
      )}
      {search && (
        <Modal title="快速查找" close={() => setSearch(false)}>
          <input
            autoFocus
            placeholder="搜索运行、设备或用例"
            onChange={(e) => {
              const q = e.target.value.toLowerCase();
              document.querySelectorAll("[data-search]").forEach((el) => {
                (el as HTMLElement).style.opacity = (
                  el.getAttribute("data-search") ?? ""
                )
                  .toLowerCase()
                  .includes(q)
                  ? "1"
                  : ".3";
              });
            }}
          />
          <p className="muted">⌘1–⌘5 切换页面，⌘. 停止选中的运行。</p>
        </Modal>
      )}
    </div>
  );
}
