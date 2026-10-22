import { call } from "./bridge";
import type { ReportArchive, ReportArchiveChunk } from "./generated/protocol";

export type ReportDownloadProgress = {
  phase: "preparing" | "reading" | "started";
  received: number;
  byteLength?: number;
  fileName?: string;
  sha256?: string;
};
type Invoke = <T>(method: string, workspace: string, params: Record<string, unknown>) => Promise<T>;
const CHUNK_BYTES = 524288;
const MAX_BYTES = 1073741824;
const hash = (value: unknown): value is string => typeof value === "string" && /^[a-f0-9]{64}$/.test(value);
const archiveID = (value: unknown): value is string => typeof value === "string" && !!value && value.length <= 200 && !/[\x00-\x1f\x7f/\\]/.test(value);

export async function saveReportBlob(blob: Blob, fileName: string) {
  const anchor = document.createElement("a");
  const url = URL.createObjectURL(blob);
  try {
    anchor.href = url;
    anchor.download = fileName;
    document.body.appendChild(anchor);
    anchor.click();
  } finally {
    anchor.remove();
    await new Promise<void>((resolve) => setTimeout(() => { URL.revokeObjectURL(url); resolve(); }, 0));
  }
}

// Engine owns the archive and its frozen chunk hashes. The client verifies
// each bounded chunk, then creates a Blob from parts without a second full-size
// ArrayBuffer. A browser click starts a download; only native feedback proves
// that macOS actually saved its destination file.
export async function downloadReport(workspace: string, runId: string,
  current: () => boolean, changed: (progress: ReportDownloadProgress) => void,
  io: { invoke: Invoke; save: (blob: Blob, fileName: string) => Promise<void> } = { invoke: call, save: saveReportBlob },
) {
  if (!current()) return;
  changed({ phase: "preparing", received: 0 });
  let ownedArchive = "", archive: ReportArchive | undefined, blob: Blob | undefined;
  let failure: unknown;
  try {
    archive = await io.invoke<ReportArchive>("report.export", workspace, { runId, profile: "share" });
    if (archiveID(archive?.archiveId) && archive.runId === runId) ownedArchive = archive.archiveId;
    if (!current()) return;
    if (!archive || !ownedArchive || !/^vilox-report-[a-zA-Z0-9_-]+\.zip$/.test(archive.fileName) || archive.fileName.length > 200 ||
        !Number.isSafeInteger(archive.byteLength) || archive.byteLength < 4 || archive.byteLength > MAX_BYTES || archive.chunkBytes !== CHUNK_BYTES ||
        !hash(archive.sha256) || !Number.isFinite(Date.parse(archive.expiresAt)) || Date.parse(archive.expiresAt) <= Date.now())
      throw new Error("报告归档身份、长度或有效期无效；没有开始下载。");
    const parts: BlobPart[] = [];
    for (let offset = 0; offset < archive.byteLength;) {
      if (!current()) return;
      const chunk = await io.invoke<ReportArchiveChunk>("report.exportRead", workspace, { archiveId: archive.archiveId, offset });
      if (!current()) return;
      const count = Math.min(CHUNK_BYTES, archive.byteLength - offset);
      if (!chunk || chunk.archiveId !== archive.archiveId || chunk.offset !== offset || chunk.byteLength !== archive.byteLength ||
          chunk.eof !== (offset + count === archive.byteLength) || !hash(chunk.sha256) || typeof chunk.base64 !== "string" ||
          chunk.base64.length !== 4 * Math.ceil(count / 3))
        throw new Error("报告分块身份、偏移或结束标记不一致；没有开始下载。");
      let bytes: Uint8Array;
      try {
        const raw = atob(chunk.base64);
        if (raw.length !== count || btoa(raw) !== chunk.base64) throw new Error("base64");
        bytes = Uint8Array.from(raw, (character) => character.charCodeAt(0));
      } catch { throw new Error("报告分块字节编码或长度无效；没有开始下载。"); }
      const digest = [...new Uint8Array(await crypto.subtle.digest("SHA-256", bytes.buffer as ArrayBuffer))]
        .map((byte) => byte.toString(16).padStart(2, "0")).join("");
      if (!current()) return;
      if (digest !== chunk.sha256) throw new Error("报告分块 SHA-256 校验失败；没有开始下载。");
      if (offset === 0 && !(bytes[0] === 0x50 && bytes[1] === 0x4b &&
          (bytes[2] === 3 && bytes[3] === 4 || bytes[2] === 5 && bytes[3] === 6)))
        throw new Error("报告归档不是 ZIP；没有开始下载。");
      parts.push(bytes as BlobPart);
      offset += count;
      changed({ phase: "reading", received: offset, byteLength: archive.byteLength, fileName: archive.fileName, sha256: archive.sha256 });
    }
    blob = new Blob(parts, { type: "application/zip" });
    if (blob.size !== archive.byteLength) throw new Error("报告归档总长度不一致；没有开始下载。");
  } catch (error) { failure = error; throw error; }
  finally {
    if (ownedArchive) {
      try { await io.invoke("report.exportClose", workspace, { archiveId: ownedArchive }); }
      catch {
        throw new Error(`${failure instanceof Error ? failure.message + " " : ""}报告暂存归档清理未确认；没有开始下载，不会自动重试。`);
      }
    }
  }
  if (!current() || !archive || !blob) return;
  await io.save(blob, archive.fileName);
  if (!current()) return;
  changed({ phase: "started", received: archive.byteLength, byteLength: archive.byteLength, fileName: archive.fileName, sha256: archive.sha256 });
  return archive;
}
