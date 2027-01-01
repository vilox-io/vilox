# Changelog

## 0.7.3 (in development)

- Distinguish an unreadable UI condition from a confirmed wait timeout. Keep the original screenshot when a combined observation has no accessible tree.
- Show missing evidence on passing attempts in run diagnostics, Studio and the JUnit report. Reports identify affected steps and missing artifact kinds.
- Record the input frame separately from the evidence frame. Device 0.1.9 distinguishes a changed Android window from a blocked swipe path and preserves unknown keyboard state when the observation root is unavailable.
- Keep the full movement path of an explicit Android swipe when a synchronous input call runs past a planned sample time.

## 0.7.2

- Skip Engine notification after a successful update when this installation has never started an Engine. Invalid runtime state and failed notifications still surface as warnings.
- Archive the UI assertion value, screenshot and tree from the same evaluated frame. An unavailable text, visibility or check state cannot satisfy an assertion.
- Separate operation reads from later evidence collection in run details. Device 0.1.8 reports how long HarmonyOS spends observing, serializing and compressing each response. Use the transfer ID to find the matching send in the device log, including when the host receives only a partial response.

## 0.7.1

- Use Vilox Device 0.1.7 to stop XCTest from recording a movie for the lifetime of an iOS automation session. Vilox screenshots and failure replays remain available.
- Prepare a HarmonyOS simulator again after a cold boot without restarting the Engine. The previous UiTest bridge can be released once its exit is confirmed, including during Engine shutdown.
- Skip the HarmonyOS Settings visit when a prepared simulator already uses the requested capture proxy and there is no pending change to restore.

## 0.6.9

- Inspect case and device pairs before running. Select ready cells and explicitly include cells whose only uncertainty is device CA trust. Keep image authoring in the case delivery workflow.
- Pause dispatch at a cell boundary, resume with the same frozen inputs, and continue only cells still untouched after cancellation, interruption and related reruns.
- Compare failures against up to 20 previous runs of the same application, test and device. Remap devices for a single failure group. Local checks with current inputs reuse the original project, explicit scene and build selector. Preflight identifies missing build information for resources that follow the app build.
- Use the bundled Vilox Skill from the installed runtime and MCP resources. Request a UI tree with `device observe --projection tree`, pixels with `pixels`, or both with `combined`. Qualification and reruns preserve the chosen logical application.
- Start live views at the workspace snapshot, bound event retention and signal gaps to subscribers. View prefix state with `case record get`. Send original review frames up to 4 MiB each.
- Navigate from an example, saved AI draft or failed run to the editor. Check a draft and debug ready cells before qualification.
- Preview platform-specific and shared references, compare local packages with a catalog source and look up publication receipts. Track reference changes in impact analysis. Keep related reruns together during retention and manual deletion so continuation evidence stays available.

## 0.6.8

- Use `ctx.agent.check` for semantic checks, case reference images and observations selected within an attempt. Reference comparisons record visible facts and the decision for each requirement.
- Review saved run steps without driving a device. Keep the original verdict and the history of independent model reviews.
- Package reference PNGs with cases. Select a device for local authoring or update a specific image from a completed run. Review the files in the case publication preview before sharing.
- Migrate pixel comparison calls and approved images to named reference checks. The previous candidate approval commands and pixel thresholds have been removed.

## 0.6.7

- Keep editor history with its document, restore focus after closing a dialog and bring a linked run step into view.
- Scope Studio events to the active workspace and keep pending session updates with their original conversation.
- Serialize Mock edits and reloads. Show catalog entry problems while keeping valid entries available.
- Use Vilox Device 0.1.5 to install the selected HarmonyOS build once per device batch even when the version code matches.

## 0.6.6

- Use Vilox Device 0.1.4 for per-user Android operations, foreground checks, native input dimensions and preparation cleanup. Resolve selector geometry again when a keyboard transition invalidates a contact before dispatch.
- Reproduce runs from private frozen inputs. Isolate each Worker attempt and include replay data referenced from authored tests.
- Record the application and package for each attempt. Resolve failures and rerun outcomes from archived facts across history, comparison and trends.
- Preserve the exact screenshot frame for image matching and local vision with `ctx.ui.screenshotFrame(image)`. Review and publish the image from the selected baseline candidate.
- Freeze capture routes and recording windows, preserve request counts after cache eviction and report upstream TLS failures in network evidence.
- Respect the remaining test deadline, preserve uncertain write outcomes and drain queued work before an update takes over.
- Apply confirmed task decisions once. Reject generated assertions that disagree with the reviewed expectations.
- Validate CLI selectors and input forms before dispatch. Bind the local login service, Worker and Studio to the selected installation.
- Verify plugin source and installed package identity, mount resources by input and guard endpoint lifetimes. Expose author fields and host inputs through `vilox plugin check`.
- Require the pinned Device source and signed mobile runtime at release time. Include the mobile dependency inventory and its supporting materials.

## 0.6.5

- Save case edits against the version read by the editor. Use `createOnly` for imports and preserve the original TypeScript when adding recorded steps.
- Revalidate application changes, reviewed automation scopes, simulator choices and the final device pairs selected for a rerun.
- Use the restricted MCP endpoint and show the impact of an approval before an operator confirms it.
- Bind model edits and publication credentials to their reviewed destinations. Protect previously secret plugin settings across upgrades.
- Publish only reviewed source, branch and file revisions. Report partial results when a later remote operation fails.
- Show capture ownership from the Engine and release temporary observations with their originating operation.
- Keep concurrent update downloads isolated and replace only verified build output directories.

## 0.6.4

- Resolve the recording target from the original case and application before resetting or launching a device app.
- Use the same validated storage policy for manual and scheduled cleanup. Recheck each selected archive before removal.
- Preserve the selected project in regression plans. Compare effective test options and the selected Mock scene with their frozen inputs.
- Add an implementation guide for maintainers and AI assistants, including call paths, ownership and verification commands.
- Run all Engine packages and Studio regressions in CI. Replay frozen Worker inputs and verify stable case identity and registration diagnostics.
- Check module boundaries using resolved Go imports and align setup, extension, approval and evidence guides with the shipped code.

## 0.6.3

- Target a single platform with `vilox status --platform android`, `ios` or `harmony`. Scope optional tool setup to the chosen platform.
- Preview an extension repository in Studio, CLI or MCP before saving it. Inspect the revision, package counts and validation problems.

## 0.6.2

- Review version trends and case assets with Studio or `vilox run quality`. Group results by application, platform, declared build and commit. Keep unknown versions separate and count missing evidence independently.
- Find changed, removed and unverified case files and return to the most recent run to inspect evidence or plan a targeted regression.

## 0.6.1

- Preview affected tests on a completed run's devices in Studio, CLI and MCP. Review changed inputs, previously unresolved cells, new tests, removals and platform exclusions before starting a regression run.
- Send the exact same nonempty cell selection to `run preflight` and `run start`. Existing callers can continue to omit cells for the full matrix.

## 0.6.0

- Compare archived inputs with current workspace files and inspect recorded app and device versions in Studio, CLI and MCP.
- Use `vilox run diagnose --run-id RUN_ID` for grouped symptoms and `run triage` for individual evidence. Each group preserves its representative attempt, missing evidence and next check.
- Recheck a release candidate from its original Lab archive without submitting another run.

## 0.5.1

- Link failed checks to the preceding input receipt and target geometry. Show the author failure stage when no step was recorded, and identify overlapping network observations without adding their counts.
- Archive layout evidence from the checked frame and compare baseline stability within the recorded crop.
- Select disk references using the same cases, devices and repeat count. Compress completed attempt logs during the batch and preserve late records.
- Preserve the worker deadline when cancellation interrupts a read.
- Account for macOS proxy exceptions when capturing explicitly selected iOS Simulator hosts. Restore the settings owned by Vilox when capture ends.
- Release acceptance covers all 65 reviewed Lab cases on Android, iOS and HarmonyOS simulators.

## 0.5.0

- Check devices, enabled plugins, selected mock scenes, baseline inputs and host disk space before a run with Studio or `vilox run preflight`. Stop dispatch when the host runs out of space or exceeds its quota.
- Inspect the failed assertion, linked network observations and the first verifiable difference from an earlier comparable pass. Studio, CLI and MCP share the same `run.triage` evidence. The read-only assistant can cite steps and flow IDs.
- Attach observation batches to custom value assertions and inspect which matching condition excluded a request. Studio folds consecutive observations and links to the corresponding request, source and snapshots.
- Capture component unions and enclosing regions on the same frame. Preserve tree completeness and gRPC trailers.
- Use Vilox Device 0.1.2 for bounded launcher shutdown and clearer prerequisite checks. Re-prepare devices after upgrading.
- Release validation covers the 65 reviewed Lab cases on each of the Android, iOS and HarmonyOS simulators.

## 0.4.2

- Release validation covers Android, iOS and HarmonyOS simulators, with 65 Lab cases per platform.
- Use Vilox Device 0.1.1 for local Android, iOS and HarmonyOS automation. The existing Vilox CLI, Studio and MCP share the same execution library as the standalone Device client.
- Package the signed executor Runtime pinned by the Engine module. Re-prepare devices after the update and preserve the local signing identity for in-place upgrades.
- Add component baselines, layout snapshots, visual health checks and image template location. Preserve numeric tokens in network mock patches.

## 0.4.0

- Keep `unverified` as its own terminal run, cell, device-stat and rerun-resolution state across the contract, Engine and Studio without counting it as passed or failed.
- Describe a task in Studio, inspect the actions and readbacks, and turn a
  session into a TypeScript test. Choose the expected values and replay twice
  from a fresh start. Project modules can supply local steps during replay.
- Use one model connection or assign separate models for planning, device
  decisions, and vision. Review model calls alongside execution evidence.
- Keep multiple apps in a workspace, select platform-specific targets, and
  return to the last workspace when reopening Studio.
- Download [Vilox Lab](https://github.com/vilox-io/vilox-lab/releases/latest)
  separately for the simulator you use. Vilox updates respect removal of the
  example workspace.
- Open plugin pages in Studio and keep plugin settings, versions, and resource
  bindings scoped to the selected workspace.
- Scroll a native container once with `locator.scroll()` or locate an element
  with `scrollIntoViewIfNeeded()`. Android scrolls avoid nested text editors.

- Build ordinary Go command plugins with the standard-library SDK: one JSON
  object on stdin, one JSON object on stdout, context cancellation, and stderr
  diagnostics without importing Engine packages.
- Isolate compiled plugin caches by actual build inputs, including source
  contents, platform, architecture, toolchain, and build options, so changes
  under the same ID and version cannot reuse an unrelated binary.
- Discover plugins, cases, and resources together from one repository source
  while retaining single-kind sources for dedicated directories.
- Declare plugin, case, and resource requirements with version constraints and
  permissions, then review one workspace plan for reuse, installs, upgrades,
  conflicts, and missing permissions before applying it.
- Check an existing model connection with `model.probe` or Studio's capability
  button. Public synthetic samples check structured JSON for generate and
  decide, plus image input, visual text reading and region grounding for
  vision, through the shared gateway with `model.call` usage recorded. Checks
  report `verified`, `unverified` or `unavailable`; vision is verified only
  when all three samples pass, and settings and bindings are unchanged.

## 0.3.0

- Manage workspace storage and removal, inspect per-device timing and compare run outcomes in Studio.
- Find slow cases and jump to the exact attempt and action. Inspect overlapping steps, Web assertions and the time spent waiting for evidence.
- Keep passive Android gesture bars out of the app tree and reuse the initial HarmonyOS editor snapshot before typing.
- Open Vilox Agent on Android, iOS and HarmonyOS to see the installed version and setup guidance. Android keeps a shortcut to battery settings.
- Let local UI tests opt out of workspace proxy setup with `network.proxyOptional`. A device batch shares one proxy when any test needs capture or a mock scene is active.
- Align landscape screenshots and tap verification on iPhone. Surface system alerts recorded at a failed step.
- Show the running Engine and selected runtime build IDs. Release the Engine lock when launching background tools such as ADB.
- Download the HarmonyOS executor project in Studio and import separate DevEco identities for each app.
- Report unsuccessful device preparation, device actions and recording saves through the CLI exit status.

## 0.2.1

- On Android, account for keyboard resizing and temporary coverage when locating
  scroll targets. After scrolling stops, observe asynchronous content within the
  original action deadline without sending further swipes.
- Discover nearby iPhones over wireless in Studio. Distinguish pairing, XCTest
  runner, and Wi-Fi proxy failures, and tear down the proxy through the live
  iPhone session.
- Create the bundled first-run example only when the Engine has no workspace,
  leaving an existing project untouched.
- Remove a workspace registration with `workspace.remove` or
  `vilox workspace remove`. Project files and run directories remain on disk.
- Clear abandoned worker snapshots on cold startup and release failed project
  checks immediately.
- Let an idle managed MCP process switch to an updated CLI before reading the
  next request, preserving the selected workspace.

## 0.2.0

- Inspect each attempt in Studio, the CLI, or MCP. `run.get` groups results by
  case and device in `matrix` and keeps individual attempts in `result.cells`.
  `run triage --attempt` opens the steps, screenshots, UI trees, logs, traffic,
  and attachments from one execution.
- Distinguish mixed results (`unstable`), setup failures (`blocked`), and lost
  executions (`interrupted`). An expected error needs a matching rejection
  assertion in the same attempt. A caught, unverified error fails the attempt.
- Update CI scripts to check `evidenceIncomplete` and `cleanupErrors` alongside
  the test result. `cleanupErrors` replaces `captureCleanupErrors` and identifies
  the device, resource, and error code for each cleanup failure.
- Rerun or export only the selected case and device pairs. Use explicit test IDs
  to follow a test through moves and renames. Open the corresponding evidence
  directly from trends, comparisons, or an AI session.
- Validate app IDs when saving a workspace. Studio guides first-time users from
  a matching device through preparation, app installation, and their first run.
- Reconnect the Android emulator executor after CA installation restarts ADB.
  Clean up iOS runner diagnostics and skip proxy checks for offline actions.
- Cover more of the Android viewport per vertical scroll search. Reuse the
  geometry verified by the iOS scroll hit test and reduce redundant editor
  reads and HDC round trips during HarmonyOS text entry.
- Keep the HarmonyOS connection open while the Engine receives large
  screenshots. Closing it immediately after sending could truncate a response
  in transit and leave an assertion without evidence.
- Show one Android or HarmonyOS phone when both USB and wireless debugging
  are connected. Prefer wireless for a new session and keep the prepared
  connection while it is available.
- Set up and restore capture proxies in parallel across independent devices.
  On HarmonyOS, verify the connected network and restore the prepared port
  mappings when saving the proxy interrupts wireless debugging.
- Bind release promotion to the signed archive, its Lab inventory, and a
  six-device acceptance report.

## 0.1.0

- Start in the Lab workspace, choose an Android, iOS, or HarmonyOS simulator, and run a bundled form check offline. Preview a real assertion and screenshot before connecting a device.
- Connect the community plugin, case, and resource catalogs from Studio. See the target app and platforms before installing a case, then open it from the local case list.
- Show when a run is preparing devices, executing cases, or finishing cleanup. Keep the final result when cancellation and completion overlap.
- Fail a case when its script catches a failed assertion without verifying the rejection. Show missing screenshots and UI trees alongside the affected steps.
- Give each export and import its own destination so results from different devices can be compared side by side.
- Preserve custom retention settings across Engine restarts. The defaults are seven days and 10 GiB.
- Check the connected Wi-Fi network before restoring a phone's proxy. Keep forwarding unrelated traffic when macOS cannot restore its previous proxy settings.
- Follow the selected runtime from the same CLI and MCP launcher after updates. Users with a standalone CLI can [migrate once](https://github.com/vilox-io/vilox/blob/v0.1.0/packaging/upgrade.md#migrate-a-standalone-cli-once).

## 0.0.9

- Ship unsigned Android, physical iOS, and HarmonyOS executors. Device preparation signs local copies with the operator's identity, and Studio can import HarmonyOS project signing inputs from DevEco.
- Configure the connected iPhone's Wi-Fi proxy through Settings, verify the saved endpoint from the phone, and restore the prior configuration when capture stops.
- Restore the original WLAN proxy on HarmonyOS after capture. Verify the active network after a proxy change before reading back the saved endpoint.
- Show capture cleanup errors by device in Studio, run history and exported results. A passing case can still have a cleanup warning. If HarmonyOS cannot verify the connected WLAN, check the original network's proxy settings before using it again.
- Acquire the Mac proxy when an iOS Simulator run needs network capture. Restore it at the end of capture, even if the client that requested the stop has disconnected. Established HTTP CONNECT and SOCKS tunnels outside the capture scope stay open.
- Read native element properties from a valid UI snapshot during window transitions.
- Finish native session cleanup after a timed-out case and report the original transport error when an input reply is lost.
- Resume Studio event streams from the last received event and release disconnected Studio capture sessions after their active run finishes.
- Keep newer Mock edits when a previous save finishes, and save the newer draft after it passes validation.
- Switch to newly installed runtime builds that share the running build's version. A new Engine state directory also gets its own default workspace and run retention.

## 0.0.6

- Install unsigned HarmonyOS HAPs on the emulator without requiring operator signing material.
- Resolve the HarmonyOS build SDK from `OHOS_BASE_SDK_HOME`, a locally installed SDK, or the repository-pinned copy; both SDK-root and per-API-directory spellings are accepted.
- Clarify release-first installation and source-build setup in the README and quickstart docs.
- Add the step-by-step physical-device signing guide for iOS and HarmonyOS.
- Move npm lockfiles back to the public npm registry.

## 0.0.5

- Ship unsigned physical-device executors and sign them locally during device preparation.
- Re-sign the iOS physical runner on demand with locally discovered Apple development certificates.
- Keep Android and HarmonyOS executor upgrades monotonic and stop auto-uninstalling rejected packages.

## 0.0.4

- Harden release installation, migration, and update guidance for development runtimes.
- Improve catalog digest behavior for plugin source checkouts.

## 0.0.3

- Publish the first working signed GitHub release line after the initial release pipeline fixes.

## 0.0.2

- Intermediate release attempt superseded by 0.0.3; do not use.

## 0.0.1

首次公开发布。

- 单一本地 Engine（Go，单进程）承载全部产品方法，CLI、MCP 与 Studio 网页共用同一契约。
- 在 Android、iOS 与鸿蒙设备上运行 TypeScript 用例、实时抓包、设置 Mock 并查看运行证据。
- 设备执行器随运行包分发，三端共用一套协议与安装流程。
- 平台专属能力全部以外部插件接入；底座不包含任何单一被测方的业务逻辑。
