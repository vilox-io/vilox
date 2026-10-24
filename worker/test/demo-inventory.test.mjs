import test from "node:test";
import assert from "node:assert/strict";
import { mkdtemp, mkdir, symlink, writeFile, readFile, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { collect } from "../dist/runner.js";

test("the original 14 Demo scenarios plus input integrity collect through the built-in test author API", async () => {
  const temp = await mkdtemp(join(tmpdir(), "vilox-demo-inventory-"));
  try {
    const root = join(temp, "project");
    await mkdir(join(root, "node_modules/@vilox"), { recursive: true });
    await symlink(fileURLToPath(new URL("../", import.meta.url)), join(root, "node_modules/@vilox/test"));
    for (const file of ["demo.vilox.ts", "vilox.config.ts", "data/tiers.csv", "flows/login.flow.yaml", "mocks/demo.mockset.yaml"]) {
      await mkdir(dirname(join(root, file)), { recursive: true });
      await writeFile(join(root, file), await readFile(new URL(`../../fixtures/cases/${file}`, import.meta.url)));
    }
    const input = join(temp, "input.json"), output = join(temp, "snapshot.json");
    await writeFile(input, JSON.stringify({ root, entryPoints: ["demo.vilox.ts"] }));
    await collect(input, output);
    const snapshot = JSON.parse(await readFile(output, "utf8"));
    assert.equal(snapshot.manifest.length, 15);
    assert.deepEqual(snapshot.manifest.map(entry => entry.title), [
      "输入、提交并读取结果", "计数器可交互", "输入可替换和清空", "列表末项可滚动定位",
      "嵌套双列列表按作用域滚动且互不干扰", "弹窗确认后回读结果与底层页面状态", "输入按键和 Locator 读取",
      "鸿蒙键盘状态与收起", "横向容器可往返定位", "拖动绑定源与目标元素", "android 双指缩放", "ios 双指缩放",
      "勾选设置可重复执行且原生状态准确", "后台切回保留 App 状态",
      "输入保留占位文本同值、完整长值和追加语义",
    ]);
    for (const entry of snapshot.manifest) {
      assert.equal(entry.file, "demo.vilox.ts");
      assert.ok(Object.keys(entry.options.requires).length > 0);
      assert.equal(entry.options.retry, 0);
    }
    assert.deepEqual(snapshot.manifest[7].options.platforms, ["harmony"]);
    assert.deepEqual(snapshot.manifest[10].options.platforms, ["android"]);
    assert.deepEqual(snapshot.manifest[11].options.platforms, ["ios"]);
    const integrity = snapshot.manifest[14];
    assert.deepEqual(integrity.options.platforms, ["android", "ios", "harmony"]);
    assert.deepEqual(integrity.options.requires, {
      placeholder: "value", placeholderText: "ui", long: "value", appended: "value", cleared: "value",
    });
    assert.equal(snapshot.config.app.harmony.abilityName, "EntryAbility");
  } finally { await rm(temp, { recursive: true, force: true }); }
});

test("native, business and Hybrid Demo suites freeze together with explicit evidence sources", async () => {
  const temp = await mkdtemp(join(tmpdir(), "vilox-demo-complete-"));
  try {
    const root = join(temp, "project");
    await mkdir(join(root, "node_modules/@vilox"), { recursive: true });
    await symlink(fileURLToPath(new URL("../", import.meta.url)), join(root, "node_modules/@vilox/test"));
    for (const file of ["demo.vilox.ts", "home.vilox.ts", "search.vilox.ts", "hybrid.vilox.ts", "demo-account.ts", "vilox.config.ts", "data/tiers.csv", "flows/login.flow.yaml", "mocks/demo.mockset.yaml"]) {
      await mkdir(dirname(join(root, file)), { recursive: true });
      await writeFile(join(root, file), await readFile(new URL(`../../fixtures/cases/${file}`, import.meta.url)));
    }
    const input = join(temp, "input.json"), output = join(temp, "snapshot.json");
    await writeFile(input, JSON.stringify({ root, entryPoints: ["demo.vilox.ts", "home.vilox.ts", "search.vilox.ts", "hybrid.vilox.ts"] }));
    await collect(input, output);
    const snapshot = JSON.parse(await readFile(output, "utf8"));
    assert.equal(snapshot.manifest.length, 24);
    assert.equal(snapshot.manifest.filter(entry => entry.file === "demo.vilox.ts").length, 15);
    const hybrid = snapshot.manifest.filter(entry => entry.file === "hybrid.vilox.ts");
    assert.equal(hybrid.length, 3);
    for (const entry of hybrid) for (const requirement of Object.values(entry.options.requires)) {
      if (requirement !== "value") assert.deepEqual(requirement, { source: "ui", sourceStrength: "dom-tree" });
    }
    assert.equal(snapshot.config.app.harmony.webviewPort, 9222);
    assert.ok(snapshot.sourceGraph["demo-account.ts"]);
    assert.equal(snapshot.config.network.mockset, "mocks/demo.mockset.yaml");
  } finally { await rm(temp, { recursive: true, force: true }); }
});
