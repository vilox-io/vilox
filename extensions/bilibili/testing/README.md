# Bilibili business input helpers

These tools prepare offline source material and draft cases. They never fetch
remote data, control a device, rewrite a live request, or claim business
acceptance.

## Search response provenance

`search_fixture.py` audits a closed complete capture or an explicitly
independent host sample for `app.bilibili.com/x/v2/search/recommend`.
A timeout, a 502, an incomplete flow, an overlay-only fixture, or a response
from another endpoint remains diagnostic evidence and never becomes a
replacement response.

```sh
python3 extensions/bilibili/testing/search_fixture.py audit \
  SOURCE_EVIDENCE.json --output search-audit.json
python3 extensions/bilibili/testing/search_fixture.py import \
  --archive SOURCE_ARCHIVE.json --case-id independent-source \
  --output NEW_LOCAL_DIRECTORY
```

`import` copies valid archive bytes unchanged and writes provenance; it does
not supply business assertions. An independent host sample has
`appResponseCapture: false` and cannot claim to be the response of a historical
App flow. To repair an old host-fetch container that borrowed an App request's
IDs, use `normalize-independent`; the original request IDs move to
`originRequestReference` and response bytes remain unchanged.

## Cases with missing original responses

`capture_plan.py` reads the preserved ten-case source map, verifies the
original source bytes, and emits per-platform capture drafts plus the original
UI actions and assertions:

```sh
python3 extensions/bilibili/testing/capture_plan.py \
  --missing ORIGINAL_MISSING_CAPTURE.json \
  --android-ogv-tab "CURRENT_REVIEWED_LABEL" \
  --output NEW_DRAFT_DIRECTORY
```

The Android label is an observed input, not a guessed selector. iOS drafts
require the actual installed App id and the two reviewed entry labels before
they are generated. Each draft records the exact endpoint, starts recording
before the real action, and attaches the closed recording window. An Android
response cannot stand in for an iOS source, and one captured response does not
prove the separate business assertions of several cases.

## Popular and Search plans

`popular/` and `search/` contain generators for original business draft
inputs. They require reviewed source assets, current UI observations and
explicit field channels; generated files remain drafts until a parent reviews
them and runs the relevant cases. See their READMEs for exact inputs.
