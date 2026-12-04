# Popular business draft inputs

`generate.py` turns a reviewed original Popular migration and one explicit
current Release UI profile into six draft `.vilox.ts` cases and an acceptance
plan. It does not install an App, navigate a device, run a case, or promote a
draft to verified.

```sh
python3 extensions/bilibili/testing/popular/generate.py \
  --migration /absolute/path/to/reviewed-popular-migration.json \
  --decoder-manifest /absolute/path/to/actual-decoder-manifest.json \
  --ui-profile /absolute/path/to/reviewed-complete-release-profile.json \
  --output /absolute/path/to/new-draft-directory
```

The output directory must not exist. The profile must describe the observed
current UI, selectors, value channels and the original applied entry action.
Selectors are profile data; the generator has no built-in resource IDs,
fallback alternatives or automatic locale inference.

## Inputs

The migration contains six reviewed cases and the original protocol metadata.
The decoder manifest must expose the plugin's `flow-details` decoder. The UI
profile contains:

- `appId`, `platform`, locale and exact source observation paths;
- value fields such as `cardTitle`, `vtValue` and `feedbackMenu`;
- targets for the Popular entry, animation tab, viewport, card, card title,
  feedback entry, feedback menu and VT value;
- the applied entry input identity and its source evidence.

The original `rightDesc2` and `rightIcon2` values for the VT case, the feedback
menu's exact text and the original six-case field expectations remain
assertions. Missing or ambiguous observations fail generation.

## Outputs

`acceptance-plan.json` records the original cases, source revisions, Mock
rules, expectations, UI profile, selected value channels and the raw Wise
oracle input. Generated authors use `context.net.record()` around the real
action and attach the closed recording window. They remain drafts until a
parent reviews and runs them.

Exact Wise field comparison uses the original captured request bytes:

```sh
python3 extensions/bilibili/testing/popular/oracle.py \
  --captured CLOSED_WINDOW_RESULT.json \
  --plan acceptance-plan.json \
  --case EXACT_CASE_ID --output raw-field-result.json
```

`oracle.py` checks every upload in the supplied closed recording window and
does not fetch traffic. Incomplete windows, missing evidence or endpoint
mismatches fail. Its result applies only to that window and does not by itself
make a business run pass.
