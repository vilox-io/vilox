import { createHash } from "node:crypto";

// Canonical JSON: UTF-16 key order, JSON string escaping and ECMAScript number
// serialization. Hashes exclude only the snapshot's top-level hash member.
export function canonicalJSON(value: unknown): string {
  if (value === null || typeof value === "boolean") return JSON.stringify(value);
  if (typeof value === "number") {
    if (!Number.isFinite(value) || (Number.isInteger(value) && !Number.isSafeInteger(value)))
      throw new Error("UNSAFE_JSON_INTEGER");
    return JSON.stringify(value);
  }
  if (typeof value === "string") {
    if (/[\uD800-\uDFFF]/u.test(value)) throw new Error("INVALID_JSON_UNICODE");
    return JSON.stringify(value);
  }
  if (Array.isArray(value)) return "[" + value.map(canonicalJSON).join(",") + "]";
  if (value && typeof value === "object")
    return "{" + Object.keys(value).sort().map(key => canonicalJSON(key) + ":" + canonicalJSON((value as Record<string, unknown>)[key])).join(",") + "}";
  throw new Error("INVALID_CANONICAL_JSON");
}

export function snapshotHash(snapshot: Record<string, unknown>): string {
  const { hash: _claimed, ...contents } = snapshot;
  return createHash("sha256").update(canonicalJSON(contents)).digest("hex");
}
