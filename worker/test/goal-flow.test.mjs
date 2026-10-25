import test from "node:test";
import assert from "node:assert/strict";
import { parseFlow, executeFlow } from "../dist/index.js";

const flow = patch => parseFlow(JSON.stringify({ case: "goal trace", requires: {}, setup: ["launch"], steps: [], cleanup: ["terminate"], ...patch }));
function context(events, type = async text => { events.push(["type", text]); }) {
  return { signal: new AbortController().signal,
    app: { launch: async () => events.push("launch"), terminate: async () => events.push("terminate") },
    ui: { locator: selector => ({ type: (text, options) => type(text, options, selector) }) },
    agent: { act: async (goal, options) => events.push([goal, options]) },
  };
}

test("Flow setup and cleanup use the same execution path and edited data remains exact", async () => {
  const events = [], value = '9007199254740993\nquoted "名字"';
  await executeFlow(flow({ inputs: { account: "string" }, steps: [{ type: { selector: { id: "name" }, valueFrom: "account", replace: true } }] }), context(events), { account: value });
  assert.deepEqual(events, ["launch", ["type", value], "terminate"]);
});
test("body failure still runs cleanup and retains the original error", async () => {
  const events = [], failure = new Error("body failed");
  await assert.rejects(executeFlow(flow({ steps: [{ type: { selector: { id: "name" }, value: "x" } }] }), context(events, async () => { events.push("body"); throw failure; }), {}), error => error === failure);
  assert.deepEqual(events, ["launch", "body", "terminate"]);
});
test("cleanup does not swallow an undefined rejection or replace a body failure", async () => {
  const events = [], c = context(events, async () => { throw undefined; });
  c.app.terminate = async () => { events.push("terminate"); throw new Error("cleanup failed"); };
  await assert.rejects(executeFlow(flow({ steps: [{ type: { selector: { id: "name" }, value: "x" } }] }), c, {}), error =>
    error instanceof AggregateError && error.errors.length === 2 && error.errors[0] === undefined && error.errors[1].message === "cleanup failed");
  assert.deepEqual(events, ["launch", "terminate"]);
});
test("model-dependent Flow goals bind edited inputs before submitting the goal", async () => {
  const events = [];
  await executeFlow(flow({ inputs: { account: "string" }, steps: [{ act: { goal: "Fill account", inputs: { account: { valueFrom: "account", replace: true } }, until: [{ selector: { id: "name" }, condition: "text", expected: "" }] } }] }), context(events), { account: "" });
  assert.deepEqual(events[1], ["Fill account", { inputs: { account: { text: "", replace: true } }, until: [{ selector: { id: "name" }, condition: "text", expected: "" }] }]);
  assert.throws(() => flow({ steps: [{ act: { goal: "bad", inputs: { account: { text: "a", valueFrom: "b", replace: true } } } }] }), /Invalid Flow goal input/);
});

test("portable DOM Flow keeps frame ownership, edited input and the explicit check without any model", async () => {
  const events = [], c = context(events);
  const scope = { url: "https://fixture.invalid/", debugPort: 9222, rootPath: [{ kind: "shadow", selector: "#shadow" }, { kind: "frame", selector: "#frame", expectedUrl: "about:srcdoc" }] };
  const selector = { steps: [{ kind: "css", value: '[id="username"]' }] };
  const page = { shadow: async selector => { events.push(["shadow", selector]); return page; },
    frame: async (selector, url) => { events.push(["frame", selector, url]); return page; },
    mutate: async (...args) => events.push(args), assertion: async (...args) => events.push(args) };
  c.web = { page: async options => { events.push(["page", options]); return page; } };
  c.agent.act = async () => { throw new Error("model must not be called"); };
  const doc = flow({ inputs: { account: "string" }, requires: { exact: "ui" }, steps: [
    { web: { scope, selector, action: "fill", valueFrom: "account" } },
    { check: { id: "exact", web: { scope, selector, matcher: "value", expected: "9007199254740993" } } },
  ] });
  await executeFlow(doc, c, { account: "9007199254740993" });
  assert.deepEqual(events, ["launch", ["page", { url: scope.url, debugPort: 9222 }], ["shadow", "#shadow"], ["frame", "#frame", "about:srcdoc"],
    ["web.fill", selector, "9007199254740993"], [selector, "exact", "value", "9007199254740993", false], "terminate"]);
  assert.throws(() => flow({ steps: [{ web: { scope, selector, action: "evaluate" } }] }), /Invalid Flow DOM action/);
  assert.throws(() => flow({ steps: [{ web: { scope: { ...scope, rootPath: [{ kind: "frame", selector: "#frame" }] }, selector, action: "click" } }] }), /Invalid Flow DOM scope/);
});
