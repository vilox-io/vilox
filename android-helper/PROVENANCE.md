# Vilox Android Helper provenance

The service runtime is Vilox's implementation of its documented Device contract,
using public Android APIs. Collector revision 36 replaces the previous service
and value-normalization implementation in full:

- `TreeService` owns AccessibilityService lifecycle, request envelopes and one
  process-wide native-operation owner. Disconnecting or timing out cannot release
  an operation while its worker or native gesture callback remains outstanding.
- `DeviceObservation` owns bounded observation transactions, scroll settling,
  public screenshot acquisition, cache invalidation and App/window validation.
- `SnapshotTargets` freezes primitive target signatures from a successful tree.
  It reacquires and refreshes native nodes before input; it never caches live nodes.
- `NativeInput` implements text, global Back and GestureDescription inputs with
  a single dispatch, explicit completion and retained unknown outcomes. Text
  safety uses AccessibilityNodeInfo password and hint flags. Bounded long input
  accepts cumulative values up to 10,000 UTF-16 code units so Wright can append
  grapheme-safe native chunks without replaying an earlier chunk.
- `DeviceEndpoint`, `ScreenCapture`, `ClipboardActivity`, `PermissionState`
  and `MainActivity` are Vilox implementations using Android public APIs and
  `org.json`. No external command server, internal tool installation or old
  test project is required.

The only incorporated external implementation is the Apache-2.0 ARTEMIS tree
collector under `agents/android/src/dev/vilox/helper/artemis`. Original files,
license, fixed commit and hashes are retained in `third_party/artemis` and
`third_party/source-lock.json`; adaptations are listed in
`agents/android/PROVENANCE.md`.

API references:

- https://developer.android.com/reference/android/accessibilityservice/AccessibilityService
- https://developer.android.com/reference/android/accessibilityservice/GestureDescription
- https://developer.android.com/reference/android/view/accessibility/AccessibilityNodeInfo
- https://developer.android.com/reference/android/view/accessibility/AccessibilityWindowInfo
- https://developer.android.com/reference/android/content/ClipboardManager

The build uses only the installed Android SDK and JDK. APK metadata binds all
current Helper and collector sources by SHA-256. Native staging copies this
notice and the retained third-party licenses. The development APK is signed
with a local development key; this is not a release-signing claim.

Collector revision 38 keeps the existing 1500 ms observation deadline. For a
requested full tree, a structurally incomplete, non-truncated capture accompanied
by a native event is discarded and reacquired within that same budget. A stable
complete tree still takes one capture; stable incompleteness, hard limits and
native failures stay explicit. App, window and display identity cannot change
between attempts. Snapshot targets are published only from the final selected
tree. Attempt metadata and native missing-node/window reason counts are retained;
no actions are replayed and no partial trees are merged. `SnapshotAcquisition`
is Vilox's platform-independent acquisition policy, covered by
`npm run test:android-observation`.

Full-tree scope metadata is declared as `all-unfiltered-windows` only when the
request uses `scope=all` and `includeInvisible=true`. Filtered all-window reads
retain `all-interactive-windows`; active-window reads retain
`active-window-and-ime-with-occluders`. This corrects the existing Device
observation contract metadata without changing protocol or collector revision.

## Request-correlated channel recovery

`RequestSettlement` adds optional `recoveryProtocol:1` independently of tree
collector revision 38. Two endpoint clients can run concurrently: idle health
cannot settle a request that has not yet reached admission. Health carrying
`settleRequestId` atomically obtains `pending`, `settled`, `fenced`, or
`unavailable` under the lock used for native admission. Settlement waits for the
operation and its callbacks; a fence rejects any late admission of that ID.
Neither reconstructs a lost business result.

There are 256 completed receipts and 256 permanent fences per service instance.
Completed receipts may expire; an expired/unseen ID can only obtain a new fence.
Fences are never evicted. At capacity, proof is unavailable and ownership remains.
The host refuses changed identities or missing recovery capability. Older Helper
builds still support ordinary capture, but idle health cannot settle unknown work.

Pure Java admission/fence races run with `npm run test:android-observation`.
Compilation, host fixtures, APK packaging, installation and device execution are
separate evidence. This source change does not update an installed Helper.
