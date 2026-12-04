import assert from "node:assert/strict";
import test from "node:test";
import {installRuntime} from "../dist/runtime.js";
import {autoDismissOperation,handleInterruption} from "../dist/interruption.js";
import {OpError} from "../dist/operation.js";

function observation({appContext = "com.android.permissioncontroller", tree = [], screenshotRef, treeRef}) {
  return {
    obsId: "obs-1",
    captureSeq: "1",
    deviceId: "device-1",
    appContext,
    viewport: {logicalSize: [1000, 2000]},
    treeStructure: "hierarchical",
    tree,
    projection: "combined",
    ...(screenshotRef ? {screenshotRef} : {}),
    ...(treeRef ? {treeRef} : {}),
  };
}

function androidPermission() {
  return observation({
    appContext: "com.example.app",
    screenshotRef: "shot-before",
    treeRef: "tree-before",
    tree: [{
      nodeId: "permission-dialog",
      text: "",
      package: "com.android.permissioncontroller",
      class: "android.app.AlertDialog",
      bounds: [20, 600, 980, 1400],
      enabled: true,
      visible: true,
      children: [{
        nodeId: "allow",
        text: "允许",
        package: "com.android.permissioncontroller",
        bounds: [600, 1200, 900, 1320],
        enabled: true,
        clickable: true,
        visible: true,
      }],
    }],
  });
}

function baseContext(observe, resolve = async () => ({observationId: "obs-1", results: []})) {
  const attachments = [];
  const clicks = [];
  const points = [];
  return {
    context: {
      timeouts: {assertionMs: 10000, remainingMs: () => 10000},
      signal: new AbortController().signal,
      ui: {
        observe,
        locator(selector) {
          return {click: async options => {
            clicks.push({selector, options});
            return {status: "succeeded", evidenceRefs: ["act-evidence"]};
          }};
        },
        tapPoint: async point => {
          points.push(point);
          return {status: "succeeded", evidenceRefs: ["point-evidence"]};
        },
        resolve,
      },
      testInfo: {
        attach: async (name, attachment) => {
          attachments.push({name, body: JSON.parse(attachment.body)});
        },
      },
    },
    attachments,
    clicks,
    points,
  };
}

function runtime(mode, policy) {
  return {
    mode,
    root: "/tmp",
    tests: [],
    assets: {},
    currentFile: "",
    deviceId: "device-1",
    platform: "android",
    runtimeKind: "simulator",
    deadline: Date.now() + 60000,
    signal: new AbortController().signal,
    frozen: true,
    projectConfig: {workspaceSnapshot: {policy}},
  };
}

test("android permission dialog accepts Allow and records before/after evidence", async () => {
  installRuntime(runtime("attempt", {}));
  const before = androidPermission();
  const after = observation({
    appContext: "com.example.app",
    screenshotRef: "shot-after",
    treeRef: "tree-after",
  });
  let observed = 0;
  const {context, attachments, clicks} = baseContext(async () => observed++ === 0 ? before : after);
  let sends = 0;
  const result = await autoDismissOperation(context, "tap", {}, async () => {
    sends++;
    if (sends === 1) throw new OpError("TARGET_NOT_FOUND", {});
    return {status: "succeeded"};
  });

  assert.deepEqual(result, {status: "succeeded"});
  assert.equal(sends, 2);
  assert.equal(clicks.length, 1);
  assert.match(JSON.stringify(clicks[0].selector), /允许/);
  assert.equal(clicks[0].options.app, "com.android.permissioncontroller");
  assert.equal(attachments.length, 1);
  const record = attachments[0].body;
  assert.equal(record.kind, "autoDismiss");
  assert.equal(record.source, "system");
  assert.equal(record.package, "com.android.permissioncontroller");
  assert.equal(record.button, "允许");
  assert.equal(record.before.screenshotRef, "shot-before");
  assert.equal(record.after.screenshotRef, "shot-after");
});

test("explicit manual policy preserves INTERRUPTION_REQUIRES_MANUAL", async () => {
  installRuntime(runtime("collect", {systemDialogs: "manual"}));
  const {context} = baseContext(async () => androidPermission());
  await assert.rejects(
    handleInterruption(context, {
      id: "system-permission",
      source: {kind: "system", description: "permission dialog"},
      blocking: true,
      policy: {kind: "manual", instructions: "Accept the permission"},
    }),
    error => error instanceof OpError && error.code === "INTERRUPTION_REQUIRES_MANUAL",
  );
});

test("generic app modal remains test logic and is not auto-dismissed", async () => {
  installRuntime(runtime("attempt", {systemDialogs: "accept"}));
  const before = observation({
    appContext: "com.example.app",
    screenshotRef: "app-before",
    treeRef: "app-tree-before",
    tree: [{
      nodeId: "app-dialog",
      text: "",
      package: "com.example.app",
      class: "android.app.Dialog",
      bounds: [100, 500, 900, 1500],
      enabled: true,
      visible: true,
      children: [{
        nodeId: "known",
        text: "我知道了",
        package: "com.example.app",
        bounds: [600, 1300, 850, 1420],
        enabled: true,
        clickable: true,
        visible: true,
      }],
    }],
  });
  let observed = 0;
  const {context, attachments, clicks, points} = baseContext(async () => {
    observed++;
    return before;
  });
  let sends = 0;
  await assert.rejects(
    autoDismissOperation(context, "tap", {}, async () => {
      sends++;
      if (sends === 1) throw new OpError("LOCATOR_UNAVAILABLE", {});
      return {status: "succeeded"};
    }),
    error => error instanceof OpError && error.code === "LOCATOR_UNAVAILABLE",
  );
  assert.equal(sends, 1);
  assert.equal(observed, 1);
  assert.equal(clicks.length, 0);
  assert.equal(points.length, 0);
  assert.equal(attachments.length, 0);
});
