# Android Compose dynamic-freshness fixture

Status: diagnostic fixture and producer-side oracle. It is not a production Vela/helper/SDK change, a general accessibility freshness guarantee, or an acceptance result for a cache policy.

## Build pins and reproducible build

The fixture lives in `android-compose-demo/`. Its current pins are:

| Component | Pin |
|---|---:|
| Gradle | 8.13 (verified project-local distribution/cache) |
| Android Gradle Plugin | 8.10.0 |
| Kotlin Android and Compose compiler plugins | 2.2.21 |
| Compose UI and Foundation | 1.11.0 |
| `androidx.activity:activity-compose` | 1.12.1 |
| Compile SDK | 36 |
| Minimum / target SDK | 26 / 35 |
| Java source/target and Kotlin bytecode | 17 |

From the repository root, build offline with the already-cached Gradle and Maven artifacts:

```sh
node scripts/build-compose-demo.mjs --offline
```

The script assembles and inspects the debug APK, writes `bin/vela-compose-demo.apk`, and writes its source hash manifest to `bin/vela-compose-demo.json`. The script itself pins Gradle 8.13; the Compose demo Gradle files pin the other versions listed above. The manifest is a hash of the script and the Compose-demo project inputs, not a claim about emulator-installed bytes.

## Launch, endpoint, and controls

Before installation or testing, verify that the selected ADB target is a QEMU/emulator instance and confirm its identity. The examples below explicitly select `emulator-5560`; substitute only another authorized simulator. This does not imply approval to use a physical device.

Launch the Activity with:

```sh
adb -s emulator-5560 shell am start -n dev.vela.demo.compose/.MainActivity
```

Independent producer truth is available through the exported, read-only ContentProvider at:

```text
content://dev.vela.demo.compose.truth/state
```

For example, a shell with the Android `DUMP` permission can read the JSON column with:

```sh
adb -s emulator-5560 shell content query --uri content://dev.vela.demo.compose.truth/state --projection json
```

The manifest requires `android.permission.DUMP` to read and write the provider. Only the `json` projection and the `/state` URI are accepted; query filters/commands and provider mutations are rejected. Reads return an immutable JSON string atomically published by the fixture. The endpoint neither reads nor infers Accessibility/Vela tree contents.

Stable Compose test/resource tags are:

- `control-reset`
- `control-replace`
- `control-remove-row-02`
- `control-move-row-01`
- `control-open-dialog`
- `fixture-lazy-column`
- `fixture-row-00` through `fixture-row-17` (the prefix is `fixture-` plus the row ID)
- `dialog-title`
- `dialog-close`

The labels and identities are intentionally stable: the fixture contains rows `row-00` … `row-17`; Remove targets `row-02`, Move targets `row-01`, and the standard Compose dialog has title “Freshness fixture dialog — epoch N”. The existing buttons/semantics are retained for the parent collector.

## Producer truth and readiness contract

`FixtureState` is the Activity-local model of intended data, interactions, and Compose observations. It publishes serialized snapshots through an `AtomicReference`; the provider is a separate shell-readable observation path. The `protocol` is `vela.compose.truth.v1`. Activity instance identity, wall-clock timestamps, and `SystemClock.elapsedRealtimeNanos()` timestamps are provided so an observer can detect Activity replacement and compare events from this process. Mutable fixture state and publication stay on the main thread.

`intendedRows` is the intended model. `actualComposedRows` describes active row identities known to composition/layout callbacks; it can deliberately contain old or partially updated information while a revision is pending. `visibleRows` is the subset with positive-area intersection against the latest measured LazyColumn viewport. A row is not called ready merely because one current row or a post-composition frame exists.

For a non-loading data revision, the one-time render commit requires:

1. the matching screen composition side effect, a measured list viewport, and non-placeholder intended rows for the revision;
2. every active row record whose last measured bounds intersect the LazyColumn viewport to match the current intended row (identity, text, generation, placeholder flag, and data revision), have a current layout revision/sequence and positive clipped geometry, and have a completed draw callback for that same data revision and layout sequence;
3. pending move and removal checks to pass. In particular, an old visible row record cannot be omitted from the candidate set because its row data/layout is stale, and a removed row must be disposed before its pending removal can commit.

A `drawWithContent` callback calls `drawContent()` first, then captures an elapsed-realtime timestamp and queues evidence processing on the main thread. Layout placement has its own monotonic sequence. A queued draw older than the recorded layout is rejected. Composition, row placement, draw completion, viewport placement, and row disposal all cause readiness to be reevaluated; the first frame-clock callback is not a one-shot readiness gate. Loading placeholders never commit. A data revision commits at most once, and its first-commit timestamps/visible-row evidence remain stable on later redraws.

The evidence means **completed Compose row draw callbacks after `drawContent()`**. It does not prove that pixels were presented by SurfaceFlinger, visible to a human, unobscured, or captured in a screenshot. `frameTimeNanos` is descriptive frame-clock information only. This is intentionally not a screenshot/presentation architecture.

## Coordinates, clipping, and occlusion

`boundsInComposeRootPx` uses physical pixels in the Activity Compose root, whose origin is its top-left. `listViewport` is the measured LazyColumn rectangle in the same coordinate space. `clippedBoundsInListViewportPx` is the positive-area intersection of those rectangles; `visibleFractionWithinListViewport` is the clipped area divided by the measured row area. A row touching only an edge is not geometrically visible.

Root-local coordinates are not screen coordinates. The parent’s API-33 emulator observation found a 128 px vertical root-to-screen offset for that window (`screenY = rootY + 128 px` in that observation). Insets, display, and window configuration can change the offset; measure it for each environment rather than hard-code it. Clipping here is specifically against the LazyColumn viewport, not the whole screen or system bars.

The standard Compose `Dialog` is a separate window. Underlying LazyColumn rows may remain composed, laid out, geometrically visible within their list viewport, and drawable while the dialog is open. That evidence is not an “unoccluded” assertion. The `dialog` object reports requested/composed/open state and composition/disposal times separately; the fixture does not subtract dialog bounds from list geometry. Accessibility tree membership and screenshot pixels are separate measurements.

## Lifecycle and measurement scopes

- **Activity scope:** a fresh `activityInstanceId`, Activity start wall time and elapsed-realtime timestamp; Activity recreation creates a new producer instance.
- **Intended-data scope:** epoch, scheduled/current generation, data revision, intended rows, loading/ready phase, action counts, and action/schedule timestamps. Replace, reset, move, and remove mutate this model; loading is never render-ready.
- **Composition scope:** `lastCompositionApplied` records the revision and side-effect observation time. It does not imply layout, draw, accessibility-node refresh, or presentation.
- **Row identity/composition scope:** LazyColumn keys remain the stable row IDs. `DisposableEffect(row.id)` removes the active record on disposal and records `lastDisposedRow`; disposal is not inferred from absence in a partial visible set.
- **Layout/geometry scope:** row `onPlaced` observations record root-local bounds, `layoutRevision`, per-placement `layoutSequence`, and elapsed observation time. Viewport `onGloballyPositioned` observations define the clipping rectangle. Geometry values are Compose layout measurements, not Accessibility bounds.
- **Draw scope:** each row’s draw callback contributes `drawRevision`, associated layout revision/sequence, and elapsed callback-completion time. Draw evidence is scoped to the last measured layout and does not assert display presentation.
- **Dialog scope:** the dialog’s Compose lifecycle is recorded independently; it does not change the geometric visibility definition for list rows.
- **Provider scope:** a query atomically returns the last serialized truth snapshot without triggering a UI read, waiting for idle, reading Accessibility, clearing an Android node cache, or interacting with Vela.
- **Native snapshot RPC scope:** wall time includes that RPC's transport, waits/quiescence, and traversal, but excludes any separately issued oracle query.
- **Action-to-first-matching-postcommit-snapshot scope:** timing starts immediately before action dispatch and ends when the first matching post-commit snapshot read returns. That returned snapshot is retrospectively validated against the independent oracle; the oracle query is a separate measurement and is not part of this action-to-read interval.
- **Full diagnostic scope:** includes the fixed 16-read burst plus the separate oracle query. It is not minimal operation time.
- **Public CLI process scope:** wall time includes process startup and public execution, but excludes separately issued raw oracle queries unless explicitly stated.
- **App commit clock:** schedule-to-commit and other app-side durations use the app's elapsed clock and are reported separately from host wall-time measurements. Screenshots are excluded from these timings unless explicitly stated.

Do not compare a roughly 3 ms static provider/tree read with action or task latency. All cross-event elapsed timestamps use `SystemClock.elapsedRealtimeNanos()`. Wall-clock timestamps are descriptive and must not be subtracted from elapsed-realtime values. Frame-clock values are reported separately, not treated as interchangeable proof of a completed draw.

## Why this diagnostic exists and source-version scope

Upstream mobilecli’s `UiTreeSerializer.dump` clears the framework node cache before a dump. Its source comment describes a Compose placeholder/content race in which stale nodes can be re-cached after invalidation. The exact reviewed source pin is [`mobilecli` `03be42d41fb8173203498222f24325073fcdf04a`](https://github.com/mobile-next/mobilecli/blob/03be42d41fb8173203498222f24325073fcdf04a/agents/android/java/UiTreeSerializer.java). This is a cached source snapshot/reference pin, **not a claim that it is mobilecli’s latest revision**. The fixture supplies an independent same-window Compose truth source to help test dynamic acquisition; it neither copies mobilecli’s acquisition policy nor proves that cache clearing is correct or faster for Vela.

## Preliminary evidence and limits

The parent’s earlier, pre-repair runs were preliminary: four ABBA replacement runs collected 64 reads, and mutation checks reported 31 passing checks across controls, movement/removal, dialog, and scrolling. Those runs used the prior frame/partial-visible readiness oracle, so they are not validation of the draw-state repair and are not full freshness benchmarks. Preserve them as older-oracle history; they are not overwritten by the final fixture evidence.

Final draw-repair fixture evidence: the unchanged build pins are Compose 1.11.0 and Kotlin 2.2.21 (with the other pins above unchanged); the APK SHA-256 is `4d00bedd9e1519636850995b8270b902ecc596cc08c141d68ce80d4876844a71`. The parent dynamic-final run reported 4 ABBA replacements, 64 reads, 55 eligible post-commit reads, 0 mismatches, and stable first commit. The independent oracle query took about 900 ms and is excluded from native RPC wall time. This is fixture/API-33 emulator evidence only: it establishes neither a cache-policy winner nor a universal pass. Public CLI final acceptance and parent review final acceptance remain pending. No broad-suite result, universal performance claim, or SurfaceFlinger presentation guarantee is asserted here.
