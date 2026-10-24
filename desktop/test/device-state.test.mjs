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
import { canObserve, canInput, deviceState, deviceCarriers } from "../src/device-state.ts";

const require = createRequire(import.meta.url);
let temporary;
let DeviceCard;
let DeviceChoices;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), "vilox-device-ui-"));
  const output = join(temporary, "device.mjs");
  await build({
    stdin: { contents: 'export { DeviceCard } from "./features/Devices"; export { DeviceChoices } from "./components/ui";', resolveDir: resolve("src"), sourcefile: "device-ui-check.ts" },
    outfile: output, bundle: true, format: "esm", platform: "node",
    define: { "import.meta.env.DEV": "false" },
    plugins: [{ name: "shared-react", setup(builder) {
      builder.onResolve({ filter: /^react(?:\/.*)?$/ }, (args) => ({ path: require.resolve(args.path), external: true }));
    } }],
  });
  ({ DeviceCard, DeviceChoices } = await import(pathToFileURL(output).href));
});
after(async () => { if (temporary) await rm(temporary, { recursive: true }); });
function device(extra = {}) {
  return {
    deviceId: "device-one", platform: "android", model: "设备一", platformIdentityRef: "serial-one", epoch: "1", fenced: false,
    presence: { status: "present", checkedAt: "2026-10-19T08:00:00Z", basis: "successful device enumeration", carriers: [{ debugTarget: "serial-one", kind: "usb", state: "available" }] },
    control: { status: "connected", checkedAt: "2026-10-19T08:00:00Z", basis: "native journal matched", providerInstance: "provider", journalInstanceId: "journal", controllerBinding: "controller" },
    readiness: { program: { status: "ready", basis: "verified native build" }, proxy: { status: "needs_setup", basis: "optional" } },
    capabilities: Object.fromEntries(["observe", "tap", "type", "key", "swipe", "gesture"].map(operation => [operation, { operation, status: "available" }])),
    ...extra,
  };
}
function render(d, extra = {}) {
  return renderToStaticMarkup(createElement(DeviceCard, {
    device: d, workspace: "workspace", online: true, perform: async () => {}, attention() {}, onDraft() {}, ...extra,
  }));
}
test("USB UI automation is ready without Mobile pairing or optional proxy setup", () => {
  const d = device();
  assert.equal(deviceState(d).status, "ready");
  assert.equal(canObserve(d), true);
  const html = render(d);
  assert.match(html, /data-device-state="ready"/);
  assert.match(html, /可测试/);
  assert.match(html, /<summary>连接诊断<\/summary>/);
  assert.doesNotMatch(html, /连接 Vilox Mobile|状态端配对|二维码|一次性配对票据/);
  assert.match(html, /<button class="primary">手工控制<\/button>/);
});
test("confirmed disconnect disables only the disconnected device", () => {
  const one = device({ control: { status: "disconnected", basis: "native connection closed" }, presence: { status: "absent", basis: "successful enumeration omitted device", carriers: [] } });
  const two = device({ deviceId: "device-two", model: "设备二" });
  assert.equal(deviceState(one).status, "offline");
  assert.equal(canObserve(one), false);
  assert.equal(deviceState(two).status, "ready");
  const disconnected = render(one);
  assert.match(disconnected, /data-device-state="offline"/);
  assert.match(disconnected, /<button class="primary" disabled="">手工控制<\/button>/);
  assert.match(render(two), /<button class="primary">手工控制<\/button>/);
});
test("enumeration or driver uncertainty is shown as unknown, never fabricated offline", () => {
  const d = device({ presence: { status: "unknown", basis: "enumeration failed", carriers: [] }, control: { status: "needs_attention", basis: "journal check unavailable" } });
  const html = render(d);
  assert.equal(deviceState(d).status, "unknown");
  assert.match(html, /状态待确认/);
  assert.doesNotMatch(html, /data-device-state="offline"/);
  assert.equal(canInput(d, "tap"), false);
});
test("a verified Wi-Fi execution carrier remains usable when USB is absent", () => {
  const d = device({ presence: { status: "present", basis: "verified wireless device identity", carriers: [{ debugTarget: "192.168.1.2:1234", kind: "wifi", state: "available" }] } });
  assert.equal(deviceState(d).status, "ready");
  assert.equal(deviceCarriers(d), "Wi-Fi");
  assert.doesNotMatch(render(d), /192\.168\.1\.2|状态端配对/);
});
test("unknown input and retained attention Hold remain fenced after control reconnects", () => {
  const d = device();
  assert.equal(deviceState(d, undefined, undefined, true).status, "attention");
  assert.equal(deviceState(d, undefined, { state: "needs_attention" }).status, "attention");
  const fenced = device({ fenced: true, holdId: "original-hold" });
  assert.match(render(fenced), /data-device-state="attention"/);
  assert.equal(deviceState(fenced).status, "attention");
  assert.equal(canInput(fenced, "tap"), false);
});
test("partial native qualification permits only verified operations and reports pending verification", () => {
  const d = device();
  d.capabilities.type.status = "needs_setup";
  assert.equal(deviceState(d).status, "unverified");
  assert.equal(canObserve(d), true);
  assert.equal(canInput(d, "tap"), true);
  assert.equal(canInput(d, "type"), false);
});
test("closed execution resources are unprepared while genuine uncertainty remains visible", () => {
  const d = device({ fenced: true, control: { status: "needs_attention" }, readiness: { program: { status: "needs_setup" } } });
  const preparation = { state: "resources_closed" };
  assert.equal(deviceState(d, preparation).status, "unprepared");
  assert.equal(canObserve(d), false);
  const html = render(d, { preparation });
  assert.match(html, /data-device-state="unprepared"/);
  assert.match(html, /执行连接已关闭/);
  assert.doesNotMatch(html, /处理未确认操作/);
  assert.equal(deviceState(d, preparation, undefined, true).status, "attention");
  assert.equal(deviceState({ ...d, holdId: "retained" }, preparation).status, "attention");
  assert.equal(deviceState(d, { state: "closing" }).status, "preparing");
  assert.equal(deviceState(d, { state: "needs_attention" }).status, "attention");
});
test("old ready flags and status heartbeat cannot replace the new control fact", () => {
  const d = device({ control: undefined, presence: undefined });
  d.readiness.native = { status: "ready", basis: "old record" };
  d.readiness.status = { status: "ready", basis: "heartbeat" };
  assert.equal(deviceState(d).status, "unprepared");
  assert.equal(canObserve(d), false);
  assert.match(render(d), /data-device-state="unprepared"/);
  assert.doesNotMatch(render(d), /heartbeat|状态端配对/);
});

test("run device selection blocks disconnected, uncertain and occupied devices without blocking free devices", () => {
  const html = renderToStaticMarkup(createElement(DeviceChoices, { devices: [
    device({ deviceId: "offline", control: { status: "disconnected" } }),
    device({ deviceId: "unknown", control: { status: "needs_attention" } }),
    device({ deviceId: "manual", holdId: "manual-hold" }),
    device({ deviceId: "running", holdId: "run-hold", activeInputId: "current-input" }),
    device({ deviceId: "input", activeInputId: "retained-input" }),
    device({ deviceId: "ready" }),
  ] }));
  assert.match(html, /<input[^>]*value="offline"[^>]*disabled=""|<input[^>]*disabled=""[^>]*value="offline"/);
  assert.match(html, /<input[^>]*value="unknown"[^>]*disabled=""|<input[^>]*disabled=""[^>]*value="unknown"/);
  for (const id of ["manual", "running", "input"]) {
    const input = html.match(new RegExp(`<input[^>]*value="${id}"[^>]*>`))?.[0];
    assert.ok(input, id);
    assert.match(input, /disabled/, id);
  }
  assert.equal((html.match(/已占用，请先结束当前控制或任务/g) ?? []).length, 3);
  const ready = html.match(/<input[^>]*value="ready"[^>]*>/)?.[0];
  assert.ok(ready);
  assert.doesNotMatch(ready, /disabled/);
});
