import { useEffect, useState } from "react";

export type ThemeMode = "system" | "light" | "dark";

const THEME_KEY = "vilox:theme";
const ACCENT_KEY = "vilox:accent";

export const ACCENTS: Array<{ id: string; label: string; color: string }> = [
  { id: "", label: "默认蓝", color: "#3b82f6" },
  { id: "violet", label: "紫", color: "#8b5cf6" },
  { id: "green", label: "绿", color: "#22a06b" },
  { id: "orange", label: "橙", color: "#e0822f" },
  { id: "red", label: "红", color: "#e5484d" },
  { id: "graphite", label: "石墨", color: "#8a919e" },
];

const ACCENT_FAVICONS: Record<string, string> = {
  "": "/brand/favicon-blue.png",
  violet: "/brand/favicon-violet.png",
  green: "/brand/favicon-green.png",
  orange: "/brand/favicon-orange.png",
  red: "/brand/favicon-red.png",
  graphite: "/brand/favicon-graphite.png",
};

export function readThemeMode(): ThemeMode {
  const value = localStorage.getItem(THEME_KEY);
  return value === "light" || value === "dark" ? value : "system";
}

/* data-theme 只记录手动选择，系统外观在未指定主题时生效。 */
const systemDark = window.matchMedia("(prefers-color-scheme: dark)");
function syncSystemTheme() {
  document.documentElement.classList.toggle("system-dark", systemDark.matches);
}

export function applyThemeMode(mode: ThemeMode) {
  const root = document.documentElement;
  if (mode === "system") root.removeAttribute("data-theme");
  else root.setAttribute("data-theme", mode);
  localStorage.setItem(THEME_KEY, mode);
}

export function readAccent(): string {
  return localStorage.getItem(ACCENT_KEY) ?? "";
}

export function applyAccent(id: string) {
  const root = document.documentElement;
  if (!id) root.removeAttribute("data-accent");
  else root.setAttribute("data-accent", id);

  const accent = ACCENTS.find(item => item.id === id) ?? ACCENTS[0];
  document.querySelector<HTMLLinkElement>('link[rel="icon"]')?.setAttribute(
    "href",
    ACCENT_FAVICONS[accent.id],
  );
  document.querySelector<HTMLMetaElement>('meta[name="theme-color"]')?.setAttribute(
    "content",
    accent.color,
  );

  localStorage.setItem(ACCENT_KEY, id);
}

export function useThemeMode(): [ThemeMode, (mode: ThemeMode) => void] {
  const [mode, setMode] = useState<ThemeMode>(() => readThemeMode());
  useEffect(() => {
    applyThemeMode(mode);
  }, [mode]);
  return [mode, setMode];
}

export function useAccent(): [string, (id: string) => void] {
  const [accent, setAccent] = useState<string>(() => readAccent());
  useEffect(() => {
    applyAccent(accent);
  }, [accent]);
  return [accent, setAccent];
}

/* 模块加载时就应用一次,避免首帧闪烁。 */
syncSystemTheme();
systemDark.addEventListener("change", syncSystemTheme);
applyThemeMode(readThemeMode());
applyAccent(readAccent());
