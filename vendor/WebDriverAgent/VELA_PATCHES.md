# Vela integration patches

Upstream: https://github.com/appium/WebDriverAgent
Pinned commit: see UPSTREAM_COMMIT (478b4ef00be2b9dcc12805418fa6e9911c9db51b).
Original source, tests and license/provenance files are retained. This is a locally built platform core; Vela does not require an external Appium installation.

Local modifications:

1. Routing/FBWebServer.m: default HTTP binding is loopback; the extra MJPEG listener is opt-in via VELA_ENABLE_MJPEG and also binds only to loopback. Vela assigns it a per-run port and owns its lifecycle with the WDA process. Utilities/FBMjpegServer.m authenticates the complete HTTP header with the same X-Vela-Token before sending any frame; pending headers are bounded by size, count and time. Vela's build manifest declares this contract and the host rejects products without it before launch.
2. Routing/FBHTTPServer.m: all HTTP requests require X-Vela-Token matching the per-run VELA_WDA_TOKEN environment variable. Missing or mismatched tokens fail closed before dispatch. Run configuration files containing the ephemeral token are private to the owner.
3. Commands/FBElementCommands.m: adds a read-only /vela/element/:uuid/value endpoint returning complete canonical raw content and native UID/identifier/label/type from a fresh standard/custom/standard snapshot pair. Stable standard raw bookends establish actual emptiness; the custom channel supplies full nonempty content. Matching placeholder text alone never means empty. Password values are rejected before reading and again against the returned snapshot; inconsistent pairs return unavailable rather than guessed content.
4. Categories/XCUIApplication+FBHelpers.m: includes rawValue alongside WebDriver value in JSON snapshots. The canonical JSON tree pairs fresh standard/custom/standard snapshots by native UID/type/identifier/placeholder, with identical non-sensitive editable membership and stable standard raw bookends. The value index traverses every child, requiring a nonempty unique UID for each TextField/TextView/SearchField. XCTest may repeat non-editable subtrees such as scroll indicators; these remain in the public tree and do not invalidate an otherwise proven editable value. Repeated editable UIDs, including editable children under repeated parents, remain unavailable. This value receipt does not certify global tree UID uniqueness: native action binding still separately requires a unique instance across normalized elements. The pinned upstream documents custom snapshots as preserving complete values and standard snapshots as truncating editable values at 512. The tree declares `xctest-paired-raw-values-v2`; no cached or alternate read substitutes for a failed pair. Empty standard bookends disambiguate custom placeholder substitution, while literal user text equal to its placeholder remains intact. Vela uses rawValue for editable content; source snapshots containing password nodes are not persisted raw by the public runtime.

Native element cache, visibility, lookup, typing, clearing, gesture execution and event handling remain the upstream implementation. Vela's TypeScript adapter adds explicit app/context validation, shared runtime ownership, fresh target checks and exact text readback. HTTP mutations are never automatically retried.

5. WebDriverAgentRunner/Info.plist: Vela Run test bundle display name. The first-party packaging script brands the generated outer XCTest runner and re-signs it using its original identity (simulator: ad-hoc).

6. Routing/RouteResponse.h/.m and FBHTTPServer.m expose a one-shot send completion. FBWebServer.m waits for the authenticated shutdown receipt to finish sending before stopping the server, preventing main-queue teardown from closing its response socket early.

7. Categories/XCUIApplication+FBHelpers.m exposes the native accessibility UID in JSON snapshots. This binds observation deltas to native identities without turning partial tree membership into proof of UI absence.

- JSON observation includes native `hasKeyboardFocus`; text input focus must not use the tvOS-style WebDriver focus flag.

- Native selected state is retained in JSON observations; Switch checked state uses the native value, not a guessed label.

8. Categories/XCUIApplication+FBHelpers.m declares the current unfiltered native App snapshot scope and measures depth, children and node count against native traversal limits. Reaching a limit remains incomplete. The host preserves zero-area nodes and checks the complete producer receipt; this does not claim unloaded lists or inaccessible App content are present.

9. Categories/XCUIApplication+FBHelpers.m honors an explicit `customActions` JSON attribute exclusion. The Vela adapter does not consume that attribute and excludes its per-node native queries in both observations and keyboard-state reads. Native visibility, focus, identity, bounds and the completeness receipt remain included.

10. Generated WDA products declare `snapshotSource: xctest-paired-raw-values-v2` in their source/product inventory manifest. Runtime and native staging reject products lacking that contract. Screenshot observations bookend the complete raw-value/native-identity tree and foreground App; changing input suffixes cannot be hidden by a 512-prefix snapshot. A mixed read yields an unavailable observation, and never supplies pixels as proof. `UPSTREAM_COMMIT` remains unchanged: these are documented integration patches, with source hashes generated by the builder and verified before staging.
