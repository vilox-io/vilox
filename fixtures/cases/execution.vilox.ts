import { expect, test } from "@vilox/test";

// This extends the original Demo; no executor operation knows these IDs or modes.
const scenarios = [
  ["unrelated_animation", "无关区域持续动画时仍准确点击目标"],
  ["moving_target", "目标移动结束后准确点击且没有提前触发"],
  ["delayed_enabled", "按钮稍后启用时等待实际可交互"],
  ["overlay", "遮挡消失后点击目标且不误点遮挡层"],
] as const;

for (const [scenario, title] of scenarios) {
  test(title, {
    platforms: ["ios"],
    requires: { armed: "value", hits: "ui", blocker: "ui", early: "ui", phase: "ui" },
  }, async context => {
    await context.app.terminate();
    await context.app.launch({ arguments: { VILOX_DEMO_SCENARIO: scenario } });
    await context.ui.locator({ id: "probe-arm" }).click();
    await expect(await context.ui.locator({ id: "probe-phase" }).textContent(), "armed").toEqual("running");
    if (scenario === "overlay") {
      await context.ui.locator({ id: "probe-blocker" }).waitFor({ state: "hidden" });
    }
    const started = performance.now();
    await context.ui.locator({ id: "probe-target" }).click();
    const actionMs = performance.now() - started;
    await expect(context.ui.locator({ id: "probe-hits" }), "hits").toHaveText("Hits: 1");
    await expect(context.ui.locator({ id: "probe-blocker-hits" }), "blocker").toHaveText("Blocker hits: 0");
    await expect(context.ui.locator({ id: "probe-early-hits" }), "early").toHaveText("Early hits: 0");
    await expect(context.ui.locator({ id: "probe-phase" }), "phase")
      .toHaveText(scenario === "unrelated_animation" ? "running" : "ready");
    await context.testInfo.attach("target-action-timing", {
      contentType: "application/json",
      body: JSON.stringify({ scenario, actionMs, boundary: "Locator click including native readiness and completion" }),
    });
  });
}
