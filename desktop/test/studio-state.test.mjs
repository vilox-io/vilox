import test, { before, after } from "node:test";
import assert from "node:assert/strict";
import { build } from "esbuild";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { pathToFileURL } from "node:url";
import { createRequire } from "node:module";
const require = createRequire(import.meta.url);
let temporary, createStudioStore, runnableDevice, closureLabel;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-studio-state-"));
  await build({
    stdin: {
      contents:
        'export {createStudioStore} from "./studio-state"; export {runnableDevice,closureLabel} from "./features/Workbench";',
      resolveDir: resolve("src"),
      loader: "ts",
    },
    outfile: join(temporary, "state.mjs"),
    bundle: true,
    format: "esm",
    platform: "node",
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
  ({ createStudioStore, runnableDevice, closureLabel } = await import(
    pathToFileURL(join(temporary, "state.mjs")).href
  ));
});
after(async () => {
  if (temporary) await rm(temporary, { recursive: true });
});
test("Studio store publishes one atomic workspace transition and keeps stable functional setters", () => {
  const store = createStudioStore("A", true),
    seen = [];
  const unsubscribe = store.subscribe(() => seen.push(store.read()));
  const selected = store.setter("workbenchDevices");
  assert.equal(selected, store.setter("workbenchDevices"));
  store.transaction(() => {
    store.set("workspace", "B");
    selected(["B-phone"]);
    store.set("history", {
      runs: { count: 1, revision: "7", nextCursor: "page-2" },
    });
  });
  assert.equal(seen.length, 1);
  assert.equal(seen[0].workspace, "B");
  assert.deepEqual(seen[0].workbenchDevices, ["B-phone"]);
  assert.equal(seen[0].history.runs.revision, "7");
  selected((before) => [...before, "B-second"]);
  assert.deepEqual(store.read().workbenchDevices, ["B-phone", "B-second"]);
  const snapshot = store.read();
  store.set("workspace", "B");
  assert.equal(store.read(), snapshot);
  assert.equal(seen.length, 2);
  unsubscribe();
  store.set("workspace", "A");
  assert.equal(seen.length, 2);
});
test("runnable device requires actual connection, program readiness and no active ownership or fence", () => {
  const device = {
    fenced: false,
    control: { status: "connected" },
    readiness: { program: { status: "ready" } },
  };
  assert.equal(runnableDevice(device), true);
  for (const patch of [
    { fenced: true },
    { holdId: "owned" },
    { activeInputId: "unknown" },
    { control: undefined },
    { control: { status: "reconnecting" } },
    { readiness: {} },
    { readiness: { program: { status: "needs_setup" } } },
  ])
    assert.equal(runnableDevice({ ...device, ...patch }), false);
});
test("task result never substitutes for a resource closure receipt", () => {
  for (const verdict of [{ headline: "pass" }, { headline: "fail" }]) {
    assert.equal(closureLabel({ verdict, cleanup: [] }), "尚无资源关闭结果");
    assert.equal(
      closureLabel({ verdict, cleanup: [{ status: "pending" }] }),
      "仍有资源需要确认",
    );
    assert.equal(
      closureLabel({ verdict, cleanup: [{ status: "superseded" }] }),
      "仍有资源需要确认",
    );
    assert.equal(
      closureLabel({
        verdict,
        cleanup: [{ status: "closed" }, { status: "unresolved" }],
      }),
      "仍有资源需要确认",
    );
    assert.equal(
      closureLabel({ verdict, cleanup: [{ status: "closed" }] }),
      "资源已关闭",
    );
  }
});
