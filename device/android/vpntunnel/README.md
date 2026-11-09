# Owned Android VPN library

This library builds the JNI packet engine and Android NetworkSession/route
controller. The main App compiles the existing VPN sources and generates only
its native libraries through Gradle; its manifest declares the Service and
consent Activity. Canonical Native operations and the Engine route lifecycle
use the same owned capture plan. Build success alone does not establish App
traffic acceptance; runtime evidence is recorded in the implementation matrix.

## Local build and verification

Only the installed tools/cache are used: Go 1.27.3, JDK 17, Gradle 8.13,
AGP 8.10.0, Kotlin 2.2.21, API 36, and NDK 27.2.12479018. The minimum native
API is 24; arm64-v8a and x86_64 are built with 16 KiB ELF load alignment.
No gomobile, SDK download, emulator download or Go toolchain update is needed.

From this directory:

```sh
python3 build.py --host
python3 test_jni.py
python3 build.py --sdk "$ANDROID_HOME"
../../../.toolchains/gradle-8.13/bin/gradle testDebugUnitTest assembleDebug --offline --console=plain
```

`build/host-receipt.json`, `build/build-receipt.json` contain actual tool
versions, binary bytes and SHA256. `build/jniLibs/<ABI>/elf.txt` contains ELF
headers and load alignment. The AAR is `build/outputs/aar/vilox-vpntunnel-debug.aar`.
These generated outputs are ignored, not committed source. The Debug AAR
contains production VPN classes and both JNI libraries. Main Engine/SQLite
packages appear only in Go integration tests, not the native library.

The real JVM loads the host c-shared library with `-Xcheck:jni`. A test-only
Unix datagram socketpair stands in for the TUN FD. Real packet bytes traverse
native FD I/O and gVisor; a real UDP server supplies DNS responses. It checks
pre-connect protection, rejected protection zero dispatch, the historical
UDP443-zero-socket behavior (superseded by the transparent UDP relay below),
actual JNI root-kind/at event shape without the old envelope or JNI sequence,
event-publication failure auto retirement, live-handle release rejection,
construction-failure ownership, and peer-observed FD closure after Stop/Wait.
Full output is `build/host/jni-smoke.log`. HotSpot reports Go c-shared signal
handler changes on macOS; those warnings are retained in the log. This is not
ART execution or a proof of signal interoperability on an Android device.

Robolectric API 24/35 tests cover exact UID and shared-UID membership, Agent
UID exclusion, package visibility, genuine-platform-grant gating, frozen
network/owner, and consent Activity destroy fencing. Graphics rendering is
irrelevant and uses legacy shadows. These are platform-boundary unit tests,
not actual system consent or kernel VpnService/TUN tests.

## Controller contract

`VpnCapturePlan` freezes capture/generation, NetworkSession/route IDs, plan
hash, exact package/UID allowlist, numeric carrier endpoint, observed primary
DNS address, and the underlying Android network handle. The observed DNS
address is provenance, not a selected upstream resolver. Android API 29+ uses
`DnsResolver.rawQuery` on that exact Network; Android owns server selection and
Private DNS policy. The raw query and answer bytes cross JNI unchanged, with
no additional proxy cache, fixed resolver, or application retry. Older Android
versions explicitly reject this capture capability before starting resources. A test attempt never creates its own VPN
or duplicates the Netplane binding ledger. A different plan/owner is refused
until the preceding owner has confirmed retirement.

`prepare` validates all target UIDs and the complete shared-UID package set,
excludes the Agent UID, and refuses another active VPN. Android package
visibility filters shared-UID siblings too, so API 30+ requires
QUERY_ALL_PACKAGES; absence fails with VPN_PACKAGE_VISIBILITY_INCOMPLETE.
The library declares that permission. Any distribution policy review belongs
to the product owner; narrowing launcher queries cannot prove the same fact.

`launchConsent` explicitly launches the nonexported preparation Activity. It
registers the dispatched producer before asking Android to start it, so Stop
cannot retire a late Activity before its real onDestroy. The Activity uses
VpnService.prepare and the actual system result; a claimed RESULT_OK without
a platform grant remains denied. Cancellation finishes its own dialog request
and Activity. A thrown dispatch leaves an unresolved owned producer, never a
successful retirement. Late/stale Activities never start capture.

`start` requires the platform grant and frozen UID/network again, loads JNI
before requesting the foreground service, and uses Builder.addAllowedApplication
for every target with nonempty allowlist. It establishes actual IPv4/IPv6
routes and DNS virtual addresses, not Builder.setHttpProxy. Every Go outbound
socket calls VpnService.protect before connect and binds the same socket to
the frozen underlying Network via a temporary duplicate. Failure rejects
that socket; changed package identity/network, revoke, service destruction,
or user notification Stop cancels capture. No appops or consent bypass exists.

`stop` is for an executor thread; -1 follows the caller with no implicit
budget, 0 requests stop without blocking, positive milliseconds are that
caller's budget. It waits for Go Stop/Wait, global callback release, actual
Service.onDestroy and observer cleanup. Incomplete closure is unresolved,
not success. Status retains actual transport errors separately from closure.
The same owner can be reconciled by an explicit later Stop, without traffic
replay or constructing another VPN. Android's single-VPN-per-profile policy
means this controller never takes over an existing VPN.

The JNI API is deliberately narrow: start(adoptedFd, config, callbacks),
stop(handle), waitForRetirement(handle,budget), release(handle). FD ownership
passes on entry even on failure; typed StartFailure.fdClosed records the
confirmed failure cleanup. Start JSON accepts only numeric `proxyAddress`;
unknown/trailing input is rejected. Java callbacks provide raw DNS exchange and
owner cancellation, socket protection and durable event publication. DNS errors
remain errors, and every stop cause cancels pending resolver work before joining
producers. Registry/global refs are retained until native retirement, followed
by the platform callback executor joining; cancellation is never a fake answer.

Go OnEvent emits one JSON object with root `kind`, the event's root transport
fields and UTC RFC3339Nano `at`. It never emits an `event` envelope or a JNI
`sequence`. The App journals the exact UTF-8 string and supplies the sole
authoritative durable sequence on `NativeNetworkCaptureEvent`; its hash and
original bytes pass unchanged to the Engine's root-kind classifier. App
lifecycle events keep their existing root `kind: "capture_state"` plus `facts`.
There is no reader for the removed Go envelope.

## Main App build and remaining acceptance

The main App compiles sources under `app/src/main/java/.../vpn` once and has
no AAR dependency. `:app:buildVpnNative` declares production Go/C/header,
module lock files, build script, Go version and installed NDK metadata as
inputs, with `app/build/generated/vpntunnel` as its output. Changed or missing
outputs rebuild from source. `:app:verifyVpnNative` always checks the current
source/tool/binary receipt, JNI exports and 16 KiB ELF alignment before
preBuild/native merge. Every assemble therefore builds or verifies both ABIs;
it does not consume the standalone library's prebuilt directory.

From `device/android`, after the product owner regenerates NativeIdentity:

```sh
../../.toolchains/gradle-8.13/bin/gradle :app:testDebugUnitTest :app:assembleDebug --offline --console=plain
python3 vpntunnel/verify_apk.py --sdk "$ANDROID_HOME"
```

The main manifest adds only the reviewed VPN Service, nonexported consent
Activity and required network/package visibility/system-exempted foreground
permissions. Existing RuntimeService, instrumentation and permissions remain.
APK verification checks actual packaged classes, NativeIdentity constants,
merged manifest, exact post-strip SO bytes and 16 KiB ZIP/ELF alignment.
The canonical native boundary is now routed by NativeRuntime at
`/v2/network-capture/{prepare,consent,start,status,stop,events}`. Requests and
responses use the generated native schema. Current Bootstrap device,
preparation and allowedApps are authoritative; prepare resolves actual UIDs
and pins the immutable plan hash. The captureId/generation pair cannot be
rebound to another complete owner. UI session replacement/close neither
retires the capture nor blocks its status/Stop via the UI lifecycle lock.
Stop requires an explicit caller timeoutMs; zero requests cancellation and
returns current retirement facts. Lost mutation replies are inspected by
requestId, never dispatched again under the same ID.

The App-private journal fsyncs each operation admission and event publication.
Event frames retain exact eventJson UTF-8 plus SHA-256, indexed by a durable
sequence; events pages read a fixed high-watermark and expose only fully
committed frames. Journal failure returns false to JNI, stops capture and
remains explicit in status. A response beyond the existing 8 MiB native
transport budget fails explicitly; no event is silently truncated or deleted.
A cold reader preserves durable facts but cannot re-adopt a previous process's
unretired resources. This journal has not by itself been ingested as Engine
NetworkSession/binding completeness evidence. Native operations also do not
invent HTTP Flow facts or grant target-app evidence strength from route-only
proof. Engine lifecycle integration and actual-device acceptance remain
separate work.

The current carrier classifies client-first bytes before CONNECT. Server-first
TCP is unsupported; standard HTTP methods are decoded while extension methods
are opaque. h2c is unsupported and TLS HTTP/2 works in historical host packet
tests. External UDP now retains its original destination through the protected
socket path and is transparently relayed, including QUIC. Original UDP packets
are synchronously journaled at TUN Read before gVisor delivery and at TUN Write
with its actual transferred length/error. The existing observed finite native
watermark therefore covers original packets before socket queues; unknown
protocols, fragments, truncation and relay failures retain their gaps. Strict
per-packet request-domain exclusion belongs to the Engine. This source
change has not been built or verified on a device in the current task.
CA installation and target-App trust,
pinned TLS, OEM foreground/background/consent behavior, process death,
restoration, real underlying-network binding and actual allowlisted App
traffic still require the authorized product/device chain. No universal
transparent-capture or device-ready claim is made from this library build.

Sources: [Android VPN guide](https://developer.android.com/develop/connectivity/vpn),
[VpnService reference](https://developer.android.com/reference/android/net/VpnService),
[JNI thread/ref rules](https://developer.android.com/ndk/guides/jni-tips),
[AOSP shared UID filtering](https://android.googlesource.com/platform/frameworks/base/+/refs/heads/main/services/core/java/com/android/server/pm/ComputerEngine.java),
[foreground service types](https://developer.android.com/develop/background-work/services/fgs/service-types).
