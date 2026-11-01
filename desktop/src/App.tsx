import { useEffect, useSyncExternalStore } from "react";
import { call, startEngine } from "./bridge";
import { Empty, Modal, DeviceChoices, json } from "./components/ui";
import { WorkspaceForm, RunForm } from "./features/Forms";
import { DeviceWorkspace } from "./features/DeviceWorkspace";
import { AgentSessions } from "./features/AgentSessions";
import { Debug } from "./features/Debug";
import { updateTray } from "./native-tray";
import { CaseEditor } from "./features/Cases";
import { RunTable, ReportView } from "./features/Runs";
import { NetworkPage } from "./features/Network";
import { Settings } from "./features/Settings";
import { PluginCenter } from "./features/Plugins";
import { LiveRun } from "./features/LiveRun";
import { Workbench, InputRecovery } from "./features/Workbench";
import { downloadMessage } from "./native-download";
import { PAGES, routeTarget } from "./navigation";
import type { StudioCollection } from "./snapshot-refresh";
import { StudioContext, useStudioController } from "./StudioContext";
export { openCurrentReport } from "./studio-state";

export function App() {
  const studio = useStudioController();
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
    setConnectionRevision,
    runActivity,
    page,
    setPage,
    chooseWorkspace,
    refresh,
    loadMore,
    perform,
    openReport,
    openDraft,
  } = studio;
  useEffect(() => {
    if (["inspect", "record", "debug"].includes(target.page) && target.workspaceId && target.workspaceId !== workspace &&
        workspaces.some(item => item.workspaceId === target.workspaceId)) chooseWorkspace(target.workspaceId);
  }, [target.page, target.workspaceId, workspace, workspaces]);
  function historyControls(collection: StudioCollection, label: string) {
    const state = history[collection];
    return <div className="actions" aria-label={label + "分页"}>
      <span className="muted">{label}：已加载 {state?.count ?? 0} 条{state && !state.nextCursor ? " · 已全部加载" : ""}</span>
      {state?.nextCursor && <button type="button" disabled={!online || loadingPages.includes(collection)} onClick={() => void loadMore(collection)}>
        {loadingPages.includes(collection) ? "正在加载…" : "加载更多" + label}
      </button>}
    </div>;
  }
  const activeWorkspace = workspaces.find((w) => w.workspaceId === workspace);
  const loadedActiveRuns = runs.filter(run => !run.sealedAt).length;
  useEffect(() => {
    let active = true;
    void updateTray({ online, workspace: activeWorkspace?.name ?? "", devices: devices.length, loadedActiveRuns })
      .catch(() => { if (active) setError("菜单栏状态更新失败；请以 Studio 当前工作区画面为准。"); });
    return () => { active = false; };
  }, [online, activeWorkspace?.name, devices.length, loadedActiveRuns]);
  const problem = devices.filter((d) => d.fenced);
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
          {PAGES.filter(item => item.id !== "settings").map(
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
        {historyError && <div className="error-banner" role="alert">{historyError}</div>}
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
              <h1>{report ? "诊断报告" : PAGES.find(item => item.id === page)!.label}</h1>
            </div>
            <div className="actions">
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
                    onClick={() => { setExploreDevices([]); setDialog("explore"); }}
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
              {page === "runs" && !report && (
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
          {!workspace && online && page !== "devices" && page !== "settings" && (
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
          {page === "overview" && workspace && <Workbench key={workspace} />}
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
              versions={versions}
              online={online}
              perform={perform}
              asOf={snapshotAsOf}
              openRun={(run) => { setReport(null); setSelectedRun(run); setPage("runs"); }}
              openReport={(runId) => void openReport(runId)}
              openRequest={draftOpenRequest}
            />
          </>)}
          {page === "runs" &&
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
                    activityRevision={runActivity[selectedRun.runId]}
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
                {historyControls("runs", "运行")}
                <RunTable
                  runs={runs}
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
              devices={devices}
              versions={versions}
              sessions={sessions}
              submit={async (params) => {
                const r = await perform(() =>
                  call("run.start", workspace, params),
                );
                if (r) {
                  setDialog(null);
                  setSelectedRun(r);
                  setReport(null);
                  setPage("runs");
                }
              }}
            />
          </>) : (<>
            {historyControls("sessions", "网络会话")}
            <form
              onChange={(event) => setExploreDevices(new FormData(event.currentTarget).getAll("devices").map(String))}
              onSubmit={(e) => {
                e.preventDefault();
                const form = new FormData(e.currentTarget);
                const deviceIds = form.getAll("devices").map(String);
                const networkSessions = Object.fromEntries(deviceIds.flatMap(deviceId => {
                  const sessionId = String(form.get("network:" + deviceId) ?? "");
                  return sessionId ? [[deviceId, sessionId]] : [];
                }));
                void perform(() =>
                  call("explore.start", workspace, {
                    goal: String(form.get("goal") ?? ""),
                    deviceIds,
                    networkSessions,
                  }),
                ).then((value) => {
                  if (value) {
                    setDialog(null);
                    setPage("runs");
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
              {devices.filter(device => exploreDevices.includes(device.deviceId)).map(device => {
                const available = sessions.filter(session => session.deviceId === device.deviceId && session.state === "active" && !session.borrowedBy);
                return <label key={device.deviceId}>{device.alias ?? device.model ?? device.deviceId} 的网络会话
                  <select name={"network:" + device.deviceId} defaultValue="">
                    <option value="">不借用手工会话</option>
                    {available.map(session => <option key={session.sessionId} value={session.sessionId}>{session.address} · {session.sessionId}</option>)}
                  </select>
                </label>;
              })}
              <p className="muted">仅借用明确选择的会话；未选择时使用本次探索自己的网络环境。</p>
              <p className="muted">
                模型必须已配置。所有动作经过相同输入准入；只生成草稿与发现。
              </p>
              <button className="primary" disabled={busy}>
                开始探索
              </button>
            </form>
          </>)}
        </Modal>
      )}
      {attention && (
        <Modal
          title={attention.alias ?? attention.model ?? "设备需要处理"}
          close={() => setAttention(null)}
        >
          <p>先核对原操作与连接，再决定是否恢复设备。历史输入不会重放。</p>
          <InputRecovery key={workspace + ":" + attention.deviceId + ":" + attention.sessionId + ":" + attention.activeInputId} device={attention} />
          <button disabled={!online} onClick={() => void perform(
            () => call("device.resetExecution", workspace, { deviceId: attention.deviceId }),
            "设备恢复请求已完成，请核对更新后的连接与占用状态。",
          )}>恢复设备连接</button>
          <details>
            <summary>诊断详情</summary>
            <pre>
              {json({
                deviceId: attention.deviceId,
                sessionId: attention.sessionId,
                control: attention.control,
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
