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
let temporary, createRuntimeRecovery, RuntimeRecoveryDetails, BootRecovery;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-runtime-recovery-"));
  const output = join(temporary, "recovery.mjs");
  await build({
    entryPoints: [resolve("src/features/BootRecovery.tsx")],
    outfile: output,
    bundle: true,
    format: "esm",
    platform: "node",
    define: { "import.meta.env.DEV": "false" },
    plugins: [
      {
        name: "shared-react",
        setup(builder) {
          builder.onResolve({ filter: /^react(?:\/.*)?$/ }, (args) => ({
            path: require.resolve(args.path),
            external: true,
          }));
        },
      },
    ],
  });
  ({ createRuntimeRecovery, RuntimeRecoveryDetails, BootRecovery } =
    await import(pathToFileURL(output).href));
});
after(async () => {
  if (temporary) await rm(temporary, { recursive: true });
});

function saved(overrides = {}) {
  return {
    intentId: `runtime_recovery_${"a".repeat(32)}`,
    subject: "native_inputs",
    roundId: `runtime_round_${"e".repeat(32)}`,
    previousRounds: [],
    sourcePreparation: { preparationId: "old-preparation" },
    workspaceId: "project",
    deviceId: "ios-simulator",
    oldDevice: {
      deviceId: "ios-simulator",
      platform: "ios",
      kind: "simulator",
    },
    stage: "planned",
    status: "ready",
    inputs: [{ inputId: "old-unknown-input", payloadHash: "b".repeat(64) }],
    material: {
      artifact: "/candidate/Runner.xctestrun",
      artifactHash: "c".repeat(64),
      teamId: "TEAM",
      runnerHash: "d".repeat(64),
      products: [
        {
          path: "Runner.xctestrun",
          hash: "c".repeat(64),
          mode: 384,
          directory: false,
        },
        {
          path: "Runner.app/Runner",
          hash: "d".repeat(64),
          mode: 448,
          directory: false,
        },
      ],
    },
    ...overrides,
  };
}
function harness(invoke, confirm = () => true, platform = "ios") {
  let selection = {
    workspace: "project",
    subject: "native_inputs",
    deviceId: platform === "ios" ? "ios-simulator" : "harmony-simulator",
    platform,
    online: true,
  };
  const views = [],
    requests = [],
    confirmations = [];
  const recovery = createRuntimeRecovery(
    () => selection,
    (view) => views.push(view),
    async (...args) => {
      requests.push(args);
      return invoke(...args);
    },
    (message) => {
      confirmations.push(message);
      return confirm(message);
    },
  );
  return {
    recovery,
    views,
    requests,
    confirmations,
    select: (next) => {
      selection = { ...selection, ...next };
    },
    view: () => views.at(-1),
  };
}
function deferred() {
  let resolve, reject;
  const promise = new Promise((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return { promise, resolve, reject };
}

test("viewing a plan makes only the read-only plan API call and exposes its saved identity", async () => {
  const expected = saved();
  const ui = harness(async () => expected);
  await ui.recovery.plan("/candidate/Runner.xctestrun", "TEAM");
  assert.deepEqual(ui.requests, [
    [
      "input.planRuntimeRecovery",
      "project",
      {
        deviceId: "ios-simulator",
        subject: "native_inputs",
        artifact: "/candidate/Runner.xctestrun",
        teamId: "TEAM",
      },
    ],
  ]);
  assert.equal(ui.confirmations.length, 0);
  assert.deepEqual(ui.view().plan, expected);
  const html = renderToStaticMarkup(
    createElement(RuntimeRecoveryDetails, { plan: expected, error: "" }),
  );
  for (const text of [
    expected.deviceId,
    expected.intentId,
    expected.stage,
    expected.inputs[0].inputId,
    expected.inputs[0].payloadHash,
    "尚未执行",
    "结果仍未知",
    "不会将它们改为成功",
  ])
    assert.ok(html.includes(text), text);
});

test("cancelling explicit confirmation clears the local plan without recovering or resetting a device", async () => {
  const ui = harness(
    async () => saved(),
    () => false,
  );
  await ui.recovery.plan("/candidate/Runner.xctestrun", "TEAM");
  await ui.recovery.recover();
  await ui.recovery.recover();
  assert.equal(ui.requests.length, 1);
  assert.equal(ui.view().plan, undefined);
  assert.equal(ui.confirmations.length, 1);
  for (const text of [
    "ios-simulator",
    saved().intentId,
    "正常停止并重新启动",
    "保留模拟器数据",
    "结果仍未知",
    "不会重放",
  ])
    assert.ok(ui.confirmations[0].includes(text), text);
});

test("only confirmed recovery executes the Human API and completed plans cannot execute again", async () => {
  const original = saved();
  const snapshot = structuredClone(original.inputs);
  const ui = harness(async (method) =>
    method === "input.planRuntimeRecovery"
      ? original
      : saved({ stage: "completed", status: "completed" }),
  );
  await ui.recovery.plan("/candidate/Runner.xctestrun", "TEAM");
  assert.equal(ui.requests.length, 1);
  await ui.recovery.recover();
  assert.deepEqual(ui.requests[1], [
    "input.recoverRuntime",
    "project",
    { intentId: original.intentId, roundId: original.roundId },
  ]);
  assert.equal(ui.confirmations.length, 1);
  assert.equal(ui.view().plan.status, "completed");
  await ui.recovery.recover();
  assert.equal(ui.requests.length, 2);
  assert.deepEqual(original.inputs, snapshot);
});

test("ambiguous recovery reads its persisted needs_attention stage once and never automatically repeats reset", async () => {
  const original = saved();
  const originalJSON = JSON.stringify(original);
  let reads = 0;
  const ui = harness(async (method) => {
    if (method === "input.recoverRuntime")
      throw new Error("Engine disconnected during shutdown");
    return ++reads === 1
      ? original
      : saved({
          stage: "shutdown_dispatching",
          status: "needs_attention",
          errorCode: "RUNTIME_RECOVERY_RESET_STILL_UNCONFIRMED",
        });
  });
  await ui.recovery.plan("/candidate/Runner.xctestrun", "TEAM");
  await assert.rejects(ui.recovery.recover(), /disconnected during shutdown/);
  assert.deepEqual(
    ui.requests.map(([method]) => method),
    [
      "input.planRuntimeRecovery",
      "input.recoverRuntime",
      "input.planRuntimeRecovery",
    ],
  );
  assert.equal(ui.confirmations.length, 1);
  assert.equal(ui.view().plan.stage, "shutdown_dispatching");
  assert.equal(ui.view().plan.status, "needs_attention");
  assert.deepEqual(ui.view().plan.inputs, original.inputs);
  assert.equal(JSON.stringify(original), originalJSON);
  const html = renderToStaticMarkup(
    createElement(RuntimeRecoveryDetails, {
      plan: ui.view().plan,
      error: ui.view().error,
    }),
  );
  for (const text of [
    "shutdown_dispatching",
    "设备仍保持隔离",
    "old-unknown-input",
    "RUNTIME_RECOVERY_RESET_STILL_UNCONFIRMED",
    "Engine disconnected",
  ])
    assert.ok(html.includes(text), text);
});

test("offline status read preserves the last saved stage and does not substitute success", async () => {
  let calls = 0;
  const ui = harness(async () => {
    if (++calls > 1) throw new Error("offline");
    return saved();
  });
  await ui.recovery.plan("/candidate/Runner.xctestrun", "TEAM");
  await assert.rejects(ui.recovery.recover(), /offline/);
  assert.equal(ui.requests.length, 3);
  assert.equal(ui.view().plan.stage, "planned");
  assert.equal(ui.view().plan.status, "ready");
  assert.equal(ui.view().error, "offline");
  assert.equal(ui.view().busy, false);
});

for (const change of [
  { workspace: "other-project" },
  { deviceId: "other-simulator" },
  { platform: "harmony" },
  { online: false },
]) {
  test(`selection change ${JSON.stringify(change)} discards an in-flight plan and disables the old action`, async () => {
    const pending = deferred();
    const ui = harness(async () => pending.promise);
    const work = ui.recovery.plan("/candidate/Runner.xctestrun", "TEAM");
    ui.select(change);
    // A response may arrive before React's scope-change effect; the controller
    // also checks the current selection before displaying it.
    pending.resolve(saved());
    assert.equal(await work, undefined);
    ui.recovery.reset();
    await ui.recovery.recover();
    assert.equal(ui.requests.length, 1);
    assert.equal(ui.view().plan, undefined);
  });
}

test("changing selection during confirmation cannot dispatch recovery for the previous device", async () => {
  const ui = harness(
    async () => saved(),
    () => {
      ui.select({ deviceId: "other-simulator" });
      return true;
    },
  );
  await ui.recovery.plan("/candidate/Runner.xctestrun", "TEAM");
  await ui.recovery.recover();
  assert.equal(ui.requests.length, 1);
  assert.equal(ui.view().plan, undefined);
});

test("duplicate clicks are suppressed and unmount invalidates outstanding plan notifications", async () => {
  const pending = deferred();
  const ui = harness(async () => pending.promise);
  const work = ui.recovery.plan("/candidate/Runner.xctestrun", "TEAM");
  await ui.recovery.plan("/candidate/Runner.xctestrun", "TEAM");
  assert.equal(ui.requests.length, 1);
  const count = ui.views.length;
  ui.recovery.invalidate();
  pending.resolve(saved());
  await work;
  assert.equal(ui.views.length, count);
});

test("a recovery result from the previous device cannot populate a newly selected workspace", async () => {
  const pending = deferred();
  const ui = harness(async (method) =>
    method === "input.planRuntimeRecovery" ? saved() : pending.promise,
  );
  await ui.recovery.plan("/candidate/Runner.xctestrun", "TEAM");
  const work = ui.recovery.recover();
  ui.select({ workspace: "other-project" });
  ui.recovery.reset();
  pending.resolve(saved({ stage: "completed", status: "completed" }));
  await work;
  assert.equal(ui.view().plan, undefined);
  assert.deepEqual(
    ui.requests.map(([method]) => method),
    ["input.planRuntimeRecovery", "input.recoverRuntime"],
  );
});

test("cross-workspace or altered recovery identities cannot replace the displayed unknown input list", async () => {
  const other = harness(async () => saved({ workspaceId: "other-project" }));
  await assert.rejects(
    other.recovery.plan("/candidate/Runner.xctestrun", "TEAM"),
    /不匹配/,
  );
  assert.equal(other.view().plan, undefined);
  const ui = harness(async (method) =>
    method === "input.planRuntimeRecovery"
      ? saved()
      : saved({
          inputs: [{ inputId: "different-input", payloadHash: "c".repeat(64) }],
        }),
  );
  await ui.recovery.plan("/candidate/Runner.xctestrun", "TEAM");
  await assert.rejects(ui.recovery.recover(), /不匹配/);
  assert.deepEqual(ui.view().plan.inputs, saved().inputs);
  assert.equal(
    ui.requests.filter(([method]) => method === "input.recoverRuntime").length,
    1,
  );
});

test("iOS and Harmony simulators share plan-then-confirm recovery; physical devices keep their boot flow", () => {
  const device = {
    deviceId: "ios-simulator",
    platform: "ios",
    kind: "simulator",
    fenced: true,
    holdId: "old-hold",
    capabilities: { "boot.identity": { status: "available" } },
  };
  const props = {
    device,
    workspace: "project",
    online: true,
    perform: async (fn) => fn(),
  };
  const simulator = renderToStaticMarkup(createElement(BootRecovery, props));
  for (const text of [
    "只生成并查看恢复计划",
    "正常停止并重新启动",
    "保留模拟器数据",
    "原未知操作不会重放",
  ])
    assert.ok(simulator.includes(text), text);
  assert.doesNotMatch(simulator, /确认执行或核对此恢复计划/);
  const physical = renderToStaticMarkup(
    createElement(BootRecovery, {
      ...props,
      device: { ...device, kind: "physical" },
    }),
  );
  assert.match(physical, /已手动重启并解锁这台设备/);
  assert.doesNotMatch(physical, /只生成并查看恢复计划/);
  const harmony = renderToStaticMarkup(
    createElement(BootRecovery, {
      ...props,
      device: { ...device, deviceId: "harmony-simulator", platform: "harmony" },
    }),
  );
  for (const text of [
    "只生成并查看恢复计划",
    "已签名主程序 HAP",
    "已签名测试 HAP",
    'name="testArtifact"',
    "保留模拟器数据",
  ])
    assert.ok(harmony.includes(text), text);
  assert.doesNotMatch(harmony, /Apple Team ID|xctestrun|已手动重启/);
});

function harmonySaved(overrides = {}) {
  return saved({
    deviceId: "harmony-simulator",
    oldDevice: {
      deviceId: "harmony-simulator",
      platform: "harmony",
      kind: "simulator",
    },
    material: {
      artifact: "/candidate/main.hap",
      artifactHash: "c".repeat(64),
      testArtifact: "/candidate/test.hap",
      testArtifactHash: "d".repeat(64),
      runnerHash: "d".repeat(64),
      products: [
        {
          path: "artifact.hap",
          hash: "c".repeat(64),
          mode: 384,
          directory: false,
        },
        {
          path: "test-artifact.hap",
          hash: "d".repeat(64),
          mode: 384,
          directory: false,
        },
      ],
    },
    ...overrides,
  });
}

test("Harmony planning and the single error read-back both carry the exact main and test HAP", async () => {
  let reads = 0;
  const ui = harness(
    async (method) => {
      if (method === "input.recoverRuntime")
        throw new Error("boot result unknown");
      return harmonySaved(
        ++reads === 1
          ? {}
          : { stage: "boot_dispatching", status: "needs_attention" },
      );
    },
    () => true,
    "harmony",
  );
  await ui.recovery.plan("/candidate/main.hap", "", "/candidate/test.hap");
  assert.equal(ui.confirmations.length, 0);
  const selected = {
    deviceId: "harmony-simulator",
    subject: "native_inputs",
    artifact: "/candidate/main.hap",
    testArtifact: "/candidate/test.hap",
  };
  assert.deepEqual(ui.requests[0], [
    "input.planRuntimeRecovery",
    "project",
    selected,
  ]);
  await assert.rejects(ui.recovery.recover(), /boot result unknown/);
  assert.deepEqual(ui.requests[2], [
    "input.planRuntimeRecovery",
    "project",
    { ...selected, roundId: harmonySaved().roundId },
  ]);
  assert.equal(
    ui.requests.filter(([method]) => method === "input.recoverRuntime").length,
    1,
  );
  assert.equal(ui.view().plan.stage, "boot_dispatching");
  assert.deepEqual(ui.view().plan.inputs, harmonySaved().inputs);
  const html = renderToStaticMarkup(
    createElement(RuntimeRecoveryDetails, {
      plan: ui.view().plan,
      error: ui.view().error,
    }),
  );
  for (const text of [
    "主候选",
    "测试候选",
    "/candidate/main.hap",
    "/candidate/test.hap",
    "c".repeat(64),
    "d".repeat(64),
  ])
    assert.ok(html.includes(text), text);
});

test("Harmony cannot plan with a missing test candidate, duplicate roles or an Apple team", async () => {
  for (const [team, candidate] of [
    ["", ""],
    ["", "/candidate/main.hap"],
    ["TEAM", "/candidate/test.hap"],
  ]) {
    const ui = harness(
      async () => harmonySaved(),
      () => true,
      "harmony",
    );
    await assert.rejects(
      ui.recovery.plan("/candidate/main.hap", team, candidate),
      /完整候选绝对路径/,
    );
    assert.equal(ui.requests.length, 0);
    assert.equal(ui.view().plan, undefined);
  }
});

test("a plan for a different platform or selected candidate cannot be presented as the requested plan", async () => {
  for (const change of [
    {
      oldDevice: {
        deviceId: "ios-simulator",
        platform: "harmony",
        kind: "simulator",
      },
    },
    {
      material: {
        ...saved().material,
        artifact: "/different/Runner.xctestrun",
      },
    },
    { material: { ...saved().material, teamId: "OTHER" } },
  ]) {
    const ui = harness(async () => saved(change));
    await assert.rejects(
      ui.recovery.plan("/candidate/Runner.xctestrun", "TEAM"),
      /不匹配/,
    );
    assert.equal(ui.view().plan, undefined);
    assert.equal(ui.requests.length, 1);
  }
  const ui = harness(
    async () =>
      harmonySaved({
        material: {
          ...harmonySaved().material,
          testArtifact: "/different/test.hap",
        },
      }),
    () => true,
    "harmony",
  );
  await assert.rejects(
    ui.recovery.plan("/candidate/main.hap", "", "/candidate/test.hap"),
    /不匹配/,
  );
  assert.equal(ui.view().plan, undefined);
});

test("recovery and status read-back cannot substitute any source material identity", async () => {
  for (const change of [
    { artifact: "/different/Runner.xctestrun" },
    { artifactHash: "e".repeat(64) },
    { runnerHash: "e".repeat(64) },
    { teamId: "OTHER" },
    {
      products: saved().material.products.map((entry) => ({
        ...entry,
        mode: 256,
      })),
    },
  ]) {
    let reads = 0;
    const changed = saved({
      stage: "completed",
      status: "completed",
      material: { ...saved().material, ...change },
    });
    const ui = harness(async (method) =>
      method === "input.planRuntimeRecovery" && ++reads === 1
        ? saved()
        : changed,
    );
    await ui.recovery.plan("/candidate/Runner.xctestrun", "TEAM");
    await assert.rejects(ui.recovery.recover(), /不匹配/);
    assert.equal(ui.view().plan.stage, "planned");
    assert.deepEqual(ui.view().plan.material, saved().material);
    assert.equal(
      ui.requests.filter(([method]) => method === "input.recoverRuntime")
        .length,
      1,
    );
  }
  const changed = harmonySaved();
  changed.material.testArtifactHash = "e".repeat(64);
  changed.material.runnerHash = changed.material.testArtifactHash;
  changed.material.products[1].hash = changed.material.testArtifactHash;
  let reads = 0;
  const ui = harness(
    async (method) =>
      method === "input.planRuntimeRecovery" && ++reads === 1
        ? harmonySaved()
        : changed,
    () => true,
    "harmony",
  );
  await ui.recovery.plan("/candidate/main.hap", "", "/candidate/test.hap");
  await assert.rejects(ui.recovery.recover(), /不匹配/);
  assert.deepEqual(ui.view().plan.material, harmonySaved().material);
});

test("frozen material may first appear after confirmation but cannot be partially supplied or replaced", async () => {
  const frozen = {
    ...harmonySaved().material,
    frozenArtifact: "/state/main.hap",
    frozenHash: "c".repeat(64),
    frozenTestArtifact: "/state/test.hap",
    frozenTestHash: "d".repeat(64),
    frozenProducts: harmonySaved().material.products,
  };
  const ui = harness(
    async (method) =>
      method === "input.planRuntimeRecovery"
        ? harmonySaved()
        : harmonySaved({
            material: frozen,
            stage: "completed",
            status: "completed",
          }),
    () => true,
    "harmony",
  );
  await ui.recovery.plan("/candidate/main.hap", "", "/candidate/test.hap");
  await ui.recovery.recover();
  assert.equal(ui.view().plan.status, "completed");
  assert.deepEqual(ui.view().plan.material, frozen);

  const partial = harness(
    async () =>
      harmonySaved({
        material: {
          ...harmonySaved().material,
          frozenArtifact: "/state/main.hap",
        },
      }),
    () => true,
    "harmony",
  );
  await assert.rejects(
    partial.recovery.plan("/candidate/main.hap", "", "/candidate/test.hap"),
    /不匹配/,
  );
  let reads = 0;
  const changed = { ...frozen, frozenTestArtifact: "/foreign/test.hap" };
  const later = harness(
    async (method) =>
      method === "input.planRuntimeRecovery" && ++reads === 1
        ? harmonySaved({ material: frozen, stage: "preparing" })
        : harmonySaved({
            material: changed,
            stage: "completed",
            status: "completed",
          }),
    () => true,
    "harmony",
  );
  await later.recovery.plan("/candidate/main.hap", "", "/candidate/test.hap");
  await assert.rejects(later.recovery.recover(), /不匹配/);
  assert.equal(later.view().plan.stage, "preparing");
  assert.deepEqual(later.view().plan.material, frozen);
});

test("late Harmony plan results cannot restore a plan after candidate form invalidation", async () => {
  const pending = deferred();
  const ui = harness(
    async () => pending.promise,
    () => true,
    "harmony",
  );
  const result = ui.recovery.plan(
    "/candidate/main.hap",
    "",
    "/candidate/test.hap",
  );
  ui.recovery.reset();
  pending.resolve(harmonySaved());
  assert.equal(await result, undefined);
  assert.equal(ui.view().plan, undefined);
  await ui.recovery.recover();
  assert.equal(ui.requests.length, 1);
});

test("malformed or partial material identity cannot become a recoverable plan", async () => {
  for (const change of [
    { artifactHash: "missing-hash" },
    { runnerHash: "" },
    { products: [] },
    {
      products: saved().material.products.map((entry) => ({
        ...entry,
        directory: undefined,
      })),
    },
    { testArtifact: 0 },
    { testArtifactHash: false },
    { frozenTestArtifact: 0 },
    { frozenTestHash: false },
  ]) {
    const ui = harness(async () =>
      saved({ material: { ...saved().material, ...change } }),
    );
    await assert.rejects(
      ui.recovery.plan("/candidate/Runner.xctestrun", "TEAM"),
      /不匹配/,
    );
    assert.equal(ui.view().plan, undefined);
    await ui.recovery.recover();
    assert.equal(ui.requests.length, 1);
  }
});

function preparationSaved(overrides = {}) {
  return harmonySaved({ subject: "preparation", inputs: [], ...overrides });
}
function preparationHarness(invoke, confirm = () => true) {
  const ui = harness(invoke, confirm, "harmony");
  ui.select({
    subject: "preparation",
    preparationId: "old-preparation",
    ownerIdentity: "original-source",
  });
  return ui;
}
test("preparation-only recovery admits empty inputs and confirms the exact failed installation and round", async () => {
  const original = preparationSaved();
  const ui = preparationHarness(async (method) =>
    method === "input.planRuntimeRecovery"
      ? original
      : preparationSaved({ stage: "completed", status: "completed" }),
  );
  await ui.recovery.plan("/candidate/main.hap", "", "/candidate/test.hap");
  assert.deepEqual(ui.requests[0][2], {
    deviceId: "harmony-simulator",
    subject: "preparation",
    preparationId: "old-preparation",
    artifact: "/candidate/main.hap",
    testArtifact: "/candidate/test.hap",
  });
  await ui.recovery.recover();
  assert.deepEqual(ui.requests[1][2], {
    intentId: original.intentId,
    roundId: original.roundId,
  });
  assert.match(ui.confirmations[0], /old-preparation/);
  assert.match(ui.confirmations[0], /安装结果仍未知/);
  const html = renderToStaticMarkup(
    createElement(RuntimeRecoveryDetails, { plan: original, error: "" }),
  );
  assert.ok(html.includes(original.roundId));
  assert.match(html, /旧安装执行源退役/);
});
test("empty native-input plans, preparation plans with inputs and unknown subjects are rejected", async () => {
  for (const bad of [
    preparationSaved({
      inputs: [{ inputId: "unexpected", payloadHash: "b".repeat(64) }],
    }),
    preparationSaved({ subject: "unknown" }),
    preparationSaved({ roundId: "" }),
  ]) {
    const ui = preparationHarness(async () => bad);
    await assert.rejects(
      ui.recovery.plan("/candidate/main.hap", "", "/candidate/test.hap"),
      /不匹配/,
    );
    await ui.recovery.recover();
    assert.equal(ui.requests.length, 1);
  }
  const native = harness(async () => saved({ inputs: [] }));
  await assert.rejects(
    native.recovery.plan("/candidate/Runner.xctestrun", "TEAM"),
    /不匹配/,
  );
});
test("failed replacements need an explicit new round and the Human API uses only its new round", async () => {
  const original = preparationSaved({
    stage: "preparing",
    status: "needs_attention",
    newPreparationId: "failed-replacement",
  });
  const retry = preparationSaved({
    roundId: `runtime_round_${"f".repeat(32)}`,
    previousRounds: [original.roundId],
    sourcePreparation: { preparationId: "failed-replacement" },
  });
  const ui = preparationHarness(async (method, _workspace, params) => {
    if (method === "input.recoverRuntime")
      return { ...retry, stage: "completed", status: "completed" };
    return params.retryPreparationId ? retry : original;
  });
  ui.select({ preparationId: "failed-replacement" });
  await ui.recovery.plan("/candidate/main.hap", "", "/candidate/test.hap");
  assert.equal(ui.requests.length, 1);
  await ui.recovery.replan();
  assert.deepEqual(ui.requests[1][2], {
    deviceId: "harmony-simulator",
    subject: "preparation",
    roundId: original.roundId,
    retryPreparationId: "failed-replacement",
    preparationId: "old-preparation",
    artifact: "/candidate/main.hap",
    testArtifact: "/candidate/test.hap",
  });
  assert.equal(ui.confirmations.length, 0);
  assert.equal(ui.view().plan.roundId, retry.roundId);
  await ui.recovery.recover();
  assert.deepEqual(ui.requests[2][2], {
    intentId: original.intentId,
    roundId: retry.roundId,
  });
});
test("a foreign or stale round cannot replace the current saved plan", async () => {
  const original = preparationSaved();
  const ui = preparationHarness(async (method) =>
    method === "input.recoverRuntime"
      ? preparationSaved({
          roundId: `runtime_round_${"f".repeat(32)}`,
          stage: "completed",
          status: "completed",
        })
      : original,
  );
  await ui.recovery.plan("/candidate/main.hap", "", "/candidate/test.hap");
  await assert.rejects(ui.recovery.recover(), /不匹配/);
  assert.equal(ui.view().plan.roundId, original.roundId);
  assert.equal(ui.view().plan.stage, "planned");
  assert.equal(
    ui.requests.filter(([method]) => method === "input.recoverRuntime").length,
    1,
  );
});
test("cancelling a persisted undispatched plan does not recover or release its unknown outcome", async () => {
  const original = preparationSaved();
  const ui = preparationHarness(async (method) =>
    method === "input.cancelRuntimeRecoveryPlan"
      ? preparationSaved({ stage: "cancelled", status: "cancelled" })
      : original,
  );
  await ui.recovery.plan("/candidate/main.hap", "", "/candidate/test.hap");
  await ui.recovery.cancelPlan();
  assert.deepEqual(ui.requests[1], [
    "input.cancelRuntimeRecoveryPlan",
    "project",
    { intentId: original.intentId, roundId: original.roundId },
  ]);
  await ui.recovery.recover();
  assert.equal(ui.requests.length, 2);
  assert.equal(ui.view().plan.status, "cancelled");
});
test("same-device owner ABA invalidation cannot resurrect a preparation plan", async () => {
  const pending = deferred();
  const ui = preparationHarness(async () => pending.promise);
  const work = ui.recovery.plan(
    "/candidate/main.hap",
    "",
    "/candidate/test.hap",
  );
  ui.select({ ownerIdentity: "new-owner" });
  ui.recovery.invalidate();
  ui.select({ ownerIdentity: "original-source" });
  pending.resolve(preparationSaved());
  assert.equal(await work, undefined);
  assert.equal(ui.view().plan, undefined);
  await ui.recovery.recover();
  assert.equal(ui.requests.length, 1);
});
test("Harmony simulator preparation recovery entry remains available without a Hold", () => {
  const html = renderToStaticMarkup(
    createElement(BootRecovery, {
      device: {
        deviceId: "harmony-simulator",
        platform: "harmony",
        kind: "simulator",
        fenced: true,
        preparationId: "failed-preparation",
        capabilities: {},
      },
      workspace: "project",
      online: true,
      perform: async (action) => action(),
    }),
  );
  assert.match(html, /<button>只生成并查看恢复计划<\/button>/);
});

test("candidate preflight failure with no replacement record can explicitly replan rebuilt material at the same paths", async () => {
  const original = preparationSaved({
    stage: "preparing",
    status: "needs_attention",
    errorCode: "CANDIDATE_PREFLIGHT_FAILED",
  });
  const material = structuredClone(original.material);
  material.artifactHash = "1".repeat(64);
  material.products[0].hash = material.artifactHash;
  const retry = preparationSaved({
    roundId: `runtime_round_${"f".repeat(32)}`,
    previousRounds: [original.roundId],
    material,
  });
  const ui = preparationHarness(async (method, _workspace, params) => {
    if (method === "input.recoverRuntime")
      return { ...retry, stage: "completed", status: "completed" };
    return params.retryPreparationId ? retry : original;
  });
  await ui.recovery.plan("/candidate/main.hap", "", "/candidate/test.hap");
  await ui.recovery.replan();
  assert.equal(ui.requests[1][2].retryPreparationId, "old-preparation");
  assert.equal(ui.requests[1][2].roundId, original.roundId);
  assert.equal(ui.confirmations.length, 0);
  assert.equal(ui.view().plan.material.artifactHash, material.artifactHash);
  await ui.recovery.recover();
  assert.equal(ui.requests[2][2].roundId, retry.roundId);
  assert.equal(ui.confirmations.length, 1);
});

test("replacement failure updates live selection and cannot revive the old asynchronous recovery view", async () => {
  const pending = deferred();
  const original = preparationSaved();
  const failed = preparationSaved({
    stage: "preparing",
    status: "needs_attention",
    newPreparationId: "failed-replacement",
  });
  const retry = preparationSaved({
    roundId: `runtime_round_${"f".repeat(32)}`,
    previousRounds: [original.roundId],
    sourcePreparation: { preparationId: "failed-replacement" },
  });
  let reads = 0;
  const ui = preparationHarness(async (method, _workspace, params) => {
    if (method === "input.recoverRuntime") return pending.promise;
    if (params.retryPreparationId) return retry;
    return ++reads === 1 ? original : failed;
  });
  await ui.recovery.plan("/candidate/main.hap", "", "/candidate/test.hap");
  const recovering = ui.recovery.recover();
  ui.select({
    preparationId: "failed-replacement",
    ownerIdentity: "failed-replacement-owner",
  });
  // Matches BootRecovery's owner-change effect: clear the rendered plan as
  // well as invalidating callbacks from the previous owner.
  ui.recovery.reset();
  pending.resolve(failed);
  assert.equal(await recovering, undefined);
  assert.equal(ui.view().plan, undefined);
  await ui.recovery.recover();
  assert.equal(ui.requests.length, 2);
  await ui.recovery.plan("/candidate/main.hap", "", "/candidate/test.hap");
  assert.equal(ui.view().plan.stage, "preparing");
  await ui.recovery.replan();
  assert.equal(ui.requests.at(-1)[2].retryPreparationId, "failed-replacement");
  assert.equal(ui.view().plan.roundId, retry.roundId);
  assert.equal(ui.requests.filter(([method]) => method === "input.recoverRuntime").length, 1);
});
