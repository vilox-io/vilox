# Vilox Lab preparation and acceptance

`tests/acceptance/deadlines.vilox.ts` verifies the actual three-platform deadline
path: default action inheritance, an explicit short action budget, outer-case
expiry and independent continuation. Its outer-expiry counterexample must retain
a raw failed attempt; acceptance separately checks native settlement and absence
of input. Collect it with current sources and `run.timeouts.assertion` to verify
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

`prepare.py` creates device-to-host routes through the existing Engine operator RPC,
collects an immutable suite definition with those receipts, prepares one network
test session per selected device, and passes the exact session references to the
draft run. It waits for the run to seal before stopping the sessions and closing
the service routes. Any required system permission must settle before dispatch.
The native suite consumes the frozen
`labPreparation`; attempts never read an endpoint file or ambient environment.
Engine owns the route and capture operations. The helper uses the running
Engine and the selected devices.

For local acceptance, start the backend with automatic fixture TLS:

```sh
lab-server \
  --engine-operator-socket /absolute/path/engine.sock.operator \
  --fixture-tls-directory /absolute/new-material-directory
```

It selects the current primary LAN interface and advertises the actual loopback
and LAN HTTP/TLS origins in `/qa/preparation`. See [server/README.md](server/README.md)
for ports and explicit-interface selection. Ordinary server mode still uses an
explicit address; iOS HTTP/2 in that mode requires `--tls-cert` and `--tls-key`
and a certificate trusted by the host and device. TLS and cleartext modes use the
same handlers. Fixture mode sends a leaf CSR to the selected Engine's private
operator socket and receives a leaf signed by that Engine's one
public Vilox CA. The CA private key remains in Engine. A missing or rejected
signature fails startup; the fixture never creates a replacement CA. TLS
verification is never disabled.

Use an already running Engine and already selected devices. Configure the workspace's
`backendOrigins` with the actual host and selected LAN origins. Physical iOS,
Android, and HarmonyOS select the live TLS fixture's LAN declaration automatically.
The Android Lab API client connects to its prepared fixture without inheriting
the device's HTTP proxy. The Vilox capture session still sees that traffic.
Other supported devices can select it with `--lan-origin DEVICE_ID=auto`
when a direct LAN route is required.
Automatic LAN selection requires fixture TLS mode and exactly one advertised
non-loopback origin matching the control protocol. Ordinary server mode requires
an explicit per-device LAN origin. An iOS simulator uses the selected host origin.
The backend must listen on the selected addresses and both must return the same
live `/qa/preparation` process instance; equal ports alone prove no relationship.
Explicit addresses are never silently replaced. In fixture TLS mode, preparation
rejects a changed or unavailable network declaration before creating any device route. Restarting the
fixture and collecting a new definition are required after its LAN binding changes;
an existing run retains its frozen endpoint and ownership.
Preparation accepts only `vilox-lab-fixture-tls-2`, compares the receipt CA DER
with the selected Engine through `network.ca`, and uses that same CA for the
Mac-side upstream route. The iOS App receives the same public CA as its scoped
fixture anchor. A CA mismatch fails before any device route is created.
Workspace root for this example is `lab/tests`:

```sh
python3 lab/prepare.py \
  --engine-socket /absolute/path/engine.sock.operator --workspace WORKSPACE_ID \
  --host-origin http://127.0.0.1:8787 \
  --device ANDROID_ID --device HARMONY_ID --device IOS_SIM_ID --device IOS_PHYSICAL_ID \
  --tls-fixture-receipt /absolute/new-material-directory/receipt.json \
  --output /absolute/path/new-route-receipt.json \
  --entry-point forms.vilox.ts --entry-point ui.vilox.ts --entry-point readiness.vilox.ts \
  --entry-point network.vilox.ts --entry-point hybrid.vilox.ts \
  --entry-point lifecycle.vilox.ts --entry-point shop.vilox.ts \
  --entry-point components.vilox.ts
```

`account.vilox.ts`, `network-variants.vilox.ts` and the saved `generated/` cases
exercise capture and Mock. Use `--filter-file` with a JSON array of exact test IDs
to run a subset. The helper starts one `network.testSession.start` only for each
device with a selected test that actually declares a network dependency, and
records each initial state before waiting for readiness. The Engine chooses the
capture source for the collected definition. On Harmony simulator it uses the
exact reverse fixture route from the definition without requesting Agent VPN.
The helper checks that device's network and CA readiness before starting the Run.
It passes the explicit device-to-session map in `networkSessions` at `run.start`
and stops every owned session before retiring the service routes. Lab uses the selected
system capture adapter and the prepared service route. The iOS client uses its
ordinary URLSession; it does not inject an App-specific HTTP proxy alongside
system capture. If an iOS TLS fixture is prepared, capture cases use that HTTPS
origin as well. Verify the actual request scheme in the report: TLS on the VPN
carrier alone does not prove HTTPS in the target App. Lab's fixture trust does
not establish trust for an independent App. The preparation helper does not grant capture authority or
change system network settings.

If the helper loses the `run.status` observation RPC, it records
`observation_lost`, retains the original Run ID and owned routes, and exits with
code 75. A later explicit signal remains a cancellation and settles that same
Run before route cleanup. Sealed verdicts use distinct exit categories: pass 0,
fail 1, undetermined or incomplete 69, cancelled 130.

The preparation uses real `case.collect` and `run.start` RPCs with exactly the
selected devices and their explicit platform/runtime coverage. It does not publish
a case version; accepting a reusable version remains a separate human action. It journals the start request ID before dispatch and
the actual run ID after the response. `run.status` observes that exact run; no CLI
subprocess owns an independent run. A previous receipt is never overwritten.
The selected Engine needs `device.manage` and the required workspace; collection
and draft execution retain their ordinary permissions.

SIGINT/SIGTERM or an observation failure admits one `run.cancel`, then observes
`run.status` until `sealedAt` confirms settlement. Only then are routes retired.
`--settle-timeout` controls that cancellation wait (30 seconds by default). A lost
start response is queried once through the original `request.status`; it never
causes another `run.start`. A confirmed Engine rejection, received directly or
read as the original request's complete API error, records `start_rejected` and
allows route cleanup without cancellation. RPC delivery/persistence errors
(`MUTATION_RESULT_ENCODING_FAILED`, `MUTATION_RESULT_NOT_DURABLE`) and
`REQUEST_PENDING_RECONCILIATION` remain unknown and retain the route obligations.
A lost cancellation is followed only by status reads,
never another cancel. If startup or settlement remains unknown, the command exits
with `LAB_RUN_UNSETTLED`, retains its request/run locator and every route closure,
and reports the unfinished resource ownership in the receipt. It does not turn
observer process exit into proof that the Engine run stopped.

Android and the HarmonyOS simulator default to a reverse carrier. A physical
HarmonyOS device uses a reverse carrier in ordinary server mode or when given
an explicit `--device-port`. Engine selects an available device
port before dispatch, excluding occupied sockets and other active or unresolved
route owners. The actual device origin is part of the route receipt and the
frozen definition; it is independent of the backend's port. Specify
`--device-port DEVICE_ID=PORT` only when the device port needs to be pinned;
an occupied pinned port fails without trying another address. An explicit
`--lan-origin DEVICE_ID=ORIGIN` selects a direct route instead, using a non-loopback
Mac interface address for the same Lab server instance; `DEVICE_ID=auto` selects
that address from the live TLS fixture declaration. Neither can be combined with
`--device-port` for that device. iOS simulator uses the explicit host origin as a
direct descriptor; physical iOS defaults to automatic fixture LAN selection, with
an explicit `--lan-origin` available for ordinary server mode or a deliberately
selected network route.
The Engine checks
the actual host socket and normal HTTPS certificate trust. A direct receipt declares
the address and host facts, not phone connectivity or an application request.
It does not bypass the phone's existing HTTP proxy. A proxy path that uses
HTTP/1.1 can pass REST while failing the HTTP/2 and gRPC checks.

Proxy routes and service routes share one atomic SQLite reverse-port owner index,
including aliases of one hardware identity across workspaces. Plans and critical
closure obligations are durable before carrier dispatch. An existing route ID only
reads the same immutable payload; a different payload is rejected. Unknown create
is never replayed. Unknown close is reconciled by read-only absence, without another
remove. Engine restart retains unresolved owners; shutdown closes only its own
resources. Inspect the original `device.route.get`/`device.route.list` records when
the receipt reports an unresolved close. Do not resend an uncertain mutation.

`open()` checks the frozen workspace authorization, actual route receipt and running server instance,
then supplies the matching device endpoint and instance in the portable
`app.launch({ arguments })` map. The iOS native executor writes this explicit map
to `XCUIApplication.launchEnvironment`; the iOS Lab reads only the launched app's
`ProcessInfo.environment` for these values. It does not fall back to command-line
arguments. This is the frozen launch-map transport, not an independent host
configuration source. Native requests include that instance; a different backend returns an explicit conflict.
A restarted backend requires a new preparation and a newly collected definition.
No previous endpoint is used as a default. QA backend requests explicitly select
the frozen host origin, including when the workspace authorizes several origins.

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
audit without a separately hardcoded case count, then checks
preparation selection/rejection and launch arguments against that collected frozen
snapshot. It also statically verifies that the production iOS executor transports
that map through `launchEnvironment` and that the Lab consumes only that channel.
It uses no device, backend or Engine connection. Any type or collection
error exits nonzero. Lab declares no automatic case recovery or retry; the first
failure is preserved. Native long press uses 1500 ms, the official Harmony UiTest API
20 minimum duration; the original Lab spec does not prescribe 1200 ms.

`python3 -m unittest discover -s lab/tests/local -p 'test_*.py' -v` exercises the
actual preparation client with local Unix RPC and HTTP fixtures, process SIGTERM,
run start/cancel/settlement and retained unknown run ownership, finally cleanup,
unknown create/close, receipt persistence failure, server replacement
and wrong-owner rejection. These fixtures do not prove device routes. Go tests under
`engine/internal/devicehostroute` cover real SQLite claims and TCP forwarding, and
provider tests run the production pinned carriers against isolated fake command
processes. None of these checks installs or contacts a device.

The rendering/component/media/startup additions use actual platform views and
players. `labStartup=on` enters the in-app splash on cold launch; normal attempts
explicitly pass `off`. This does not simulate the OS launch window. Media fixtures
are generated geometric content, checked by `python3 lab/generate-media.py --check`;
only explicit regeneration requires ffmpeg. Build inputs never download media.

See [COVERAGE.md](COVERAGE.md) for the scene matrix and the distinction between
interaction, decoder state, pixel evidence and visual/model acceptance. Parent
build and local-check results are recorded in `docs/IMPLEMENTATION-MATRIX.md`; device
acceptance of these additions remains pending.
