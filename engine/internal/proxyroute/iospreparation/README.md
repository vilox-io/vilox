# Ordinary-App iOS capture preparation

This package implements the preparation resource and a macOS command adapter.
Public registration is owned by the API/bootstrap integration. The existing iOS direct route remains a
listener/route descriptor; it is not evidence that the proxy or CA was installed.
No simulator, physical device, Mac proxy setting, keychain or trust store is
changed by planning, material generation, the tests or `build.py`.

## Authority integration

The public authority must supply every field of `Binding` from the actual
`NetworkSession`, exact listener and route owner, current device identity/boot/
connection and host public CA. `ProxyAddress` is the listener's already
bound device-reachable address, never a guessed LAN address. `CADER` is the
existing host CA certificate (not its private key and not Lab fixture TLS).
The local Engine store owns one CA across workspaces and capture windows;
workspace authorization still controls access to each session and preparation.
Planning checks its complete DER, current validity, self-signature, CA usage and
SHA-256. The simulator endpoint is explicit loopback; physical requires an
explicit non-loopback IP.

`New(sharedLeaseDirectory, platform, Hooks)` requires four hooks:

* `ValidateLive` checks the pinned Engine/session/listener/route, exact Device
  identity, boot/generation and CA. It runs at plan, initial apply and verify;
  a plan hash alone never grants a new session permission.
* `Claim` atomically links that still-current network owner and a critical
  `ResourceClosure` to this immutable plan before any dispatch. Retain the proxy
  listener until restoration is read back; a shared Mac must not be left pointing
  at a listener that session cleanup has already stopped. The callback
  should use the owner's revision/CAS and retain the full plan/journal reference.
* `Publish` mirrors each durable resource receipt to the same closure. The
  host lease remains held if publication fails. A later close can publish the
  already verified receipt without dispatching restoration again.
* `ValidateCleanup` checks the immutable original resource owner. It must permit
  an ended session to clean up its original configuration, never substitute the
  next session or reject cleanup merely because the original listener stopped.

Use one fixed, private, absolute **per-user host resource directory shared by
all Engine installations/state roots**, not a subdirectory of each Engine DB.
The file lock coordinates concurrent processes; an fsynced journal retains the
owner after process exit. There is one simulator proxy lease for the whole Mac,
not one lease per service, App or simulator. Other users/tools do not participate
in this lease; preferences CAS and external-change detection remain necessary.
Physical manual preparations use a separate exact-device lease and cannot claim
that Mac settings describe device Wi-Fi settings.

The authority must obtain explicit authorization for the exact plan hash,
binding hash, all selected service UUIDs and shared-host effects before `Apply`.
The verified human authority then calls
`WithHumanSystemAuthorization(ctx, plan, authorization, SystemApply)` for Apply,
or `SystemRestore` for an explicitly selected human close of the original plan.
This context carries exact product approval, not an OS credential. The actual
journal plan and operation are attached privately by Manager before dispatch.
The component verifies the SHA-256 of the canonical plan bytes, binding hash,
selected services, expected configuration and exact forward/inverse deltas.
Only an exact interactive request can create a fresh `AuthorizationRef`, request
`system.services.systemconfiguration.network` through public
`AuthorizationCopyRights`, and open `SCPreferencesCreateWithAuthorization`.
Security Server may display its normal authorization UI; cached OS rights may
also satisfy it. Neither outcome changes the product plan/binding/CAS checks.
The reference is freed after this transaction; no credentials or serialized
Authorization data are returned, persisted or logged. No sudo, AppleScript,
custom privileged daemon, alternative writer or runtime compilation is used.

Apple configd permits interaction in its own checks for Lock/Commit/Apply.
A noninteractive preflight therefore cannot guarantee that subsequent calls
will avoid a prompt. **Background Close never invokes a new system write**:
it returns `IOS_PROXY_INTERACTIVE_RESTORE_REQUIRED` before publishing a restore
dispatch, retaining the original lease/listener. Read-only verification of an
already restored original can still close. Only a distinct, verified human
close request can supply the exact `SystemRestore` approval. Configuration,
startup recovery, ordinary session cleanup and programmatic/MCP close never
obtain that approval. `Platform.SystemAuthorizationRequired()` is mandatory;
production `Command` always returns true, private fixture adapters explicitly
return false. OS permission errors, including SCPreferences 1003, are surfaced
without retry. Actual system authorization and system writes are unperformed
acceptance steps; fixture status injection does not establish either one.

## Netplane lifecycle adapter

`engine/internal/netplane/ios_preparation*.go` now supplies the real hooks.
Bootstrap calls `Netplane.ConfigureIOSPreparation` with the exact route-manager
Engine instance, absolute executable `ComponentPath` and `ComponentSHA256`, a fixed
cross-Engine private lease directory, and an `AuthorizeWriter(ctx, plan)`
deployment gate (`SystemWriterPreflight` for this component). There is no implicit component path or per-state-root lease.
The component hash is checked again before every invocation. A missing writer
returns `IOS_MAC_PROXY_WRITER_NOT_DEPLOYED`; no component installation, privilege
escalation, proxy write or trust change occurs in configuration or planning.
The writer gate is read-only and checks the exact product approval. It does not
claim the OS has granted rights; that happens inside the compiled component.
Returning nil cannot make SCPreferences permission 1003 disappear. A new restore
also requires the original plan's human approval and deployed component; an
already-dispatched unknown restore is only read back.

The service API is `Plan(ctx, workspace, sessionID, IOSPreparationPlanOptions)`,
`Get`, `Apply`, `Verify`, `Close`, and `Materials`. Plan options contain only
`AppID`, explicit service UUIDs and the material delivery URL. Callers cannot
supply a fabricated Binding or CA. The adapter pins the actual workspace App
scope, present iOS Device identity/boot/connection, active unborrowed manual
session, session generation, live listener lifetime nonce, manual binding,
exact ready direct route and route closure, and current listener/host CA.
SQLite revision guards cover all these owner documents at resource Claim.
New Apply is refused after a Store durability failure; cleanup still runs.

Apply authorization is `iospreparation.Authorization{PlanHash, BindingHash,
SharedHostApproved, ServiceIDs}`. Copy `Plan.hash` and its published
`Plan.bindingHash`; clients never have to reproduce Go JSON encoding. The binding
hash is derived once from the actual owner, included in the Plan hash, and checked
again in both SQLite and journal reads. Rehashing a forged binding-hash field does
not make that owner valid. Shared-host approval covers the full competing
settings shown in `Plan.Original`/`Plan.Changes`. First integration deliberately
supports **manual unborrowed sessions only**. A claimed unclosed preparation
blocks Borrow/Open/Resume of that same session, so automatic attempts cannot
silently inherit a global proxy. Neighbor sessions retain their independent
listeners; host-wide competition is coordinated by the shared file journal,
including across different SQLite state roots.

Before stopping a listener, `closeSession` marks the session unresolved to stop
new control-plane admission while still serving existing proxy traffic. For a
claimed unclosed preparation it calls `CloseIOSPreparations` and requires actual
restoration/readback plus durable `ResourceClosure` publication. Sessions without
such a resource keep the original closing fence under the registry lock. Only then are listener, bindings and route closed.
Unknown commands, external configuration changes, manual physical settings and
failed publication retain the listener and unresolved resource. The ended-session
shortcut also invokes this barrier. A failure does not force release a host lease
or replay a command. A crash between SQLite Claim and host-journal dispatch can
close with a distinct no-dispatch proof; it does not invent restoration.

Bootstrap may call `IOSPreparation.RecoverReadOnly(ctx)` to inventory original
Engine/session/plan, durable journal state and closure status. This never changes
SQL, preferences or lease ownership. Ordinary `Netplane.Recover` still reconciles
local network transport, while the iOS preparation remains pending/unknown until
its original resource is reconciled. A new Engine instance/PID does not retire
that resource. Cleanup accepts an ended original session and checks its immutable
route/owner; it never substitutes a current Device or CA for the old binding.

The owning public API must still enforce workspace/operator authorization and
serve the exact public materials over a separately authorized delivery route.
A supplied HTTPS URL is not delivery proof. Public schema/API registration and
reviewed component packaging/deployment are coordinated by the parent owner;
these source tests do not establish ordinary-App TLS or device trust acceptance.

## Plan and lifecycle

`Plan` captures the current host UUID/UID, current network-set UUID, complete
service inventory (UUID/name/BSD interface/enabled state), full Proxies protocol
dictionaries, independently read applied service state and effective global
proxy dictionary. `primaryRoutes` records actual IPv4/IPv6 primary service UUIDs
and their live interfaces from the same system read. `primaryServices` is the
distinct sorted UUID index, not a route alias. Explicit selected UUIDs must equal
that index exactly: missing routes, extra non-primary services, missing interface
facts and duplicate families are rejected before any system command. A display
name or first-service selection is rejected.
The proposed delta enables explicit HTTP/HTTPS capture, disables PAC/discovery/
SOCKS/FTP and clears bypass rules. Unknown keys and disabled endpoints remain
in the complete before/after dictionaries. The user must review the competing
proxy and bypass changes; these affect other processes and simulators.

`Apply` claims the resource and saves `applying` plus the host lease before the
single command. The Swift writer obtains `SCPreferencesLock`, re-reads and
compares the pinned inventory/configuration, validates every delta, stages all
services, commits once and applies once. A failure after commit is unknown.
An independent read checks persistent configuration, applied per-service state
and the effective global endpoint/bypass settings before `proxy_configured`.
Each actual primary route must also have a matching `__SCOPED__[interface]`
policy for that selected service: HTTP/HTTPS endpoints, PAC and bypass decisions
are checked, rather than blanket rejecting a normal scoped dictionary. The
configured BSD interface name is not substituted for this live route fact.
Unselected scopes remain untouched and provide no capture proof. Supplemental,
domain and App/service-specific overrides remain unconfirmed; they are not
ignored. Neither global nor selected-service configuration proves App TLS or
traffic attribution.
This state still has `trustVerified=false` and `appTlsVerified=false`.

Repeated apply is a query. `Verify` is read-only and can reconcile an unknown
write from current facts. It never reissues the command. `Close` restores only
when the full current service configuration equals this plan's intended values.
Intervening external changes remain untouched and the lease stays unresolved.
Restoration is saved as `restoring` before its single dispatch; a repeated close
only reads afterward. `closed` with `restoreVerified=true` requires independent
readback of the exact original preference/applied/effective state. A never
dispatched planned/rejected record can close without claiming restoration.
No expiry timer, process exit or transport success proves restoration.
Even a known before-effect restoration rejection retains the original lease;
this package does not mint a new authorization or retry it. It reports
`restore_rejected` separately from an unknown dispatch. An operator can restore
the original values under separately reviewed authorization; close then only
reads the resulting state. Cancellation/denial preserves the original rejection
code on repeated close; it does not become an unknown dispatch. The same ID
cannot request authorization again. A rejected Apply has no effect and releases
its lease after durable publication; a new Plan with new exact approval is
required to try again. A rejected restoration keeps the original host lease and
requires separate manual restoration followed by read-only reconciliation.

## Certificate/profile/QR materials

`Materials` creates exact public `ca.cer`, an **unsigned** root-CA-only
`capture.mobileconfig`, an HTML setup/removal guide, SHA-256s and a PNG QR code
whose payload is the exact supplied HTTPS delivery URL. The caller owns and
authorizes that temporary material route; this module starts no server and
invented/demo URLs are not device delivery proof. No Wi-Fi password, CA private
key, hidden Wi-Fi payload or automatic installation is included.

For physical iOS, `Apply` returns `manual_pending`. The guide requires recording
the original Wi-Fi proxy settings, configuring the explicit endpoint, reviewing
and installing the profile, and enabling full certificate trust. Verify cannot
read these device settings and returns manual action required. Close remains
`restore_pending`; user confirmation does not pretend to be configuration
readback. A future separately trusted device readback/acceptance integration is
needed to prove closure. The simulator likewise requires separately authorized
CA installation; this package never calls `simctl keychain`.

Actual ordinary-target-App TLS traffic through the current listener, durable
flow/exchange evidence and independently justified App attribution are still
needed for capture acceptance. A profile, QR scan, listener probe or Lab-only
TLS anchor cannot supply that proof. Custom stacks/certificate pinning may
bypass or reject this system proxy. There is no per-App isolation claim.

## Checks

```sh
cd engine
go test -race ./internal/proxyroute/... -count=1
python3 internal/proxyroute/iospreparation/build.py --output /absolute/artifacts/ProxyPreferences
```

On macOS, tests compile the actual Swift component, read real SystemConfiguration
before/after, generate a QR and decode it with Apple Vision. Write tests invoke
the same component's shared CAS/delta logic against an explicitly separate private
temporary plist under a POSIX lock. They do **not** invoke the real system writer
or claim to verify its privileged commit/apply path. Tests include stale plans,
session/boot/CA replacement, concurrent Managers and persistent lease ownership,
external edits, missing applied/effective readback, primary route/interface/index
changes, scoped-policy/PAC/bypass mismatch, domain/App overrides, before-dispatch closure
publication failure, commit-with-lost-stdout, no replay, exact restoration and
physical material/manual-pending boundaries. Compiled-component authorization
tests exercise missing approval, hash/binding/op/service/delta/snapshot mismatch
and a fake host before any OS authorization. Cancellation, denial and interaction
not allowed are injected only into the private plist endpoint; they test durable
known-no-effect settlement, repeated original IDs, restart and the human restore
boundary. In-memory tests are state-machine
fixtures; neither type of fixture is device or ordinary-App capture evidence.

Set `IOS_PREPARATION_EVIDENCE` to an existing private artifact directory to retain
read-only system snapshots, isolated lifecycle receipts, QR PNGs and example
physical materials. Example bindings/CAs are fixtures, not authorization-ready
live session plans. The component build contains arm64 and x86_64 slices targeting
macOS 13 and uses only Apple system frameworks; the Go module adds no dependency.

Apple references: [preferences lock](https://developer.apple.com/documentation/systemconfiguration/scpreferenceslock(_:_:)),
[commit and separate apply](https://developer.apple.com/documentation/systemconfiguration/scpreferencescommitchanges(_:)),
[root certificate payload](https://github.com/apple/device-management/blob/release/mdm/profiles/com.apple.security.root.yaml),
[Mac network service proxy settings](https://support.apple.com/guide/mac-help/mchlp2591/mac),
[Apple's scoped proxy construction](https://github.com/apple-oss-distributions/configd/blob/main/Plugins/IPMonitor/proxy-configuration.c).
The last source explains the observed interface-keyed readback shape; no private
SystemConfiguration function is called by this component.

Authorization references:
[public authorization preferences API](https://developer.apple.com/documentation/systemconfiguration/scpreferencescreatewithauthorization(_:_:_:_:)),
[public rights acquisition](https://developer.apple.com/documentation/security/authorizationcopyrights(_:_:_:_:_:)),
[Apple scutil's public API use](https://github.com/apple-oss-distributions/configd/blob/main/scutil.tproj/prefs.c),
[configd's interaction-enabled authorization checks](https://github.com/apple-oss-distributions/configd/blob/main/SystemConfiguration.fproj/helper/SCHelper_server.c).
The OS's network right name is documented by Apple's source in
[SCPreferencesPrivate.h](https://github.com/apple-oss-distributions/configd/blob/main/SystemConfiguration.fproj/SCPreferencesPrivate.h);
the component uses that string with public Security APIs, without importing a
private header or calling a private function.
