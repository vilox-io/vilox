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
