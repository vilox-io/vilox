export const DOWNLOAD_EVENT = "vilox:download";
export type DownloadFeedback = {
  downloadId: string;
  status: "started" | "completed" | "failed" | "rejected";
  fileName?: string;
  path?: string;
  code?: string;
};
type Register = (receive: (payload: unknown) => void) => Promise<() => void>;

export function downloadFeedback(payload: unknown): DownloadFeedback | null {
  if (!payload || typeof payload !== "object") return null;
  const item = payload as Record<string, unknown>;
  if (typeof item.downloadId !== "string" || !/^download-[a-z0-9-]{1,80}$/.test(item.downloadId)) return null;
  if (!["started", "completed", "failed", "rejected"].includes(String(item.status))) return null;
  if (item.fileName !== undefined && (typeof item.fileName !== "string" || item.fileName.length > 240 || /[\x00-\x1f\x7f/\\]/.test(item.fileName))) return null;
  if (item.path !== undefined && (typeof item.path !== "string" || !item.path.startsWith("/") || item.path.length > 4096 || /[\x00-\x1f\x7f]/.test(item.path))) return null;
  if (item.code !== undefined && (typeof item.code !== "string" || !/^DOWNLOAD_[A-Z_]{1,64}$/.test(item.code))) return null;
  if (item.status === "completed" && (!item.path || !item.fileName || item.code)) return null;
  if ((item.status === "failed" || item.status === "rejected") && !item.code) return null;
  return {
    downloadId: item.downloadId,
    status: item.status as DownloadFeedback["status"],
    ...(item.fileName ? { fileName: item.fileName as string } : {}),
    ...(item.path ? { path: item.path as string } : {}),
    ...(item.code ? { code: item.code as string } : {}),
  };
}

export function retainDownloadFeedback(current: DownloadFeedback[], next: DownloadFeedback): DownloadFeedback[] {
  const existing = current.find((item) => item.downloadId === next.downloadId);
  // A late start event cannot replace a completed or failed download.
  if (existing && existing.status !== "started" && next.status === "started") return current;
  return existing
    ? current.map((item) => item.downloadId === next.downloadId ? next : item)
    : [...current, next];
}

export function downloadMessage(item: DownloadFeedback): string {
  if (item.status === "completed") return `导出包已保存：${item.path}`;
  if (item.status === "started") return `正在下载导出包：${item.fileName ?? "ZIP"}`;
  const messages: Record<string, string> = {
    DOWNLOAD_SOURCE_REJECTED: "下载来源未通过本机页面校验。",
    DOWNLOAD_NAME_REJECTED: "导出包文件名无效。",
    DOWNLOAD_DIRECTORY_UNAVAILABLE: "无法写入 Downloads 文件夹，请检查目录和权限。",
    DOWNLOAD_ALREADY_PENDING: "同一导出包正在下载，请等待当前下载完成。",
    DOWNLOAD_BUDGET_EXCEEDED: "同时下载的导出包过多，请等待当前下载完成。",
    DOWNLOAD_SAVE_FAILED: "导出包未能保存到 Downloads，请检查空间和权限后重新导出。",
    DOWNLOAD_LISTENER_UNAVAILABLE: "无法接收 Mac 下载结果，请重新打开 Vilox Studio 后再导出。",
  };
  return `导出下载失败：${messages[item.code ?? ""] ?? "系统未完成下载，请重新导出。"}`;
}

export function subscribeNativeDownloads(
  native: boolean,
  receive: (feedback: DownloadFeedback) => void,
  register: Register = async (callback) => {
    const { listen } = await import("@tauri-apps/api/event");
    return listen<unknown>(DOWNLOAD_EVENT, (event) => callback(event.payload));
  },
): () => void {
  if (!native) return () => {};
  let active = true;
  let unlisten: (() => void) | undefined;
  void Promise.resolve().then(() => register((payload) => {
    if (!active) return;
    const feedback = downloadFeedback(payload);
    if (feedback) receive(feedback);
  })).then((stop) => {
    if (active) unlisten = stop;
    else stop();
  }).catch(() => {
    if (active) receive({ downloadId: "download-listener", status: "failed", code: "DOWNLOAD_LISTENER_UNAVAILABLE" });
  });
  return () => {
    active = false;
    unlisten?.();
    unlisten = undefined;
  };
}
