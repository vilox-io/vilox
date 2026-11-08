import { digest, verify, type EvidenceValue, type Report } from "./cache";
import type { EvidenceItem, NativeReconciliationSupplement } from "./generated/protocol";

export interface ReportArchiveSource {
  readonly readerId: string;
  readonly fileName: string;
  readonly report: Report;
  readonly supplement: NativeReconciliationSupplement | null;
  readonly evidenceItems: readonly EvidenceItem[];
  readonly objectCount: number;
  evidence(evidenceId: string): Promise<EvidenceValue>;
  close(): Promise<void>;
}
const native = () => typeof window !== "undefined" && "__TAURI_INTERNALS__" in window;
async function invoke<T>(command: string, args: Record<string, unknown>): Promise<T> {
  if (!native()) throw new Error("报告 ZIP 导入需要在 Vilox Studio 桌面版中打开。");
  const { invoke } = await import("@tauri-apps/api/core");
  try { return await invoke<T>(command, args); }
  catch (error) { throw new Error(typeof error === "string" ? error : "报告归档读取失败。"); }
}
export async function closeReportArchive(readerId: string): Promise<void> {
  await invoke("report_archive_close", { readerId });
}
// The native command validates every declared ZIP object before returning the
// report. Neither imports nor evidence reads enter the online/offline cache.
export async function openReportArchive(readerId: string): Promise<ReportArchiveSource | null> {
  try {
    const opened = await invoke<{
      readerId: string; fileName: string; report: Report; supplement: NativeReconciliationSupplement | null; objectCount: number;
    } | null>("report_archive_open", { readerId });
    if (!opened) return null;
    if (opened.readerId !== readerId) throw new Error("报告归档 reader 身份不一致。");
    const report = await verify(opened.report);
    const manifest = (opened.report as Report & { evidenceManifest: EvidenceItem[] }).evidenceManifest;
    const items = new Map(manifest.map(item => [item.evidenceId, item]));
    for (const item of opened.supplement?.evidenceManifest ?? []) items.set(item.evidenceId, item);
    let closed = false;
    return {
      readerId, fileName: opened.fileName, report, supplement: opened.supplement,
      evidenceItems: [...items.values()], objectCount: opened.objectCount,
      async evidence(evidenceId) {
        if (closed) throw new Error("报告归档已关闭。");
        const value = await invoke<EvidenceValue>("report_archive_evidence", { readerId, evidenceId });
        if (value.item.evidenceId !== evidenceId || value.item.workspaceId !== report.workspaceId ||
            value.item.availability !== "available") throw new Error("归档证据身份不一致。");
        const bytes = Uint8Array.from(atob(value.base64), char => char.charCodeAt(0));
        if (String(bytes.length) !== value.item.size || await digest(bytes) !== value.item.hash)
          throw new Error("归档证据校验失败。");
        const declared = items.get(evidenceId);
        if (!declared || declared.hash !== value.item.hash || declared.workspaceId !== value.item.workspaceId)
          throw new Error("归档证据与封存清单不一致。");
        if (closed) throw new Error("报告归档已关闭。");
        return value;
      },
      async close() { closed = true; await closeReportArchive(readerId); },
    };
  } catch (error) {
    // An uncertain IPC result may still have opened a reader. Close only the
    // originally requested owner, even when no response reached the frontend.
    if (native()) {
      try { await closeReportArchive(readerId); }
      catch (cleanup) {
        throw new Error(`${error instanceof Error ? error.message : "归档打开失败"}；归档资源关闭未确认：${cleanup instanceof Error ? cleanup.message : String(cleanup)}`);
      }
    }
    throw error;
  }
}
