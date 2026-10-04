# Device-helper source provenance

The persistent AccessibilityService/LocalSocket pattern and initial text-redaction rules were adapted from the internal GoblinX repository, commit `6f5525c126b3331bcbb6bceef3244bae223ccfa3`:

- devicekit/android/app/src/main/java/com/bilibili/goblinx/ViewTreeSerializer.kt
- devicekit/android/app/src/main/java/com/bilibili/goblinx/ViewTreeAccessibilityService.kt

Vela uses its own package, protocol, request identity, snapshot metadata, bounded reads, caller restrictions and password redaction. No Goblin proxy UI, Agent, backend or runtime is bundled. Source remains company-internal pending a separate distribution decision. Android platform APIs and org.json are the only runtime dependencies.

## Current collector

The only snapshot collector is the pinned ARTEMIS adaptation in `agents/android`. This directory owns the UID-restricted Vela transport, install identity, guarded actions and shared password/text normalization. See `agents/android/PROVENANCE.md` and `third_party/source-lock.json`.
