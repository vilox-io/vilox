# Popular draft UI profiles

`generate.py` requires an explicit Android App locale profile through
`--ui-profile`. Select the profile for the actual Release under test. The
generator does not infer locale or try alternative labels. Both navigation
targets are required, even when an individual case only uses the Popular entry.

The profile has exactly this structure (placeholders must be replaced with
reviewed evidence; this example is not an executable profile):

```json
{
  "format": "vilox.bilibili-popular-ui-profile/v1",
  "profileId": "android-release-zh-CN-reviewed",
  "platform": "android",
  "appId": "tv.danmaku.bili",
  "locale": "zh-CN",
  "observations": [
    {
      "path": "canonical-observation.json",
      "sha256": "<SHA256 of the original Observation file bytes>",
      "observationId": "<original obsId>",
      "evidenceId": "<original treeRef>"
    }
  ],
  "targets": {
    "popularEntry": {
      "semanticTarget": "popular-entry",
      "selector": {
        "id": "tv.danmaku.bili:id/tab_title",
        "text": "热门",
        "visible": true
      },
      "observationId": "<original obsId>",
      "nodeId": "<original Popular entry nodeId>"
    },
    "animationTab": {
      "semanticTarget": "animation-tab",
      "selector": {
        "id": "tv.danmaku.bili:id/tab_title",
        "text": "动画",
        "visible": true
      },
      "observationId": "<original obsId>",
      "nodeId": "<original Animation tab nodeId>"
    }
  }
}
```

Observation paths are absolute or relative to the profile file. Each source must
be the canonical root Observation with matching `obsId`, `treeRef`, and
`appContext`, a native `hierarchical` or `flat` tree, `treeComplete: true`,
`afterSettled: true`, and original device/session IDs. The lowercase hexadecimal
SHA256 binds the original file bytes. Each target's `nodeId` anchors the reviewed
semantic target in that evidence; it is never emitted as a runtime selector.

Selectors allow only exact string identity fields (`id`, `class`, `package`,
`role`, `text`, `label`, `placeholder`, `hint`) and boolean state fields
(`enabled`, `visible`, `clickable`, `checked`, `focused`, `scrollable`,
`selected`, `editable`). At least one string field is required. OR, regular
expressions, contains matching, indexes, and captured node IDs are rejected.
The selector must match exactly its evidence node and no other node in the
complete tree; fields marked unavailable cannot establish a match. Semantic
assignment and locale are explicit reviewer declarations. A matching snapshot
does not establish future UI or business acceptance.

```sh
python3 extensions/bilibili/testing/popular/generate.py \
  --migration /absolute/path/to/reviewed-migration.json \
  --decoder-manifest /absolute/path/to/decoder-manifest.json \
  --ui-profile /absolute/path/to/reviewed-ui-profile.json \
  --output /absolute/path/to/new-draft-directory
```

Missing or invalid profiles fail before creating the output directory. Existing
output directories are rejected. Keep old drafts and runtime workspace cases
unchanged; generate into a new directory for review.

`acceptance-plan.json` records the original profile byte hash, source path,
locale, semantic targets/selectors, and each Observation's byte hash,
observation/evidence IDs, device, session, and App. Each case also records the
profile ID, locale, and hash. Mock rules, advertisement visibility, complete
recording windows, exact report counts, raw Wise field oracle, and the separate
close-target evidence requirement retain their existing contracts. Generated
assets remain unaccepted drafts until the original business checks pass.
An incomplete closed window records the original completeness failure and
throws before exact-count assertions. Its empty query result cannot establish
zero reports; those quantity checks remain unexecuted and the count is unknown.
