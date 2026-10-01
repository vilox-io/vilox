# Android observation implementation

Primary collector: google/artemis, commit `371aa6df56880643da57b30da936e9812fb0ec66`, Apache-2.0. Exact original sources and LICENSE are retained under `third_party/artemis`; `third_party/source-lock.json` records their hashes.

The four adapted files under `src/dev/mtest/helper/artemis` are authoritative editable implementation source. They retain the upstream multi-window enumeration, visible/scroll-ancestor clipping, semantic attributes, and immutable node representation. Adaptations:

- Named Android HYBRID prefetch constant replaces the mislabeled depth-first numeric value. On API 33+, the bounded prefetch batch is uninterruptible: its root and prefetched descendants return together. The root, child, and active-window fallback honor the same prefetch option.
- One bounded collection attempt, no fixed root-retry sleeps or global idle wait. Truncation and partial reads are explicit.
- Snapshot-scoped native paths use original child indices, with raw and clipped bounds kept separate.
- Window deduplication uses window identity instead of node hash collisions; off-display bounds are empty rather than guessed.
- Password text is removed; window resources are released; unavailable display dimensions fail instead of defaulting to 1080x2400.
- Screenshot plus tree is documented as concurrent acquisition, not a system-atomic transaction.

Integration uses the existing MTest UID-restricted LocalSocket transport and lifecycle (`android-helper/TreeService.java`) rather than starting a second HTTP server. ADB forwards only the owned abstract socket. This preserves the existing signed helper identity and one device owner. Framework event-driven cache invalidation (with explicit cold-cache diagnostics), device lock checks, action target validation, and gesture outcome classification are MTest integration responsibilities. The host never silently switches from this helper to system UIAutomator.

GestureController.java is retained as reviewed upstream reference; the existing MTest bounded gesture implementation is used and hardened. No claim is made that the entire ARTEMIS agent or command server has been integrated.

`python3.12 scripts/build-helper.py` compiles the adapted source plus the existing transport. Building does not install or grant accessibility permission. Live platform acceptance is recorded separately.

Freshness adaptation (collector revision 24): `AccessibilityNodeInfo.refresh()` bypasses the cache without writing its result back. On API 33+, the integration clears the known active root subtree before collecting a new bounded HYBRID batch; validation roots and action-path descendants do not initiate asynchronous prefetch. Root geometry before traversal, in the serialized tree, and after traversal must agree before publishing. Inconsistent roots return READ_MOVING and retain diagnostics; the existing host read budget and single idle read retry are unchanged. Action targets still refresh and compare exact identity/raw bounds before dispatch, with no mutation replay. `clearCache: true` remains an explicit whole-cache diagnostic. Below API 33 the framework event cache remains in use; this platform path has not been newly accepted. Android itself may widen subtree invalidation if its cache topology is incomplete. This is neither a system-atomic tree nor a general guarantee that all descendants or other windows stayed unchanged. Runtime evidence and failed candidates are recorded in docs/foundation/NATIVE-MENU-ACCEPTANCE-20260930.md.
