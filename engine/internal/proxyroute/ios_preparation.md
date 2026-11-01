# iOS capture preparation boundary

The existing iOS direct route proves that a particular Engine proxy listener is
reachable. It does not configure macOS or iOS proxy settings, install a CA, prove
target-App TLS trust or attribute captured requests to an App. A route descriptor
must not be reported as successful capture preparation.

## Simulator: review before a shared-host change

The product plan proposes a macOS system proxy while simulator capture is active.
Apple documents this as a setting on a Mac network service, not a simulator-only
setting: [Change proxy settings on Mac](https://support.apple.com/guide/mac-help/mchlp2591/mac).
The system proxy dictionary can be read through
[`SCDynamicStoreCopyProxies`](https://developer.apple.com/documentation/systemconfiguration/scdynamicstorecopyproxies(_:)).
No verified public process-scoped simulator capture path is implemented here.

Changing a Mac service can affect other simulators, browsers, author Workers and
parallel tasks. The current multi-task host therefore must not silently apply
that change. The following is a preparation design for review, not a new public
API or permission to execute it.

1. A read-only plan binds an immutable plan ID/hash to the current Engine instance,
   UID, session/listener identity, simulator UDID/boot identity, target App ID,
   endpoint address and CA SHA-256 fingerprint. It reads the actual network
   service IDs, HTTP/HTTPS proxy enablement and endpoints, PAC and bypass settings.
   The plan lists every affected service and the exact proposed delta. A pending
   plan has `proxyVerified=false` and `trustVerified=false`.
2. Applying the plan requires explicit authorization for that exact plan hash and
   its shared-host service scope. An exclusive durable host-proxy resource belongs
   to the Engine/session. A different active owner blocks preparation. The Engine
   compares the current preferences to the frozen original values immediately
   before its one write; a changed service set, endpoint, CA or simulator boot
   invalidates the plan. It must not select the first service or rewrite a service
   based on its display name.
3. Before dispatch, the durable closure contains both the original preferences
   and intended values. The implementation must use the platform's configuration
   transaction/authorization mechanism. A permission failure or unknown write
   result is a preparation failure requiring reconciliation, not a signal to
   retry or overwrite another task's settings.
4. Certificate preparation is separate and binds the exact CA fingerprint to the
   exact simulator UDID and boot identity. `simctl keychain add-root-cert` is a
   mutating operation and must use the approved plan. Installation alone is not
   proof that a target App accepted a proxy-issued certificate.
5. On end/cancel, restoration compares current preferences with the values this
   resource actually wrote. Only an exact match may restore the original snapshot.
   A user or another tool's intervening change leaves the resource unresolved and
   reports the conflicting service and current state. An Engine restart reconciles
   the same durable owner; it cannot infer successful restoration from process exit.

The formal entry point should expose planning separately from authorized apply,
and return per-step receipts for proxy configuration, CA installation, TLS trust
and restoration. Planning must not mark those steps complete. Its public DTO and
authorization integration remain owned by the Engine contract/authority layer.

## Physical iOS

Proxy configuration and certificate trust are user-visible device setup steps.
The plan must identify the current device, reachable proxy endpoint and CA
fingerprint and present the required Wi-Fi/profile/trust actions. It must not
silently alter Mac trust or substitute an old LAN address. A profile install
receipt and manual confirmation still require a real target-App TLS request
through the current listener before reporting TLS capture as verified.

## Acceptance and attribution

Acceptance requires the actual target App, its ordinary network stack, the current
prepared route, and resulting durable Flow/exchange/body evidence. An Engine
loopback request or a Demo-only URLSession proxy override does not prove App
capture. A Mac system proxy can also receive unrelated processes' traffic, so
route-only evidence must remain route-only until an independent trusted producer
proves App identity. The preparation path must preserve this source strength in
network assertions and reports.

This change adds no system proxy/trust mutation. Simulator process isolation,
shared-host authorization/lease implementation, physical-device setup and genuine
target-App acceptance remain pending platform work.
