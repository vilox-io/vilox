import type {
  EvidenceItem,
  RunReport,
} from "./generated/protocol";
export type { NativeInputOrigin, NativeRetryLink } from "./generated/protocol";
export type Report = RunReport;
function bytes(base64: string) {
  return Uint8Array.from(atob(base64), (c) => c.charCodeAt(0));
}
export async function digest(b: Uint8Array) {
  return Array.from(
    new Uint8Array(await crypto.subtle.digest("SHA-256", b as BufferSource)),
    (v) => v.toString(16).padStart(2, "0"),
  ).join("");
}
async function db() {
  return await new Promise<IDBDatabase>((resolve, reject) => {
    const r = indexedDB.open("dev.vilox.studio.sealed-reports", 1);
    r.onupgradeneeded = () => {
      r.result.createObjectStore("reports", { keyPath: "runId" });
      r.result.createObjectStore("evidence", { keyPath: "id" });
    };
    r.onsuccess = () => resolve(r.result);
    r.onerror = () => reject(r.error);
  });
}
async function put(store: string, value: unknown) {
  const d = await db();
  try {
    await new Promise<void>((resolve, reject) => {
      const tx = d.transaction(store, "readwrite");
      tx.objectStore(store).put(value);
      tx.oncomplete = () => resolve();
      tx.onerror = () => reject(tx.error);
      tx.onabort = () => reject(tx.error ?? new Error("Offline cache transaction aborted"));
    });
  } finally {
    d.close();
  }
}
async function get<T>(store: string, id?: string): Promise<T> {
  const d = await db();
  try {
    return await new Promise<T>((resolve, reject) => {
      const object = d.transaction(store).objectStore(store);
      const r = id ? object.get(id) : object.getAll();
      r.onsuccess = () => resolve(r.result as T);
      r.onerror = () => reject(r.error);
    });
  } finally {
    d.close();
  }
}
export async function verify(report: Report): Promise<Report> {
  if (!report.sealedAt || !report.sealedPayloadBase64 || !report.manifestHash)
    throw new Error("未封存报告不能离线保存");
  const raw = bytes(report.sealedPayloadBase64);
  if ((await digest(raw)) !== report.manifestHash)
    throw new Error("报告清单校验失败");
  const parsed = JSON.parse(new TextDecoder().decode(raw)) as Report;
  if (
    parsed.workspaceId !== report.workspaceId ||
    parsed.run.runId !== report.run.runId ||
    !parsed.run.sealedAt
  )
    throw new Error("报告身份不一致");
  // These are current report identity checks, not full JSON Schema validation.
  // Missing coverage identities are rejected rather than migrated in the cache.
  if (
    !parsed.nativeScope ||
    parsed.nativeScope.runId !== parsed.run.runId ||
    parsed.nativeScope.workspaceId !== parsed.workspaceId ||
    !Array.isArray(parsed.nativeScope.holds) ||
    !Array.isArray(parsed.nativeInputs) ||
    !Array.isArray(parsed.nativeInputOrigins) ||
    !Array.isArray(parsed.retryLinks) ||
    !Array.isArray(parsed.run.coverageTargets) ||
    !parsed.run.coverageTargets.length ||
    parsed.run.coverageTargets.some(target => !target ||
      !["android", "ios", "harmony"].includes(target.platform) ||
      !["simulator", "physical"].includes(target.runtimeKind) ||
      (target.requiredDeviceId !== undefined && (typeof target.requiredDeviceId !== "string" || !target.requiredDeviceId))) ||
    !Number.isInteger(parsed.run.assignmentRevision) ||
    !Array.isArray(parsed.run.assignments) ||
    parsed.run.assignments.some(cell => !cell || typeof cell.cellId !== "string" || !cell.cellId) ||
    !Array.isArray(parsed.attempts) ||
    parsed.attempts.some(attempt => !attempt || typeof attempt.cellId !== "string" || !attempt.cellId || !Number.isInteger(attempt.assignmentRevision)) ||
    (parsed.matrix !== undefined && (!Array.isArray(parsed.matrix) || parsed.matrix.some(cell =>
      !cell || typeof cell.cellId !== "string" || !cell.cellId ||
      !["android", "ios", "harmony"].includes(cell.platform) ||
      !["simulator", "physical"].includes(cell.runtimeKind) ||
      (cell.requiredDeviceId !== undefined && (typeof cell.requiredDeviceId !== "string" || !cell.requiredDeviceId)))))
  )
    throw new Error("报告结构不符合当前协议");
  return {
    ...parsed,
    manifestHash: report.manifestHash,
    sealedPayloadBase64: report.sealedPayloadBase64,
  };
}
// Only this storage-stage error carries a report that already passed the
// sealed-byte verification above. Validation errors never use this type.
export class ReportCacheWriteError extends Error {
  readonly report: Report;
  constructor(report: Report, cause: unknown) {
    super("本机离线缓存未保存；当前在线报告已校验，仍可查看和导出。", { cause });
    this.name = "ReportCacheWriteError";
    this.report = report;
  }
}
export async function cacheReport(report: Report) {
  const verified = await verify(report);
  try {
    await put("reports", {
      runId: verified.run.runId,
      report: verified,
      cachedAt: new Date().toISOString(),
    });
  } catch (cause) {
    throw new ReportCacheWriteError(verified, cause);
  }
  return verified;
}
export async function cachedReport(runId: string) {
  const row = await get<{ report: Report }>("reports", runId);
  if (!row) throw new Error("此报告未保存到本机");
  return await verify(row.report);
}
export async function cachedReports(workspaceId?: string) {
  const rows =
    await get<Array<{ report: Report; cachedAt: string }>>("reports");
  const result: Report[] = [];
  for (const row of rows) {
    if (workspaceId && row.report.workspaceId !== workspaceId) continue;
    try {
      result.push(await verify(row.report));
    } catch {
      /* A damaged cache entry cannot become a report. */
    }
  }
  return result;
}
export interface EvidenceValue {
  item: EvidenceItem;
  base64: string;
}
// This error is only produced after the evidence availability and digest checks.
export class EvidenceCacheWriteError extends Error {
  readonly evidence: EvidenceValue;
  constructor(evidence: EvidenceValue, cause: unknown) {
    super("本机离线证据缓存未保存；当前在线证据已校验，仍可查看。", { cause });
    this.name = "EvidenceCacheWriteError";
    this.evidence = evidence;
  }
}
export async function cacheEvidence(value: EvidenceValue) {
  if (
    value.item.availability !== "available"
  )
    throw new Error("证据不可用");
  if ((await digest(bytes(value.base64))) !== value.item.hash)
    throw new Error("证据校验失败");
  try {
    await put("evidence", { id: value.item.evidenceId, ...value });
  } catch (cause) {
    throw new EvidenceCacheWriteError(value, cause);
  }
  return value;
}
export async function cachedEvidence(id: string) {
  const v = await get<{ item: EvidenceItem; base64: string }>("evidence", id);
  if (
    !v ||
    v.item.availability !== "available" ||
    (await digest(bytes(v.base64))) !== v.item.hash
  )
    throw new Error("证据未保存或校验失败");
  return v;
}
