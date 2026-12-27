# Harmony UiTest boundary

The Harmony App executor reads native UI state and submits input through one
official UiTest extension process. Importing `@ohos.UiTest` in another process
opens a competing AAMS connection, so that path is absent.

The adapter was traced against OpenHarmony `testfwk_arkxtest` commit
`a9a8b4700b0b79ee0057f36de6e351d7e647a656`:

- `uitest/addon/extension_c_api.h` and `extension_executor.cpp` define official
  `startCapture("dumpLayout")` and `callThroughMessage({api,this,args})` APIs.
  The retained Apache-2.0 header is in the `vilox-device` repository
  under `device/harmony/uitest`. Vilox Device compiles
  its adapter for arm64 and x86_64 with the official installed NDK and packages
  both products in the main HAP. Setup selects one bridge binary and transfers
  it through the loopback forward. The bridge accepts only the executor's fixed
  API allowlist, validates caller types and request framing, and never retries.
- Screenshot descriptors are opened and immediately unlinked inside the same
  UiTest process. Bounded PNG bytes return directly over loopback. Neither a
  shell output path nor an App sandbox mount is a capture transport.
- `uitest/core/frontend_api_handler.cpp` defines `On.accessibilityId` and
  `Component.getAccessibilityId` as the numeric accessibility identity;
  `On.id` / `Component.getId` are business resource ids. The executor uses
  actual native component handles, releases temporary backend objects at the
  operation boundary and retains one driver handle for the active session.
- `uitest/core/ui_model.cpp` serializes real child edges, accessibility id,
  host window id, hashcode, bounds, visibility and interaction attributes.
  `widget_operator.cpp` resolves retained widgets for click/replacement input.

Combined observation reads the focused window and display geometry, then
the layout and screenshot in sequence. The two reads share a capture sequence.
The UI can change between them, especially during animations or slow screenshot
encoding. A missing focused window in a transitional layout invalidates the
observation. Malformed or unavailable capture remains an error. Capture-local
public node ids are separate from native identity.

Selector input checks the stored accessibility/window/hash tuple in a fresh
layout, resolves its unique native handle, checks current facts, and validates
its identity again before dispatch. Equal text, resource id, geometry or list
position cannot replace a different native target. Unsafe numeric identities
and ambiguous targets fail before dispatch.

The API-23 runtime did not export the App SDK's `Driver.dumpLayout` method, and
its App sandbox could not read shell-generated files. A separate read-only
extension captured 61,818-byte trees alone but lost its AAMS connection after
the App opened another UiTest connection (`REGISTER_LISTENER_FAILED`). Those
routes were rejected; their probes do not prove coexistence or acceptance.
The single-process adapter still requires same-source Demo runtime acceptance;
compilation and boundary tests are reported separately from device results.
