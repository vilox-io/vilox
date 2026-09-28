# Device-helper source provenance

The tree serializer and persistent AccessibilityService/LocalSocket pattern are adapted from the internal GoblinX repository, commit `6f5525c126b3331bcbb6bceef3244bae223ccfa3`:

- devicekit/android/app/src/main/java/com/bilibili/goblinx/ViewTreeSerializer.kt
- devicekit/android/app/src/main/java/com/bilibili/goblinx/ViewTreeAccessibilityService.kt

MTest uses its own package, protocol, request identity, snapshot metadata, bounded reads, caller restrictions and password redaction. No Goblin proxy UI, Agent, backend or runtime is bundled. Source remains company-internal pending a separate distribution decision. Android platform APIs and org.json are the only runtime dependencies.

## Collector revision 7

The default snapshot collector now uses the pinned ARTEMIS adaptation in `agents/android`, while this directory retains the UID-restricted MTest transport, install identity and gesture integration. See `agents/android/PROVENANCE.md` and `third_party/source-lock.json`. The previous serializer remains for text normalization and historical compatibility; it no longer owns the default traversal.
