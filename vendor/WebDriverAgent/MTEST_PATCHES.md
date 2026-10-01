# MTest integration patches

Upstream: https://github.com/appium/WebDriverAgent
Pinned commit: see UPSTREAM_COMMIT (478b4ef00be2b9dcc12805418fa6e9911c9db51b).
Original source, tests and license/provenance files are retained. This is a locally built platform core; MTest does not require an external Appium installation.

Local modifications:

1. Routing/FBWebServer.m: default HTTP binding is loopback; the extra MJPEG listener is opt-in via MTEST_ENABLE_MJPEG (MTest does not set this).
2. Routing/FBHTTPServer.m: all HTTP requests require X-MTest-Token matching the per-run MTEST_WDA_TOKEN environment variable. Missing or mismatched tokens fail closed before dispatch. Run configuration files containing the ephemeral token are private to the owner.
3. Commands/FBElementCommands.m: adds a read-only /mtest/element/:uuid/value endpoint returning the verified-live snapshot's raw value and raw identifier/label/type, without WebDriver's placeholder fallback. Password values are rejected.
4. Categories/XCUIApplication+FBHelpers.m: includes rawValue alongside standard value in JSON snapshots. MTest uses rawValue for editable content; source snapshots containing password nodes are not persisted raw by the public runtime.

Native element cache, visibility, lookup, typing, clearing, gesture execution and event handling remain the upstream implementation. MTest's TypeScript adapter adds explicit app/context validation, shared runtime ownership, fresh target checks and exact text readback. HTTP mutations are never automatically retried.

5. WebDriverAgentRunner/Info.plist: Vela Run test bundle display name. The first-party packaging script brands the generated outer XCTest runner and re-signs it using its original identity (simulator: ad-hoc).
