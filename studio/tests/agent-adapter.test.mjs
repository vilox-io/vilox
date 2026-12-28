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

const { homeSessionAdapter } = await import("../src/features/home/agentAdapter.ts");

async function captureCreate(context) {
  const requests = [];
  const previousFetch = globalThis.fetch;
  globalThis.fetch = async (url, init = {}) => {
    const body = JSON.parse(String(init.body));
    requests.push({ url: String(url), method: init.method, headers: init.headers, body });
    return {
      json: async () => ({
        result: { id: "session_test", workspaceId: body.workspaceId },
      }),
    };
  };
  const adapter = homeSessionAdapter();
  try {
    const created = await adapter.create(context);
    assert.deepEqual(created, { sessionId: "session_test" });
    assert.equal(requests.length, 1);
    assert.equal(requests[0].url, "/__vilox/rpc");
    assert.equal(requests[0].method, "POST");
    assert.equal(requests[0].body.method, "agent.create");
    assert.equal(requests[0].body.workspaceId, context.workspaceId);
    return requests[0].body.params;
  } finally {
    globalThis.fetch = previousFetch;
    adapter.disconnect();
  }
}

test("create sends liveOnly only for exploration with a device and app package", async () => {
  const base = {
    workspaceId: "ws-home",
    mainConnectionId: "conn_main",
    text: "open the app",
    intent: "explore",
  };
  const cases = [
    {
      name: "device and app package",
      context: { ...base, deviceId: "dev-1", app: "dev.vilox.mobile", appId: "mobile-lab" },
      check(params) {
        assert.equal(params.liveOnly, true);
        assert.deepEqual(params.target, { deviceId: "dev-1", app: "dev.vilox.mobile" });
        assert.equal(params.appId, "mobile-lab");
      },
    },
    {
      name: "trimmed device and app package",
      context: { ...base, deviceId: " dev-1 ", app: " dev.vilox.mobile ", appId: " mobile-lab " },
      check(params) {
        assert.equal(params.liveOnly, true);
        assert.deepEqual(params.target, { deviceId: "dev-1", app: "dev.vilox.mobile" });
        assert.equal(params.appId, "mobile-lab");
      },
    },
    {
      name: "library stays read-only",
      context: { ...base, intent: "library" },
      check(params) {
        assert.equal(params.library, true);
        assert.equal("liveOnly" in params, false);
        assert.equal("target" in params, false);
        assert.equal("appId" in params, false);
      },
    },
    {
      name: "library ignores device and app fields",
      context: { ...base, intent: "library", deviceId: "dev-1", app: "dev.vilox.mobile", appId: "mobile-lab" },
      check(params) {
        assert.equal(params.library, true);
        assert.equal("liveOnly" in params, false);
        assert.equal("target" in params, false);
        assert.equal("appId" in params, false);
      },
    },
    {
      name: "app package without device remains planning",
      context: { ...base, app: "dev.vilox.mobile", appId: "mobile-lab" },
      check(params) {
        assert.equal("liveOnly" in params, false);
        assert.deepEqual(params.target, { app: "dev.vilox.mobile" });
        assert.equal(params.appId, "mobile-lab");
      },
    },
    {
      name: "device without app package remains planning",
      context: { ...base, deviceId: "dev-1" },
      check(params) {
        assert.equal("liveOnly" in params, false);
        assert.deepEqual(params.target, { deviceId: "dev-1" });
        assert.equal("appId" in params, false);
      },
    },
    {
      name: "empty planning context remains unchanged",
      context: base,
      check(params) {
        assert.equal("liveOnly" in params, false);
        assert.equal("target" in params, false);
        assert.equal("appId" in params, false);
      },
    },
    {
      name: "blank device with app remains planning",
      context: { ...base, deviceId: "   ", app: "dev.vilox.mobile" },
      check(params) {
        assert.equal("liveOnly" in params, false);
        assert.deepEqual(params.target, { app: "dev.vilox.mobile" });
      },
    },
  ];

  for (const tc of cases) {
    await test(tc.name, async () => {
      const params = await captureCreate(tc.context);
      assert.equal(params.text, base.text);
      assert.equal(params.mainConnectionId, base.mainConnectionId);
      assert.equal(params.background, true);
      tc.check(params);
    });
  }
});
