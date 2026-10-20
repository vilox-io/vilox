import { expect, test } from "@vilox/wright";

// Search is a project profile example. The engine owns the proxy and gRPC
// transport; the case only declares the business intent and deterministic
// observations that must be true on each selected platform variant.
test(
  "搜索空结果展示与 SearchAll 命中",
  {
    requires: {
      空结果空态: { source: "ui", required: true, sourceStrength: "platform-tree" },
      SearchAll: { source: "network", required: true, sourceStrength: "route-only" },
    },
    network: { scope: "search-empty" },
  },
  async ({ app, ui, net }) => {
    await app.launch();
    await ui.wait({ id: "search-input" });
    await ui.tap({ id: "search-submit" });
    await expect.ui("空结果空态", { id: "empty-state" }).toBeVisible();
    await net.expectHit("SearchAll", { rule: "search-all-empty", within: "10s" });
  },
);
