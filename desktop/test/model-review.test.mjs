import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { createRequire } from "node:module";
import { build } from "esbuild";

const require = createRequire(import.meta.url);
let temporary, reviewRecordedCheck;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-model-review-"));
  const output = join(temporary, "review.mjs");
  await build({ entryPoints: [resolve("src/features/Runs.tsx")], outfile: output, bundle: true, format: "esm", platform: "node",
    define: { "import.meta.env.DEV": "false" },
    plugins: [{ name: "shared-react", setup(builder) {
      builder.onResolve({ filter: /^react(?:\/.*)?$/ }, (args) => ({ path: require.resolve(args.path), external: true }));
    } }],
  });
  ({ reviewRecordedCheck } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });
const check = () => ({ obligationId: "exact-obligation", status: "pass", source: "backend", evidenceRefs: ["raw-secret-root", "safe-root"],
  assertion: { state: "available", privacyFingerprint: "a".repeat(64), backend: { path: "/account", expected: { private: "must-stay-local" } } } });
test("read-only review sends only attempt and obligation identities", async () => {
  const requests = [];
  const result = await reviewRecordedCheck("workspace", "attempt", check(), async (...args) => {
    requests.push(args); return { status: "unverified", publicExplanation: "evidence insufficient", evidenceRefs: ["safe-root"] };
  });
  assert.deepEqual(requests, [["model.review", "workspace", { attemptId: "attempt", obligationId: "exact-obligation" }]]);
  assert.equal(result, "unverified · evidence insufficient");
  assert.doesNotMatch(JSON.stringify(requests), /raw-secret-root|safe-root|must-stay-local|expected/);
});
test("legacy, not-run, privacy-unavailable and unsupported oracles never invoke review", async () => {
  const base = check();
  const rows = [{ ...base, assertion: undefined }, { ...base, status: "not_run" }, { ...base, status: "skip" },
    { ...base, assertion: { state: "unavailable", reason: "privacy_redacted" } },
    { ...base, assertion: { state: "available", value: { expected: null } } },
    { ...base, assertion: { state: "available", web: { expected: null, negated: true } } }];
  let calls = 0;
  for (const row of rows) await assert.rejects(reviewRecordedCheck("w", "a", row, async () => { calls++; }));
  assert.equal(calls, 0);
});
test("Engine policy errors and malformed provider results remain explicit", async () => {
  await assert.rejects(reviewRecordedCheck("w", "a", check(), async () => { throw new Error("REVIEW_ASSERTION_PRIVACY_CHANGED"); }), /REVIEW_ASSERTION_PRIVACY_CHANGED/);
  for (const result of [{ status: "passed", publicExplanation: "bad" }, { status: "pass" }, { status: "unverified", publicExplanation: null }]) {
    await assert.rejects(reviewRecordedCheck("w", "a", check(), async () => result), /无效结果/);
  }
});
