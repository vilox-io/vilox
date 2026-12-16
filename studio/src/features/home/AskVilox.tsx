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
import type { HomeSessionsController } from "./useHomeSessions";
import "./ask-vilox.css";

function platformLabel(platform: DeviceView["platform"]) {
  if (platform === "android") return "Android";
  if (platform === "ios") return "iOS";
  return "HarmonyOS";
}

function deviceReference(deviceId: string, device: DeviceView | undefined) {
  if (!device) return `设备 ${deviceId}`;
  const platform = platformLabel(device.platform);
  const name = device.name.trim();
  if (!name || name === deviceId) return `设备 ${deviceId}（${platform}）`;
  return `设备 ${name}（${deviceId}，${platform}）`;
}

function runReference(runId: string, run: RunSummary | undefined) {
  const title = run?.caseTitles?.[0] ?? run?.cases[0] ?? run?.kind ?? "";
  return title ? `运行 ${runId}（${title}）` : `运行 ${runId}`;
}

export function AskVilox({ controller }: { controller: HomeSessionsController }) {
  const { route, workspace, workspaceInfo, devices, runs, navigate } = useStudio();

  if (route.page === "overview" || !workspace) return null;

  const pageLabel = PAGES.find(item => item.id === route.page)?.label ?? "当前";
  const workspaceName = workspaceInfo?.name.trim() ?? "";
  const location = `${workspaceName ? `工作区「${workspaceName}」的` : ""}「${pageLabel}」页`;
  const references: string[] = [];

  if ((route.page === "devices" || route.page === "network") && route.deviceId) {
    const device = devices.find(item => item.deviceId === route.deviceId);
    references.push(deviceReference(route.deviceId, device));
  }
  if (route.page === "runs") {
    if (route.runId) {
      const run = runs.find(item => item.runId === route.runId);
      references.push(runReference(route.runId, run));
    }
    if (route.deviceId) {
      const device = devices.find(item => item.deviceId === route.deviceId);
      references.push(deviceReference(route.deviceId, device));
    }
    if (route.caseId) references.push(`用例 ${route.caseId}`);
    if (route.attempt !== undefined) references.push(`第 ${route.attempt} 次尝试`);
    if (route.step !== undefined) references.push(`步骤 ${route.step}`);
  }
  if (route.page === "cases") {
    const tabLabel = CASES_TABS[route.casesTab ?? "mine"];
    references.push(route.casePackage
      ? `用例包 ${route.casePackage}（${tabLabel}）`
      : `用例 · ${tabLabel}`);
  }
  if (route.page === "extensions") {
    const tab = route.extensionTab ?? "plugins";
    references.push(`扩展 · ${EXTENSION_TABS[tab]}`);
  }
  if (route.page === "settings") {
    const tab = route.settingsTab ?? "general";
    references.push(`设置 · ${SETTINGS_TABS[tab]}`);
  }

  const askText = references.length
    ? `帮我看看${location}，引用对象：${references.join("、")}`
    : `帮我看看${location}`;
  const hasConversation = Boolean(controller.sessionId);
  const dedicatedCaseAsk = route.page === "cases" && (route.casesTab ?? "mine") === "mine";

  if (dedicatedCaseAsk && !hasConversation) return null;

  function ask() {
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
    navigate("overview");
  }

  function returnToConversation() {
    if (!controller.sessionId) return;
    navigate("overview");
  }

  return (
    <div className="ask-vilox-layer" role="region" aria-label="首页会话入口">
      <div className="ask-vilox-dock">
        {hasConversation && (
          <button
            type="button"
            className="ask-vilox-return"
            title="不写入页面引用，返回当前对话"
            onClick={returnToConversation}
          >
            <MessageSquare size={13} strokeWidth={1.75} aria-hidden="true" />
            <span>只返回原对话</span>
          </button>
        )}
        {!dedicatedCaseAsk && (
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
