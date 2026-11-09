# Popular draft Release UI profile

`generate.py` requires one explicit `--ui-profile` in
`vilox.bilibili-popular-ui-profile/v2` format. It covers the entire current
Release UI path. Locale, navigation, swipe viewport, card ancestry, feedback and
VT value channels are declared from original native observations. The generator
has no resource-ID defaults, selector alternatives, automatic locale inference,
or second close-profile path. Existing drafts and profiles remain historical
artifacts; write new authors into a new output directory.

The profile has exactly these root fields:

```json
{
  "format": "vilox.bilibili-popular-ui-profile/v2",
  "profileId": "<reviewed current Release profile ID>",
  "platform": "android",
  "appId": "tv.danmaku.bili",
  "locale": "<explicit actual App locale>",
  "observations": [
    {"path": "home-observation.json", "sha256": "<original byte SHA256>", "observationId": "<home obsId>", "evidenceId": "<home treeRef>"},
    {"path": "popular-observation.json", "sha256": "<original byte SHA256>", "observationId": "<Popular obsId>", "evidenceId": "<Popular treeRef>"},
    {"path": "menu-observation.json", "sha256": "<original byte SHA256>", "observationId": "<menu obsId>", "evidenceId": "<menu treeRef>"}
  ],
  "valueFields": {"cardTitle": "text", "vtValue": "text", "feedbackMenu": "label"},
  "targets": {
    "popularEntry": {"semanticTarget": "popular-entry", "selector": {"text": "热门", "class": "android.widget.TextView", "visible": true}, "observationId": "<home obsId>", "nodeId": "<Popular entry nodeId>"},
    "animationTab": {"semanticTarget": "animation-tab", "selector": {"text": "动画", "class": "android.widget.TextView", "visible": true}, "observationId": "<home obsId>", "nodeId": "<Animation tab nodeId>"},
    "popularViewport": {"semanticTarget": "popular-scroll-viewport", "selector": {"class": "androidx.recyclerview.widget.RecyclerView", "scrollable": true, "visible": true}, "observationId": "<Popular obsId>", "nodeId": "<swipe viewport nodeId>"},
    "card": {"semanticTarget": "original-ad-card", "selector": {"class": "android.view.View", "clickable": true, "visible": true}, "observationId": "<Popular obsId>", "nodeId": "<original card nodeId>"},
    "cardTitle": {"semanticTarget": "original-card-title", "selector": {"class": "android.widget.TextView", "text": "【2021bw】【自由舞台】《与梦盛开》", "visible": true}, "observationId": "<Popular obsId>", "nodeId": "<title nodeId>"},
    "feedbackEntry": {"semanticTarget": "negative-feedback-entry", "selector": {"class": "android.view.View", "label": "更多", "visible": true}, "observationId": "<Popular obsId>", "nodeId": "<entry nodeId>"},
    "feedbackMenu": {"semanticTarget": "original-custom-negative-feedback", "selector": {"class": "android.view.View", "label": "自定义\n负反馈", "visible": true}, "observationId": "<menu obsId>", "nodeId": "<feedback menu nodeId>"},
    "vtValue": {"semanticTarget": "original-card-vt-value", "selector": {"class": "android.widget.TextView", "text": "119观看 · 2021-07-10", "visible": true}, "observationId": "<Popular obsId>", "nodeId": "<original card description nodeId>"}
  },
  "entryInput": {"path": "entry-native-input.json", "sha256": "<original NativeInput byte SHA256>", "inputId": "<original feedback entry inputId>"}
}
```

The example describes the observed Release shape; replace every evidence
placeholder with actual reviewed sources. Selectors are profile data, not
built-in defaults. Observation paths may be absolute or relative to the profile.
Each source must be a canonical complete, settled native Observation with
matching `obsId`, `treeRef` and App. All source Observations share the same
actual device, native session and epoch; an older navigation capture cannot be
mixed into this current capture group. SHA256 binds the original bytes. Captured node IDs anchor evidence and are never runtime selectors.

All eight targets are mandatory. Their exact predicates allow string fields
`id`, `class`, `package`, `role`, `text`, `label`, `placeholder`, `hint` and boolean
state fields `enabled`, `visible`, `clickable`, `checked`, `focused`, `scrollable`,
`selected`, `editable`. Each selector includes `visible: true`, at least one exact
string field, and must match its evidence node using available fields only.
There are no OR, regex, contains, indexes or node-ID predicates.

Navigation entries, viewport and feedback menu must be globally unique in their
respective source trees. The viewport must publish `scrollable: true`. Card,
title, feedback entry and VT prototype must share a complete **hierarchical**
Popular Observation. Exactly one card predicate match contains the exact original
title target, and that card must descend from the unique swipe viewport. Title,
entry and VT prototype predicates must each identify exactly one descendant of
that card. Geometry is never used to infer ancestry.

The viewport is the observed region supplied to native `scrollIntoViewIfNeeded`.
For this Release it is the unique visible, scrollable AndroidX RecyclerView
containing the Compose Popular card. Native scrolling owns the reachable region,
swipe and target guards. The author does not substitute the hidden old GridView,
assume a resource ID, or claim the viewport is the inner Compose list.

`valueFields` explicitly chooses one AX field, `text` or `label`, for each value.
The original title is bound from each case's unchanged fixture title to that
profile field. The VT profile retains the **actually observed** prototype value
`119观看 · 2021-07-10`, matching the original ordinary card fixture. For the vv/vt
case only, its declared field is bound to the unchanged original expectation
`119 · 2021-07-10`. The original vv/vt fixture must still contain that exact
`rightDesc2` and `rightIcon2: 33`. This creates the expected runtime predicate;
it does not rewrite an observation or establish that the expected VT value was
seen. `vtValueBinding` records prototype, expected value, field and original
fixture path/hash. Only the fresh original `original_vt_text` Run check can pass
that business assertion.

The feedback menu's declared value field must equal the original
`自定义\n负反馈` string exactly. The source Python argument, original fixture desc
and current accessible label contain seven code points, including U+000A. JSON
`\n` encodes that newline; literal backslash plus n is a different string.
The old helper used Android `UiSelector().text`; this Release publishes the same
reason in `label`, with empty `text`. The explicit profile chooses `label` and
never normalizes or tries another field.

The original entry qualification must be one applied native Act with App
`tv.danmaku.bili`, `action: {kind: "tap"}` and this exact relation selector:

```json
{
  "kind": "descendant",
  "ancestor": {
    "kind": "filter",
    "locator": "<replace with the profile card predicate object>",
    "has": {"text": "【2021bw】【自由舞台】《与梦盛开》"}
  },
  "locator": "<replace with the profile feedbackEntry predicate object>"
}
```

Here the `has` key uses the explicit `valueFields.cardTitle` channel. Save the
canonical `NativeInput` as `entryInput`. It must have current
`certaintyMode: native_rpc`, `operation: act`, `settlement: settled_ok`, exact
App/target/action payload, and nonpartial completed execution with Act effect
`applied`. Execution request ID and Act action ID equal the original input ID;
both session IDs equal the input session. No optional legacy receipt is consumed.
The menu Observation's `afterInput` equals this input ID; Popular/menu/input share
the same device, session and epoch. Under the same manual hold,
`Authority.Observe` emits the latest owner/device input ID and requires unchanged
input state and no pending input for `afterSettled`. Semantic review establishes
that the original target is the intended negative-feedback affordance.

At runtime the author resolves profile viewport → title-bearing card → title or
feedback entry; the menu target follows the entry. The same original card scopes
the VT value assertion. Current native freshness, ambiguity, window, geometry and
input guards stay authoritative.

```sh
python3 extensions/bilibili/testing/popular/generate.py \
  --migration /absolute/path/to/reviewed-popular-migration.json \
  --decoder-manifest /absolute/path/to/actual-decoder-manifest.json \
  --ui-profile /absolute/path/to/reviewed-complete-release-profile.json \
  --output /absolute/path/to/new-draft-directory
```

Invalid or missing evidence fails before output creation; existing directories
are rejected. The acceptance plan retains all six original cases and their
source revisions, Mock rules, original expectations, exact report counts and
raw Wise field oracle. It records the complete profile, source hashes, selected
value channels and native input link. Author sources remain unaccepted drafts.
The parent can collect only the remaining click/close/vv cases; already passed
show/strict/inventory need not run again.

Click keeps its original card action and complete fixed recording window.
Completeness failure remains a failure and throws before count assertions;
empty results from an incomplete capture cannot establish zero. No prior failed
run is retroactively changed by a new profile or new execution.
