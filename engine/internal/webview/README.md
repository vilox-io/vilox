# App-owned WebView transport

`Manager` is an Engine-owned protocol adapter. It does not acquire a lease,
create another input journal, or expose arbitrary JavaScript evaluation to an
author. Public DTOs are aliases of the generated `contracts.Web*` types.

An Orchestrator caller supplies its checked `Scope`, the selected Device, and a
fresh settled native Observation. The caller must also call
`Authority.CurrentObservation` after a read before publishing the result. This
detects a completed native input during the protocol read. Every DOM input goes
through `Authority.Input` and then `Manager.Execute`; Execute checks the actual
persisted dispatch record, owner, attempt, hold, payload hash, epoch and active
input ID. It returns `verified_tool_receipt` only for a matching protocol reply.
It never returns a native journal sequence or settles an unknown input through
the native journal.

The retained remote Document, root, and captured node objects establish DOM
identity. A page reload, URL change, iframe document replacement, shadow-root
replacement, or equal-looking replacement element cannot silently receive an
action intended for the old object. Read and input paths verify the foreground
App and platform owner before and after protocol work. Debugger disconnection
or loss of a mutation reply is uncertain and is never retried.

`dom_snapshot` evidence has the versioned payload
`{version:1,binding,captureId,complete,total,elements}`. The returned canonical
`WebInspection` envelope adds the actual `evidenceRef` after the artifact exists.
Engine checks use this evidence with source strength `dom-tree`; it is not a
native platform-tree or a physical-device receipt. Password/hidden values are
not returned; the workspace's original-data evidence contract also applies.
This package does not grant DOM evidence model-read permission.

Platform prerequisites are explicit:

- Android uses the selected ADB transport and the exact App process identity.
  A debug socket's PID-shaped name is insufficient: `run-as` must prove that
  the socket inode is owned by that debuggable App process. Each forward is
  recorded before creation, uses `--no-rebind`, and is removed only after exact
  device/local/remote ownership checks.
- Harmony uses the frozen App `webviewPort`, BundleManager's exact App UID,
  native foreground, main PID/start identity, and the unique kernel TCP socket
  inode/UID. `/proc/PID/fd` access is not required. Each HDC forward retains its
  exact ownership in its own in-memory state.
- iOS Simulator uses only the selected CoreSimulator's `RWI_LISTEN_SOCKET` and
  installed App executable/PID/start identity. Physical iOS uses an existing
  CoreDevice tunnel, verifies the selected UDID in the RSD handshake, and opens
  `com.apple.webinspector.shim.remote`. It does not pair, mount an image, launch
  Safari, or start a tunnel. CoreDevice's exact installed executable/PID plus
  the WebKit App-connection generation and retained Document objects provide
  the physical App binding; no process-start timestamp is invented.

DOM `web.scroll` is a separate admitted, single-send input with a protocol
receipt. Offscreen click/fill first scrolls the retained target, then captures
new DOM and native state before admitting the activation. A failed, uncertain
or cancelled scroll never dispatches a follow-up click/fill. Inspection and
assertion reads do not scroll; hidden, disabled, protected or replaced nodes
remain unavailable. Explicit `scrollIntoViewIfNeeded()` uses the same path.

Frame/shadow scopes are explicit and bounded. Same-origin frames, including
`about:srcdoc`, and cross-origin frames share one protocol binding path. Each
frame retains its actual owner node, parent Document/root, protocol frame ID,
normal execution context, and child Document. CDP uses `DOM.describeNode` and
Runtime context events, routing cross-process frames through attached sessions
on the existing page connection. WebKit uses `DOM.requestNode`/DOM node events
and `Runtime.executionContextCreated`, including frame targets on the owned
inspector relay. The child URL must equal the author's absolute expected URL.
No page JavaScript crosses the same-origin boundary, changes browser security,
or selects a different debugger page by URL. A closed shadow root, lost frame
context or replaced owner/document stays unavailable. Shadow hosts may be
inline or `display:contents`; target hit testing follows the composed tree,
without requiring the host's own center/box to cover its child. Frame input
checks target-point projection and occlusion in every ancestor document.
An offscreen frame scrolls its retained ancestors and target within one admitted
input; a partial/lost scroll remains uncertain and never activates the target.
DOM click/fill
are semantic DOM operations and do not claim a browser `isTrusted` event or a
physical pointer/keyboard gesture.

`CloseDeviceOwner` closes only the selected owner's device; `CloseOwner` closes
all its devices. `CloseAttempt` retires that attempt's protocol pages and remote
objects after the caller has drained operations and committed its evidence
references; the run's browser/forward stays available for the next attempt.
Pins and contexts are scoped to the actual attempt, independent of the first
attempt that established the run's forward. A new explicit bind may retire a
restarted App's old browser and establish its current owner; existing bindings
never reconnect or follow it. `Close` drains this Engine's registered owners on
orderly shutdown without closing its DB. A resource is open only while its
owning module retains it in memory; process exit ends it, with no recovery or
reconciliation.

The headless Chromium test uses an isolated temporary profile and a local HTML
fixture. It proves the CDP/DOM core, including stale-node and navigation checks.
The cross-site test verifies an actual separate iframe renderer/session and
that `contentDocument` remains inaccessible to the parent. WIR protocol tests
use explicit in-memory peers. Neither test is a three-platform
simulator or physical-device acceptance result.

Protocol sources: [CDP DOM](https://chromedevtools.github.io/devtools-protocol/tot/DOM/),
[CDP Runtime](https://chromedevtools.github.io/devtools-protocol/tot/Runtime/),
[WebKit DOM](https://github.com/WebKit/WebKit/blob/main/Source/JavaScriptCore/inspector/protocol/DOM.json),
[WebKit Runtime](https://github.com/WebKit/WebKit/blob/main/Source/JavaScriptCore/inspector/protocol/Runtime.json).
