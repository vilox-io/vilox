import { createRoot } from "react-dom/client";
import "../../src/style.css";
import CasesPage from "../../src/features/Cases";
import { StudioContext } from "../../src/StudioContext";

const paths = {
  first: "cases/ad/pause-free.vilox.ts",
  second: "cases/search/history.vilox.ts",
  third: "cases/feed/like.vilox.ts",
};

const source = `import { test, expect } from '@vilox/test';

test('暂停广告 0 元隐藏按钮', { platforms: ['android', 'ios', 'harmony'] }, async context => {
  await context.ui.locator({ id: 'lab-nav-ad' }).click({});
  await context.ui.locator({ id: 'pause-ad-free' }).type('0', { replace: true });
  await expect(context.ui.locator({ id: 'pause-ad-buy' }), 'buy').toBeHidden();
});
`;

const steps = [
  { index: 0, operation: "click", target: "lab-nav-ad", params: { selector: { id: "lab-nav-ad" } } },
  { index: 1, operation: "type", target: "pause-ad-free", params: { selector: { id: "pause-ad-free" }, text: "0", replace: true } },
  { index: 2, operation: "assert", target: "pause-ad-buy", params: { selector: { id: "pause-ad-buy" }, condition: "visible", obligationId: "buy" } },
];

const caseList = [
  { path: paths.first, title: "暂停广告 0 元隐藏按钮", platforms: ["android", "ios", "harmony"], verified: true, lastRunId: "run-20261203-101500" },
  { path: paths.second, title: "搜索历史清空", platforms: ["android", "ios"], verified: false, lastRunId: "run-20261202-183000" },
  { path: paths.third, title: "Feed 点赞循环", platforms: ["android"], verified: false },
];

const details: Record<string, unknown> = {
  [paths.first]: { path: paths.first, source, steps, editable: true },
  [paths.second]: {
    path: paths.second,
    source: "import { test } from '@vilox/test';\n\ntest('搜索历史清空', { platforms: ['android', 'ios'] }, async context => {\n  await context.ui.locator({ id: 'search-clear' }).click({});\n});\n",
    steps: [
      { index: 0, operation: "click", target: "context.ui.locator({\"id\":\"search-clear\"})", params: {} },
    ],
    editable: true,
  },
  [paths.third]: {
    path: paths.third,
    source: "import { test } from '@vilox/test';\n\ntest('Feed 点赞循环', { platforms: ['android'] }, async context => {\n  for (const item of [1, 2, 3]) await context.ui.locator({ id: `like-${item}` }).click({});\n});\n",
    editable: false,
  },
};

window.fetch = async (input, init) => {
  if (String(input) !== "/__vilox/rpc") return new Response("not found", { status: 404 });
  const request = JSON.parse(String(init?.body ?? "{}")) as { method?: string; params?: { path?: string } };
  let result: unknown = null;
  if (request.method === "case.list") result = caseList;
  else if (request.method === "case.read") result = details[request.params?.path ?? ""] ?? null;
  else if (request.method === "case.check") result = { ok: false, errors: [{ line: 4, message: "找不到 locator 的 timeout 选项。" }] };
  else if (request.method === "case.save") result = details[request.params?.path ?? ""];
  else if (request.method === "case.qualify" || request.method === "run.start") result = { runId: "run-20261203-111500" };
  else if (request.method === "context.search") result = [];
  else if (request.method === "task.plan") result = {
    id: "task-1",
    title: "调整暂停广告断言",
    status: "planned",
    points: [{ id: "p1", text: "补充隐藏按钮检查", basis: { type: "requirement", ref: "tapd#123" }, cases: [paths.first], new: false, mocks: [] }],
  };
  else if (request.method === "run.get") {
    result = {
      run: { runId: "run-20261203-101500", status: "failed", startedAt: "2026-12-03T10:15:00Z", finishedAt: "2026-12-03T10:16:04Z" },
      result: [
        { caseId: paths.first, deviceId: "android-1", cellId: "android-1", status: "failed", failedStep: 2 },
        { caseId: paths.first, deviceId: "ios-1", cellId: "ios-1", status: "passed" },
      ],
    };
  }
  return new Response(JSON.stringify({ result }), { status: 200, headers: { "Content-Type": "application/json" } });
};

const controller = {
  connection: "online",
  online: true,
  busy: false,
  error: "",
  setError: () => undefined,
  notice: "",
  setNotice: () => undefined,
  perform: async <T,>(work: () => Promise<T>) => work(),
  reconnect: () => undefined,
  startLocalEngine: async () => undefined,
  workspaces: [{ workspaceId: "w1", name: "Bilibili", root: "/tmp/bilibili" }],
  workspace: "w1",
  workspaceInfo: { workspaceId: "w1", name: "Bilibili", root: "/tmp/bilibili" },
  chooseWorkspace: () => undefined,
  createWorkspace: async () => undefined,
  refreshWorkspaces: async () => undefined,
  refresh: async () => undefined,
  devices: [
    { deviceId: "android-1", name: "Pixel 9", platform: "android", kind: "physical", connection: "usb", osVersion: "16", state: "idle" },
    { deviceId: "ios-1", name: "iPhone 17 Pro", platform: "ios", kind: "simulator", connection: "local", osVersion: "26.0", state: "idle" },
    { deviceId: "harmony-1", name: "Mate 80", platform: "harmony", kind: "physical", connection: "usb", osVersion: "6.0", state: "needsPrepare" },
  ],
  refreshDevices: async () => undefined,
  runs: [],
  refreshRuns: async () => undefined,
  selectedRunId: "",
  openRun: () => undefined,
  page: "cases",
  route: { page: "cases", settingsTab: undefined, workspaceId: "", deviceId: "", runId: "" },
  navigate: () => undefined,
  setPage: () => undefined,
};

createRoot(document.getElementById("root")!).render(
  <StudioContext.Provider value={controller as never}>
    <div className="app">
      <div className="shell">
        <main>
          <div className="shell-main">
            <CasesPage />
          </div>
        </main>
      </div>
    </div>
  </StudioContext.Provider>,
);
