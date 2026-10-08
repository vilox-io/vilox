# Vela Android Helper provenance

The service runtime is Vela's implementation of its documented Device contract,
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
  and `MainActivity` are Vela implementations using Android public APIs and
  `org.json`. No external command server, internal tool installation or old
  test project is required.

The only incorporated external implementation is the Apache-2.0 ARTEMIS tree
collector under `agents/android/src/dev/vela/helper/artemis`. Original files,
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
