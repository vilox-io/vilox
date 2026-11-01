import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { createRequire } from "node:module";
import { build } from "esbuild";
const require = createRequire(import.meta.url);
let directory, AppSDKTools;
before(async () => {
  directory = await mkdtemp(join(tmpdir(), "vilox-sdk-ui-"));
  const outfile = join(directory, "sdk.mjs");
  await build({
    entryPoints: [resolve("src/features/AppSDKTools.tsx")],
    outfile,
    bundle: true,
    platform: "node",
    format: "esm",
    plugins: [
      {
        name: "sdk-harness",
        setup(builder) {
          builder.onResolve({ filter: /^react$/ }, () => ({
            path: "hooks",
            namespace: "sdk-harness",
          }));
          builder.onResolve({ filter: /^react\// }, (args) => ({
            path: require.resolve(args.path),
            external: true,
          }));
          builder.onResolve(
            { filter: /^\//, namespace: "sdk-harness" },
            (args) => ({ path: args.path, external: true }),
          );
          builder.onResolve({ filter: /(?:^|\/)bridge$/ }, () => ({
            path: "bridge",
            namespace: "sdk-harness",
          }));
          builder.onLoad(
            { filter: /.*/, namespace: "sdk-harness" },
            ({ path }) => ({
              contents:
                path === "bridge"
                  ? "export const call=(...args)=>globalThis.__sdkDispatch(...args);export const requestReference=(method,workspaceId)=>({method,workspaceId,requestId:crypto.randomUUID()});"
                  : `export * from ${JSON.stringify(require.resolve("react"))}; export const useState=v=>globalThis.__sdkHooks.state(v);export const useRef=v=>globalThis.__sdkHooks.ref(v);export const useEffect=(f,d)=>globalThis.__sdkHooks.effect(f,d);`,
            }),
          );
        },
      },
    ],
  });
  ({ AppSDKTools } = await import(pathToFileURL(outfile).href));
});
after(async () => {
  if (directory) await rm(directory, { recursive: true });
});
const bridge = {
  pluginId: "fixture.sdk",
  pluginVersion: "2.0.1",
  bridgeId: "app",
  title: "Fixture SDK",
  devicePort: 9876,
  enabled: true,
};
const session = {
  sdkSessionId: "actual-sdk",
  streamId: "stream",
  pluginId: bridge.pluginId,
  pluginVersion: bridge.pluginVersion,
  bridgeId: bridge.bridgeId,
  manifestHash: "manifest",
  app: "lab.app",
  deviceId: "phone",
  holdId: "hold",
  nativeSessionId: "native",
  epoch: "2",
  state: "ready",
  identity: { deviceId: "opaque-sdk-id" },
  tools: [
    {
      id: "set",
      title: "Set value",
      description: "Actual tool",
      effect: "write",
      parameters: { type: "object", required: ["value"] },
    },
  ],
};
const originalProps = {
  workspace: "w",
  device: { deviceId: "phone", epoch: "2", control: { sessionId: "native" } },
  hold: { holdId: "hold", epoch: "2" },
  online: true,
  ready: true,
  observedApp: "lab.app",
  perform: async (fn) => {
    try {
      return await fn();
    } catch {}
  },
};
function elements(value, type) {
  if (!value || typeof value !== "object") return [];
  return [
    ...(value.type === type ? [value] : []),
    ...[value.props?.children]
      .flat(Infinity)
      .flatMap((child) => elements(child, type)),
  ];
}
const text = (value) =>
  typeof value === "string"
    ? value
    : [value?.props?.children]
        .flat(Infinity)
        .map((value) => (value == null ? "" : text(value)))
        .join("");
function harness(dispatch, props = {}, storage = new Map()) {
  const slots = [],
    effects = [],
    calls = [];
  let index = 0,
    dirty = false,
    tree;
  globalThis.window = {
    localStorage: {
      getItem: (key) => storage.get(key) ?? null,
      setItem: (key, value) => storage.set(key, value),
      removeItem: (key) => storage.delete(key),
    },
  };
  globalThis.__sdkDispatch = async (...args) => {
    calls.push(args);
    return args[0] === "plugin.deviceBridges" ? [bridge] : dispatch(...args);
  };
  const hooks = {
    state(initial) {
      const at = index++;
      slots[at] ??= { value: initial };
      return [
        slots[at].value,
        (value) => {
          slots[at].value =
            typeof value === "function" ? value(slots[at].value) : value;
          dirty = true;
        },
      ];
    },
    ref(initial) {
      const at = index++;
      slots[at] ??= { value: { current: initial } };
      return slots[at].value;
    },
    effect(fn, deps) {
      const at = index++,
        prior = slots[at];
      if (!prior || deps.some((value, i) => !Object.is(value, prior.deps[i])))
        effects.push(() => {
          prior?.cleanup?.();
          slots[at] = { deps, cleanup: fn() };
        });
    },
  };
  const values = { ...originalProps, ...props };
  function render() {
    index = 0;
    dirty = false;
    globalThis.__sdkHooks = hooks;
    tree = AppSDKTools(values);
    for (const effect of effects.splice(0)) effect();
  }
  async function settle() {
    for (let i = 0; i < 30; i++) {
      if (dirty) render();
      await new Promise((done) => setImmediate(done));
      if (!dirty) return;
    }
    assert.fail("UI did not settle");
  }
  render();
  return {
    calls,
    storage,
    props: values,
    render,
    settle,
    elements: (type) => elements(tree, type),
    button: (label) =>
      elements(tree, "button").find((item) => text(item).includes(label)),
    close() {
      for (const slot of slots) slot?.cleanup?.();
      delete globalThis.window;
      delete globalThis.__sdkDispatch;
      delete globalThis.__sdkHooks;
    },
  };
}
async function connect(ui) {
  await ui.settle();
  ui.elements("select")[0].props.onChange({
    target: {
      value: JSON.stringify([
        bridge.pluginId,
        bridge.pluginVersion,
        bridge.bridgeId,
      ]),
    },
  });
  await ui.settle();
  await ui.button("连接并发现").props.onClick();
  await ui.settle();
}
test("SDK panel requires owned ready scope and explicit bridge, then calls only actual tools with pinned identity", async () => {
  const ui = harness(async (method, workspace, params) =>
    method === "device.app.sdk.connect"
      ? session
      : {
          sdkSessionId: session.sdkSessionId,
          effect: "write",
          dispatched: true,
          settlement: "completed",
          input: {
            inputId: params.request.inputId,
            settlement: "settled_ok",
            certaintyMode: "app_sdk",
          },
          result: { value: "exact" },
        },
  );
  try {
    await ui.settle();
    assert.equal(ui.elements("select")[0].props.value, "");
    assert.equal(ui.button("连接并发现").props.disabled, true);
    await connect(ui);
    const request = ui.calls.find(
      (item) => item[0] === "device.app.sdk.connect",
    );
    assert.deepEqual(request[2], {
      holdId: "hold",
      app: "lab.app",
      request: {
        pluginId: bridge.pluginId,
        pluginVersion: bridge.pluginVersion,
        bridgeId: bridge.bridgeId,
      },
    });
    assert.equal(ui.elements("select")[1].props.value, "");
    assert.deepEqual(
      elements(ui.elements("select")[1], "option").map(
        (item) => item.props.value,
      ),
      ["", "set"],
    );
    ui.elements("select")[1].props.onChange({ target: { value: "set" } });
    await ui.settle();
    ui.elements("textarea")[0].props.onChange({
      target: { value: '{"value":"exact"}' },
    });
    await ui.settle();
    await ui.button("调用选定").props.onClick();
    await ui.settle();
    const call = ui.calls.find((item) => item[0] === "device.app.sdk.call");
    assert.deepEqual(
      { ...call[2].request, inputId: "stable-id" },
      {
        pluginId: bridge.pluginId,
        pluginVersion: bridge.pluginVersion,
        bridgeId: bridge.bridgeId,
        inputId: "stable-id",
        tool: "set",
        params: { value: "exact" },
      },
    );
    assert.match(
      ui.elements("details").map(text).join(""),
      /settled_ok.*app_sdk/,
    );
    assert.equal(ui.storage.size, 0);
  } finally {
    ui.close();
  }
  const blocked = harness(async () => session, { ready: false });
  try {
    await blocked.settle();
    assert.equal(blocked.button("连接并发现").props.disabled, true);
    await blocked.button("连接并发现").props.onClick();
    assert.equal(blocked.calls.length, 1);
  } finally {
    blocked.close();
  }
});
test("SDK lost write response keeps original request and inputId; readonly recovery and close never release unknown", async () => {
  let original;
  const ui = harness(async (method, workspace, params) => {
    if (method === "device.app.sdk.connect") return session;
    if (method === "device.app.sdk.call") {
      original = params.request.inputId;
      throw Error("lost wire response");
    }
    if (method === "request.status")
      return {
        status: "complete",
        result: {
          result: {
            sdkSessionId: session.sdkSessionId,
            effect: "write",
            dispatched: true,
            settlement: "unknown",
            input: {
              inputId: original,
              settlement: "interrupted",
              certaintyMode: "app_sdk",
            },
          },
        },
      };
    if (method === "device.app.sdk.close") return { closed: true };
    throw Error(method);
  });
  try {
    await connect(ui);
    ui.elements("select")[1].props.onChange({ target: { value: "set" } });
    await ui.settle();
    await ui.button("调用选定").props.onClick();
    await ui.settle();
    const pending = JSON.parse([...ui.storage.values()][0]);
    assert.equal(pending.inputId, original);
    assert.equal(pending.sdkSessionId, "actual-sdk");
    assert.equal(pending.params, undefined);
    assert.equal(ui.button("调用选定").props.disabled, true);
    await ui.button("只读核查原 SDK").props.onClick();
    await ui.settle();
    assert.deepEqual(ui.calls.at(-1), [
      "request.status",
      "w",
      { method: "device.app.sdk.call", requestId: pending.request.requestId },
    ]);
    assert.equal(
      ui.calls.filter((item) => item[0] === "device.app.sdk.call").length,
      1,
    );
    assert.equal(ui.button("调用选定").props.disabled, true);
    await ui.button("关闭本 hold").props.onClick();
    await ui.settle();
    assert.equal(ui.button("连接并发现").props.disabled, true);
    assert.match(ui.elements("details").map(text).join(""), /unknown/);
  } finally {
    ui.close();
  }
});
test("SDK original locator survives remount and mismatched session result cannot clear it", async () => {
  const storage = new Map(),
    pending = {
      request: {
        method: "device.app.sdk.call",
        workspaceId: "w",
        requestId: "original-request",
      },
      kind: "call",
      app: "lab.app",
      pluginId: bridge.pluginId,
      pluginVersion: bridge.pluginVersion,
      bridgeId: bridge.bridgeId,
      inputId: "original-input",
      sdkSessionId: "actual-sdk",
    };
  storage.set(
    "vilox:app-sdk-request:" +
      JSON.stringify(["w", "phone", "hold", "2", "native"]),
    JSON.stringify(pending),
  );
  const ui = harness(
    async () => ({
      status: "complete",
      result: {
        result: {
          sdkSessionId: "different-sdk",
          effect: "write",
          dispatched: true,
          settlement: "completed",
          input: { inputId: "original-input", settlement: "settled_ok" },
        },
      },
    }),
    {},
    storage,
  );
  try {
    await ui.settle();
    assert.equal(ui.button("连接并发现").props.disabled, true);
    await ui.button("只读核查原 SDK").props.onClick();
    await ui.settle();
    assert.equal(storage.size, 1);
    assert.equal(
      ui.calls.filter((item) => item[0] === "device.app.sdk.call").length,
      0,
    );
  } finally {
    ui.close();
  }
});

test("confirmed SDK close ends this hold scope instead of offering a fake reconnect", async () => {
  const ui = harness(async (method) =>
    method === "device.app.sdk.connect" ? session : { closed: true },
  );
  try {
    await connect(ui);
    await ui.button("关闭本 hold").props.onClick();
    await ui.settle();
    assert.equal(ui.button("连接并发现").props.disabled, true);
    await ui.button("连接并发现").props.onClick();
    await ui.settle();
    assert.equal(
      ui.calls.filter((item) => item[0] === "device.app.sdk.connect").length,
      1,
    );
    assert.match(ui.elements("details").map(text).join(""), /明确结束当前控制/);
  } finally {
    ui.close();
  }
});

test("failed connect can close resources by its owned hold without fabricating a session", async () => {
  const ui = harness(async (method) => {
    if (method === "device.app.sdk.connect") throw Error("pairing failed");
    if (method === "request.status")
      return {
        status: "complete",
        result: { error: { code: "APP_SDK_PAIRING_REQUIRED" } },
      };
    return { closed: true };
  });
  try {
    await connect(ui);
    await ui.button("只读核查原 SDK").props.onClick();
    await ui.settle();
    assert.equal(ui.button("关闭本 hold").props.disabled, false);
    await ui.button("关闭本 hold").props.onClick();
    await ui.settle();
    assert.deepEqual(ui.calls.at(-1).slice(0, 3), [
      "device.app.sdk.close",
      "w",
      { holdId: "hold" },
    ]);
    assert.equal(ui.button("连接并发现").props.disabled, true);
  } finally {
    ui.close();
  }
});
