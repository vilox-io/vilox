# Execution demand and Harmony input optimization

This change follows the accepted `d97449e` execution pipeline. It reduces work
inside the existing Engine/native contract; it adds no alternate executor,
compatibility adapter, cached input target, retry, or relaxed assertion.

## Read requirements

An action readiness probe reads the selector dependencies and the physical
facts used to compare its target. A snapshot-bound selector still requests all
fields. The final retained observation is unchanged and alone authorizes input.
Scroll probes explicitly include scrollability and keyboard state; collection
probes also include the role/label used in page identity and all requested row
fields. Omitted optional fields remain unknown.

A native condition always consumes visibility, its actual predicate (text or
checked where applicable), and every selector branch, including negative
branches. It no longer requests unrelated editable values or focus attributes.
The check still evaluates fresh native facts and preserves its evidence.

## Harmony operations

The inspected ArkXtest source is pinned at
[`f59296c7`](https://github.com/openharmony/testfwk_arkxtest/tree/f59296c77aac5037a9335c317af58de3a0c22ecb).
`uitest/core/frontend_api_handler.cpp`, `RegisterUiDriverInputText`, performs a
click and a 500ms focus delay, then conditionally moves to the end and waits
another 500ms when `addition` is true. Vilox replacement already completes
select-all/delete and verifies an empty value before insertion. It now requests
`addition: false` for that insertion; actual append retains `addition: true`.
Neither clear nor post-input verification is removed. No SDK wait constant is
patched and no private input API is introduced.

`UiDriver::FindWindow` in `uitest/core/ui_driver.cpp` updates the window inventory
and matches all filter fields. `RetrieveWindow` refreshes that inventory again
for getters. When the expected bundle is already known, the final capture and
input admission therefore match bundle plus focus in one query. Admission
queries run after geometry reads, immediately before dispatch. Discovery still
reads the actual foreground bundle. Rotation, dimensions, target identity,
visibility, enabled state, native-handle binding and cancellation remain checked.

## Acceptance method

Use the existing Android, iOS and Harmony simulators concurrently, the original
24 registered Demo definitions (22 applicable per device), identical config,
assertions, timeouts and zero attempt retries. Record baseline and candidate run
IDs, complete input/check/cleanup results, Engine CPU/RSS, per-device durations
and stage distributions. No builds or host tests overlap measured runs.

Baseline source: `09eab9560a7d2f34444af589879fdd8eee7300beac1160ad3145b2f77631d740`.
Baseline run: `run_fda37a8b3a42487fbed07c885d4b4498`, 66/66 attempts,
210 checks, 397 settled inputs, 441 required closures. Whole-run duration
334.985s; Engine CPU 65.56s, mean 19.53% of one core, peak RSS 158.125MiB.
Raw receipts are in `.checks/execution-speed-20261027/`.

Candidate results and limitations are maintained in `docs/REFACTOR-STATUS.md`.
Passing functional checks alone does not prove a speed improvement. SDK and
transport stage timings are inclusive and must not be added together.

## iOS hierarchy attribute demand: measured and rejected

The current Appium WebDriverAgent source was rechecked at
[`3d6a4e03`](https://github.com/appium/WebDriverAgent/tree/3d6a4e03cdd673e540289c610f7e189f8ffea434).
`XCUIElement+FBUtilities.m` obtains standard snapshots through `snapshotWithError:`
and custom snapshots through the query's unique snapshot. Its descendant binding
uses native identities and explicitly avoids an unrelated stale `lastSnapshot`.
This supports preserving native binding and distinguishing snapshot purposes;
it does not establish a performance result for Vilox's attribute projection.

Vilox's candidate fact reader already omits unused scalar getters, but its
visibility hierarchy still requested the full default attribute set. The
experimental attribute planner mapped candidate fields to SDK logical key paths
before requesting that hierarchy. Structural reads retained element type, identifier,
frame and enabled state; text also required label, value, placeholder, selection
and focus. Checked/placeholder reads retained value and placeholder. The SDK
performed the AX mapping and transport sanitization; the trial supplied no numeric
attribute guesses. Complete retained observations and target input preflight
kept their existing complete plan.

The trial's production function loaded against this Mac's Xcode 27 `XCUIAutomation`
framework requested 9 attributes for ID/visibility, 10 for label/visibility,
12 for text/visibility and 11 for checked/visibility, versus 24 for the complete
plan. This is a local SDK mapping check, not a device timing result. Trial
production-function tests separately checked field dependencies, unknown wire fields,
complete logical Value preservation and invalid SDK mappings.

Both runs used the same existing iOS 27 simulator, identical definition hash,
config, original 24 registered definitions (22 applicable), assertions and
timeouts, with Studio open and no concurrent host builds/tests. Baseline
`run_17b989625b26e426829036c93012461b` took 310.943s; trial
`run_e4a50341bc2ab04091885cb58fdda528` took 308.320s. Both passed 22 attempts,
69 checks and 128 settled inputs, closed 149 resources and had no extra attempts.
The 0.84% wall-time reduction is not an established gain: Runner CPU was
43.40s versus 43.58s and peak RSS 359.45 versus 359.58MiB. Engine mean CPU was
7.49% versus 7.44% of one core, peak RSS 135.09 versus 134.81MiB.

The trial was not retained. Reducing requested attributes did not establish a
useful execution-cost reduction in this comparison, so it does not justify another
native attribute contract. Production source/generated identities and installed runtime,
CLI, plugin and Studio return to the qualified `698e72f` implementation. The
experimental patch, source copies, signed builds, native logs and full comparison
receipts remain in `.checks/ios-attribute-demand-20261027/`. This does not prove
there is no possible benefit in a different workload, or that iOS performance
has reached a limit.
