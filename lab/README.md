# Vilox Lab execution and acceptance

`tests/acceptance/deadlines.vilox.ts` verifies the actual three-platform deadline
path: default action inheritance, an explicit short action budget, outer-case
expiry and independent continuation. A long explicit action wait must outlast the
removed thirty-second cap and report TIMEOUT with no input applied.
Collect it with current sources and `run.timeouts.assertion` to verify
the configurable assertion default. It does not reuse historical definitions.

Android native UI/performance acceptance uses the non-debuggable Release Lab, signed with the
local Android debug certificate because Lab is a local test target. Build it from
the repository root with
`.toolchains/gradle-8.13/bin/gradle -p lab/app/android :app:assembleRelease --no-daemon`;
the APK is
`lab/app/android/app/build/outputs/apk/release/app-release.apk`. Debug builds remain
for interactive debugging. The same test assertions and deadlines apply to both;
a slow Debug run must not be counted as a Release acceptance result.

For Android DOM acceptance, build `:app:assembleWebviewAcceptance` and install
`lab/app/android/app/build/outputs/apk/webviewAcceptance/app-webviewAcceptance.apk`.
This internal Lab variant copies the Release settings and enables `debuggable`.
Vilox uses `run-as` to prove the App process owns the WebView socket. Turning
on WebView debugging alone does not grant that process read. Keep these DOM
results separate from performance measurements on the non-debuggable Release.

`run.py` uses the running Engine operator RPC. It configures the workspace for the
fixed Lab addresses, collects the selected suite entries, starts one draft run on
the selected devices, waits for the run to seal, and writes its result. The App
reaches the backend at `https://lab.vilox.test:9443` through the device proxy;
`workspace.update` installs the `lab.vilox.test` host override. Mac-side QA checks
use `http://127.0.0.1:8787`.

For local acceptance, start the backend with automatic fixture TLS:

```sh
lab-server \
  --engine-operator-socket /absolute/path/engine.sock.operator \
  --fixture-tls-directory /absolute/new-material-directory
```

It serves the Lab fixture certificate for `lab.vilox.test`. See
[server/README.md](server/README.md) for ports and explicit-interface selection.
Fixture mode sends a leaf CSR to the selected Engine's private operator socket
and receives a leaf signed by that Engine's public Vilox CA. The CA private key
remains in Engine, and TLS verification is never disabled.

Use an already running Engine and already selected devices. Workspace root for
this example is `lab/tests`:

```sh
python3 lab/run.py \
  --engine-socket /absolute/path/engine.sock.operator --workspace WORKSPACE_ID \
  --device ANDROID_ID --device HARMONY_ID --device IOS_SIM_ID --device IOS_PHYSICAL_ID \
  --output /absolute/path/new-run.json \
  --entry-point forms.vilox.ts --entry-point ui.vilox.ts --entry-point readiness.vilox.ts \
  --entry-point network.vilox.ts --entry-point hybrid.vilox.ts \
  --entry-point lifecycle.vilox.ts --entry-point shop.vilox.ts \
  --entry-point components.vilox.ts
```

`account.vilox.ts`, `network-variants.vilox.ts` and the saved `generated/` cases
exercise capture and Mock. Use `--filter-file` with a JSON array of exact test IDs
to run a subset. `run.py` polls `run.status` once per second. On
`--deadline-seconds` expiry it calls `run.cancel`, exits 2, and writes nothing to
`--output`. A sealed pass exits 0 and every other outcome exits 1. The output JSON
contains `runId`, `definitionHash`, `verdict`, per-file counts, and failures.

`open()` supplies the fixed device endpoint and live server instance in the
portable `app.launch({ arguments })` map. The iOS native executor writes this map
to `XCUIApplication.launchEnvironment`; the iOS Lab reads only the launched app's
`ProcessInfo.environment` for these values. It does not fall back to command-line
arguments. Native requests include that instance, so a different backend returns
an explicit conflict. QA backend requests explicitly use `HOST_ORIGIN`.

All native builds run `python3 scripts/sync-lab.py --check`; stale release metadata
fails before packaging. Run `python3 scripts/sync-lab.py` after a product release
change, then regenerate the iOS project. The release source is
`.codex-plugin/plugin.json`; the existing product native build number is read from
`device/harmony/AppScope/app.json5`. This never changes the Dev version. Minimum
Lab deployment targets are Android 8/API 26, iOS 16 and Harmony API 20. SwiftUI
onChange uses the iOS 16 signature; Harmony's explicit Web debugger port requires
API 20. iOS web inspection additionally needs iOS 16.4 or newer.

All platforms register the HTTP/2, gRPC and Hybrid cases. Missing capabilities fail
rather than removing the case from platform coverage:

| Capability | Implemented path | Acceptance still required |
| --- | --- | --- |
| HTTP/2 | HTTPS fixture with ALPN `h2` for simulator regression. Cleartext HTTP/2 remains available for dedicated protocol checks. | Device negotiation; backend `proto` must be `HTTP/2.0` |
| gRPC | Unary framed response with final trailers. On Harmony, Lab's native client verifies the peer chain and hostname against the frozen Vilox CA after confirming that the OS has enabled that root. | Require HTTP/2, a complete response and `grpc-status: 0` on the actual device. |
| Hybrid | Platform WebView debugging and the same DOM/iframe case | Three platform provider paths; iOS inspection requires 16.4+ |
| Gestures | Atomic `longPress` and `doubleTap` author APIs | Each platform injector must support the actual actions; unsupported is a failure |
| Notifications | Harmony requests the system dialog and reads the platform enabled state | System-dialog acceptance; service errors remain errors, `unknown` is not success |
| Crash recovery | OS PID plus process-lifetime UUID, synchronous crash-source marker, deliberate fatal error, new process generation on launch | Device run; an uncertain tap fails and is not swallowed. This proves process replacement after the trigger, not an Engine OS-crash-log detector |

After rebuilding Worker, run `node lab/check.mjs` with the product Node 24 runtime.
It typechecks Lab against the built author declarations without skipping declaration
checks, requires TypeScript to reject an invalid native observation projection, runs the real Worker
collector, matches every case in `labAuthorEntries` against the source obligation
audit without a separately hardcoded case count, and checks launch arguments. It
also statically verifies that the production iOS executor transports that map
through `launchEnvironment` and that the Lab consumes only that channel. Its
preparation-selection fixtures still target the removed receipt model and need
migration to `run.py`.
It uses no device, backend or Engine connection. Any type or collection
error exits nonzero. Lab declares no automatic case recovery or retry; the first
failure is preserved. Native long press uses 1500 ms, the official Harmony UiTest API
20 minimum duration; the original Lab spec does not prescribe 1200 ms.

Go tests under `engine/internal/devicehostroute` cover real SQLite claims and TCP
forwarding, and provider tests run the production pinned carriers against isolated
fake command processes. None of these checks installs or contacts a device.

The rendering/component/media/startup additions use actual platform views and
players. `labStartup=on` enters the in-app splash on cold launch; normal attempts
explicitly pass `off`. This does not simulate the OS launch window. Media fixtures
are generated geometric content, checked by `python3 lab/generate-media.py --check`;
only explicit regeneration requires ffmpeg. Build inputs never download media.

See [COVERAGE.md](COVERAGE.md) for the scene matrix and the distinction between
interaction, decoder state, pixel evidence and visual/model acceptance. Parent
device acceptance of these additions remains pending.
