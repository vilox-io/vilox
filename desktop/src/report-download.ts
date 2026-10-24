import { call } from "./bridge";
import type { ReportArchive } from "./generated/protocol";

export type ReportDownloadProgress = {
  phase: "preparing" | "reading" | "started" | "completed" | "cancelled";
  received: number; byteLength?: number; fileName?: string; sha256?: string; path?: string;
};
type Invoke = <T>(method: string, workspace: string, params: Record<string, unknown>) => Promise<T>;
export type NativeReportSave = { downloadId: string; path: string; fileName: string; byteLength: number };
type Save = (request: { workspace: string; runId: string; downloadId: string; archive: ReportArchive },
  progress: (value: { downloadId: string; received: number; byteLength: number; fileName: string }) => void,
  signal: AbortSignal | undefined, ownership: (transferred: boolean) => void) => Promise<NativeReportSave | null>;
type IO = { invoke: Invoke; native: () => boolean; save: Save; start: (workspace: string, archive: ReportArchive, ownership: (transferred: boolean) => void) => void };
const id = (value: unknown): value is string => typeof value === "string" && /^archive_[a-f0-9]{32}$/.test(value);
const hash = (value: unknown): value is string => typeof value === "string" && /^[a-f0-9]{64}$/.test(value);
function validate(archive: ReportArchive, runId: string) {
  if (!archive || !id(archive.archiveId) || archive.runId !== runId || archive.fileName !== `vilox-report-${archive.archiveId}.zip` ||
      !Number.isSafeInteger(archive.byteLength) || archive.byteLength < 4 || archive.byteLength > 1073741824 || archive.chunkBytes !== 524288 ||
      !hash(archive.sha256) || !Number.isFinite(Date.parse(archive.expiresAt)) || Date.parse(archive.expiresAt) <= Date.now())
    throw new Error("报告归档身份、长度或有效期无效；没有开始下载。");
}

export function startReportDownload(workspace: string, archive: ReportArchive, ownership: (transferred: boolean) => void) {
  const anchor = document.createElement("a");
  // Engine's same-origin attachment response owns streaming, backpressure and
  // final archive cleanup. No report bytes are retained by React or a Blob URL.
  anchor.href = "/__vilox/report-download?" + new URLSearchParams({ workspace, archive: archive.archiveId });
  anchor.download = archive.fileName;
  try { document.body.appendChild(anchor); ownership(true); anchor.click(); }
  catch (error) { ownership(false); throw error; }
  finally { anchor.remove(); }
}
async function saveNative(request: Parameters<Save>[0], progress: Parameters<Save>[1], signal: AbortSignal | undefined, ownership: Parameters<Save>[3]): Promise<NativeReportSave | null> {
  const [{ invoke }, { listen }] = await Promise.all([import("@tauri-apps/api/core"), import("@tauri-apps/api/event")]);
  const stop = await listen<{ downloadId: string; received: number; byteLength: number; fileName: string }>("vilox:report-save", event => {
    if (event.payload.downloadId === request.downloadId) progress(event.payload);
  });
  let aborting: Promise<unknown> | undefined;
  const abort = () => { aborting ??= invoke("report_cancel", { downloadId: request.downloadId }).catch(() => {}); };
  signal?.addEventListener("abort", abort, { once: true });
  try {
    // report_save registers its owner before awaiting the native picker. A
    // progress event or abort cancels that exact transfer, never another save.
    ownership(true);
    const result = invoke<NativeReportSave | null>("report_save", { request });
    if (signal?.aborted) abort();
    try { return await result; }
    catch (error) {
      if (error && typeof error === "object" && (error as { archiveOwned?: unknown }).archiveOwned === false) ownership(false);
      const code = error && typeof error === "object" ? (error as { code?: unknown }).code : undefined;
      if (code === "REPORT_SAVE_CANCELLED") throw new Error("REPORT_SAVE_CANCELLED");
      throw new Error(code === "REPORT_ARCHIVE_CLOSE_UNCONFIRMED" ? "报告归档清理未确认，没有发布文件。" :
        "报告保存未完成或响应未确认；请核查本机文件，未自动重新保存。");
    }
  } finally { signal?.removeEventListener("abort", abort); await aborting; stop(); }
}
const defaultIO: IO = { invoke: call, native: () => typeof window !== "undefined" && "__TAURI_INTERNALS__" in window, save: saveNative, start: startReportDownload };

export async function downloadReport(workspace: string, runId: string,
  current: () => boolean, changed: (progress: ReportDownloadProgress) => void,
  io: IO = defaultIO, signal?: AbortSignal,
) {
  const active = () => current() && !signal?.aborted;
  if (!active()) return;
  changed({ phase: "preparing", received: 0 });
  let archive: ReportArchive | undefined, ownedArchive = "", transferred = false;
  try {
    archive = await io.invoke<ReportArchive>("report.export", workspace, { runId });
    if (id(archive?.archiveId) && archive.runId === runId) ownedArchive = archive.archiveId;
    if (!active()) { if (current() && signal?.aborted) changed({ phase: "cancelled", received: 0 }); return; }
    validate(archive, runId);
    if (io.native()) {
      const downloadId = "save-" + crypto.randomUUID();
      // Once accepted by the host command, Rust owns both cancellation and
      // archive close on every terminal path. The UI never races its cleanup.
      let result: NativeReportSave | null;
      try { result = await io.save({ workspace, runId, downloadId, archive }, value => {
        if (value.downloadId !== downloadId || value.byteLength !== archive!.byteLength || !Number.isSafeInteger(value.received) || value.received < 0 || value.received > archive!.byteLength) return;
        if (active()) changed({ phase: "reading", received: value.received, byteLength: archive!.byteLength, fileName: archive!.fileName });
      }, signal, value => { transferred = value; }); }
      catch (error) {
        if (signal?.aborted && error instanceof Error && error.message === "REPORT_SAVE_CANCELLED") {
          if (current()) changed({ phase: "cancelled", received: 0 });
          return;
        }
        throw error;
      }
      // Cancellation can race final file publication. A verified completed
      // host receipt is still a saved file; never relabel it as cancelled.
      if (!current()) return;
      if (result === null) { changed({ phase: "cancelled", received: 0 }); return; }
      if (result.downloadId !== downloadId || result.byteLength !== archive.byteLength || !result.path.startsWith("/") || !result.fileName)
        throw new Error("报告保存结果身份未确认；请核查本机保存状态。");
      changed({ phase: "completed", received: archive.byteLength, byteLength: archive.byteLength, fileName: result.fileName, path: result.path, sha256: archive.sha256 });
    } else {
      io.start(workspace, archive, value => { transferred = value; });
      if (active()) changed({ phase: "started", received: 0, byteLength: archive.byteLength, fileName: archive.fileName });
    }
    return archive;
  } finally {
    if (ownedArchive && !transferred) {
      const closed = await io.invoke<{ closed: boolean }>("report.exportClose", workspace, { archiveId: ownedArchive });
      if (!closed?.closed) throw new Error("报告暂存归档清理未确认；没有开始下载。");
    }
  }
}
