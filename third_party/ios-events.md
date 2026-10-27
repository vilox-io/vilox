# XCTest event interface source

The small Objective-C interface declarations in `device/ios/Runner/NativeEvents.m` were
checked against Appium WebDriverAgent at commit
`3d6a4e03cdd673e540289c610f7e189f8ffea434`: `PrivateHeaders/XCTest/XCPointerEventPath.h`,
`PrivateHeaders/XCTest/XCSynthesizedEventRecord.h`, and the event-synthesizer completion
call in `WebDriverAgentLib/Utilities/FBXCTestDaemonsProxy.m`.

Upstream: https://github.com/appium/WebDriverAgent/tree/3d6a4e03cdd673e540289c610f7e189f8ffea434

Vilox constructs and journals its own bounded records, validates selectors at runtime,
and consumes the actual daemon completion. It does not embed a WDA server or use a
public synchronous tap as evidence that an event settled. Errors and missing callbacks
remain unresolved. Device/OS qualification is separately required before managed input.

## Focused editor clearing

The keyboard-clear device event was checked against the same pinned upstream's
`WebDriverAgentLib/Routing/FBXCDeviceEvent.{h,m}`,
`WebDriverAgentLib/Categories/XCUIDevice+FBHelpers.m`, and
`WebDriverAgentLib/Categories/XCUIElement+FBTyping.m`. Keyboard/Keypad page
`0x07`, usage `0x9c` is its fast clear primitive. Vilox constructs the event
before input, dispatches it once through XCTest, and still verifies that the
same focused editor reports an empty complete value. No upstream retry or
triple-tap fallback is included.

The prior Command-A/delete sequence acknowledged key delivery without proving
a selected range. In a repeated iOS 27 run, clearing `Vilox` left `Vilo`.
Keyboard Clear replaces that sequence; an SDK error or missing primitive does
not silently switch back to selection shortcuts. Constructor/dispatch fixture
tests do not qualify actual editor behavior; the original simulator cases must
still prove ordinary, secure, long, placeholder-equal and append semantics.

## Native capture identity

Capture preserves the complete tuple used by the current XCTest
`XCAccessibilityElement.isEqual:`:

| Getter | Objective-C return encoding | Captured value |
| --- | --- | --- |
| `processIdentifier` | `i` | Positive application PID |
| `originPlatform` | `Q` | Unsigned 64-bit native platform identity |
| `elementOrHash` | `Q` | Unsigned 64-bit opaque native identity component |
| `elementID` | `Q` | Unsigned 64-bit opaque native identity component |
| `token` | `@` | Copied `NSData`, or `nil` |

All getters, including the snapshot's object-returning `accessibilityElement`,
must have the checked no-argument method signatures. A non-data token fails
capture. The internal comparison key consists of the decimal PID, three fixed
16-digit hexadecimal fields in the order above, and either `nil` or
`data:` followed by unwrapped base64. This is a lossless encoding: nil and empty
data differ, and no native component is reduced to a computed hash. The native
token-only constructor permits both numeric element components to be zero, so
`elementID > 0` is not a validity requirement for the complete identity. No
payload-dictionary, object hash, label or traversal-index identity is substituted.
The key stays inside capture; query binding still uses the original AX element.
The key identifies a native AX target, not a unique position in the structural
tree. Actual iOS 27 simulator capture returned two distinct Other snapshots with
native AX equality, identical frames and one child each. Their structural
occurrences must both remain observable. Capture counts the complete key across
the whole tree, including aliases of the root: only a count of one can receive a
selector binding. An editable sharing its AX identity with any other occurrence
fails complete-value capture rather than overwriting a dictionary entry.

Evidence was inspected on 2026-10-20 in the selected Xcode's iPhoneSimulator
`PrivateFrameworks/XCTAutomationSupport.framework/XCTAutomationSupport`, version
`25228.0.0`, arm64 UUID `2AFDDABB-38F9-38F3-B805-AC3B60BDF165` and fat-binary
SHA-256 `f0ad0fb34d79157594a7c014aa1717303a7cfec354e7d04635eb11c3a91886e3`.
Objective-C metadata declares the scalar encodings above and token property
`T@"NSData",R,C,V_token`. Arm64 `isEqual:` at `0x15848` compares all five fields
and explicitly distinguishes nil from nonnil tokens. `initWithAXUIElement:` at
`0x154dc` preserves both words returned by `__AXUIElementIDForElement`.
`encodeWithCoder:` at `0x15c64` writes both numeric identity components; the old
payload representation also contains both `uid.elementOrHash` and `uid.elementID`.
Taking only the latter, as in the pinned WDA's historical UID helper, therefore
does not establish uniqueness on this SDK.

`XCElementSnapshot.isEqual:` at `0x1d558` and `_matchesElement:` at `0x23dac`
delegate to the complete AX equality. `elementSnapshotMatchingAccessibilityElement:`
at `0x22bb4` logs multiple complete matches, but subsequently returns the first
match. A nonnil matching result therefore does not establish a unique target.
Vilox never uses that result to select one alias. Structural traversal retains
each occurrence and rejects cycles by snapshot object pointer on the current
ancestor path, separately from native AX equality. Its existing depth/node
budgets still apply. The isolated Foundation test in
`device/ios/tests/check-native-identity.py` compiles the actual identity, hierarchy
and grouping functions against local fixtures; it does not qualify XCTest or a
device. Actual capture and input acceptance remain separately required.

## Snapshot facts and text projections

The same local framework's `XCElementSnapshot.value` and `children` implementations
can fault through their AX data source and update cached properties. Retaining a
snapshot object is therefore insufficient to retain an earlier observation.
Vilox copies each channel's required scalar values and native child identities
before requesting the next channel. Retained V1 snapshots serve only to bind the
exact native AX targets; node output and comparisons consume the copied facts.

Capture proceeds through a standard application hierarchy B and a native visible
hierarchy V1. Their roots must have the same native identity and geometry. Each V1
editable supplies its already copied complete value as F1. Only a value explicitly
marked truncated is completed through that editable's exact AX-bound element query.
After the screenshot, Vilox reads the visible hierarchy V2, obtains F2 from V2
under the same rule, and finally reads a standard application hierarchy A. B/V1/V2/A must
contain the same editable native identities; V1/V2 must have identical bounded
facts and child occurrence indices, including native visibility and hit-point
actionability. Missing descendants or differing identities fail capture. Native
visibility/hittability are not changed to conceal an ambiguous target binding.

An application query's unique result is the application element, not a guarantee
of a complete descendant hierarchy. The local SDK's
`_elementMatchingAccessibilityElementOfSnapshot:` constructs the native predicate
`accessibilityElement == %@` without expanding its receiver's scope. Vilox uses
the public `descendantsMatchingType:XCUIElementTypeAny` query as that receiver for
every uniquely bindable non-root occurrence. Only occurrence zero uses the
application query; a descendant with an aliased root AX identity never becomes
the root. Internal bindings map occurrence indices to native elements, while
the public observation keeps its existing capture-local `seq:index` node IDs.
These positions identify structure and never substitute for native target
identity. Selector input requires a source binding and the same complete AX
identity to be uniquely bindable in the live capture; absent or ambiguous
bindings are rejected before dispatch. Explicit coordinate input retains its
existing semantics. Each required editable query result must match its original V1
identity, type, frame, identifier and placeholder, and must be untruncated. Only
these single-element F1/F2 facts are read; their children are not treated as a tree.

The local iOS hierarchy attribute sanitizer replaces `XC_kAXXCAttributeValue` with
`XC_kAXXCAttributeTruncatedValue`. The pinned WDA `XCUIElement+FBUtilities.h` also
documents standard values truncated to 512 bytes versus complete query values.
Consequently V1/V2 raw strings are not required to equal the complete F1 string.
Prefix comparison is permitted only when the copied `isTruncatedValue` flag says
that projection is truncated; untruncated nonempty strings must match exactly.
F1/F2 must both be untruncated and agree on complete text and editable state.
An offscreen editable with a complete captured value therefore needs no fresh
element resolution. A missing or incomplete query still rejects a truncated value.

The visible-hierarchy request retains the SDK's logical `value` and
`placeholderValue` attributes alongside its standard hierarchy attributes.
`axAttributesForElementSnapshotKeyPaths:isMacOS:` at `0x1b27c` returns an `NSSet`:
value maps to Value, and placeholder maps to PlaceholderValue plus Value.
`requestSnapshotForElement:attributes:parameters:error:` sanitizes its transport
request, but marks returned caches using the caller's original attribute names
(`XCUIAutomation`, `0x60c8`). Passing only an already sanitized TruncatedValue
loses that Value cache marker and can cause redundant nil/empty-value AX reads.
Capture checks the mapping and sanitizer ABIs and their returned containers,
then lets the request API perform its own sanitization. It does not set native
caches itself. The SDK's value getter still completes explicitly truncated
values through AX (`XCTAutomationSupport`, `0x20000–0x2002c`); this change neither
removes that read nor establishes a performance result. The isolated production
attribute-plan test checks logical/default preservation and invalid ABI, mapping
and attribute rejection. Device acceptance remains separate.

Both capture and `textStateForElement` use the same B/F1/F2/A normalization. Stable
empty standard bookends distinguish a placeholder from content; a nonempty user
value equal to the placeholder remains content. Secure fields never return their
value, and their text-state result requires stable native identity and masked/raw
bookends. Missing primitives, unsupported value types or inconsistent facts fail
closed. No coordinate-derived visibility or label/index-derived identity is used.

Public text uses the captured label for noneditable elements. XCTest may return
an empty string or a separate state as their value once an attribute source is
attached; neither replaces the display label. Editable text continues to require
the confirmed B/F1/F2/A content, including known empty content, and secure text
remains empty. Native values still supply independent properties such as checked
state.

These checks do not make sequential XCTest requests atomic, nor do static framework
inspection and source review qualify query freshness across every SDK/OS. Simulator
and physical-device acceptance must separately exercise empty, secure, placeholder-
equal and long/multibyte values, changing native identities and native visibility.

## Native snapshot attribute context

On the same Xcode SDK above, `XCUIElementQuery`'s local and remote matching paths
attach `elementSnapshotAttributeDataSource` and the existing application to their
root snapshots. The source getter at `0x37adc` returns the application's current
`XCUIApplicationProcess`. `XCElementSnapshot.dataSource` is a weak object property;
children inherit it through their parent. `processID` returns an `int`, and the
context setters have a void return and one object argument. Capture checks these
ABIs and the source PID against the root AX PID, then attaches the same held source
and application to both visible roots before materializing their facts.

The hierarchy defaults plus required `parent`/`elementType` attributes omit
`activationPoint`. Its getter at `0x1fa34` can fault through the data source, and
hosting/orientation transformation also uses that source. `hitPoint:` additionally
reads `application.device.platform`. A direct AX hierarchy request does not attach
either context object. The explicit-attribute path used by `snapshotWithError:`
also does not guarantee that its returned hierarchy has a data source, so capture
does not copy a potentially absent source from that hierarchy. It uses the existing
application query's source without another resolution or snapshot request.

These are observed interfaces in the pinned local SDK, not a public Apple API
guarantee. The extracted production-function tests cover context ABI/PID/root
binding and bookend identity changes. They do not establish a device's activation
point or qualify a dispatched input. A standard-before/after editable identity
change is a typed capture change only after both valid, same-root hierarchies were
materialized; stable cross-channel disagreements still fail capture.
