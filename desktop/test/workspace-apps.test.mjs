import test from "node:test";
import assert from "node:assert/strict";
import { workspaceApps } from "../src/workspace-apps.ts";

test("workspace app submission only includes declared native platforms, even with extra form fields", () => {
  const form = new FormData();
  form.set("android", "dev.product.android");
  form.set("ios", "dev.product.ios");
  form.set("harmony", "dev.product.harmony");
  form.set("fake", "dev.product.test");
  form.set("workspaceName", "my project");
  assert.deepEqual(workspaceApps(form), { android: "dev.product.android", ios: "dev.product.ios", harmony: "dev.product.harmony" });
  form.delete("android");
  form.set("harmony", "");
  assert.deepEqual(workspaceApps(form), { ios: "dev.product.ios" });
});
