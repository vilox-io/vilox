import test from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { pathToFileURL } from "node:url";
import { build } from "esbuild";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
const require = createRequire(import.meta.url);
const output = await build({ stdin: { contents: 'export { GoalTrace } from "./src/features/GoalTrace.tsx"; export { goalExecutionParams } from "./src/features/GoalExecution.tsx";', resolveDir: process.cwd() },
  bundle: true, write: false, platform: "node", format: "esm", plugins: [{ name: "shared-react", setup(builder) {
    builder.onResolve({ filter: /^react(?:\/.*)?$/ }, args => ({ path: pathToFileURL(require.resolve(args.path)).href, external: true }));
  } }] });
const { GoalTrace, goalExecutionParams } = await import(`data:text/javascript;base64,${Buffer.from(output.outputFiles[0].text).toString("base64")}`);
const goal = { operationId: "goal", attemptId: "attempt", deviceId: "test-device", goal: "填入账户", state: "finished", result: { status: "completed", stage: "finished", code: "" },
  steps: [{ operationId: "step", operation: "type", params: { text: "9007199254740993", replace: true }, inputRefs: ["actual-input"], observationId: "actual-capture", modelRequired: false }] };
test("goal completion is not displayed as test or regression qualification", () => {
  const html = renderToStaticMarkup(createElement(GoalTrace, { goals: [goal], devices: [{ deviceId: goal.deviceId, model: "iPhone 18 Pro" }] }));
  assert.match(html, /目标条件已满足/); assert.match(html, /不代表测试通过/);
  assert.match(html, /9007199254740993/); assert.match(html, /actual-capture/); assert.match(html, /iPhone 18 Pro/);
  assert.doesNotMatch(html, /复跑验证：已验证|测试通过<|>通过</);
});
test("direct goals preserve exact named input and five-device selection without budget options", () => {
  const form = new FormData(); form.set("goal", "填写账户");
  for (const id of ["android-real", "android-sim", "harmony-real", "harmony-sim", "ios-sim"]) form.append("devices", id);
  form.set("vision", "on"); form.set("options", JSON.stringify({ inputs: { account: { text: "9007199254740993", replace: true } } }));
  const params = goalExecutionParams(form);
  assert.equal(params.deviceIds.length, 5); assert.equal(params.inputs.account.text, "9007199254740993"); assert.equal(params.allowVision, true);
  form.set("options", '{"tokenBudget":1}'); assert.throws(() => goalExecutionParams(form), /目标选项/);
  form.set("options", '{}'); form.append("devices", "ios-sim"); assert.throws(() => goalExecutionParams(form), /选择设备/);
});
test("attempt selection and model-dependent trace remain explicit", () => {
  const html = renderToStaticMarkup(createElement(GoalTrace, { goals: [goal, { ...goal, operationId: "other", attemptId: "other", goal: "不属于当前设备的目标" }], attemptId: "attempt" }));
  assert.doesNotMatch(html, /不属于当前设备的目标/);
  const vision = renderToStaticMarkup(createElement(GoalTrace, { goals: [{ ...goal, steps: [{ ...goal.steps[0], operation: "vision", modelRequired: true }] }] }));
  assert.match(vision, /复跑需要模型/); assert.match(vision, /视觉定位与点击/);
});
