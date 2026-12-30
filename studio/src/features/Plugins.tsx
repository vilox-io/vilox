import { useEffect, useMemo, useRef, useState } from "react";
import { CircleX, Plug, TriangleAlert } from "lucide-react";
import { useStudio } from "../StudioContext";
import type {
  CatalogEntryRef,
  EnvVarStatus,
  PluginSettingValue,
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
  setPluginEnabled,
  uninstallWorkspacePlugin,
  type MarketAction,
  type MarketCheckResult,
  type MarketSourceProblem,
} from "./plugins/api";
import { usePluginInventory } from "./plugins/PluginActions";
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
  type MarketData,
  type MarketPackageView,
} from "./plugins/market";
import {
  emptyMarketData,
  messageOf,
  pluginCheck,
  pluginRemoveError,
} from "./plugins/pluginView";
import "../styles/catalog.css";
import "./plugins/plugins-market.css";

export function PluginCenter() {
  const {
    online,
    workspace,
    workspaceInfo,
    reconnect,
    navigate,
  } = useStudio();
  const workspaceRef = useRef(workspace);
  workspaceRef.current = workspace;
  const workspaceName = workspaceInfo?.name?.trim() || "";

  const [data, setData] = useState<MarketData>(emptyMarketData);
  const inventory = usePluginInventory();
  const plugins = inventory?.plugins ?? [];
  const [checks, setChecks] = useState<MarketCheckResult[]>([]);
  const [sourceProblems, setSourceProblems] = useState<MarketSourceProblem[]>([]);
  const [checkError, setCheckError] = useState("");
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
  const [togglingId, setTogglingId] = useState("");

  const loadSeq = useRef(0);
  const planSeq = useRef(0);
  const applyingPlan = useRef<AbortController | null>(null);
  const uninstallSeq = useRef(0);
  const toggleSeq = useRef(0);

  async function load() {
    const targetWorkspace = workspaceRef.current;
    if (!targetWorkspace) {
      setLoading(false);
      return;
    }
    const request = ++loadSeq.current;
    setLoading(true);
    setError("");
    try {
      const result = await loadMarket(targetWorkspace, plugins);
      if (
        request !== loadSeq.current
        || workspaceRef.current !== targetWorkspace
      ) {
        return;
      }
      setData(result.data);
      setChecks(result.checks);
      setSourceProblems(result.problems);
      setCheckError(result.checkError ?? "");
      setEnvStatus(result.envStatus);
      setSettingsStatus(result.settingsStatus);
    } catch (reason) {
      if (
        request === loadSeq.current
        && workspaceRef.current === targetWorkspace
      ) {
        setError(messageOf(reason));
      }
    } finally {
      if (
        request === loadSeq.current
        && workspaceRef.current === targetWorkspace
      ) {
        setLoading(false);
      }
    }
  }

  useEffect(() => {
    loadSeq.current++;
    planSeq.current++;
    uninstallSeq.current++;
    toggleSeq.current++;
    setData(emptyMarketData());
    setChecks([]);
    setSourceProblems([]);
    setCheckError("");
    setEnvStatus(undefined);
    setSettingsStatus({});
    setDetailKey("");
    setPlanDraft(null);
    setUninstallDraft(null);
    setTogglingId("");
    setError("");
    if (!online || !workspace) {
      setLoading(false);
      return;
    }
    return () => {
      loadSeq.current++;
      planSeq.current++;
      uninstallSeq.current++;
      toggleSeq.current++;
    };
  }, [online, workspace]);

  useEffect(() => {
    if (inventory) void load();
  }, [inventory]);

  const checksByPlugin = useMemo(() => new Map(checks.map(check => [
    marketPackageKey(check.entry.sourceId, check.entry.entryId), check,
  ])), [checks]);

  const packages = useMemo(
    () => data.packages.map(pkg =>
      installedPackageView(pkg, plugins, envStatus, settingsStatus)
    ),
    [data.packages, plugins, envStatus, settingsStatus],
  );

  const installed = useMemo(() => plugins.map(plugin =>
    packages.find(pkg => pkg.installedPlugin === plugin)
      ?? installedPluginPackage(plugin, envStatus, settingsStatus)
  ), [packages, plugins, envStatus, settingsStatus]);

  const detail = [...packages, ...installed].find(
    (pkg) => marketPackageKey(pkg.sourceId, pkg.id) === detailKey,
  );
  const detailCheck = pluginCheck(detail?.installedPlugin, checksByPlugin);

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
      if (
        seq !== planSeq.current
        || workspaceRef.current !== targetWorkspace
      ) {
        return;
      }
      setPlanDraft((current) =>
        current && current.workspaceId === targetWorkspace
          ? { ...current, loading: false, plan }
          : current
      );
    } catch (reason) {
      if (
        seq !== planSeq.current
        || workspaceRef.current !== targetWorkspace
      ) {
        return;
      }
      setPlanDraft((current) =>
        current
          ? { ...current, loading: false, error: messageOf(reason) }
          : current
      );
    }
  }

  function openPlan(pkg: MarketPackageView, action: MarketAction) {
    const targetWorkspace = workspaceRef.current;
    if (!targetWorkspace) {
      setError("请先选择工作区。");
      return;
    }
    const entry = action === "remove"
      ? pkg.installedPlugin?.entryRef
      : entryForPackage(pkg);
    if (!entry) {
      setError(
        action === "remove"
          ? "当前工作区没有可精确移除的插件选择，请刷新后重试。"
          : "目录条目缺少可安装修订，请刷新后重试。",
      );
      return;
    }
    setDetailKey("");
    void requestPlan(pkg, action, entry);
  }

  function closePlan() {
    if (planDraft?.applying) {
      if (planDraft.action !== "remove") applyingPlan.current?.abort();
      return;
    }
    planSeq.current++;
    setPlanDraft(null);
  }

  async function confirmPlan() {
    if (!planDraft?.plan || planDraft.loading || planDraft.applying) return;
    const targetWorkspace = planDraft.workspaceId;
    if (
      !targetWorkspace
      || workspaceRef.current !== targetWorkspace
      || planBlockers(planDraft.plan).length > 0
    ) {
      return;
    }
    const seq = planSeq.current;
    const { pkg, action, plan } = planDraft;
    setPlanDraft((current) =>
      current ? { ...current, applying: true, error: "" } : current
    );
    const controller = new AbortController();
    applyingPlan.current = controller;
    try {
      await applyMarketPlan(targetWorkspace, pkg.id, plan, action, controller.signal);
    } catch (reason) {
      if (seq !== planSeq.current) return;
      if (controller.signal.aborted) {
        planSeq.current++;
        setPlanDraft(null);
        await load();
      } else {
        setPlanDraft(current => current
          ? { ...current, applying: false, error: messageOf(reason) }
          : current);
      }
      return;
    } finally {
      if (applyingPlan.current === controller) applyingPlan.current = null;
    }
    if (
      seq !== planSeq.current
      || workspaceRef.current !== targetWorkspace
    ) {
      return;
    }
    planSeq.current++;
    setPlanDraft(null);
    toast(
      action === "remove"
        ? "已从当前工作区移除插件"
        : action === "upgrade"
          ? "插件已在当前工作区更新"
          : pkg.installed
            ? "已添加到当前工作区"
            : "插件已安装到当前工作区",
      "ok",
    );
  }

  async function togglePlugin(pkg: MarketPackageView) {
    const plugin = pkg.installedPlugin;
    const targetWorkspace = workspaceRef.current;
    if (!plugin || !targetWorkspace || togglingId) return;
    const seq = ++toggleSeq.current;
    setTogglingId(plugin.id);
    setError("");
    try {
      await setPluginEnabled(
        targetWorkspace,
        plugin.id,
        !plugin.enabled,
      );
      if (
        seq !== toggleSeq.current
        || workspaceRef.current !== targetWorkspace
      ) {
        return;
      }
      toast(
        plugin.enabled
          ? "已在当前工作区停用插件"
          : "已在当前工作区启用插件",
        "ok",
      );
    } catch (reason) {
      if (
        seq === toggleSeq.current
        && workspaceRef.current === targetWorkspace
      ) {
        setError(messageOf(reason));
      }
    } finally {
      if (seq === toggleSeq.current) setTogglingId("");
    }
  }

  function openUninstall(pkg: MarketPackageView) {
    if (!pkg.installedPlugin) return;
    uninstallSeq.current++;
    setDetailKey("");
    setUninstallDraft({ pkg, busy: false, error: "" });
  }

  function openRemove(pkg: MarketPackageView) {
    const selection = pkg.installedPlugin?.entryRef;
    if (selection && selection.sourceId !== "local") {
      openPlan(pkg, "remove");
      return;
    }
    openUninstall(pkg);
  }

  function closeUninstall() {
    if (uninstallDraft?.busy) return;
    uninstallSeq.current++;
    setUninstallDraft(null);
  }

  async function confirmUninstall() {
    const draft = uninstallDraft;
    const plugin = draft?.pkg.installedPlugin;
    const targetWorkspace = workspaceRef.current;
    if (!draft || !plugin || !targetWorkspace || draft.busy) return;
    const seq = ++uninstallSeq.current;
    setUninstallDraft((current) =>
      current ? { ...current, busy: true, error: "" } : current
    );
    try {
      await uninstallWorkspacePlugin(targetWorkspace, plugin.id);
    } catch (reason) {
      if (seq === uninstallSeq.current) {
        setUninstallDraft((current) =>
          current
            ? {
                ...current,
                busy: false,
                error: pluginRemoveError(reason),
              }
            : current
        );
      }
      return;
    }
    if (
      seq !== uninstallSeq.current
      || workspaceRef.current !== targetWorkspace
    ) {
      return;
    }
    uninstallSeq.current++;
    setUninstallDraft(null);
    toast("已从当前工作区移除插件", "ok");
  }

  const notices = (
    <>
      {(error || inventory?.error) && (
        <div className="catalog-notice" role="alert">
          <CircleX size={15} strokeWidth={1.75} aria-hidden="true" />
          <span>{error || inventory?.error}</span>
        </div>
      )}
      {checkError && (
        <div className="catalog-notice plugin-version-notice" role="status">
          <TriangleAlert size={15} strokeWidth={1.75} aria-hidden="true" />
          <span>目录更新检查失败：{checkError}</span>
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
              description="连接后查看当前工作区的插件。"
              action={
                <Button size="sm" onClick={reconnect}>重新连接</Button>
              }
            />
          </div>
        ) : !workspace ? (
          <div className="catalog-empty">
            <EmptyState
              icon={<Plug size={32} strokeWidth={1.75} />}
              title="请先选择工作区"
              description="在侧栏选择工作区后，查看和管理该工作区的插件。"
            />
          </div>
        ) : (
          <PluginBrowser
            workspace={workspace}
            packages={packages}
            installed={installed}
            sources={data.sources}
            checksByPlugin={checksByPlugin}
            workspaceName={workspaceName}
            loading={loading || !inventory}
            notices={notices}
            onDetail={(pkg) =>
              setDetailKey(marketPackageKey(pkg.sourceId, pkg.id))
            }
            onAction={openPlan}
            onRemove={openRemove}
            onOpenSources={() =>
              navigate("extensions", { extensionTab: "sources" })
            }
            onRefresh={() => void inventory?.refresh()}
          />
        )}
      </div>

      <PluginDetail
        pkg={detail}
        sources={data.sources}
        check={detailCheck}
        config={detail?.config}
        workspace={workspace}
        workspaceName={workspaceName}
        refreshing={loading}
        toggling={
          Boolean(detail?.installedPlugin)
          && togglingId === detail?.installedPlugin?.id
        }
        onClose={() => setDetailKey("")}
        onAction={(action) => {
          if (detail) openPlan(detail, action);
        }}
        onRemove={() => {
          if (detail) openRemove(detail);
        }}
        onToggle={() => {
          if (detail) void togglePlugin(detail);
        }}
        onRefresh={() => void inventory?.refresh()}
        onOpenSources={() =>
          navigate("extensions", { extensionTab: "sources" })
        }
        onOpenEnv={() => navigate("settings", { settingsTab: "env" })}
      />
      <PluginPlanDialog
        draft={planDraft}
        sources={data.sources}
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
