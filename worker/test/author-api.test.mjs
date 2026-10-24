import test from "node:test";
import assert from "node:assert/strict";
import {
  Agent,
  defineConfig,
  explore,
  plan,
  replay,
  report,
} from "../dist/index.js";

test("The built-in API exposes the authoring and Engine-facing facade", () => {
  assert.deepEqual(defineConfig({ testDir: "tests" }), { testDir: "tests" });
  for (const api of [Agent, explore, plan, replay, report]) assert.ok(api);
});

test("planning and replay reject incomplete identity before an Engine call", async () => {
  await assert.rejects(() => plan({ goal: "" }, { submitVerification() { throw new Error("called"); } }), /PLAN_GOAL_REQUIRED/);
  await assert.rejects(() => replay({ definitionHash: "", deviceIds: [] }, { call() { throw new Error("called"); } }), /REPLAY_IDENTITY_REQUIRED/);
});
