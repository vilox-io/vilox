# Fast execution and evidence collection

Use the current conversation for decisions. Known steps execute locally with
`vela_batch`; do not start another model or a hidden verifier to speed them up.
Keep the existing task claim, selected App build, frozen checks and Mock rules.

## Semantic paths

Batch known navigation with exact observed selectors and `wait_for` readiness
conditions. An action already returns its new observation; use it before asking
for another screenshot. `vela_act` now projects its standalone receipt to the
same semantic view as `vela_observe`. Full evidence remains archived.

Intermediate batch observations can be deferred until the next required read;
native target checks, proxy ownership, cancellation and unknown-result guards
remain active. A fresh observation immediately followed by a `check` is reused
when it meets that check's evidence needs and is at most one second old. Set
`reuseObservation:false` on the check step to explicitly recapture.

## Repeated visual targets on Android

Prefer **one `vela_batch` call** with `visualTargets` after inspecting the current
run's screenshot. Each target is `{name,observationId,x,y,searchRadiusPx?}`;
use its `name` as `anchorId` in that request's visual steps. The server validates
the entire recipe (at most 12 steps, frozen check IDs, aliases and finish wait)
before reading/preparing any target. It then captures one fresh image, checks
App/geometry/rotation and exact local pixels for every target, records anchors,
and executes under one session owner. Read `preparedVisualTargets` for their
real anchor IDs and `targetPreparationMs` for the preparation cost.

The reference must still be the current held observation of this same run.
It may be older than 30 seconds because this path requires a fresh matching
image before registration. A different current observation, recovery, missing
rotation, changed pixels or ambiguous bounded match stops before dispatch.
This does not permit cross-run templates or unreviewed coordinates. The native
fresh-pixel guard still runs for every tap.

For example, when the frozen case permits Android Back to close the panel:

```json
{
  "runId": "CURRENT_RUN",
  "visualTargets": [
    {"name":"link","observationId":"CURRENT_REVIEWED_OBSERVATION","x":0.5,"y":0.25}
  ],
  "continueOnVisualReview": true,
  "finish": true,
  "steps": [
    {"type":"tap_visual","anchorId":"link"},
    {"type":"check","checkId":"EXACT_FROZEN_OPENED_CHECK"},
    {"type":"back"},
    {"type":"wait_for_visual","anchorId":"link","timeoutMs":3000},
    {"type":"check","checkId":"EXACT_FROZEN_RETURNED_CHECK"},
    {"type":"tap_visual","anchorId":"link"},
    {"type":"check","checkId":"EXACT_FROZEN_REOPENED_CHECK"},
    {"type":"back"},
    {"type":"wait_for_visual","anchorId":"link","timeoutMs":3000}
  ]
}
```

These coordinates and IDs are illustrative; select the actual target from the
reviewed screenshot. A matching link patch is not proof that the whole panel
closed: retain the frozen returned screenshot/check and page-specific readiness
requirements. When X close is required, use its observed unique selector or
same-run visual anchor. If the first opening reveals a new target, pause once
to inspect it, then batch the remaining known segment. Never substitute Back
for X or omit a content-readiness wait required by the case.

Use the configured CLI's `call session.batch --file PLAN.json` for the same
request. Save/reuse the known recipe shape; change only its current run/reference,
explicit targets and frozen check IDs. Do not write a new Python/PIL click
wrapper or split target registration and batch submission into model rounds.
Checkpoint `evidenceIds` already identify the captured images; inspect those
instead of issuing a redundant screenshot after every check.

The separate registration API remains available when needed.

## 评论蓝链广告 / 蓝链广告

For an Android Bilibili run, use the Bilibili profile's `vela_blue_link_cycle`
once the link, close method and page readiness are known. The same configured
CLI accepts `call session.batch --file PLAN.json` with `blueLinkCycle` instead
of free `steps`/`visualTargets`. This built-in recipe always emits eleven steps:
open, wait, opened check, close, wait, returned check, reopen, wait, reopened
check, close, wait. It retains all three frozen checks, final checks and the
original batch's guards; it does not create another session or model.

```json
{
  "runId": "CURRENT_RUN",
  "finish": true,
  "continueOnVisualReview": true,
  "blueLinkCycle": {
    "scene": "comment_blue_link_ad",
    "link": {"type":"tap_visual","target":{"observationId":"CURRENT_REVIEWED_OBSERVATION","x":0.5,"y":0.25}},
    "close": {"type":"tap","selector":{"description":"EXACT_OBSERVED_CLOSE_CONTROL"}},
    "readiness": {
      "opened": {"type":"wait_for","selector":{"text":"EXACT_PANEL_CONTENT"}},
      "returned": {"type":"wait_for_visual","target":{"observationId":"CURRENT_REVIEWED_OBSERVATION","x":0.5,"y":0.75},"timeoutMs":3000},
      "reopened": {"type":"wait_for","selector":{"text":"EXACT_REOPENED_PANEL_CONTENT"}}
    },
    "checks": {"opened":"EXACT_FROZEN_OPENED_CHECK","returned":"EXACT_FROZEN_RETURNED_CHECK","reopened":"EXACT_FROZEN_REOPENED_CHECK"}
  }
}
```

These are placeholders, including coordinates. `scene:"blue_link_ad"` uses the
same known cycle for a Bilibili blue-link ad outside the comment scene; it does
not extend that run's allowed Apps or automatically choose a navigation path.
The link may also be an exact semantic `tap` or an existing same-run
`tap_visual` anchor. Open/reopen readiness uses an observed semantic condition
or an existing same-run visual anchor. Returned readiness uses either, or a
separate region selected from the current held screenshot before opening.

Choose a restored-page region the panel actually covers, such as the comment
input area. The recipe refuses directly using the same link selector, anchor
or reference point as return readiness. This reduces premature screenshots
during close animation, but a local region still cannot prove whole-panel
closure; inspect the returned frozen screenshot. Unknown regions or content
must be inspected first, not guessed. The explicit close action may be Back
only when allowed by the source; the recipe never substitutes it for an X.
If the close control is new, inspect the first opening and bind its exact
selector or same-run anchor before invoking the known cycle. Do not save raw
coordinates/anchors across runs or treat a recipe receipt as an accepted replay.

Read `recipe`, `preparedVisualTargets`, `targetPreparationMs`,
`pendingReviewCheckIds` and each frozen check's `evidenceIds` from the response.
Preserve every blocked attempt and pending verdict; successful execution is
not CMP/native parity or business acceptance.

For a link/button missing from the semantic tree:

1. Capture `vela_observe` with `screenshot:true,tree:false` and inspect its image.
2. Select the target from that image, then call `vela_remember_visual_target`
   with the current `observationId` and normalized `x,y` in `target`.
3. Use its `anchorId` in `{type:"tap_visual",anchorId:"..."}`. Before every tap
   the batch captures a new image and checks the original App, screen geometry,
   rotation and exact local pixels. The native pixel guard still runs.
4. `{type:"wait_for_visual",anchorId:"...",timeoutMs:3000}` waits inside a bounded
   budget for that recorded target to appear at its original location.

References default to a fixed position within one run. Movement, animation or
changed content can invalidate them. For a known target that may shift, explicitly
set `searchRadiusPx` on `vela_remember_visual_target` to 1..256 screen pixels.
It searches at most that distance along each axis for one exact translated
97x97 pixel patch in a fresh screenshot. The reference must be unique in that
area and fully inside the image. Multiple matches, changed pixels, App/geometry/
rotation changes or movement outside the budget stop. This is bounded exact
template search, not OCR, semantic identification or scale-tolerant recognition.
The tap uses the newly located coordinates and current observation; the native
fresh-pixel guard still runs. Relocations are archived as `visual_target_relocated`.
On mismatch, observe and locate again; do not guess coordinates or relax checks.
A reference requires an explicit display rotation; missing or ambiguous state
blocks recording. References cannot cross devices, runs, builds or explicit device recovery, and
cannot be saved as verified replay steps. Semantic selectors remain preferable
when they can reliably identify a target.

## Collect visual checkpoints without claiming acceptance

For an external run, `continueOnVisualReview:true` lets a batch continue after
an external visual check has captured valid evidence and returned
`inconclusive,reviewRequired:true`. It does not continue after a failed/blocked
check, missing evidence or an uncertain action result. The default still pauses.

For example, after both the link and close button have been observed and
recorded in this run:

```json
{
  "runId": "CURRENT_RUN",
  "continueOnVisualReview": true,
  "steps": [
    {"type":"tap_visual","anchorId":"LINK_ANCHOR"},
    {"type":"check","checkId":"EXACT_FROZEN_OPENED_CHECK"},
    {"type":"tap_visual","anchorId":"CLOSE_ANCHOR"},
    {"type":"tap_visual","anchorId":"LINK_ANCHOR"},
    {"type":"check","checkId":"EXACT_FROZEN_REOPENED_CHECK"},
    {"type":"tap_visual","anchorId":"CLOSE_ANCHOR"}
  ]
}
```

Read `pendingReviewCheckIds` and each check's frozen evidence. A batch status of
`completed` describes execution; pending checks and the final run remain
inconclusive. Do not overwrite them with an injected passing verdict.

For screenshot-only evidence inside a batch use
`{type:"observe",screenshot:true,tree:false}`. `open_url` is also supported in
batches using the same guarded App context as standalone URL navigation.

## Closed helper transport

`treeErrorCode:HELPER_CONNECTION_CLOSED` stops semantic waits immediately. The
reader retains the failure until explicit device recovery instead of repeatedly
requesting a broken socket. Recover the owned connection, inspect the current
page and the interrupted action's effect, then record fresh visual references.
Recovery never replays a click. Pixel-only evidence still has its own explicit
observation path; it must not be presented as proof of a healthy semantic tree.

## Measure the real cost

Use saved `batch_step_completed.elapsedMs`, dispatched `action.timings.actionMs`
and `observation.timings` to separate local execution from time between requests.
Gaps between archived events include host decision/tool time; they are not proven
model inference time. Prefer one batch for the next known segment, then inspect
its returned observation and frozen checkpoint evidence once. A smaller response
or faster PNG pixel guard is only one part of the full test duration.

Collect logs through Vela's bounded snapshot/follow API with explicit timeout
and byte/entry budgets. A foreground `adb logcat` without a stopping condition
can block the whole verification turn indefinitely; do not use it for evidence
collection. A follow capture must reserve time for process cleanup as well.

`scripts/bench-visual-guard.mjs` compares the pixel guard on an explicit manifest
of saved PNG evidence and a saved baseline module. It reports CPU p50/p95 and
checks that every result agrees. It does not control the phone or rank frameworks.

## Incremental semantic output

`vela_observe`, `vela_act` and `vela_batch` accept `detail:"changes"` with
`baseObservationId` equal to the observation you currently hold. The configured
CLI `call session.observe/session.act/session.batch` accepts the same fields.
The first response, a mismatched baseline, changed device/App/geometry, or
unavailable semantic evidence returns `changes.mode:"full"` and all published
semantic elements. If an incremental response would be larger, it also returns
the full view.

For `changes.mode:"delta"`, start from that exact baseline, delete the IDs in
`changes.removedFromViewElementIds`, replace/add the returned `elements`, then
order them by `changes.elementOrder`. Use the **new** observation ID for actions.
These are changes in the published view; an element omitted from a partial tree
does not prove it disappeared from the App. A new screenshot still needs visual
inspection even when `publishedElementsChanged:false`. Full original trees,
screenshots and observations remain archived, and verdicts are unaffected.

Within a batch, a target wait may reuse a one-second-old or newer owned tree
as its first read only when no action's observation is pending. An actionable
target still requires a new stable read and the native pre-dispatch guard.
Expired/future timestamps, screenshot-only evidence, tree errors and recovery
requirements do not provide a reusable starting tree. A deferred action forces
the next target wait to read its post-action state.
