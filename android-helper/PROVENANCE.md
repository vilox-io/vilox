# Device-helper source provenance

Collector revision 31 adds focused clipboard read/write with exact readback and
foreground restoration, native PackageManager permission readback, and persistent
pending-Activity ownership after an unknown launch outcome. Every response binds
to the current service instance; reconnecting cannot certify an earlier operation
as cleaned. Requests are bounded at 512 KiB to carry the declared text limit.
These additions use public Android APIs. Full observation explicitly requests
all interactive windows and invisible nodes from the same ARTEMIS collector.

Collector revision 29 adds bounded two-finger paths for pinch through Android's
public GestureDescription API, using the same operation lane, target validation
and completion receipt as other gestures. Non-finite coordinates are rejected
before dispatch. No additional input server or compatibility transport is used.

Collector revision 27 introduced Vela's `DeviceEndpoint` using Android
`LocalServerSocket`: 32-bit big-endian length framing, at most two admitted
clients with no waiting queue, peer-UID restriction, bounded payloads and a
socket deadline. `TreeService` retains one process-wide native-operation lane
across service reconnects. The host and helper use only length framing;
there is no compatibility path for the former transport.

Collector revision 28 adds Vela's `ScreenCapture` using the public Android 11+
AccessibilityService screenshot API. Captures use the same native operation
lane, a bounded wait for its callback, lossless PNG encoding and foreground/display
validation. Late buffers are closed after a timeout. Native errors are not
retried through another screenshot backend. Android 10 declares ADB capture
because the public API does not exist there. The unused upstream screenshot
executor was removed from the adapted tree collector; its original source is
still preserved in `third_party/artemis`.

The only snapshot collector is the pinned Apache-2.0 ARTEMIS adaptation in
`agents/android`. That directory owns window enumeration and semantic tree
capture. Vela owns request identity, snapshot metadata, guarded actions,
password/text normalization, action outcome classification and resource
lifecycle. Android platform APIs and `org.json` are the only runtime
dependencies beyond the retained ARTEMIS source.

The original service and text serialization were adapted from the internal
GoblinX repository at `6f5525c126b3331bcbb6bceef3244bae223ccfa3`:

- devicekit/android/app/src/main/java/com/bilibili/goblinx/ViewTreeSerializer.kt
- devicekit/android/app/src/main/java/com/bilibili/goblinx/ViewTreeAccessibilityService.kt

Replacing the socket transport does not establish that every retained service,
dispatch or text-normalization fragment has been independently replaced or
cleared for redistribution. Current-source provenance review or owner permission
is still required before public distribution. Exporting a snapshot omits old
Git history but does not by itself resolve the provenance of retained code.

See `agents/android/PROVENANCE.md`, `third_party/source-lock.json` and the pinned
ARTEMIS license for the collector provenance.
