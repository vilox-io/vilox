import { useEffect, useRef, useState, useSyncExternalStore } from "react";
import { call } from "./bridge";
import { Empty, Modal, json } from "./components/ui";
import { WorkspaceForm, RunForm } from "./features/Forms";
import { DeviceWorkspace } from "./features/DeviceWorkspace";
import { GoalExecution } from "./features/GoalExecution";
import { AgentSessions } from "./features/AgentSessions";
import { Debug } from "./features/Debug";
import { updateTray } from "./native-tray";
import { CaseEditor } from "./features/Cases";
import { RunTable, ReportView } from "./features/Runs";
import { NetworkPage } from "./features/Network";
import { Settings } from "./features/Settings";
import { PluginCenter } from "./features/Plugins";
import { HistoryCleanup } from "./features/HistoryCleanup";
import { ResourceLedger } from "./features/ResourceLedger";
import { LiveRun, PendingRunAssignments } from "./features/LiveRun";
import { Workbench, InputRecovery } from "./features/Workbench";
import { downloadMessage } from "./native-download";
import { openReportArchive, closeReportArchive, type ReportArchiveSource } from "./report-archive";
import { PAGES, MAIN_PAGES, CONTEXT_PAGES, routeTarget } from "./navigation";
import { STUDIO_COLLECTIONS, type StudioCollection } from "./snapshot-refresh";
import { StudioContext, useStudioController } from "./StudioContext";
import { deviceRecoveryPlan } from "./device-state";
export { openCurrentReport } from "./studio-state";

export function App() {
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
    attention,
    setAttention,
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
    if (["inspect", "record", "debug"].includes(target.page) && target.workspaceId && target.workspaceId !== workspace &&
        workspaces.some(item => item.workspaceId === target.workspaceId)) chooseWorkspace(target.workspaceId);
  }, [target.page, target.workspaceId, workspace, workspaces]);
  function historyControls(collection: StudioCollection, label: string) {
    const state = history[collection];
    return <div className="actions" aria-label={label + "分页"}>
      <span className="muted">{label}：已加载 {state?.count ?? 0} 条{state?.stale ? " · 列表已变化，待刷新" : state && !state.nextCursor ? " · 已全部加载" : ""}{state && state.rejected.length > 0 ? ` · ${state.rejected.length} 条历史记录无法读取` : ""}</span>
      {state?.nextCursor && <button type="button" disabled={!online || state.stale || loadingPages.includes(collection)} onClick={() => void loadMore(collection)}>
        {loadingPages.includes(collection) ? "正在加载…" : "加载更多" + label}
      </button>}
    </div>;
  }
  const rejectedDocuments = STUDIO_COLLECTIONS.flatMap(collection => {
    const state = history[collection];
    return state ? state.rejected.map(document => ({ collection, ...document })) : [];
  });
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
  const problem = devices.filter(device => deviceRecoveryPlan(
    device,
    preparations.find(item => item.preparationId === device.preparationId),
    manualHolds.find(item => item.holdId === device.holdId),
  ).blockers.length > 0);
  const attentionDevice = attention?.device;
  const attentionRecovery = attentionDevice
    ? deviceRecoveryPlan(
        attentionDevice,
        preparations.find(item => item.preparationId === attentionDevice.preparationId),
        manualHolds.find(item => item.holdId === attentionDevice.holdId),
        attention?.unknownInput,
      )
    : undefined;
  function openAttentionDevice() {
    if (!attentionDevice) return;
    const deviceId = attentionDevice.deviceId;
    setAttention(null);
    studio.setSelectedDeviceId(deviceId);
    setPage("devices");
  }
  return (
    <StudioContext.Provider value={studio}><div className="app">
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
            setPage(page); chooseWorkspace(e.target.value);
          }}
        >
          <option value="">本机设备 · 无项目</option>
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
          {MAIN_PAGES.filter(item => item.id !== "settings").map(
            ({ id: name, label, icon }, i) => (
              <button
                key={name}
                aria-label={label}
                className={page === name ? "selected" : ""}
                aria-current={page === name ? "page" : undefined}
                onClick={() => {
                  setPage(name);
                  if (name !== "runs") setReport(null);
                }}
              >
                <span>{icon}</span>
                <span>{label}</span>
                {i < 5 && <kbd>⌘{i + 1}</kbd>}
              </button>
            ),
          )}
        </nav>
        <div className="sidebar-bottom">
          <button
            className={page === "settings" ? "selected" : ""}
            onClick={() => setPage("settings")}
          >
            ⚙ 设置
          </button>
          <p>一份事实，三端证据。</p>
        </div>
      </aside>
      <section className="shell">
        <header className="topbar">
          <div>
            <span className={"status-dot " + (!archive && online ? "ready" : "")} />
            {archive ? "报告归档 · 只读查看" : connection === "connecting"
              ? "正在连接本机执行引擎…" : online
                ? "这台 Mac · 执行引擎在线" : "执行引擎连接失败 · 已保存报告只读"}
          </div>
          <div className="top-actions">
            <ResourceLedger key={workspace} workspace={workspace} disabled={!online || !!archive} />
            <button className="subtle" onClick={() => setSearch(true)}>
              搜索 <kbd>⌘K</kbd>
            </button>
            <button
              className={problem.length ? "attention-button" : "subtle"}
              disabled={!!archive || !problem.length}
              onClick={() => setAttention({ device: problem[0], unknownInput: false })}
            >
              ! 需要处理 {problem.length}
            </button>
          </div>
        </header>
        {(archive || !online) && (
          <div className="offline-banner" role="status">
            {archive ? "正在只读查看报告归档；无需连接 Vilox 服务。" : connection === "connecting"
              ? "正在启动或连接本机执行引擎，确认就绪前执行操作不可用。"
              : "尚未建立可用的执行引擎连接。可打开报告 ZIP 或本机已保存并校验的报告；执行操作不可用。"}
            {!archive && connection === "failed" && <>
            <button
              disabled={busy}
              onClick={() => void startLocalEngine()}
            >
              启动本机服务
            </button>
            <button disabled={busy} onClick={reconnect}>
              重新连接
            </button>
            </>}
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
        {historyError && <div className="error-banner" role="alert">{historyError}</div>}
        {!archive && rejectedDocuments.length > 0 && !(page === "settings" && target.settingsTab === "permissions") &&
          <div className="notice" role="status">
            有 {rejectedDocuments.length} 条历史记录无法读取。
            <a href="#/settings?tab=permissions">前往权限与存储查看</a>
          </div>}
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
              <p className="eyebrow">{archive ? "报告归档" : activeWorkspace?.name ?? "VILOX"}</p>
              <h1>{archive || report ? "诊断报告" : PAGES.find(item => item.id === page)!.label}</h1>
            </div>
            <div className="actions">
              <button disabled={archiveBusy} onClick={() => void importReport()}>
                {archiveBusy ? "正在校验报告归档…" : "打开报告 ZIP"}
              </button>
              {archiveBusy && <button onClick={cancelArchiveOpen}>取消打开报告</button>}
              {page === "devices" && (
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
              {page === "overview" && (
                <>
                  <button
                    disabled={!online || !workspace}
                    onClick={() => { setExploreDevices(studio.selectedDeviceId ? [studio.selectedDeviceId] : []); setDialog("explore"); }}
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
              {page === "runs" && !report && !archive && (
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
          {CONTEXT_PAGES.has(page) && <div className="actions context-navigation" aria-label="任务上下文">
            <button onClick={() => setPage("overview")}>← 返回任务工作台</button>
            <button onClick={() => setPage("devices")}>设备与 App</button>
            <button onClick={() => setPage("runs")}>运行与证据</button>
          </div>}
          {archiveError && <div className="error-banner" role="alert">{archiveError}<button aria-label="关闭报告归档提示" onClick={() => setArchiveError("")}>×</button></div>}
          {!archive && workspace && <PendingRunAssignments key={workspace} workspace={workspace} online={online} perform={perform} />}
          {!archive && !workspace && online && !["devices", "settings", "plugins", "overview"].includes(page) && (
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
          {(["devices", "inspect", "record"].includes(page)) && (!target.workspaceId || target.workspaceId === workspace) &&
            <DeviceWorkspace key={[workspace, page, target.deviceId].join(":")} deviceId={target.deviceId}
              initialView={page === "inspect" ? "inspector" : page === "record" ? "recording" : "control"} />}
          {["inspect", "record", "debug"].includes(page) && target.workspaceId && target.workspaceId !== workspace &&
            <p role="alert">正在查找请求的工作区 {target.workspaceId}；工作区未匹配前不会打开设备控制或运行。</p>}
          {page === "overview" && <Workbench key={workspace} />}
          {page === "agents" && workspace && <AgentSessions key={workspace} />}
          {page === "debug" && workspace && (!target.workspaceId || target.workspaceId === workspace) && <Debug key={workspace + ":" + target.runId} runId={target.runId} />}
          {page === "cases" && workspace && (<>
            {historyControls("drafts", "草稿")}{historyControls("versions", "冻结版本")}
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
          </>)}
          {page === "runs" && archive && <ReportView
            key={archive.readerId} report={archive.report} archive={archive}
            workspace={archive.report.workspaceId} sessions={[]} online={false}
            perform={perform} back={closeImportedReport}
          />}
          {page === "runs" && !archive &&
            workspace &&
            (report ? (
              <ReportView
                key={report.run.runId}
                report={report}
                runs={runs}
                sessions={sessions}
                online={online}
                workspace={workspace}
                perform={perform}
                back={() => setReport(null)}
                openDraft={openDraft}
                prepareRerun={(run) => {
                  setRerunSource({ workspaceId: workspace, runId: run.runId });
                  studio.setWorkbenchDefinition(run.definitionHash);
                  studio.setWorkbenchDevices(run.deviceIds);
                  studio.setWorkbenchNetworkSessions(run.networkSessions ?? {});
                  setDialog("run");
                }}
              />
            ) : (
              <>
                {selectedRun && !selectedRun.sealedAt && (
                  <LiveRun
                    activityRevision={runActivity[selectedRun.runId]}
                    key={workspace + ":" + selectedRun.runId}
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
                )}
                {historyControls("runs", "运行")}
                <RunTable
                  runs={runs}
                  devices={devices}
                  open={(r) => {
                    setSelectedRun(r);
                    if (r.sealedAt) void openReport(r.runId);
                  }}
                />
              </>
            ))}
          {page === "network" && workspace && (<>
            {historyControls("sessions", "网络会话")}
            <NetworkPage
              key={workspace}
              workspace={workspace}
              devices={devices}
              sessions={sessions}
              deviceId={studio.selectedDeviceId}
              deviceApps={Object.fromEntries(devices.flatMap(device => activeWorkspace?.apps[device.platform] ? [[device.deviceId, activeWorkspace.apps[device.platform]]] : []))}
              online={online}
              perform={perform}
            />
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
              {!archive && rejectedDocuments.length > 0 &&
                <HistoryCleanup workspace={workspace} documents={rejectedDocuments} disabled={!online || busy} perform={perform} reload={studio.refreshHistoryEligibility} />}
            </Settings>
          )}
        </main>
        <footer>
          <span>{archive ? "报告归档 · 只读" : connection === "connecting"
            ? "正在连接执行引擎" : online ? "由本机执行引擎管理" : "只读缓存"}</span>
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
                  call("workspace.create", "", values),
                );
                if (w) {
                  chooseWorkspace(w.workspaceId);
                  setDialog(null);
                }
              }}
            />
          ) : dialog === "run" ? (<>
            {historyControls("versions", "冻结版本")}{historyControls("sessions", "网络会话")}
            <RunForm
              key={workspace + ":" + (rerunSource?.workspaceId === workspace ? rerunSource.runId : "")}
              workspace={workspace}
              sourceRunId={rerunSource?.workspaceId === workspace ? rerunSource.runId : undefined}
              online={online}
              perform={perform}
              deviceApps={Object.fromEntries(devices.flatMap(device => activeWorkspace?.apps[device.platform] ? [[device.deviceId, activeWorkspace.apps[device.platform]]] : []))}
              devices={devices}
              versions={versions}
              sessions={sessions}
              initialNetworkSessions={studio.workbenchNetworkSessions}
              initialDefinition={studio.workbenchDefinition}
              initialDevices={studio.workbenchDevices.length ? studio.workbenchDevices : studio.selectedDeviceId ? [studio.selectedDeviceId] : []}
              onStarted={run => {
                studio.setWorkbenchDefinition(run.definitionHash);
                studio.setWorkbenchDevices(run.deviceIds);
                studio.setWorkbenchNetworkSessions(run.networkSessions ?? {});
                setDialog(null); setSelectedRun(run); setReport(null); setPage("runs");
              }}
            />
          </>) : (<>
            {historyControls("sessions", "网络会话")}
            <GoalExecution embedded workspace={workspace} devices={devices} sessions={sessions} online={online}
              perform={perform} initialDevices={exploreDevices} openRun={run => {
                setSelectedRun(run); setReport(null); setDialog(null); setPage("runs");
              }} />
          </>)}
        </Modal>
      )}
      {attentionDevice && (
        <Modal
          title={attentionDevice.alias ?? attentionDevice.model ?? "设备需要处理"}
          close={() => setAttention(null)}
        >
          <p>这里保留设备、原操作、接入与连接事实。恢复动作按当前阻断原因提供；未知操作不会被自动重试。</p>
          {attentionRecovery?.blockers.map(blocker => (
            <p key={blocker.code} role="status">{blocker.detail}</p>
          ))}
          {attentionDevice.activeInputId && <InputRecovery key={workspace + ":" + attentionDevice.deviceId} device={attentionDevice} />}
          <div className="actions">
            {attentionRecovery?.canResetExecution && (
              <button disabled={!online} onClick={() => void perform(
                () => call("device.resetExecution", workspace, { deviceId: attentionDevice.deviceId, holdId: attentionDevice.holdId }),
                "执行会话重置请求已完成，请核对更新后的连接与占用状态。",
              )}>重置执行会话</button>
            )}
            {attentionRecovery?.actions
              .filter(action => action.kind === "review_preparation" || action.kind === "review_device")
              .map(action => (
                <button key={action.kind} type="button" onClick={openAttentionDevice}>
                  {action.label}
                </button>
              ))}
          </div>
          {attentionRecovery?.actions
            .filter(action => action.kind === "review_preparation" || action.kind === "review_device")
            .map(action => <p key={action.kind + ":detail"} className="muted">{action.detail}</p>)}
          {!attentionRecovery?.actions.length && (
            <p className="muted">当前没有可由本弹窗安全执行的动作；请保留以上原因并按设备原记录继续核对。</p>
          )}
          <details>
            <summary>诊断详情</summary>
            <pre>
              {json({
                deviceId: attentionDevice.deviceId,
                sessionId: attentionDevice.sessionId,
                control: attentionDevice.control,
                blockers: attentionRecovery?.blockers,
                actions: attentionRecovery?.actions,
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
    </div></StudioContext.Provider>
  );
}
