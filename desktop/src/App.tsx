import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { ArrowLeft, Check, ChevronDown, Ellipsis, Search, X } from "lucide-react";
import { call } from "./bridge";
import { WorkspaceForm, RunForm } from "./features/Forms";
import { RunLauncher } from "./features/RunLauncher";
import { DeviceWorkspace } from "./features/DeviceWorkspace";
import { GoalExecution } from "./features/GoalExecution";
import { Debug } from "./features/Debug";
import { updateTray } from "./native-tray";
import { CaseEditor } from "./features/Cases";
import { RunTable, ReportView } from "./features/Runs";
import { NetworkPage } from "./features/Network";
import { Settings } from "./features/Settings";
import { PluginCenter } from "./features/Plugins";
import { LiveRun } from "./features/LiveRun";
import { Workbench } from "./features/Workbench";
import { Assistant } from "./features/Assistant";
import { downloadMessage } from "./native-download";
import { openReportArchive, closeReportArchive, type ReportArchiveSource } from "./report-archive";
import { MAIN_PAGES, CONTEXT_PAGES, routeTarget } from "./navigation";
import type { StudioCollection } from "./snapshot-refresh";
import { StudioContext, useStudioController } from "./StudioContext";
import { Banner, Button, Dialog, EmptyState, Kbd, Menu, StatusDot, Toaster } from "./ui";
export { openCurrentReport } from "./studio-state";

const PRIMARY_NAV = ["overview", "devices", "cases", "runs", "network"]
  .map(id => MAIN_PAGES.find(item => item.id === id)!);
const SECONDARY_NAV = ["plugins", "settings"]
  .map(id => MAIN_PAGES.find(item => item.id === id)!);

export function App() {
  useEffect(() => {
    document.documentElement.dataset.runtime =
      "__TAURI_INTERNALS__" in window ? "tauri" : "browser";
  }, []);
  const [archive, setArchive] = useState<ReportArchiveSource | null>(null);
  const studio = useStudioController(!!archive);
  const [archiveBusy, setArchiveBusy] = useState(false);
  const [archiveError, setArchiveError] = useState("");
  const archiveOwner = useRef<ReportArchiveSource | null>(null);
  const archiveVisit = useRef({ revision: 0, pending: "", mounted: true });
  function archiveFailure(error: unknown) {
    if (archiveVisit.current.mounted) setArchiveError(error instanceof Error ? error.message : "报告归档关闭失败。");
  }
  function cancelArchiveOpen() {
    const reader = archiveVisit.current.pending;
    archiveVisit.current.revision++;
    archiveVisit.current.pending = "";
    setArchiveBusy(false);
    if (reader) void closeReportArchive(reader).catch(archiveFailure);
  }
  function closeImportedReport() {
    cancelArchiveOpen();
    const owner = archiveOwner.current;
    archiveOwner.current = null;
    setArchive(null);
    if (owner) void owner.close().catch(archiveFailure);
  }
  async function importReport() {
    if (archiveVisit.current.pending) return;
    const readerId = "report-reader-" + crypto.randomUUID();
    const revision = ++archiveVisit.current.revision;
    archiveVisit.current.pending = readerId;
    setArchiveBusy(true); setArchiveError("");
    const current = () => archiveVisit.current.mounted && archiveVisit.current.revision === revision;
    try {
      const imported = await openReportArchive(readerId);
      if (!current()) { if (imported) await imported.close(); return; }
      if (!imported) return;
      const previous = archiveOwner.current;
      archiveOwner.current = imported;
      setArchive(imported); studio.setReport(null); studio.setPage("runs");
      if (previous) await previous.close();
    } catch (error) { if (current()) archiveFailure(error); }
    finally {
      if (archiveVisit.current.pending === readerId) archiveVisit.current.pending = "";
      if (current()) setArchiveBusy(false);
    }
  }
  useEffect(() => {
    archiveVisit.current.mounted = true;
    return () => {
      archiveVisit.current.mounted = false;
      archiveVisit.current.revision++;
      const pending = archiveVisit.current.pending;
      archiveVisit.current.pending = "";
      if (pending) void closeReportArchive(pending).catch(archiveFailure);
      const owner = archiveOwner.current;
      archiveOwner.current = null;
      if (owner) void owner.close().catch(archiveFailure);
    };
  }, []);
  const [rerunSource, setRerunSource] = useState<{ workspaceId: string; runId: string }>();
  const hash = useSyncExternalStore(listener => {
    window.addEventListener("hashchange", listener); window.addEventListener("popstate", listener);
    return () => { window.removeEventListener("hashchange", listener); window.removeEventListener("popstate", listener); };
  }, () => window.location.hash);
  const target = routeTarget(hash);
  const {
    workspaces,
    workspace,
    devices,
    candidates,
    manualHolds,
    preparations,
    runs,
    drafts,
    draftOpenRequest,
    versions,
    sessions,
    history,
    loadingPages,
    historyError,
    online,
    connection,
    snapshotAsOf,
    busy,
    error,
    setError,
    reportCacheWarning,
    setReportCacheWarning,
    notice,
    setNotice,
    downloads,
    setDownloads,
    dialog,
    setDialog,
    report,
    setReport,
    exploreDevices,
    setExploreDevices,
    selectedRun,
    setSelectedRun,
    search,
    setSearch,
    reconnect,
    startLocalEngine,
    runActivity,
    page,
    setPage,
    chooseWorkspace,
    refresh,
    loadMore,
    perform,
    openReport: openLocalReport,
    openDraft,
  } = studio;
  function openReport(id: string) { closeImportedReport(); return openLocalReport(id); }
  useEffect(() => {
    if (dialog !== "run" || rerunSource?.workspaceId !== workspace) setRerunSource(undefined);
  }, [dialog, workspace, rerunSource?.workspaceId]);
  useEffect(() => {
    if (["inspect", "record"].includes(target.page) && target.workspaceId && target.workspaceId !== workspace &&
        workspaces.some(item => item.workspaceId === target.workspaceId)) chooseWorkspace(target.workspaceId);
  }, [target.page, target.workspaceId, workspace, workspaces]);
  function historyLoadMore(collection: StudioCollection, label: string) {
    const state = history[collection];
    if (!state?.nextCursor || state.stale) return null;
    return <div className="actions" aria-label={label + "分页"}>
      <Button
        size="sm"
        variant="ghost"
        aria-label={"加载更多" + label}
        title={"加载更多" + label}
        disabled={!online || loadingPages.includes(collection)}
        onClick={() => void loadMore(collection)}
      >
        {loadingPages.includes(collection) ? "正在加载…" : "加载更多"}
      </Button>
    </div>;
  }
  const activeWorkspace = workspaces.find((w) => w.workspaceId === workspace);
  const loadedActiveRuns = runs.filter(run => !run.sealedAt).length;
  useEffect(() => {
    // Preserve the native tray's unconfirmed state until a connection is checked.
    if (connection === "connecting") return;
    let active = true;
    void updateTray({ online, workspace: activeWorkspace?.name ?? "", devices: devices.length, loadedActiveRuns })
      .catch(() => { if (active) setError("菜单栏状态更新失败；请以 Studio 当前工作区画面为准。"); });
    return () => { active = false; };
  }, [connection, online, activeWorkspace?.name, devices.length, loadedActiveRuns]);
  useEffect(() => {
    if (page !== "runs" && archiveOwner.current) closeImportedReport();
  }, [page]);
  const navPage = page === "inspect" || page === "record" ? "devices" : page;
  const engineTone = connection === "connecting" ? "warn" : online ? "ok" : "err";
  const engineLabel = connection === "connecting" ? "连接中" : online ? "已连接" : "未连接";
  const workspaceItems = [
    {
      label: <span className="workspace-menu-option"><span className="workspace-menu-check">{!workspace && <Check size={16} strokeWidth={1.75} />}</span>本机设备 · 无项目</span>,
      onSelect: () => chooseWorkspace(""),
      disabledReason: !online ? "引擎未连接" : undefined,
    },
    ...workspaces.map(item => ({
      label: <span className="workspace-menu-option"><span className="workspace-menu-check">{workspace === item.workspaceId && <Check size={16} strokeWidth={1.75} />}</span>{item.name}</span>,
      onSelect: () => chooseWorkspace(item.workspaceId),
      disabledReason: !online ? "引擎未连接" : undefined,
    })),
    {
      label: "新建工作区",
      onSelect: () => setDialog("workspace"),
      disabledReason: !online ? "引擎未连接" : undefined,
    },
  ];
  const reportItems = [
    ...(archiveBusy ? [{ label: "取消打开报告", onSelect: cancelArchiveOpen }] : []),
    {
      label: "打开报告 ZIP…",
      onSelect: () => void importReport(),
      disabledReason: archiveBusy ? "正在校验报告" : undefined,
    },
  ];
  return (
    <StudioContext.Provider value={studio}><div className="app">
      <aside className="sidebar">
        <div className="sidebar-titlebar" data-tauri-drag-region aria-hidden="true" />
        <div className="sidebar-head">
          <img className="brand-icon" src="/vilox-icon.png" alt="Vilox" title="Vilox" />
          <div className="workspace-menu">
            <Menu
              ariaLabel="切换工作区"
              trigger={<>
                <span className="workspace-trigger-label">{activeWorkspace?.name ?? "本机设备 · 无项目"}</span>
                <ChevronDown size={16} strokeWidth={1.75} />
              </>}
              items={workspaceItems}
            />
          </div>
        </div>
        <button
          type="button"
          className="sidebar-search"
          aria-label="搜索"
          title="搜索（⌘K）"
          onClick={() => setSearch(true)}
        >
          <Search size={16} strokeWidth={1.75} />
          <span>搜索</span>
          <Kbd>⌘K</Kbd>
        </button>
        <div className="sidebar-nav-wrap">
        <nav className="sidebar-nav" aria-label="主要导航">
          {PRIMARY_NAV.map(({ id: name, label, icon: Icon }) => {
            const shortcut = MAIN_PAGES.findIndex(item => item.id === name) + 1;
            const active = navPage === name;
            return (
              <button
                key={name}
                type="button"
                aria-label={label}
                title={shortcut > 0 && shortcut <= 5 ? `${label}（⌘${shortcut}）` : label}
                className={"nav-item" + (active ? " is-active" : "")}
                aria-current={active ? "page" : undefined}
                onClick={() => {
                  setPage(name);
                  if (name !== "runs") setReport(null);
                }}
              >
                <Icon size={16} strokeWidth={1.75} />
                <span className="nav-label">{label}</span>
              </button>
            );
          })}
        </nav>
        <div className="sidebar-bottom">
          <nav className="sidebar-secondary" aria-label="辅助导航">
            {SECONDARY_NAV.map(({ id: name, label, icon: Icon }) => {
              const active = navPage === name;
              return (
                <button
                  key={name}
                  type="button"
                  aria-label={label}
                  title={label}
                  className={"nav-item" + (active ? " is-active" : "")}
                  aria-current={active ? "page" : undefined}
                  onClick={() => {
                    setPage(name);
                    setReport(null);
                  }}
                >
                  <Icon size={16} strokeWidth={1.75} />
                  <span className="nav-label">{label}</span>
                </button>
              );
            })}
          </nav>
          <div className="sidebar-engine">
            <StatusDot tone={engineTone} label={engineLabel} />
            <div className="sidebar-more">
              <Menu
                ariaLabel="更多"
                trigger={<Ellipsis size={16} strokeWidth={1.75} />}
                items={reportItems}
              />
            </div>
          </div>
        </div>
        </div>
      </aside>
      <section className="shell">
        <main>
          <div className="shell-main">
            <div className="shell-alerts">
              {archive && <Banner tone="info">正在只读查看报告归档；无需连接引擎。</Banner>}
              {!archive && !online && (
                <Banner
                  tone="warn"
                  action={<>
                    {connection === "failed" && (
                      <Button size="sm" disabled={busy} onClick={() => void startLocalEngine()}>启动本机服务</Button>
                    )}
                    <Button size="sm" disabled={busy} onClick={reconnect}>重新连接</Button>
                  </>}
                >
                  引擎未连接，设备和运行暂不可用
                </Banner>
              )}
              {error && (
                <div className="error-banner" role="alert">
                  <X size={16} strokeWidth={1.75} />
                  <span>{error}</span>
                  <button aria-label="关闭错误" onClick={() => setError("")}><X size={16} strokeWidth={1.75} /></button>
                </div>
              )}
              {historyError && <div className="error-banner" role="alert">{historyError}</div>}
              {notice && (
                <div className="notice" role="status">
                  <span>{notice}</span>
                  <button aria-label="关闭提示" onClick={() => setNotice("")}><X size={16} strokeWidth={1.75} /></button>
                </div>
              )}
              {reportCacheWarning && <div className="notice" role="alert">
                <span>{reportCacheWarning}</span>
                <button aria-label="关闭离线缓存提示" onClick={() => setReportCacheWarning("")}><X size={16} strokeWidth={1.75} /></button>
              </div>}
              {downloads.map((download) => (
                <div key={download.downloadId}
                  className={download.status === "failed" || download.status === "rejected" ? "error-banner" : "notice"}
                  role={download.status === "failed" || download.status === "rejected" ? "alert" : "status"}>
                  <span>{downloadMessage(download)}</span>
                  <button aria-label="关闭下载提示" onClick={() => setDownloads((current) => current.filter((item) => item.downloadId !== download.downloadId))}><X size={16} strokeWidth={1.75} /></button>
                </div>
              ))}
            </div>
          {CONTEXT_PAGES.has(page) && <div className="actions context-navigation" aria-label="任务上下文">
            <Button variant="ghost" size="sm" icon={<ArrowLeft size={16} strokeWidth={1.75} />} onClick={() => setPage("overview")}>返回首页</Button>
            <Button variant="ghost" size="sm" onClick={() => setPage("devices")}>设备与 App</Button>
            <Button variant="ghost" size="sm" onClick={() => setPage("runs")}>运行与证据</Button>
          </div>}
          {archiveError && <div className="error-banner" role="alert"><span>{archiveError}</span><button aria-label="关闭报告归档提示" onClick={() => setArchiveError("")}><X size={16} strokeWidth={1.75} /></button></div>}
          {!archive && !workspace && online &&
            !["devices", "settings", "plugins", "overview", "cases", "runs", "network"].includes(page) && (
            <EmptyState
              title="建立第一个工作区"
              description="为同一个被测产品声明三端 App、用例和证据策略。"
              action={<Button variant="primary" onClick={() => setDialog("workspace")}>新建工作区</Button>}
            />
          )}
          {(["devices", "inspect", "record"].includes(page)) && (!target.workspaceId || target.workspaceId === workspace) &&
            <DeviceWorkspace key={[workspace, page, target.deviceId].join(":")} deviceId={target.deviceId}
              initialView={page === "inspect" ? "inspector" : page === "record" ? "recording" : "control"} />}
          {["inspect", "record"].includes(page) && target.workspaceId && target.workspaceId !== workspace &&
            <p role="alert">正在查找请求的工作区 {target.workspaceId}；工作区未匹配前不会打开设备控制或运行。</p>}
          {page === "overview" && <Workbench key={workspace} />}
          {page === "cases" && (<>
            <CaseEditor
              key={workspace}
              workspace={workspace}
              workspaceRoot={activeWorkspace?.root ?? ""}
              devices={devices}
              drafts={drafts}
              sessions={sessions}
              versions={versions}
              online={online}
              perform={perform}
              asOf={snapshotAsOf}
              openRun={(run) => { setReport(null); setSelectedRun(run); setPage("runs"); }}
              openReport={(runId) => void openReport(runId)}
              openRequest={draftOpenRequest}
            />
            {workspace && <>{historyLoadMore("drafts", "草稿")}{historyLoadMore("versions", "版本")}</>}
          </>)}
          {page === "runs" && archive && <ReportView
            key={archive.readerId} report={archive.report} archive={archive}
            workspace={archive.report.workspaceId} online={false}
            perform={perform} back={closeImportedReport}
          />}
          {page === "runs" && !archive &&
            (report ? (
              <ReportView
                key={report.run.runId}
                report={report}
                runs={runs}
                online={online}
                workspace={workspace}
                perform={perform}
                back={() => setReport(null)}
                openDraft={openDraft}
                prepareRerun={(run) => {
                  setRerunSource({ workspaceId: workspace, runId: run.runId });
                  studio.setWorkbenchDefinition(run.definitionHash);
                  studio.setWorkbenchDevices(run.deviceIds);
                  setDialog("run");
                }}
              />
            ) : (
              <>
                {selectedRun && !selectedRun.sealedAt && (
                  <>
                    <LiveRun
                      activityRevision={runActivity[selectedRun.runId]}
                      key={workspace + ":" + selectedRun.runId + ":live"}
                      run={
                        runs.find((run) => run.runId === selectedRun.runId) ??
                        selectedRun
                      }
                      devices={devices}
                      sessions={sessions}
                      workspace={workspace}
                      online={online}
                      perform={perform}
                      openReport={(id) => void openReport(id)}
                    />
                    {selectedRun.debug && <Debug key={workspace + ":" + selectedRun.runId + ":debug"} runId={selectedRun.runId} />}
                  </>
                )}
                <RunTable
                  runs={runs}
                  devices={devices}
                  open={(r) => {
                    setSelectedRun(r);
                    if (r.sealedAt) void openReport(r.runId);
                  }}
                />
                {workspace && historyLoadMore("runs", "运行")}
              </>
            ))}
          {page === "network" && (<>
            <NetworkPage
              key={workspace}
              workspace={workspace}
              devices={devices}
              sessions={sessions}
              deviceId={studio.selectedDeviceId}
              online={online}
              perform={perform}
            />
            {workspace && historyLoadMore("sessions", "抓包")}
          </>)}
          {page === "plugins" && <PluginCenter workspace={workspace} online={online} created={(reference) => {
            openDraft(workspace, reference); void refresh(["drafts"]);
          }} />}
          {page === "settings" && (
            <Settings
              key={workspace}
              workspace={workspace}
              settingsTab={target.settingsTab}
              current={activeWorkspace}
              online={online}
              perform={perform}
            >
            </Settings>
          )}
          </div>
        </main>
      </section>
      {dialog && (dialog !== "run" || rerunSource?.workspaceId === workspace) && (
        <Dialog
          open
          title={
            dialog === "workspace"
              ? "新建工作区"
              : dialog === "run"
                ? "重跑运行"
                : "让 AI 探索"
          }
          onClose={() => setDialog(null)}
        >
          {dialog === "workspace" ? (
            <WorkspaceForm
              submit={async (values) => {
                const w = await perform(() =>
                  call("workspace.create", "", values),
                );
                if (w) {
                  chooseWorkspace(w.workspaceId);
                  setDialog(null);
                }
              }}
            />
          ) : dialog === "run" ? (<>
            <RunForm
              key={workspace + ":" + (rerunSource?.workspaceId === workspace ? rerunSource.runId : "")}
              workspace={workspace}
              sourceRunId={rerunSource?.workspaceId === workspace ? rerunSource.runId : undefined}
              online={online}
              perform={perform}
              devices={devices}
              versions={versions}
              initialDefinition={studio.workbenchDefinition}
              initialDevices={studio.workbenchDevices.length ? studio.workbenchDevices : studio.selectedDeviceId ? [studio.selectedDeviceId] : []}
              onStarted={run => {
                studio.setWorkbenchDefinition(run.definitionHash);
                studio.setWorkbenchDevices(run.deviceIds);
                setDialog(null); setSelectedRun(run); setReport(null); setPage("runs");
              }}
            />
            {historyLoadMore("versions", "版本")}{historyLoadMore("sessions", "抓包")}
          </>) : (<>
            <GoalExecution embedded workspace={workspace} devices={devices} online={online}
              perform={perform} initialDevices={exploreDevices} openRun={run => {
                setSelectedRun(run); setReport(null); setDialog(null); setPage("runs");
              }} />
            {historyLoadMore("sessions", "抓包")}
          </>)}
        </Dialog>
      )}
      {dialog === "run" && rerunSource?.workspaceId !== workspace && (
        <RunLauncher
          open
          onClose={() => setDialog(null)}
          caseIds={versions
            .filter(version => version.definitionHash === studio.workbenchDefinition)
            .map(version => version.caseId)}
          deviceIds={studio.workbenchDevices.length
            ? studio.workbenchDevices
            : studio.selectedDeviceId
              ? [studio.selectedDeviceId]
              : []}
        />
      )}
      {search && <Assistant overlay onClose={() => setSearch(false)} />}
      <Toaster />
    </div></StudioContext.Provider>
  );
}
