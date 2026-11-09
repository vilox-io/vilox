# Original Bilibili business inputs

These tools prepare and inspect real sources offline. They do not make network
requests, control devices, qualify cases, or replace a missing response with an
overlay or a different endpoint.

## Search response provenance

`search_fixture.py import` accepts either a canonical `NetworkReplayArchive/v1`
with actual App capture provenance or an explicit
`vilox.bilibili-independent-response/v1` host sample. They are different source
types. An independent host response has `appResponseCapture: false` and
`replayEligible: false`; its body can supply a declared mock response but cannot
claim to be the response of a historical App flow.

To repair a legacy host-fetch container that borrowed the originating App
request's IDs, first run:

```sh
python3 extensions/bilibili/testing/search_fixture.py normalize-independent \
  --archive LOCAL_EXISTING_HOST_FETCH.json --output NEW_LOCAL_SAMPLE.json
python3 extensions/bilibili/testing/search_fixture.py import \
  --archive NEW_LOCAL_SAMPLE.json --case-id independent-source --output NEW_LOCAL_DIRECTORY
```

Normalization preserves response bytes and actual header values. Historical
request IDs move to `originRequestReference`. Source URLs remain in the local
sample; diagnostics and the manifest contain the URL hash and endpoint only.
Keep signed request URLs and personal authorization outside version control.

## Popular exact field acceptance

`popular/generate.py` consumes the source-linked six-case protocol migration and
the actual decoder manifest. Each generated case declares every applicable
original event count and Wise field comparison in `businessChecks`. Counts and
UI checks run in the SDK draft. Wise fields use the sealed raw-body oracle,
which preserves the original Python `json.loads` then `str` subset semantics.
JavaScript decoder values alone do not prove numeric equivalence.

After a new run, export that attempt's sealed
`r160-closed-requests-<case-id>` attachment, verify its sealed evidence hash and
case/attempt identity, then run:

```sh
python3 extensions/bilibili/testing/popular/oracle.py \
  --captured ACTUAL_CLOSED_REQUESTS.json --plan EXACT_GENERATED_ACCEPTANCE_PLAN.json \
  --case EXACT_CASE_ID --output NEW_RAW_FIELD_RESULT.json
```

The oracle validates original source revision, event filter and expected fields,
checks all uploads, and reports exact counts plus field comparisons. Its result
applies only to the captured window. The parent must also review actual SDK
checks, inputs and window semantics. `vv_vt` uses its original UI text check;
the close case requires a current reviewed target selector before it is runnable.

## Missing original incoming responses

`capture_plan.py` consumes the existing ten-case missing-capture map and verifies
the original source hashes. It emits the three platform/endpoint groups, exact
original UI actions and assertions, and ordinary App capture drafts. Supply the
observed Android entry label and, when available, the inspected iOS App ID and
the two original iOS entry labels. Inspect current iOS UI labels before running.

Each draft records before cold launch, opens the original business entry, waits
for its exact endpoint, closes the window and attaches its recording identity.
Export that recording with `network.recording.export`; bind the returned archive
through `migration/bind_capture.py` using its actual SHA and original flow IDs.
`api.bilibili.com/pgc/page/channel` cannot satisfy the original `/pgc/page/`.
An Android response cannot establish iOS source provenance. Acquiring one
incoming response for several rewrites does not execute their separate business
assertions.
