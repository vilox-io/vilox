import { ArrowUpRight, MessageSquare, Sparkles } from "lucide-react";
import {
  CASES_TABS,
  EXTENSION_TABS,
  PAGES,
  SETTINGS_TABS,
} from "../../navigation";
import { useStudio } from "../../StudioContext";
import type { DeviceView, RunSummary } from "../../studio-state";
import { toast } from "../../ui";
import { usePinnedPluginPages } from "../plugins/PluginActions";
import type { HomeSessionsController } from "./useHomeSessions";
import "./ask-vilox.css";

function platformLabel(platform: DeviceView["platform"]) {
  if (platform === "android") return "Android";
  if (platform === "ios") return "iOS";
  return "HarmonyOS";
}

function deviceReference(device: DeviceView) {
  const platform = platformLabel(device.platform);
  const name = device.name.trim();
  if (!name || name === device.deviceId) return `设备 ${device.deviceId}（${platform}）`;
  return `设备 ${name}（${device.deviceId}，${platform}）`;
}

function runReference(run: RunSummary) {
  const title = (run.caseTitles?.[0] ?? run.cases[0] ?? run.kind).trim();
  return title ? `运行 ${run.runId}（${title}）` : `运行 ${run.runId}`;
}

function runHasCase(run: RunSummary, caseId: string) {
  if (run.cases.includes(caseId)) return true;
  const delimiter = caseId.indexOf("#");
  return delimiter > 0 && run.cases.includes(caseId.slice(0, delimiter));
}

export function AskVilox({ controller }: { controller: HomeSessionsController }) {
  const { route, workspace, workspaceInfo, devices, runs, navigate, agentDisabled } = useStudio();
  const pinnedPages = usePinnedPluginPages();
  const hasConversation = Boolean(
    controller.sessionId && controller.sessionWorkspaceId === workspace,
  );

  if (route.page === "overview" || !workspace) return null;
  if (agentDisabled && !hasConversation) return null;

  const pageLabel = PAGES.find(item => item.id === route.page)?.label ?? "当前";
  const workspaceName = workspaceInfo?.name.trim() ?? "";
  const location = `${workspaceName ? `工作区「${workspaceName}」的` : ""}「${pageLabel}」页`;
  const references: string[] = [];
  const pinnedPage = route.page === "extensions" && route.pluginPage
    ? pinnedPages.find(item => item.id === route.pluginPage)
    : undefined;

  if ((route.page === "devices" || route.page === "network") && route.deviceId) {
    const device = devices.find(item => item.deviceId === route.deviceId);
    if (device) references.push(deviceReference(device));
  }
  if (route.page === "runs" && route.runId) {
    const run = runs.find(item => item.runId === route.runId);
    if (run) {
      references.push(runReference(run));
      if (route.deviceId && run.devices.includes(route.deviceId)) {
        const device = devices.find(item => item.deviceId === route.deviceId);
        if (device) references.push(deviceReference(device));
      }
      const hasCase = Boolean(route.caseId && runHasCase(run, route.caseId));
      if (hasCase && route.caseId) references.push(`用例 ${route.caseId}`);
      const hasCell = hasCase && Boolean(
        route.deviceId && run.devices.includes(route.deviceId),
      );
      if (hasCell && route.attempt !== undefined) references.push(`第 ${route.attempt} 次尝试`);
      if (hasCell && route.step !== undefined) references.push(`步骤 ${route.step}`);
    }
  }
  if (route.page === "cases") {
    const tabLabel = CASES_TABS[route.casesTab ?? "mine"];
    references.push(route.casePackage
      ? `用例包 ${route.casePackage}（${tabLabel}）`
      : `用例 · ${tabLabel}`);
  }
  if (route.page === "extensions") {
    if (pinnedPage) {
      references.push(`插件页 ${pinnedPage.label}`);
    } else if (route.pluginPage) {
      references.push("插件页");
    } else {
      const tab = route.extensionTab ?? "plugins";
      references.push(`扩展 · ${EXTENSION_TABS[tab]}`);
    }
  }
  if (route.page === "settings") {
    const tab = route.settingsTab ?? "general";
    references.push(`设置 · ${SETTINGS_TABS[tab]}`);
  }

  const askText = references.length
    ? `帮我看看${location}，引用对象：${references.join("、")}`
    : `帮我看看${location}`;
  const dedicatedCaseAsk = route.page === "cases" && (route.casesTab ?? "mine") === "mine";

  if (dedicatedCaseAsk && !hasConversation) return null;

  function ask() {
    if (agentDisabled) return;
    const returnHash = window.location.hash;
    try {
      window.sessionStorage.setItem(`vilox:ask:${workspace}`, JSON.stringify({
        text: askText,
        returnHash,
      }));
    } catch {
      toast("无法把当前页面带入首页会话", "err");
      return;
    }
    navigate("overview", { workspaceId: workspace });
  }

  function returnToConversation() {
    if (!hasConversation) return;
    try {
      window.sessionStorage.removeItem(`vilox:ask:${workspace}`);
    } catch {}
    navigate("overview", { workspaceId: workspace });
  }

  return (
    <div className="ask-vilox-layer" role="region" aria-label="首页会话入口">
      <div className="ask-vilox-dock">
        {hasConversation && (
          <button
            type="button"
            className="ask-vilox-return"
            title="返回当前工作区的原对话，不带入页面引用"
            onClick={returnToConversation}
          >
            <MessageSquare size={13} strokeWidth={1.75} aria-hidden="true" />
            <span>只返回原对话</span>
          </button>
        )}
        {!agentDisabled && !dedicatedCaseAsk && (
          <button
            type="button"
            className="ask-vilox-trigger"
            title={`带入首页输入框：${askText}`}
            onClick={ask}
          >
            <Sparkles size={14} strokeWidth={1.75} aria-hidden="true" />
            <span>问 Vilox</span>
            <ArrowUpRight size={13} strokeWidth={1.75} aria-hidden="true" />
          </button>
        )}
      </div>
    </div>
  );
}
