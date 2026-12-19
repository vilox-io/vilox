import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { registerHooks } from "node:module";
import ts from "typescript";

registerHooks({
  resolve(specifier, context, nextResolve) {
    try {
      return nextResolve(specifier, context);
    } catch (error) {
      if ((specifier.startsWith("./") || specifier.startsWith("../")) && !/\.[a-z]+$/i.test(specifier)) {
        return nextResolve(specifier + ".ts", context);
      }
      throw error;
    }
  },
  load(url, context, nextLoad) {
    if (url.endsWith("/src/bridge.ts")) {
      const source = readFileSync(fileURLToPath(url), "utf8");
      const { outputText } = ts.transpileModule(source, {
        compilerOptions: {
          module: ts.ModuleKind.ESNext,
          target: ts.ScriptTarget.ES2022,
        },
      });
      return { format: "module", source: outputText, shortCircuit: true };
    }
    return nextLoad(url, context);
  },
});

const {
  buildTaskConfirmations,
  taskPointChecks,
  taskCheckEffectiveDecision,
  taskPointNeedsConfirmation,
} = await import("../src/features/cases/api.ts");

function point(overrides = {}) {
  return {
    id: "p1",
    text: "登录后展示首页",
    cases: ["cases/login.vilox.ts"],
    new: true,
    mocks: [],
    ...overrides,
  };
}

function check(overrides = {}) {
  return {
    checkId: "p1.c1",
    observationId: "obs-1",
    nodeRef: 3,
    condition: "text",
    expected: "首页",
    status: "suggested",
    ...overrides,
  };
}

test("points needing expectation confirmation are new points without a valid basis", () => {
  assert.equal(taskPointNeedsConfirmation(point({ basis: null })), true);
  assert.equal(taskPointNeedsConfirmation(point({ basis: { type: "user", ref: "应提示密码错误" } })), true);
  assert.equal(taskPointNeedsConfirmation(point({ new: false, basis: null })), false);
  assert.equal(taskPointNeedsConfirmation(point({ basis: { type: "requirement", ref: "req-1" } })), false);
  assert.equal(taskPointNeedsConfirmation(point({ basis: { type: "author", ref: "task.start" } })), false);
});

test("taskPointChecks keeps only checks with a checkId", () => {
  const checks = taskPointChecks(point({
    checks: [check(), check({ checkId: "  " }), null],
  }));
  assert.equal(checks.length, 1);
});

test("confirmed expectation produces a confirmation entry without check lists", () => {
  const built = buildTaskConfirmations(
    [point({ basis: null })],
    { p1: { value: "应进入首页", confirmed: true } },
    {},
  );
  assert.deepEqual(built.confirmations, [{ pointId: "p1", expected: "应进入首页" }]);
  assert.equal(built.missingExpectations, 0);
  assert.equal(built.undecidedChecks, 0);
});

test("unconfirmed expectations are reported as missing and produce no entry", () => {
  const built = buildTaskConfirmations(
    [point({ basis: null })],
    { p1: { value: "应进入首页", confirmed: false } },
    {},
  );
  assert.deepEqual(built.confirmations, []);
  assert.equal(built.missingExpectations, 1);
});

test("every suggested check must be explicitly accepted or rejected", () => {
  const checks = [check(), check({ checkId: "p1.c2", condition: "checked", expected: true })];
  const points = [point({ new: false, basis: { type: "requirement", ref: "req-1" }, checks })];
  const undecided = buildTaskConfirmations(points, {}, { "p1.c1": { accepted: true } });
  assert.deepEqual(undecided.confirmations, []);
  assert.equal(undecided.undecidedChecks, 1);
  const decided = buildTaskConfirmations(points, {}, {
    "p1.c1": { accepted: true },
    "p1.c2": { accepted: false },
  });
  assert.equal(decided.confirmations.length, 1);
  assert.deepEqual(decided.confirmations[0].acceptedChecks, ["p1.c1"]);
  assert.deepEqual(decided.confirmations[0].rejectedChecks, ["p1.c2"]);
  assert.equal(decided.undecidedChecks, 0);
});

test("inputValue and visual checks need explicit decisions and expectations", () => {
  const points = [point({
    new: false,
    basis: { type: "requirement", ref: "req-1" },
    checks: [
      check({ condition: "visual", nodeRef: undefined, expected: "播放中" }),
      check({ checkId: "p1.c2", condition: "inputValue", expected: undefined }),
    ],
  })];
  const undecided = buildTaskConfirmations(points, {}, {});
  assert.equal(undecided.undecidedChecks, 2);
  assert.deepEqual(undecided.confirmations, []);
  const unfilled = buildTaskConfirmations(points, {}, {
    "p1.c1": { accepted: true },
    "p1.c2": { accepted: true },
  });
  assert.equal(unfilled.unfilledChecks, 1);
  assert.deepEqual(unfilled.confirmations, []);
  const blankVisual = buildTaskConfirmations(points, {}, {
    "p1.c1": { accepted: true, expected: "  " },
    "p1.c2": { accepted: false },
  });
  assert.equal(blankVisual.unfilledChecks, 1);
  assert.deepEqual(blankVisual.confirmations, []);
  const decided = buildTaskConfirmations(points, {}, {
    "p1.c1": { accepted: false },
    "p1.c2": { accepted: true, expected: "" },
  });
  assert.equal(decided.undecidedChecks, 0);
  assert.equal(decided.unfilledChecks, 0);
  assert.equal(decided.confirmations.length, 1);
  assert.deepEqual(decided.confirmations[0].acceptedChecks, ["p1.c2"]);
  assert.deepEqual(decided.confirmations[0].rejectedChecks, ["p1.c1"]);
  assert.deepEqual(decided.confirmations[0].checkReviews, [
    { checkId: "p1.c2", expected: "" },
  ]);
});

test("inputValue checks stay in confirmation lists alongside other conditions", () => {
  const points = [point({
    new: false,
    basis: { type: "requirement", ref: "req-1" },
    checks: [
      check({ condition: "inputValue", expected: undefined }),
      check({ checkId: "p1.c2", condition: "text", expected: "首页" }),
    ],
  })];
  const built = buildTaskConfirmations(points, {}, {
    "p1.c1": { accepted: true, expected: "13800000000" },
    "p1.c2": { accepted: true },
  });
  assert.equal(built.confirmations.length, 1);
  assert.deepEqual(built.confirmations[0].acceptedChecks, ["p1.c1", "p1.c2"]);
  assert.equal(built.confirmations[0].rejectedChecks, undefined);
  assert.deepEqual(built.confirmations[0].checkReviews, [
    { checkId: "p1.c1", expected: "13800000000" },
  ]);
});

test("rejecting all suggested checks still emits the entry with only rejectedChecks", () => {
  const points = [point({
    new: false,
    basis: { type: "knowledge", ref: "kb-9" },
    expected: "草稿预期",
    checks: [check({ condition: "checked", expected: true })],
  })];
  const built = buildTaskConfirmations(points, {}, { "p1.c1": { accepted: false } });
  assert.equal(built.confirmations.length, 1);
  assert.equal(built.confirmations[0].expected, "草稿预期");
  assert.equal(built.confirmations[0].acceptedChecks, undefined);
  assert.deepEqual(built.confirmations[0].rejectedChecks, ["p1.c1"]);
});

test("checks-only confirmation falls back to the point text when the draft expectation is empty", () => {
  const points = [point({
    new: false,
    basis: { type: "user", ref: "登录后应看到首页" },
    expected: "",
    checks: [check()],
  })];
  const built = buildTaskConfirmations(points, {}, { "p1.c1": { accepted: true } });
  assert.equal(built.confirmations.length, 1);
  assert.equal(built.confirmations[0].expected, "登录后展示首页");
});

test("a new user-basis point merges the confirmed expectation and check decisions into one entry", () => {
  const points = [point({
    basis: { type: "user", ref: "应提示密码错误" },
    checks: [
      check({ condition: "text", expected: "密码错误" }),
      check({ checkId: "p1.c2", condition: "checked", expected: false }),
    ],
  })];
  const built = buildTaskConfirmations(
    points,
    { p1: { value: "应提示密码错误且不进入首页", confirmed: true } },
    { "p1.c1": { accepted: true }, "p1.c2": { accepted: false } },
  );
  assert.deepEqual(built.confirmations, [{
    pointId: "p1",
    expected: "应提示密码错误且不进入首页",
    acceptedChecks: ["p1.c1"],
    rejectedChecks: ["p1.c2"],
  }]);
});

test("points without checks or expectation needs never produce a leftover entry", () => {
  const built = buildTaskConfirmations(
    [point({ new: false, basis: { type: "requirement", ref: "req-1" }, expected: "有依据的预期" })],
    {},
    {},
  );
  assert.deepEqual(built.confirmations, []);
  assert.equal(built.missingExpectations, 0);
});

test("effective decision defaults from adjudicated status and only suggested stays undecided", () => {
  assert.equal(taskCheckEffectiveDecision(check({ status: "accepted" })), true);
  assert.equal(taskCheckEffectiveDecision(check({ status: "rejected" })), false);
  assert.equal(taskCheckEffectiveDecision(check({ status: "suggested" })), undefined);
  assert.equal(taskCheckEffectiveDecision(check({ status: "rejected" }), { accepted: true }), true);
});

test("accepted and rejected statuses count as decided without an explicit choice", () => {
  const points = [point({
    new: false,
    basis: { type: "requirement", ref: "req-1" },
    checks: [
      check({ status: "accepted" }),
      check({ checkId: "p1.c2", status: "rejected" }),
    ],
  })];
  const built = buildTaskConfirmations(points, {}, {});
  assert.equal(built.undecidedChecks, 0);
  assert.equal(built.confirmations.length, 1);
  assert.deepEqual(built.confirmations[0].acceptedChecks, ["p1.c1"]);
  assert.deepEqual(built.confirmations[0].rejectedChecks, ["p1.c2"]);
});

test("edited expectations of accepted checks are submitted as checkReviews", () => {
  const points = [point({
    new: false,
    basis: { type: "knowledge", ref: "kb-9" },
    expected: "草稿预期",
    checks: [check()],
  })];
  const built = buildTaskConfirmations(points, {}, {
    "p1.c1": { accepted: true, expected: "作者改过的预期" },
  });
  assert.deepEqual(built.confirmations[0].checkReviews, [
    { checkId: "p1.c1", expected: "作者改过的预期" },
  ]);
});

test("checked edits keep boolean type and rejected edits are dropped", () => {
  const points = [point({
    new: false,
    basis: { type: "knowledge", ref: "kb-9" },
    checks: [
      check({ condition: "checked", expected: true }),
      check({ checkId: "p1.c2" }),
    ],
  })];
  const built = buildTaskConfirmations(points, {}, {
    "p1.c1": { accepted: true, expected: false },
    "p1.c2": { accepted: false, expected: "拒绝时不应提交" },
  });
  assert.deepEqual(built.confirmations[0].checkReviews, [
    { checkId: "p1.c1", expected: false },
  ]);
  assert.equal(built.undecidedChecks, 0);
});

test("server-adjudicated accepted checks without edits produce no review entries", () => {
  const points = [point({
    new: false,
    basis: { type: "requirement", ref: "req-1" },
    checks: [check({ status: "accepted" })],
  })];
  const built = buildTaskConfirmations(points, {}, {});
  assert.equal(built.confirmations[0].checkReviews, undefined);
  assert.deepEqual(built.confirmations[0].acceptedChecks, ["p1.c1"]);
});
