import test from "node:test";
import assert from "node:assert/strict";
import "fake-indexeddb/auto";
import {
  verify,
  cacheReport,
  cachedReport,
  cacheEvidence,
  cachedEvidence,
  digest,
} from "../src/cache.ts";
async function sealed(id) {
  const body = {
    version: "1.0.0",
    workspaceId: "w",
    run: { runId: id, sealedAt: "2026-10-18T00:00:00Z" },
    attempts: [],
    nativeScope: { runId: id, workspaceId: "w", holds: [] },
    nativeInputs: [],
    nativeInputOrigins: [],
    retryLinks: [],
    sealedAt: "2026-10-18T00:00:00Z",
    notice: "redacted",
  };
  const raw = new TextEncoder().encode(JSON.stringify(body));
  return {
    ...body,
    manifestHash: await digest(raw),
    sealedPayloadBase64: Buffer.from(raw).toString("base64"),
  };
}
test("only verified sealed payload becomes an offline report", async () => {
  const report = await sealed("cached-run");
  const verified = await verify({ ...report, notice: "tampered outer fields" });
  assert.equal(verified.notice, "redacted");
  await cacheReport(report);
  assert.equal((await cachedReport("cached-run")).run.runId, "cached-run");
  await assert.rejects(verify({ ...report, manifestHash: "bad" }), /校验失败/);
  await assert.rejects(verify({ ...report, sealedAt: "" }), /未封存/);
  await assert.rejects(cachedReport("never-saved"), /未保存/);
});
test("sealed reports must contain the current native provenance contract", async () => {
  const current = await sealed("current-provenance");
  const body = JSON.parse(Buffer.from(current.sealedPayloadBase64, "base64").toString());
  for (const field of ["nativeScope", "nativeInputs", "nativeInputOrigins", "retryLinks"]) {
    const missing = { ...body };
    delete missing[field];
    const raw = Buffer.from(JSON.stringify(missing));
    await assert.rejects(verify({ ...current, manifestHash: await digest(raw), sealedPayloadBase64: raw.toString("base64") }), /当前协议/);
  }
  const wrongScope = { ...body, nativeScope: { ...body.nativeScope, runId: "another-run" } };
  const raw = Buffer.from(JSON.stringify(wrongScope));
  await assert.rejects(verify({ ...current, manifestHash: await digest(raw), sealedPayloadBase64: raw.toString("base64") }), /当前协议/);
});
test("raw/unreliable/corrupted evidence never enters offline storage", async () => {
  const raw = new TextEncoder().encode("masked tree");
  const item = {
    evidenceId: "ev_masked",
    sensitive: false,
    encrypted: false,
    mask: "masked",
    availability: "available",
    hash: await digest(raw),
  };
  const value = { item, base64: Buffer.from(raw).toString("base64") };
  await cacheEvidence(value);
  assert.equal((await cachedEvidence("ev_masked")).base64, value.base64);
  await assert.rejects(
    cacheEvidence({ item: { ...item, sensitive: true }, base64: value.base64 }),
    /仅保存已脱敏/,
  );
  await assert.rejects(
    cacheEvidence({
      item: { ...item, mask: "mask_unreliable" },
      base64: value.base64,
    }),
    /仅保存已脱敏/,
  );
  await assert.rejects(
    cacheEvidence({ item: { ...item, hash: "wrong" }, base64: value.base64 }),
    /校验失败/,
  );
  await assert.rejects(cachedEvidence("ev_missing"), /未保存/);
});
test("offline read rechecks mask and encryption metadata", async () => {
  const data = Buffer.from("not-for-offline");
  const database = await new Promise((resolve, reject) => {
    const request = indexedDB.open("dev.vilox.studio.sealed-reports", 1);
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error);
  });
  for (const change of [
    { mask: "unmasked" },
    { encrypted: true },
    { availability: "expired" },
  ]) {
    const item = {
      evidenceId: "ev_tampered",
      sensitive: false,
      encrypted: false,
      mask: "masked",
      availability: "available",
      hash: await digest(data),
      ...change,
    };
    await new Promise((resolve, reject) => {
      const tx = database.transaction("evidence", "readwrite");
      tx.objectStore("evidence").put({
        id: item.evidenceId,
        item,
        base64: data.toString("base64"),
      });
      tx.oncomplete = resolve;
      tx.onerror = () => reject(tx.error);
    });
    await assert.rejects(cachedEvidence(item.evidenceId), /校验失败/);
  }
  database.close();
});
