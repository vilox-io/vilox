# Original Vilox Demo validation

The target App remains **Vilox Demo / `dev.vilox.demo`**. Its original source is
restored in `device/android/demo`, `device/ios/Demo`, and `fixtures/harmony`.
`fixtures/cases/demo.vilox.ts` migrates the original
`examples/wright/tests/demo.vilox.ts` inventory from `47ef9d4^` to the current
`@vilox/wright` contract. It does not introduce another validation App or retain
an old device runtime. All native work is admitted and journaled by Engine.

The native definition explicitly selects `demo.vilox.ts`. The same App also
has `home.vilox.ts` and `search.vilox.ts` (six expanded business attempts), and
`hybrid.vilox.ts` (three DOM suites: form, frame/shadow, disabled controls).
Collecting all four files yields 24 registrations; collection and builds do not
establish device acceptance. Each native/Hybrid case terminates and launches
the same App process to restore its in-memory baseline.

Hybrid targets are selected from the actual App's debugger inventory. Their
checks declare `ui` with `sourceStrength: dom-tree`, independently of native
tree checks. Harmony's Demo explicitly opens debug port 9222 and declares it in
the frozen App configuration. Business cases require an explicit proxy route
and the synthetic fixture backend; native and Hybrid cases need no proxy.

For iOS proxy checks, use an explicit reachable backend address, such as the
Mac's current LAN address. On the qualified iOS 27 simulator, URLSession bypasses
loopback origins even with an explicit proxy; both the dictionary and modern
CONNECT configuration exhibited that behavior. A configured listener is not
proof of capture. The business cases require actual matching Flow records,
phone UI readback and independent backend state, so bypass cannot pass a Mock
check. The fixture server supports binding to a concrete LAN address with
`--listen ADDRESS --port 0`; its returned `apiOrigin` must be explicitly allowed
in the selected test workspace. Do not change system proxy or trust settings to
hide a missing flow.

## Original scenario mapping

| # | Original scenario | Current implementation and required readback |
|---|---|---|
| 1 | 输入、提交并读取结果 | `Locator.fill` replaces native input; Echo and Submitted have separate Engine UI obligations. |
| 2 | 计数器可交互 | Native click; counter must read `Tap count: 1`. |
| 3 | 输入可替换和清空 | Two replacement edits and an empty replacement; independent Echo obligations plus native non-sensitive input readback. |
| 4 | 列表末项可滚动定位 | Bounded captured-geometry scrolling to row 11, followed by visibility and text obligations. |
| 5 | 嵌套双列列表按作用域滚动且互不干扰 | Scoped child Locators, left/right forward scrolling and left reverse scrolling; six independent Engine UI obligations preserve sibling state. |
| 6 | 弹窗确认后回读结果与底层页面状态 | Open dialog, locate Confirm, click, verify result and unchanged underlying counter. |
| 7 | 输入按键和 Locator 读取 | Backspace, native text/value/enabled/focused/keyboard/foreground readbacks, positive bounds, real masked element PNG attachment, clear/readback. |
| 8 | 鸿蒙键盘状态与收起 | Harmony-only keyboard shown/readback, native Back, bounded wait for observed hidden state, unchanged foreground App and input text. Missing transition metadata never counts as hidden. |
| 9 | 横向容器可往返定位 | Scoped horizontal end/start Locators with left/right native swipes. |
| 10 | 拖动绑定源与目标元素 | Source and destination coordinates derive from one Observation, one journaled native drag, Drop count readback. |
| 11 | android 双指缩放 | Android-only native pinch bound to a captured element center, Pinch count readback. |
| 12 | ios 双指缩放 | iOS-only native pinch bound to a captured element center, Pinch count readback. |
| 13 | 勾选设置可重复执行且原生状态准确 | Native checked state is required; check/check and uncheck/uncheck each perform at most one necessary click; separate initial/on/off obligations. |
| 14 | 后台切回保留 App 状态 | One journaled background/reactivation operation must preserve counter state. |
| 15 | 输入保留占位文本同值、完整长值和追加语义 | Original input control accepts its placeholder literally, a 660-character value, append and clear, with full native value readback. |

A platform-specific definition is selected through `platforms`; it is not a
skipped test used as proof. The current inventory has 13 applicable cases per
platform: Android and iOS each exclude Harmony's keyboard case and the other
platform's pinch case; Harmony excludes both pinch cases. Capability or native state gaps
must remain visible as unavailable, failed, or unverified; they cannot be
reclassified as success.

## Authority and evidence

- Locator scope remains authoring data. Engine receives atomic selectors and a
  scope chain for fresh waits/assertions. Native clicks/edits receive a node ID
  and the exact Observation ID that resolved the scoped element.
- Scrolling honors native `visible`, viewport and ancestor/container clipping.
  Unknown native visibility does not become visible merely because bounds exist.
- `fill` and `clear` explicitly send `replace: true`; ordinary `ui.type` sends
  `replace: false`. Empty strings are meaningful native edits.
- Checked/focused/keyboard state is read from native observations. Missing
  state remains unknown. Checked setters reject unknown state and read back the
  result after a single click.
- Drag/pinch coordinates derive from one capture. A native uncertain result or
  transport outcome gap fences later local input and is never automatically
  replayed.
- Element screenshots come from Engine's cropped, masked native screenshot.
  A binary attachment carries the original evidence reference and bounds;
  arbitrary or mutated worker bytes cannot become native evidence.
- UI assertions use Engine's `check.ui`. Value obligations explicitly label
  worker-side comparisons as `value`; they do not claim independent UI proof.

## Verification boundaries

Worker unit checks cover scope, clipping, replacement semantics, checked-state
idempotence and unknown state, exact capture binding, gesture payloads, input
fencing, screenshot attachment provenance, and successful collection of the
original 14 definitions plus the input-value regression through the current SDK.
Collection freezes the source and requirements; it does not execute native inputs.

Actual device acceptance requires a sealed Engine run/report with applicable
case outcomes and native input/evidence records for that platform. Neither a
successful build nor the inventory/unit checks establish device acceptance.
This document does not claim any phone or simulator has passed these cases.
