# Device-helper source provenance

The tree serializer and persistent AccessibilityService/LocalSocket pattern are adapted from the internal GoblinX repository, commit `6f5525c126b3331bcbb6bceef3244bae223ccfa3`:

- devicekit/android/app/src/main/java/com/bilibili/goblinx/ViewTreeSerializer.kt
- devicekit/android/app/src/main/java/com/bilibili/goblinx/ViewTreeAccessibilityService.kt

MTest uses its own package, protocol, request identity, snapshot metadata, bounded reads, caller restrictions and password redaction. No Goblin proxy UI, Agent, backend or runtime is bundled. Source remains company-internal pending a separate distribution decision. Android platform APIs and org.json are the only runtime dependencies.
