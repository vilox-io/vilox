export const PAGES = [
  { id: "overview", label: "任务工作台", icon: "⌂" },
  { id: "devices", label: "设备", icon: "▣" },
  { id: "cases", label: "用例", icon: "≡" },
  { id: "runs", label: "运行", icon: "▶" },
  { id: "network", label: "网络", icon: "⌁" },
  { id: "plugins", label: "插件", icon: "◇" },
  { id: "settings", label: "设置", icon: "⚙" },
] as const;

export type Page = typeof PAGES[number]["id"];

export function pageFromHash(hash: string): Page {
  return PAGES.find(page => hash === "#/" + page.id)?.id ?? "overview";
}

export function createNavigation(browser: Pick<Window, "location" | "history" | "addEventListener" | "removeEventListener">) {
  const listeners = new Set<() => void>();
  const read = () => pageFromHash(browser.location.hash);
  const canonicalize = () => {
    const hash = "#/" + read();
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
