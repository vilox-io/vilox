import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { createRequire } from "node:module";
import { build } from "esbuild";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

const require = createRequire(import.meta.url);
let directory, NetworkDecoderPanel, NetworkDecoderResult, PluginCenter;
before(async () => {
  directory = await mkdtemp(join(tmpdir(), "vilox-decoder-ui-"));
  const outfile = join(directory, "decoder.mjs");
  await build({
    stdin: {
      contents:
        'export * from "./src/features/NetworkDecoder.tsx"; export * from "./src/features/Plugins.tsx";',
      resolveDir: resolve("."),
    },
    outfile,
    bundle: true,
    format: "esm",
    platform: "node",
    plugins: [
      {
        name: "decoder-harness",
        setup(builder) {
          builder.onResolve({ filter: /^react$/ }, () => ({
            path: "hooks",
            namespace: "decoder-harness",
          }));
          builder.onResolve({ filter: /^react\// }, (args) => ({
            path: require.resolve(args.path),
            external: true,
          }));
          builder.onResolve(
            { filter: /^\//, namespace: "decoder-harness" },
            (args) => ({ path: args.path, external: true }),
          );
          builder.onResolve({ filter: /(?:^|\/)bridge$/ }, () => ({
            path: "bridge",
            namespace: "decoder-harness",
          }));
          builder.onLoad(
            { filter: /.*/, namespace: "decoder-harness" },
            ({ path }) => ({
              contents:
                path === "bridge"
                  ? 'export const call=(...args)=>globalThis.__decoderBridge(...args); export const requestReference=(method,workspaceId)=>({method,workspaceId,requestId:"context-request"});'
                  : `export * from ${JSON.stringify(require.resolve("react"))}; export const useState=v=>globalThis.__decoderHooks.state(v); export const useRef=v=>globalThis.__decoderHooks.ref(v); export const useEffect=(f,d)=>globalThis.__decoderHooks.effect(f,d);`,
            }),
          );
        },
      },
    ],
  });
  ({ NetworkDecoderPanel, NetworkDecoderResult, PluginCenter } = await import(
    pathToFileURL(outfile).href
  ));
});
after(async () => {
  if (directory) await rm(directory, { recursive: true });
});

const catalog = [
  {
    pluginId: "private.decoder",
    pluginName: "Private Decoder",
    pluginVersion: "1.1.2",
    decoderId: "details",
    title: "Details",
    enabled: true,
  },
];
const output = {
  pluginId: "private.decoder",
  pluginVersion: "1.1.2",
  decoderId: "details",
  evidenceId: "ev_result",
  output: {
    schemaVersion: 1,
    flowId: "flow-one",
    status: "partial",
    sections: [
      {
        id: "request",
        kind: "any-plugin-kind",
        title: "Request",
        status: "partial",
        evidenceIds: ["ev_original"],
        data: { text: "<script>alert(1)</script>" },
        error: { code: "PARTIAL", message: "one frame rejected" },
      },
    ],
  },
};
function elements(element, type) {
  if (!element || typeof element !== "object") return [];
  return [
    ...(element.type === type ? [element] : []),
    ...[element.props?.children]
      .flat(Infinity)
      .flatMap((child) => elements(child, type)),
  ];
}
const label = (element) =>
  typeof element === "string"
    ? element
    : [element?.props?.children]
        .flat(Infinity)
        .map((value) => (value == null ? "" : label(value)))
        .join("");
function harness(component, props, dispatch) {
  const slots = [],
    effects = [],
    requests = [];
  let index = 0,
    dirty = false,
    tree;
  globalThis.__decoderBridge = async (...args) => {
    requests.push(args);
    if (args[0] === "network.decoder.context.list") {
      const value = await dispatch(...args);
      return Array.isArray(value) ? value : [];
    }
    return dispatch(...args);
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
    effect(effect, deps) {
      const at = index++,
        prior = slots[at];
      if (!prior || deps.some((v, i) => !Object.is(v, prior.deps[i])))
        effects.push(() => {
          prior?.cleanup?.();
          slots[at] = { deps, cleanup: effect() };
        });
    },
  };
  function render() {
    globalThis.__decoderHooks = hooks;
    index = 0;
    dirty = false;
    tree = component(props);
    for (const effect of effects.splice(0)) effect();
  }
  async function settle() {
    for (let i = 0; i < 20; i++) {
      if (dirty) render();
      await new Promise((done) => setImmediate(done));
      if (!dirty) return;
    }
    assert.fail("UI did not settle");
  }
  render();
  return {
    requests,
    props,
    render,
    settle,
    elements: (type) => elements(tree, type),
    button: (text) =>
      elements(tree, "button").find((item) => label(item).includes(text)),
    close() {
      for (const slot of slots) slot?.cleanup?.();
      delete globalThis.__decoderHooks;
      delete globalThis.__decoderBridge;
    },
  };
}

test("decoder result exposes source and partial diagnostics with escaped plugin data", () => {
  const html = renderToStaticMarkup(
    createElement(NetworkDecoderResult, {
      result: output,
      pluginName: "Private Decoder",
    }),
  );
  for (const value of [
    "Private Decoder",
    "1.1.2",
    "private.decoder",
    "details",
    "ev_result",
    "ev_original",
    "flow-one",
    "PARTIAL",
    "one frame rejected",
    "原始流量与证据",
  ])
    assert.ok(html.includes(value));
  assert.match(html, /部分结果/);
  assert.match(html, /&lt;script&gt;/);
  assert.doesNotMatch(html, /<script>/);
});

test("catalog never chooses a plugin automatically and explicit invocation pins its version", async () => {
  const ui = harness(
    NetworkDecoderPanel,
    { workspace: "w", flowId: "flow-one", online: true },
    async (method) => (method === "network.decoders" ? catalog : output),
  );
  try {
    await ui.settle();
    assert.deepEqual(
      ui.requests.map((value) => value[0]),
      ["network.decoder.context.list", "network.decoders"],
    );
    assert.equal(ui.elements("select")[0].props.value, "");
    assert.equal(ui.button("解码此请求").props.disabled, true);
    ui.elements("select")[0].props.onChange({
      target: { value: "private.decoder:1.1.2:details" },
    });
    await ui.settle();
    ui.button("解码此请求").props.onClick();
    await ui.settle();
    assert.deepEqual(ui.requests[2], [
      "network.decodeFlow",
      "w",
      {
        flowId: "flow-one",
        pluginId: "private.decoder",
        pluginVersion: "1.1.2",
        decoderId: "details",
      },
    ]);
    assert.deepEqual(ui.elements(NetworkDecoderResult)[0].props.result, output);
  } finally {
    ui.close();
  }
});

test("disabled decoders cannot run and failed invocation keeps a distinct error", async () => {
  const ui = harness(
    NetworkDecoderPanel,
    { workspace: "w", flowId: "flow-one", online: true },
    async (method) => {
      if (method === "network.decoders")
        return [{ ...catalog[0], enabled: false }];
      throw Error("should not execute");
    },
  );
  try {
    await ui.settle();
    ui.elements("select")[0].props.onChange({
      target: { value: "private.decoder:1.1.2:details" },
    });
    await ui.settle();
    assert.equal(ui.button("解码此请求").props.disabled, true);
    ui.button("解码此请求").props.onClick();
    await ui.settle();
    assert.equal(ui.requests.length, 2);
  } finally {
    ui.close();
  }
  const failed = harness(
    NetworkDecoderPanel,
    { workspace: "w", flowId: "flow-one", online: true },
    async (method) => {
      if (method === "network.decoders") return catalog;
      throw Error("PLUGIN_DISABLED");
    },
  );
  try {
    await failed.settle();
    failed
      .elements("select")[0]
      .props.onChange({ target: { value: "private.decoder:1.1.2:details" } });
    await failed.settle();
    failed.button("解码此请求").props.onClick();
    await failed.settle();
    assert.ok(
      failed
        .elements("p")
        .some(
          (p) =>
            p.props.role === "alert" &&
            /PLUGIN_DISABLED.*原始流量展示仍可使用/.test(label(p)),
        ),
    );
    assert.equal(failed.elements(NetworkDecoderResult).length, 0);
  } finally {
    failed.close();
  }
});

const context = {
  contextId: "ctx-pinned",
  workspaceId: "w",
  pluginId: "private.decoder",
  pluginVersion: "1.1.2",
  decoderId: "details",
  hash: "a".repeat(64),
  evidenceId: "ev-context",
};
test("decoder context is explicit and filters other workspace, plugin and version identities", async () => {
  const ui = harness(
    NetworkDecoderPanel,
    { workspace: "w", flowId: "flow-one", online: true },
    async (method) => {
      if (method === "network.decoders") return catalog;
      if (method === "network.decoder.context.list")
        return [
          context,
          { ...context, contextId: "foreign-workspace", workspaceId: "other" },
          { ...context, contextId: "old-version", pluginVersion: "1.0.0" },
          { ...context, contextId: "other-decoder", decoderId: "other" },
        ];
      return output;
    },
  );
  try {
    await ui.settle();
    ui.elements("select")[0].props.onChange({
      target: { value: "private.decoder:1.1.2:details" },
    });
    await ui.settle();
    const select = ui.elements("select")[1];
    assert.equal(select.props.value, "");
    assert.deepEqual(
      elements(select, "option").map((item) => item.props.value),
      ["", "ctx-pinned"],
    );
    ui.button("解码此请求").props.onClick();
    await ui.settle();
    assert.equal(ui.requests.at(-1)[2].contextId, undefined);
    ui.elements("select")[1].props.onChange({
      target: { value: context.contextId },
    });
    await ui.settle();
    ui.button("解码此请求").props.onClick();
    await ui.settle();
    assert.equal(ui.requests.at(-1)[2].contextId, "ctx-pinned");
  } finally {
    ui.close();
  }
});

test("context creation keeps original request after a lost reply and reads it without replay", async () => {
  const ui = harness(
    NetworkDecoderPanel,
    { workspace: "w", flowId: "flow-one", online: true },
    async (method) => {
      if (method === "network.decoders") return catalog;
      if (method === "network.decoder.context.list") return [];
      if (method === "network.decoder.context.create")
        throw Error("lost reply");
      if (method === "request.status")
        return { status: "complete", result: { result: context } };
      return output;
    },
  );
  try {
    await ui.settle();
    ui.elements("select")[0].props.onChange({
      target: { value: "private.decoder:1.1.2:details" },
    });
    await ui.settle();
    ui.elements("textarea")[0].props.onChange({
      target: { value: '{"descriptor":"fixture-v1"}' },
    });
    await ui.settle();
    ui.button("创建并选定").props.onClick();
    await ui.settle();
    const original = ui.requests.find(
      (item) => item[0] === "network.decoder.context.create",
    );
    assert.deepEqual(original, [
      "network.decoder.context.create",
      "w",
      {
        pluginId: "private.decoder",
        pluginVersion: "1.1.2",
        decoderId: "details",
        configuration: { descriptor: "fixture-v1" },
      },
      "context-request",
    ]);
    assert.equal(ui.button("创建并选定").props.disabled, true);
    assert.equal(ui.elements("select")[0].props.disabled, true);
    ui.button("只读核查").props.onClick();
    await ui.settle();
    assert.deepEqual(ui.requests.at(-1), [
      "request.status",
      "w",
      {
        method: "network.decoder.context.create",
        requestId: "context-request",
      },
    ]);
    assert.equal(ui.elements("select")[1].props.value, "ctx-pinned");
    assert.equal(
      ui.requests.filter((item) => item[0] === "network.decoder.context.create")
        .length,
      1,
    );
    ui.button("解码此请求").props.onClick();
    await ui.settle();
    assert.equal(ui.requests.at(-1)[2].contextId, "ctx-pinned");
  } finally {
    ui.close();
  }
});

test("invalid JSON and mismatched context receipts never become selected configurations", async () => {
  const ui = harness(
    NetworkDecoderPanel,
    { workspace: "w", flowId: "flow-one", online: true },
    async (method) => {
      if (method === "network.decoders") return catalog;
      if (method === "network.decoder.context.list") return [];
      if (method === "network.decoder.context.create")
        return { ...context, pluginVersion: "2.0.0" };
      return output;
    },
  );
  try {
    await ui.settle();
    ui.elements("select")[0].props.onChange({
      target: { value: "private.decoder:1.1.2:details" },
    });
    await ui.settle();
    ui.elements("textarea")[0].props.onChange({ target: { value: "[]" } });
    await ui.settle();
    ui.button("创建并选定").props.onClick();
    await ui.settle();
    assert.equal(
      ui.requests.filter((item) => item[0] === "network.decoder.context.create")
        .length,
      0,
    );
    ui.elements("textarea")[0].props.onChange({ target: { value: "{}" } });
    await ui.settle();
    ui.button("创建并选定").props.onClick();
    await ui.settle();
    assert.equal(ui.elements("select")[1].props.value, "");
    assert.equal(ui.button("创建并选定").props.disabled, true);
    assert.ok(ui.elements("p").some((item) => /回执不属于/.test(label(item))));
  } finally {
    ui.close();
  }
});

test("flow switches discard the previous subprocess result", async () => {
  let finish;
  const waiting = new Promise((done) => {
    finish = done;
  });
  const ui = harness(
    NetworkDecoderPanel,
    { workspace: "w", flowId: "flow-one", online: true },
    async (method) => (method === "network.decoders" ? catalog : waiting),
  );
  try {
    await ui.settle();
    ui.elements("select")[0].props.onChange({
      target: { value: "private.decoder:1.1.2:details" },
    });
    await ui.settle();
    ui.button("解码此请求").props.onClick();
    await ui.settle();
    ui.props.flowId = "flow-two";
    ui.render();
    await ui.settle();
    finish(output);
    await ui.settle();
    assert.equal(ui.elements(NetworkDecoderResult).length, 0);
  } finally {
    ui.close();
  }
});

test("plugin center creates a TypeScript source copy without retired Inputs and lists CLI decoders separately", async () => {
  const created = [],
    plugin = {
      id: "assets",
      name: "Assets",
      version: "1.0.0",
      kind: "testing",
      enabled: true,
      templates: [{ id: "sample", title: "Sample", sourceKind: "typescript" }],
    };
  const ui = harness(
    PluginCenter,
    { workspace: "w", online: true, created: (value) => created.push(value) },
    async (method) =>
      method === "plugin.list"
        ? [plugin]
        : method === "network.decoders"
          ? catalog
          : { caseId: "new", revision: 1 },
  );
  try {
    await ui.settle();
    const form = ui
      .elements("form")
      .find((item) =>
        elements(item, "button").some((button) =>
          label(button).includes("在当前项目创建用例"),
        ),
      );
    form.props.onSubmit({ preventDefault() {} });
    await ui.settle();
    assert.deepEqual(
      ui.requests.find((value) => value[0] === "plugin.createCase"),
      [
        "plugin.createCase",
        "w",
        { id: "assets", version: "1.0.0", template: "sample" },
      ],
    );
    assert.equal(created[0].caseId, "new");
    assert.ok(
      ui.elements("h4").some((item) => label(item).includes("Private Decoder")),
    );
  } finally {
    ui.close();
  }
});
