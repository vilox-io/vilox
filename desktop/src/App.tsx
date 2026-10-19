import { useCallback, useEffect, useRef, useState } from "react";
import { call, StudioError, subscribe, startEngine } from "./bridge";
import { cacheReport, cachedReport, cachedReports, type Report } from "./cache";
import {SCHEMA_HASH} from "./generated/protocol";
import type { PreparationSummary, Device, Workspace, Run, CaseVersion, Hold } from "./generated/protocol";
import type { Draft, Session } from "./types";
import { Badge, Empty, Modal, DeviceChoices, json } from "./components/ui";
import { WorkspaceForm, RunForm } from "./features/Forms";
import { DeviceCard } from "./features/Devices";
import { CaseEditor } from "./features/Cases";
import { RunTable, ReportView } from "./features/Runs";
import { NetworkPage } from "./features/Network";
import { Settings } from "./features/Settings";
import { LiveRun } from "./features/LiveRun";
import { BootRecovery } from "./features/BootRecovery";
type Page = "工作台" | "设备" | "用例" | "运行" | "网络" | "设置";
export function App() {
  const [page, setPage] = useState<Page>("工作台");
  const [workspaces, setWorkspaces] = useState<Workspace[]>([]);
  const [workspace, setWorkspace] = useState(
    localStorage.getItem("vilox:selected-workspace") ?? "",
  );
  const [devices, setDevices] = useState<Device[]>([]);
  const [manualHolds, setManualHolds] = useState<Hold[]>([]);
  const [preparations,setPreparations]=useState<PreparationSummary[]>([]);
  const [runs, setRuns] = useState<Run[]>([]);
  const [drafts, setDrafts] = useState<Draft[]>([]);
  const [versions, setVersions] = useState<CaseVersion[]>([]);
  const [sessions, setSessions] = useState<Session[]>([]);
  const [online, setOnline] = useState(false);
  const [testMode, setTestMode] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [dialog, setDialog] = useState<"workspace" | "run" | "explore" | null>(
    null,
  );
  const [report, setReport] = useState<Report | null>(null);

  const [selectedRun, setSelectedRun] = useState<Run | null>(null);
  const [attention, setAttention] = useState<Device | null>(null);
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
  const visit = workspaceVisit.current;
  const operations = useRef(new Map<number, number>());
  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);
  const chooseWorkspace = useCallback((next: string) => {
    if (selectedWorkspace.current !== next) workspaceVisit.current++;
    selectedWorkspace.current = next;
    setWorkspace(next);
    setManualHolds([]); setDevices([]); setPreparations([]);
    setReport(null); setSelectedRun(null); setAttention(null);
    setError(""); setNotice("");
    setBusy((operations.current.get(workspaceVisit.current) ?? 0) > 0);
    if (next) localStorage.setItem("vilox:selected-workspace", next);
    else localStorage.removeItem("vilox:selected-workspace");
  }, []);
  const refreshing = useRef(new Map<string, Promise<boolean>>());
  const refreshAgain = useRef(new Set<string>());
  const refresh = useCallback((): Promise<boolean> => {
    const current = () => mounted.current && selectedWorkspace.current === workspace && workspaceVisit.current === visit;
    if (!current()) return Promise.resolve(false);
    const key = visit + ":" + workspace;
    const pending = refreshing.current.get(key);
    if (pending) {
      refreshAgain.current.add(key);
      return pending;
    }
    const job = (async () => {
      try {
        const snapshot = await call<{
          schemaHash:string;
          preparations:PreparationSummary[];
          testMode: boolean;
          workspaces: Workspace[];
          devices: Device[];
          manualHolds: Hold[];
          runs: Run[];
          drafts: Draft[];
          versions: CaseVersion[];
          sessions: Session[];
        }>("studio.snapshot", workspace);
        if (!current()) return false;
        if(snapshot.schemaHash!==SCHEMA_HASH)throw new StudioError("PROTOCOL_SCHEMA_MISMATCH","执行引擎与客户端版本不一致，请启动与当前客户端匹配的执行引擎。");
        if (!Array.isArray(snapshot.manualHolds)) throw new StudioError("STUDIO_SNAPSHOT_INVALID", "执行引擎的手工会话事实不完整，请启动当前版本执行引擎。");
        setOnline(true);
        setTestMode(snapshot.testMode);
        setWorkspaces(snapshot.workspaces);
        if (!workspace && snapshot.workspaces.length) {
          chooseWorkspace(snapshot.workspaces[0].workspaceId);
          return false;
        }
        setDevices(snapshot.devices);
        setManualHolds(snapshot.manualHolds);
        setPreparations(snapshot.preparations);
        setRuns(snapshot.runs.reverse());
        setDrafts(snapshot.drafts);
        setVersions(snapshot.versions);
        setSessions(snapshot.sessions);
        return true;
      } catch (e) {
        if (!current()) return false;
        if (e instanceof StudioError && ["PROTOCOL_SCHEMA_MISMATCH", "STUDIO_SNAPSHOT_INVALID"].includes(e.code)) setError(e.message);
        if (e instanceof StudioError && e.code === "NOT_FOUND" && workspace) {
          chooseWorkspace("");
          setOnline(true);
          return false;
        }
        setOnline(false);
        setDevices([]);setManualHolds([]);setPreparations([]);
        const saved = await cachedReports(workspace || undefined).catch(
          () => [],
        );
        if (current())
          setRuns(saved.map((r) => r.run).reverse());
        return false;
      } finally {
        refreshing.current.delete(key);
        if (refreshAgain.current.delete(key) && current()) {
          queueMicrotask(() => void refresh());
        }
      }
    })();
    refreshing.current.set(key, job);
    return job;
  }, [workspace, visit, chooseWorkspace]);
  useEffect(() => {
    let disposed = false;
    let stop: (() => void) | undefined;
    let timer: ReturnType<typeof setTimeout> | undefined;
    void (async () => {
      const ready = await refresh();
      if (disposed || !ready) return;
      const dispose = await subscribe(
        workspace,
        () => {
          if (disposed || !mounted.current || selectedWorkspace.current !== workspace || workspaceVisit.current !== visit) return;
          if (!timer)
            timer = setTimeout(() => {
              timer = undefined;
              void refresh();
            }, 80);
        },
        () => {
          if (disposed || !mounted.current || selectedWorkspace.current !== workspace || workspaceVisit.current !== visit) return;
          setOnline(false);
          setDevices([]);setManualHolds([]);setPreparations([]);
          void cachedReports(workspace || undefined).then((saved) => {
            if (!disposed && mounted.current && selectedWorkspace.current === workspace && workspaceVisit.current === visit) setRuns(saved.map((r) => r.run).reverse());
          });
        },
      );
      if (disposed) dispose();
      else stop = dispose;
    })().catch(() => {
      if (!disposed && mounted.current && selectedWorkspace.current === workspace && workspaceVisit.current === visit) {
        setOnline(false); setDevices([]); setManualHolds([]);
      }
    });
    return () => {
      disposed = true;
      stop?.();
      clearTimeout(timer);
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
        if (message) setNotice(message);
        await refresh();
        return current() ? value : undefined;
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
    try {
      const value = online
        ? await cacheReport(
            await call<Report>("report.get", workspace, { runId: id }),
          )
        : await cachedReport(id);
      setReport(value);
      setPage("运行");
    } catch (e) {
      setError(e instanceof Error ? e.message : "报告不可用");
    }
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
          <small>新系统 · 协议 1.0.0</small>
        </div>
      </aside>
      <section className="shell">
        <header className="topbar">
          <div>
            <span className={"status-dot " + (online ? "ready" : "offline")} />
            {online ? "这台 Mac · 执行引擎在线" : "执行引擎离线 · 已保存报告只读"}
            {testMode && <span className="test-label">隔离模拟环境</span>}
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
                    onDraft={() => { if (mounted.current && selectedWorkspace.current === workspace && workspaceVisit.current === visit) setPage("用例"); }}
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
              devices={devices}
              drafts={drafts}
              versions={versions}
              online={online}
              perform={perform}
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
              />
            ) : (
              <>
                <RunTable
                  runs={runs}
                  open={(r) => {
                    setSelectedRun(r);
                    if (r.sealedAt) void openReport(r.runId);
                  }}
                />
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
          <BootRecovery device={attention} workspace={workspace} online={online} perform={perform} />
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
