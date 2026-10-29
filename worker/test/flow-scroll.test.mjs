import test from "node:test";
import assert from "node:assert/strict";
import { parseFlow, executeFlow, flowToTS } from "../dist/index.js";

const source = steps => JSON.stringify({ case: "Target scroll", requires: {}, steps });

test("Flow target scrolling uses the existing Locator operation with the declared direction", async () => {
  const steps = [{ scrollIntoView: { selector: { id: "login" } } },
    { scrollIntoView: { selector: { id: "account" }, direction: "down" } }];
  const calls = [];
  const context = { signal: new AbortController().signal, ui: { locator: selector => ({
    scrollIntoViewIfNeeded: async options => { calls.push({ selector, options }); },
  }) } };
  await executeFlow(parseFlow(source(steps)), context, {});
  assert.deepEqual(calls, [{ selector: { id: "login" }, options: {} },
    { selector: { id: "account" }, options: { direction: "down" } }]);
  assert.ok(flowToTS(source(steps)).includes("scrollIntoView"));
});

test("Flow refuses invalid target scrolling before device dispatch", () => {
  for (const value of [{}, { selector: {} }, { selector: { id: "login" }, direction: "sideways" },
    { selector: { id: "login" }, retries: 5 }]) {
    assert.throws(() => parseFlow(source([{ scrollIntoView: value }])));
  }
});

test("failed target scrolling never proceeds to its click", async () => {
  const failure = new Error("NATIVE_EXECUTION_INTERRUPTED");
  let clicked = false;
  const context = { signal: new AbortController().signal, ui: { locator: () => ({
    scrollIntoViewIfNeeded: async () => { throw failure; },
    click: async () => { clicked = true; },
  }) } };
  await assert.rejects(executeFlow(parseFlow(source([
    { scrollIntoView: { selector: { id: "login" } } }, { tap: { id: "login" } },
  ])), context, {}), error => error === failure);
  assert.equal(clicked, false);
});
