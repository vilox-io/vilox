export const PAGES = [
  { id: "overview", label: "任务工作台", icon: "⌂" },
  { id: "devices", label: "设备", icon: "▣" },
  { id: "cases", label: "用例", icon: "≡" },
  { id: "runs", label: "运行", icon: "▶" },
  { id: "network", label: "网络", icon: "⌁" },
  { id: "plugins", label: "插件", icon: "◇" },
  { id: "inspect", label: "检查器", icon: "⌖" },
  { id: "record", label: "录制", icon: "●" },
  { id: "debug", label: "调试", icon: "▷" },
  { id: "agents", label: "代理会话", icon: "◉" },
  { id: "settings", label: "设置", icon: "⚙" },
] as const;

// These routes remain directly addressable from CLI and task context.
export const CONTEXT_PAGES = new Set<string>(["inspect", "record", "debug", "agents"]);
export const MAIN_PAGES = PAGES.filter(page => !CONTEXT_PAGES.has(page.id));

export type Page = typeof PAGES[number]["id"];

export const SETTINGS_TABS = { engine: "引擎", project: "项目", models: "模型", permissions: "权限与存储" } as const;
export type SettingsTab = keyof typeof SETTINGS_TABS;

export function pageFromHash(hash: string): Page {
  return PAGES.find(page => hash.split("?", 1)[0] === "#/" + page.id)?.id ?? "overview";
}

export function routeTarget(hash: string) {
  const page = pageFromHash(hash);
  const query = new URLSearchParams(hash.split("?").slice(1).join("?"));
  const tab = query.get("tab");
  const settingsTab = page === "settings" && tab !== null && Object.hasOwn(SETTINGS_TABS, tab) ? tab as SettingsTab : undefined;
  return { page, settingsTab, workspaceId: query.get("workspaceId") ?? "", deviceId: query.get("deviceId") ?? "", runId: query.get("runId") ?? "" };
}

export function createNavigation(browser: Pick<Window, "location" | "history" | "addEventListener" | "removeEventListener">) {
  const listeners = new Set<() => void>();
  const read = () => pageFromHash(browser.location.hash);
  const canonicalize = () => {
    const route = routeTarget(browser.location.hash);
    const query = new URLSearchParams();
    if (["inspect", "record", "debug"].includes(route.page)) {
      for (const key of ["workspaceId", "deviceId", "runId"] as const) if (route[key]) query.set(key, route[key]);
    }
    if (route.settingsTab) query.set("tab", route.settingsTab);
    const hash = "#/" + read() + (query.size ? "?" + query : "");
    if (browser.location.hash !== hash) browser.history.replaceState(null, "", hash);
  };
  const changed = () => {
    canonicalize();
    for (const listener of listeners) listener();
  };
  return {
    read,
    navigate(page: Page) {
      const hash = "#/" + page;
      if (browser.location.hash === hash) return;
      browser.history.pushState(null, "", hash);
      changed();
    },
    subscribe(listener: () => void) {
      if (listeners.size === 0) {
        canonicalize();
        browser.addEventListener("hashchange", changed);
        browser.addEventListener("popstate", changed);
      }
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
        if (listeners.size === 0) {
          browser.removeEventListener("hashchange", changed);
          browser.removeEventListener("popstate", changed);
        }
      };
    },
  };
}
