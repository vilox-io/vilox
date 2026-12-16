import { useEffect, useMemo, useRef, useState } from "react";
import { CircleX, Plug, TriangleAlert } from "lucide-react";
import { useStudio } from "../StudioContext";
import type {
  CatalogEntryRef,
  EnvVarStatus,
  InstalledPlugin,
  PluginSettingValue,
  Workspace,
} from "../generated/protocol";
import {
  Button,
  EmptyState,
  toast,
} from "../ui";
import {
  applyMarketPlan,
  loadMarket,
  planBlockers,
  planMarketPackage,
  uninstallLocalPlugin,
  type MarketAction,
  type MarketCheckResult,
  type MarketLoadResult,
  type MarketSourceProblem,
} from "./plugins/api";
import { PluginBrowser } from "./plugins/PluginBrowser";
import { PluginDetail } from "./plugins/PluginDetail";
import {
  PluginPlanDialog,
  type PlanDialogState,
} from "./plugins/PluginPlanDialog";
import {
  PluginUninstallDialog,
  type UninstallDialogState,
} from "./plugins/PluginUninstallDialog";
import {
  entryForPackage,
  installedPackageView,
  installedPluginPackage,
  marketPackageKey,
  pluginConfigStatus,
  workspaceEnabledPluginIds,
  type MarketData,
  type MarketPackageView,
  type PluginConfigStatus,
  type WorkspacePluginSelection,
} from "./plugins/market";
import {
  emptyMarketData,
  localUninstallError,
  messageOf,
  pluginCheck,
  workspacePluginNotice,
} from "./plugins/pluginView";
import "../styles/catalog.css";
import "./plugins/plugins-market.css";

const EMPTY_WORKSPACE_SELECTIONS = new Map<string, WorkspacePluginSelection>();

export function PluginCenter() {
  const {
    online,
    workspace,
    workspaceInfo,
    refreshWorkspaces,
    reconnect,
    navigate,
  } = useStudio();
  const workspaceRef = useRef(workspace);
  workspaceRef.current = workspace;
  const [data, setData] = useState<MarketData>(emptyMarketData);
  const [plugins, setPlugins] = useState<InstalledPlugin[]>([]);
  const [loadedWorkspace, setLoadedWorkspace] = useState<Workspace>();
  const [workspaceSelections, setWorkspaceSelections] = useState<
    Map<string, WorkspacePluginSelection>
  >(new Map());
  const [checks, setChecks] = useState<MarketCheckResult[]>([]);
  const [sourceProblems, setSourceProblems] = useState<MarketSourceProblem[]>([]);
  const [workspacePluginError, setWorkspacePluginError] =
    useState<MarketLoadResult["workspacePluginError"]>();
  const [envStatus, setEnvStatus] = useState<Record<string, EnvVarStatus>>();
  const [settingsStatus, setSettingsStatus] = useState<
    Record<string, PluginSettingValue[]>
  >({});
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [detailKey, setDetailKey] = useState("");
  const [planDraft, setPlanDraft] = useState<PlanDialogState | null>(null);
  const [uninstallDraft, setUninstallDraft] =
    useState<UninstallDialogState | null>(null);
  const loadSeq = useRef(0);
  const planSeq = useRef(0);
  const uninstallSeq = useRef(0);

  async function load() {
    const targetWorkspace = workspaceRef.current;
    const request = ++loadSeq.current;
    setLoading(true);
    setError("");
    setSourceProblems([]);
    setWorkspacePluginError(undefined);
    try {
      const result = await loadMarket(targetWorkspace);
      if (request !== loadSeq.current) return;
      setData(result.data);
      setPlugins(result.plugins);
      setLoadedWorkspace(result.workspace);
      setWorkspaceSelections(result.workspaceSelections);
      setChecks(result.checks);
      setSourceProblems(result.problems);
      setWorkspacePluginError(result.workspacePluginError);
      setEnvStatus(result.envStatus);
      setSettingsStatus(result.settingsStatus);
    } catch (reason) {
      if (request === loadSeq.current) setError(messageOf(reason));
    } finally {
      if (request === loadSeq.current) setLoading(false);
    }
  }

  useEffect(() => {
    loadSeq.current++;
    planSeq.current++;
    uninstallSeq.current++;
    setPlugins([]);
    setLoadedWorkspace(undefined);
    setWorkspaceSelections(new Map());
    setChecks([]);
    setSourceProblems([]);
    setWorkspacePluginError(undefined);
    setEnvStatus(undefined);
    setSettingsStatus({});
    setDetailKey("");
    setPlanDraft(null);
    setUninstallDraft(null);
    setError("");
    if (!online) {
      setData(emptyMarketData());
      setLoading(false);
      return;
    }
    void load();
    return () => {
      loadSeq.current++;
      planSeq.current++;
      uninstallSeq.current++;
    };
  }, [online, workspace]);

  const currentWorkspace =
    loadedWorkspace?.workspaceId === workspace ? loadedWorkspace : workspaceInfo;
  const activeWorkspaceSelections =
    loadedWorkspace?.workspaceId === workspace
      ? workspaceSelections
      : EMPTY_WORKSPACE_SELECTIONS;
  const enabled = useMemo(
    () => workspaceEnabledPluginIds(currentWorkspace),
    [currentWorkspace],
  );
  const workspaceName = currentWorkspace?.name ?? workspaceInfo?.name;

  const configByPlugin = useMemo(() => {
    const result = new Map<string, PluginConfigStatus>();
    for (const plugin of plugins) {
      result.set(
        plugin.id,
        pluginConfigStatus(plugin, envStatus, settingsStatus[plugin.id]),
      );
    }
    return result;
  }, [plugins, envStatus, settingsStatus]);

  const checksByPlugin = useMemo(() => {
    const result = new Map<string, MarketCheckResult>();
    for (const check of checks) {
      if (!result.has(check.pluginId)) result.set(check.pluginId, check);
    }
    return result;
  }, [checks]);

  const packages = useMemo(
    () =>
      data.packages.map((pkg) =>
        installedPackageView(
          pkg,
          plugins,
          enabled,
          activeWorkspaceSelections,
        ),
      ),
    [data.packages, plugins, enabled, activeWorkspaceSelections],
  );
  const installed = useMemo(() => {
    const byId = new Map<string, MarketPackageView>();
    for (const pkg of packages) {
      if (!pkg.installedPlugin) continue;
      const selectedSource = pkg.workspaceSelection?.entry.sourceId;
      if (selectedSource && pkg.sourceId !== selectedSource) continue;
      if (!byId.has(pkg.id)) byId.set(pkg.id, pkg);
    }
    return plugins.map((plugin) => {
      const existing = byId.get(plugin.id);
      if (existing) return existing;
      const selection = activeWorkspaceSelections.get(plugin.id);
      return installedPluginPackage(
        plugin,
        enabled.has(plugin.id),
        checksByPlugin.get(plugin.id)?.entry ?? selection?.entry,
        selection,
      );
    });
  }, [
    packages,
    plugins,
    enabled,
    checksByPlugin,
    activeWorkspaceSelections,
  ]);
  const detail = [...packages, ...installed].find(
    (pkg) => marketPackageKey(pkg.sourceId, pkg.id) === detailKey,
  );
  const detailCheck = pluginCheck(detail?.installedPlugin, checksByPlugin);
  const detailConfig = detail?.installedPlugin
    ? configByPlugin.get(detail.installedPlugin.id)
    : undefined;

  async function requestPlan(
    pkg: MarketPackageView,
    action: MarketAction,
    entry: CatalogEntryRef,
  ) {
    const targetWorkspace = workspaceRef.current;
    if (!targetWorkspace) return;
    const seq = ++planSeq.current;
    setPlanDraft({
      pkg,
      action,
      workspaceId: targetWorkspace,
      entry,
      loading: true,
      applying: false,
      error: "",
    });
    try {
      const plan = await planMarketPackage(targetWorkspace, entry, action);
      if (seq !== planSeq.current || workspaceRef.current !== targetWorkspace) {
        return;
      }
      setPlanDraft((current) =>
        current?.loading ? { ...current, loading: false, plan } : current,
      );
    } catch (reason) {
      if (seq !== planSeq.current || workspaceRef.current !== targetWorkspace) {
        return;
      }
      setPlanDraft((current) =>
        current
          ? { ...current, loading: false, error: messageOf(reason) }
          : current,
      );
    }
  }

  function openPlan(pkg: MarketPackageView, action: MarketAction) {
    const entry = action === "remove"
      ? pkg.workspaceSelection?.entry
      : entryForPackage(pkg);
    if (!entry) {
      if (action === "remove") {
        setError("当前工作区没有可精确移除的插件选择，请刷新后重试。");
      }
      return;
    }
    setDetailKey("");
    void requestPlan(pkg, action, entry);
  }

  function closePlan() {
    if (planDraft?.applying) return;
    planSeq.current++;
    setPlanDraft(null);
  }

  async function confirmPlan() {
    if (!planDraft?.plan || planDraft.loading || planDraft.applying) return;
    const targetWorkspace = workspaceRef.current;
    if (
      !targetWorkspace
      || planDraft.workspaceId !== targetWorkspace
      || planBlockers(planDraft.plan).length > 0
    ) {
      return;
    }
    const seq = planSeq.current;
    const { pkg, action, plan } = planDraft;
    setPlanDraft((current) =>
      current ? { ...current, applying: true, error: "" } : current,
    );
    try {
      await applyMarketPlan(targetWorkspace, pkg.id, plan, action);
    } catch (reason) {
      if (seq === planSeq.current) {
        setPlanDraft((current) =>
          current
            ? { ...current, applying: false, error: messageOf(reason) }
            : current,
        );
      }
      return;
    }
    if (seq !== planSeq.current || workspaceRef.current !== targetWorkspace) {
      return;
    }
    planSeq.current++;
    setPlanDraft(null);
    toast(
      action === "remove"
        ? "已从工作区移除"
        : action === "upgrade"
          ? "插件已更新"
          : pkg.installed ? "已添加到工作区" : "插件已安装",
      "ok",
    );
    let refreshError = "";
    try {
      await refreshWorkspaces();
    } catch (reason) {
      refreshError = messageOf(reason);
    }
    if (workspaceRef.current !== targetWorkspace) return;
    await load();
    if (refreshError) {
      setError((current) => current || refreshError);
    }
  }

  function openUninstall(pkg: MarketPackageView) {
    if (!pkg.installedPlugin) return;
    uninstallSeq.current++;
    setDetailKey("");
    setUninstallDraft({ pkg, busy: false, error: "" });
  }

  function closeUninstall() {
    if (uninstallDraft?.busy) return;
    uninstallSeq.current++;
    setUninstallDraft(null);
  }

  async function confirmUninstall() {
    const draft = uninstallDraft;
    const plugin = draft?.pkg.installedPlugin;
    if (!draft || !plugin || draft.busy) return;
    const seq = ++uninstallSeq.current;
    setUninstallDraft((current) =>
      current ? { ...current, busy: true, error: "" } : current,
    );
    try {
      await uninstallLocalPlugin(plugin.id);
    } catch (reason) {
      if (seq === uninstallSeq.current) {
        setUninstallDraft((current) =>
          current
            ? {
                ...current,
                busy: false,
                error: localUninstallError(reason),
              }
            : current,
        );
      }
      return;
    }
    if (seq !== uninstallSeq.current) return;
    uninstallSeq.current++;
    setUninstallDraft(null);
    toast("本机插件已卸载", "ok");
    await load();
  }

  const notices = (
    <>
      {error && (
        <div className="catalog-notice" role="alert">
          <CircleX size={15} strokeWidth={1.75} aria-hidden="true" />
          <span>{error}</span>
        </div>
      )}
      {workspacePluginError && (
        <div className="catalog-notice plugin-version-notice" role="status">
          <TriangleAlert size={15} strokeWidth={1.75} aria-hidden="true" />
          <span>{workspacePluginNotice(workspacePluginError)}</span>
        </div>
      )}
      {sourceProblems.length > 0 && (
        <div className="catalog-notice" role="alert">
          <CircleX size={15} strokeWidth={1.75} aria-hidden="true" />
          <span>
            {sourceProblems.length} 项目录源问题：
            {sourceProblems
              .slice(0, 3)
              .map((item) => {
                const label = item.sourceName || item.sourceId;
                const target = item.path || item.entryId;
                return `${label}${target ? `/${target}` : ""} ${item.problem}`;
              })
              .join("；")}
            {sourceProblems.length > 3 ? "；更多见扩展 → 来源" : ""}
          </span>
        </div>
      )}
    </>
  );

  return (
    <>
      <div className="document-page-body catalog-page-body">
        {!online ? (
          <div className="catalog-empty">
            <EmptyState
              icon={<Plug size={32} strokeWidth={1.75} />}
              title="引擎未连接"
              description="连接后查看已安装插件和插件市场。"
              action={
                <Button size="sm" onClick={reconnect}>重新连接</Button>
              }
            />
          </div>
        ) : (
          <PluginBrowser
            packages={packages}
            installed={installed}
            sources={data.sources}
            checksByPlugin={checksByPlugin}
            configByPlugin={configByPlugin}
            workspace={workspace}
            workspaceName={workspaceName}
            loading={loading}
            notices={notices}
            onDetail={(pkg) =>
              setDetailKey(marketPackageKey(pkg.sourceId, pkg.id))
            }
            onAction={openPlan}
            onUninstall={openUninstall}
            onOpenSources={() =>
              navigate("extensions", { extensionTab: "sources" })
            }
            onRefresh={() => void load()}
          />
        )}
      </div>

      <PluginDetail
        pkg={detail}
        sources={data.sources}
        check={detailCheck}
        config={detailConfig}
        workspace={workspace}
        workspaceName={workspaceName}
        refreshing={loading}
        onClose={() => setDetailKey("")}
        onAction={(action) => {
          if (detail) openPlan(detail, action);
        }}
        onUninstall={() => {
          if (detail) openUninstall(detail);
        }}
        onRefresh={() => void load()}
        onOpenSources={() =>
          navigate("extensions", { extensionTab: "sources" })
        }
        onOpenEnv={() => navigate("settings", { settingsTab: "env" })}
      />
      <PluginPlanDialog
        draft={planDraft}
        sources={data.sources}
        workspace={workspace}
        workspaceName={workspaceName}
        onClose={closePlan}
        onRetry={() => {
          if (planDraft) {
            void requestPlan(
              planDraft.pkg,
              planDraft.action,
              planDraft.entry,
            );
          }
        }}
        onConfirm={() => void confirmPlan()}
      />
      <PluginUninstallDialog
        draft={uninstallDraft}
        onClose={closeUninstall}
        onConfirm={() => void confirmUninstall()}
      />
    </>
  );
}
