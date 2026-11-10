import { expect, test, type TestContext } from "@vilox/test";

// This is the original Vilox Demo inventory, migrated to the Engine-owned
// test author contract. Each case restarts the same Demo process for its baseline.
async function fresh({ app }: TestContext) {
  await app.terminate();
  await app.launch();
}

test.beforeEach(fresh);

const control = (context: TestContext, id: string) => context.ui.locator({ id });

test("输入、提交并读取结果", { recovery: { max: 1, baseline: "beforeEach" }, requires: { echo: "ui", submitted: "ui" } }, async context => {
  await control(context, "vilox-input").fill("Vilox");
  await expect(control(context, "vilox-echo"), "echo").toHaveText("Value: Vilox");
  await control(context, "vilox-submit").click();
  await expect(control(context, "vilox-submitted"), "submitted").toHaveText("Submitted: Vilox");
});

test("计数器可交互", { recovery: { max: 1, baseline: "beforeEach" }, requires: { counter: "ui" } }, async context => {
  await control(context, "vilox-counter").click();
  await expect(control(context, "vilox-counter"), "counter").toHaveText("Tap count: 1");
});

test("输入可替换和清空", { recovery: { max: 1, baseline: "beforeEach" }, requires: { first: "ui", replacement: "ui", readback: "value", cleared: "ui" } }, async context => {
  const input = control(context, "vilox-input");
  await input.fill("Vilox first");
  await expect(control(context, "vilox-echo"), "first").toHaveText("Value: Vilox first");
  await input.fill("Vilox second");
  await expect(control(context, "vilox-echo"), "replacement").toHaveText("Value: Vilox second");
  await expect(await input.inputValue(), "readback").toEqual("Vilox second");
  await input.clear();
  await expect(control(context, "vilox-echo"), "cleared").toHaveText("Value: ");
});

test("列表末项可滚动定位", { recovery: { max: 1, baseline: "beforeEach" }, requires: { lastVisible: "ui", lastText: "ui" } }, async context => {
  const row = control(context, "vilox-row-11");
  await row.scrollIntoViewIfNeeded({ maxSwipes: 12 });
  await expect(row, "lastVisible").toBeVisible();
  await expect(row, "lastText").toHaveText("Fixture row 11");
});

test("嵌套双列列表按作用域滚动且互不干扰", {
  recovery: { max: 1, baseline: "beforeEach" }, requires: { leftEnd: "ui", rightStart: "ui", rightEnd: "ui", leftStillEnd: "ui", leftStart: "ui", rightStillEnd: "ui" },
  timeoutMs: 240000,
}, async context => {
  await control(context, "vilox-open-lists").click();
  const left = control(context, "vilox-pane-left"), right = control(context, "vilox-pane-right");
  const leftEnd = left.locator({ text: "Repeated row 20" });
  await leftEnd.scrollIntoViewIfNeeded({ timeoutMs: 60000, maxSwipes: 12 });
  await expect(leftEnd, "leftEnd").toBeVisible();
  await expect(right.locator({ text: "Repeated row 0" }), "rightStart").toBeVisible();
  const rightEnd = right.locator({ text: "Repeated row 20" });
  await rightEnd.scrollIntoViewIfNeeded({ container: right, timeoutMs: 60000, maxSwipes: 12 });
  await expect(rightEnd, "rightEnd").toBeVisible();
  await expect(leftEnd, "leftStillEnd").toBeVisible();
  const leftStart = left.locator({ text: "Repeated row 0" });
  await leftStart.scrollIntoViewIfNeeded({ direction: "down", timeoutMs: 60000, maxSwipes: 12 });
  await expect(leftStart, "leftStart").toBeVisible();
  await expect(rightEnd, "rightStillEnd").toBeVisible();
});

test("弹窗确认后回读结果与底层页面状态", { recovery: { max: 1, baseline: "beforeEach" }, requires: { confirm: "ui", result: "ui", counterUnchanged: "ui" } }, async context => {
  const opener = control(context, "vilox-open-dialog");
  await opener.scrollIntoViewIfNeeded({ timeoutMs: 20000 });
  await opener.click();
  const confirm = context.ui.locator({ text: "Confirm" });
  await expect(confirm, "confirm").toBeVisible();
  await confirm.click();
  await expect(control(context, "vilox-dialog-result"), "result").toHaveText("Dialog confirmations: 1");
  await expect(control(context, "vilox-counter"), "counterUnchanged").toHaveText("Tap count: 0");
});

test("输入按键和 Locator 读取", {
  recovery: { max: 1, baseline: "beforeEach" }, requires: { text: "ui", readback: "value", enabled: "value", focused: "value", keyboard: "value", foreground: "value", geometry: "value", image: "value", cleared: "value" },
}, async context => {
  const input = control(context, "vilox-input");
  // A keyboard assertion needs the user interaction that opens the IME;
  // setting input focus or text alone does not promise a visible keyboard.
  await input.click();
  await input.fill("ViloxX");
  await context.ui.key("Backspace");
  await expect(input, "text").toHaveText("Vilox");
  await expect(await input.inputValue(), "readback").toEqual("Vilox");
  await expect(await input.isEnabled(), "enabled").toEqual(true);
  await expect(await input.isFocused(), "focused").toEqual(true);
  // Native text completion does not settle the system keyboard's presentation.
  // Wait explicitly here; keyboardVisible() remains a one-shot native read.
  await context.agent.waitFor(observation => {
    const state = observation as { keyboardVisible?: boolean };
    return state.keyboardVisible === true ? state : false;
  }, { timeoutMs: 10000 });
  await expect(await context.ui.keyboardVisible(), "keyboard").toEqual(true);
  const observation = await context.ui.observe() as { appContext: string };
  await expect(observation.appContext, "foreground").toEqual("dev.vilox.demo");
  const box = await input.boundingBox();
  await expect(!!box && box.width > 0, "geometry").toEqual(true);
  const image = await input.screenshot();
  await expect(image.byteLength > 24, "image").toEqual(true);
  await context.testInfo.attach("input-element", { contentType: "image/png", body: image });
  await input.clear();
  await expect(await input.inputValue(), "cleared").toEqual("");
});

test("键盘状态与收起", { recovery: { max: 1, baseline: "beforeEach" }, requires: { shown: "value", hidden: "value", foreground: "value", text: "ui", submitted: "ui" } }, async context => {
  const input = control(context, "vilox-input");
  await input.fill("keyboard");
  if (!await context.ui.keyboardVisible()) await input.click();
  await expect(await context.ui.keyboardVisible(), "shown").toEqual(true);
  await control(context, "vilox-submit").click();
  // Button completion precedes the system keyboard's window transition. Require
  // an observed false; missing metadata never counts as a hidden keyboard.
  const hidden = await context.agent.waitFor(observation => {
    const state = observation as { keyboardVisible?: boolean };
    return state.keyboardVisible === false ? state : false;
  }, { timeoutMs: 10000 });
  await expect(hidden.keyboardVisible, "hidden").toEqual(false);
  const observation = await context.ui.observe() as { appContext: string };
  await expect(observation.appContext, "foreground").toEqual("dev.vilox.demo");
  await expect(input, "text").toHaveText("keyboard");
  await expect(control(context, "vilox-submitted"), "submitted").toHaveText("Submitted: keyboard");
});

test("横向容器可往返定位", { recovery: { max: 1, baseline: "beforeEach" }, requires: { end: "ui", start: "ui" } }, async context => {
  await control(context, "vilox-open-lists").click();
  const pane = control(context, "vilox-horizontal");
  await pane.scrollIntoViewIfNeeded({ timeoutMs: 30000 });
  const end = pane.locator({ text: "Horizontal page 3" });
  await end.scrollIntoViewIfNeeded({ direction: "left", timeoutMs: 30000 });
  await expect(end, "end").toBeVisible();
  const start = pane.locator({ text: "Horizontal page 0" });
  await start.scrollIntoViewIfNeeded({ direction: "right", timeoutMs: 30000 });
  await expect(start, "start").toBeVisible();
});

test("拖动绑定源与目标元素", { recovery: { max: 1, baseline: "beforeEach" }, requires: { drop: "ui" } }, async context => {
  await control(context, "vilox-open-lists").click();
  const source = control(context, "vilox-drag-source");
  await source.scrollIntoViewIfNeeded({ container: control(context, "vilox-nested-page"), timeoutMs: 30000 });
  const target = control(context, "vilox-drag-target");
  await target.scrollIntoViewIfNeeded({ container: control(context, "vilox-nested-page"), timeoutMs: 30000 });
  await source.dragTo(target);
  await expect(control(context, "vilox-drag-result"), "drop").toHaveText("Drop count: 1");
});

test("双指缩放", {
  recovery: { max: 1, baseline: "beforeEach" }, requires: { pinch: "ui" },
}, async context => {
  await control(context, "vilox-open-lists").click();
  const pad = control(context, "vilox-gesture-pad");
  await pad.scrollIntoViewIfNeeded({ timeoutMs: 30000 });
  await pad.pinch(1.8, { durationMs: 800 });
  await expect(control(context, "vilox-pinch-result"), "pinch").toHaveText("Pinch count: 1");
});

test("勾选设置可重复执行且原生状态准确", {
  recovery: { max: 1, baseline: "beforeEach" }, requires: { count: "value", initial: "ui", checked: "ui", unchecked: "ui" },
}, async context => {
  const toggle = control(context, "vilox-toggle");
  await toggle.scrollIntoViewIfNeeded({ timeoutMs: 30000 });
  await expect(await toggle.count(), "count").toEqual(1);
  await expect(toggle, "initial").not.toBeChecked();
  await toggle.check(); await toggle.check();
  await expect(toggle, "checked").toBeChecked();
  await toggle.uncheck(); await toggle.uncheck();
  await expect(toggle, "unchecked").not.toBeChecked();
});

test("后台切回保留 App 状态", { recovery: { max: 1, baseline: "beforeEach" }, requires: { restored: "ui" } }, async context => {
  await control(context, "vilox-counter").click();
  await context.app.background(1000);
  await expect(control(context, "vilox-counter"), "restored").toHaveText("Tap count: 1");
});

test("输入保留占位文本同值、完整长值和追加语义", {
  platforms: ["android", "ios", "harmony"],
  recovery: { max: 1, baseline: "beforeEach" }, requires: { placeholder: "value", placeholderText: "ui", long: "value", appended: "value", cleared: "value" },
}, async context => {
  const input = control(context, "vilox-input");
  const placeholder = "Enter test text";
  await input.fill(placeholder);
  await expect(await input.inputValue(), "placeholder").toEqual(placeholder);
  await expect(input, "placeholderText").toHaveText(placeholder);

  // A unique tail exposes prefix-only or commonly truncated input readbacks.
  // This ASCII value needs about 11 seconds even at 60 characters per second.
  const longValue = "0123456789".repeat(64) + "-vilox-long-tail-7c91";
  await input.fill(longValue);
  await expect(await input.inputValue(), "long").toEqual(longValue);
  const suffix = "-append-58d2";
  await input.type(suffix);
  await expect(await input.inputValue(), "appended").toEqual(longValue + suffix);
  await input.clear();
  await expect(await input.inputValue(), "cleared").toEqual("");
});
