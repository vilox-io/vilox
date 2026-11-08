export const DOWNLOAD_EVENT = "vilox:download";
export type DownloadFeedback = {
  downloadId: string;
  status: "started" | "choosing" | "saving" | "completed" | "cancelled" | "failed" | "rejected";
  fileName?: string;
  path?: string;
  code?: string;
};
type Register = (receive: (payload: unknown) => void) => Promise<() => void>;

export function downloadFeedback(payload: unknown): DownloadFeedback | null {
  if (!payload || typeof payload !== "object") return null;
  const item = payload as Record<string, unknown>;
  if (typeof item.downloadId !== "string" || !/^download-[a-z0-9-]{1,80}$/.test(item.downloadId)) return null;
  if (!["started", "choosing", "saving", "completed", "cancelled", "failed", "rejected"].includes(String(item.status))) return null;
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
  // Queued progress must not replace a terminal result or move an operation backwards.
  const phase = { started: 0, choosing: 1, saving: 2, completed: 3, cancelled: 3, failed: 3, rejected: 3 };
  if (existing && (phase[existing.status] === 3 || phase[next.status] < phase[existing.status])) return current;
  return existing
    ? current.map((item) => item.downloadId === next.downloadId ? next : item)
    : [...current, next];
}

export function downloadMessage(item: DownloadFeedback): string {
  if (item.status === "completed") return `导出文件已保存：${item.path}`;
  if (item.status === "started") return `正在准备导出文件：${item.fileName ?? "文件"}`;
  if (item.status === "choosing") return `请在系统保存面板选择新文件：${item.fileName ?? "文件"}`;
  if (item.status === "saving") return `正在保存导出文件：${item.fileName ?? "文件"}`;
  if (item.status === "cancelled") return "已取消保存导出文件。";
  const messages: Record<string, string> = {
    DOWNLOAD_SOURCE_REJECTED: "下载来源未通过本机页面校验。",
    DOWNLOAD_NAME_REJECTED: "导出文件名无效或与原导出类型不一致。",
    DOWNLOAD_STAGE_UNAVAILABLE: "无法创建本次导出的私有暂存文件。",
    DOWNLOAD_ALREADY_PENDING: "同一导出文件仍在准备、选择位置或保存，请等待本次操作结束。",
    DOWNLOAD_BUDGET_EXCEEDED: "待完成的导出文件过多，请先完成现有保存操作。",
    DOWNLOAD_SAVE_FAILED: "未能保存到所选位置，请检查该位置的空间和访问权限。",
    DOWNLOAD_FILE_EXISTS: "所选文件已存在，未覆盖，也未自动改名。请重新导出并选择新文件。",
    DOWNLOAD_PATH_INVALID: "系统返回的保存路径无效。",
    DOWNLOAD_CONTENT_INVALID: "导出暂存文件未通过原件校验。",
    DOWNLOAD_PICKER_BUSY: "另一个系统文件选择面板正在使用中，请先完成该操作，再重新导出。",
    DOWNLOAD_DIALOG_UNAVAILABLE: "系统保存面板未返回有效结果。",
    DOWNLOAD_LISTENER_UNAVAILABLE: "无法接收 Mac 下载结果，请重新打开 Vilox Studio 后再导出。",
  };
  return `导出文件未保存：${messages[item.code ?? ""] ?? "系统未完成导出保存。"}`;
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
