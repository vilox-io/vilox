# 父任务开源源码复盘 B

只读源码审查；未执行任何上游构建、测试、模型 benchmark 或设备操作。所有引用已按归档 receipt 检查单文件 SHA-256 和行号范围。结论区分实现事实、局限与新设计启发。

## B01 · Authenticated pairing and media-ticket issuance are distinct from operation settlement

实现：Pairing serializes user approval and expiry. Authenticated RPC validates an envelope before dispatch. Successful authenticated calls can mint a single-use expiring ticket for a stream connection.

边界：The nonce cache is a transport replay guard, not a durable input receipt or proof that a repeated operation is safe. Pairing approval is not network-proxy or business evidence.

新设计启发：Consider versioned capability discovery and separate control/media credentials, with a separately specified durable native-operation protocol. Do not copy the existing product interface.

- [OpenMinis/iCTRL · iCTRLKit/AuthManager.swift:147](https://github.com/OpenMinis/iCTRL/blob/d88bbf0b3a5addead31b4298d605d7ac7a87d6e7/iCTRLKit/AuthManager.swift#L147-L208)（d88bbf0b3a5a，sha256 64b2f447a0e8）
- [OpenMinis/iCTRL · iCTRLKit/AuthManager.swift:239](https://github.com/OpenMinis/iCTRL/blob/d88bbf0b3a5addead31b4298d605d7ac7a87d6e7/iCTRLKit/AuthManager.swift#L239-L315)（d88bbf0b3a5a，sha256 64b2f447a0e8）
- [OpenMinis/iCTRL · iCTRLKit/AuthManager.swift:318](https://github.com/OpenMinis/iCTRL/blob/d88bbf0b3a5addead31b4298d605d7ac7a87d6e7/iCTRLKit/AuthManager.swift#L318-L345)（d88bbf0b3a5a，sha256 64b2f447a0e8）
- [OpenMinis/iCTRL · iCTRLKit/JSONRPCServer.swift:1008](https://github.com/OpenMinis/iCTRL/blob/d88bbf0b3a5addead31b4298d605d7ac7a87d6e7/iCTRLKit/JSONRPCServer.swift#L1008-L1088)（d88bbf0b3a5a，sha256 7394a3956a7d）

## B02 · UI work and diagnostics need separate execution lanes; response timeout does not cancel queued work

实现：UI requests enter a serial queue; logs/config/reset can use a concurrent non-UI queue. A watchdog can reply before native work ends. A request still queued behind another may execute after its timeout response, which the source explicitly warns about.

边界：Circuit reset and a responsive log channel do not prove native work has ended. Existing replies are not a new-system durable per-input settlement journal.

新设计启发：Design independent diagnostics and a pre-dispatch deadline/admission barrier. Distinguish queued-not-dispatched, dispatched-unsettled and settled; never equate a client timeout with cancellation.

- [OpenMinis/iCTRL · iCTRLUITests/iCTRLUITests.swift:1036](https://github.com/OpenMinis/iCTRL/blob/d88bbf0b3a5addead31b4298d605d7ac7a87d6e7/iCTRLUITests/iCTRLUITests.swift#L1036-L1127)（d88bbf0b3a5a，sha256 bc69b5f9582e）
- [OpenMinis/iCTRL · iCTRLUITests/iCTRLUITests.swift:1176](https://github.com/OpenMinis/iCTRL/blob/d88bbf0b3a5addead31b4298d605d7ac7a87d6e7/iCTRLUITests/iCTRLUITests.swift#L1176-L1305)（d88bbf0b3a5a，sha256 bc69b5f9582e）

## B03 · Reconnect callbacks are generation-scoped, and transport/media lifetimes are distinguished

实现：Each WebSocket generation checks onOpen/onMessage/onClose/onError against the active generation. Retry scheduling and delayed callbacks are gated; terminal errors tear media down while transient reconnect may retain it.

边界：This proves callback freshness for this connection path, not arbitrary command idempotency or native input settlement. The action handler was not audited in this finding.

新设计启发：Connection generation, device boot identity and operation identity should be separate in the new protocol. Reconnect must not imply input replay or a successful run.

- [droidrun/mobilerun-portal · app/src/main/java/com/mobilerun/portal/service/ReverseWebSocketGenerationGate.kt:5](https://github.com/droidrun/mobilerun-portal/blob/cc3fa91b15847ca9f7cc9a5afdd6b8e1db7e4ec2/app/src/main/java/com/mobilerun/portal/service/ReverseWebSocketGenerationGate.kt#L5-L31)（cc3fa91b1584，sha256 004907c291ab）
- [droidrun/mobilerun-portal · app/src/main/java/com/mobilerun/portal/service/ReverseConnectionService.kt:274](https://github.com/droidrun/mobilerun-portal/blob/cc3fa91b15847ca9f7cc9a5afdd6b8e1db7e4ec2/app/src/main/java/com/mobilerun/portal/service/ReverseConnectionService.kt#L274-L365)（cc3fa91b1584，sha256 41890f1b4a7d）
- [droidrun/mobilerun-portal · app/src/main/java/com/mobilerun/portal/service/ReverseConnectionService.kt:384](https://github.com/droidrun/mobilerun-portal/blob/cc3fa91b15847ca9f7cc9a5afdd6b8e1db7e4ec2/app/src/main/java/com/mobilerun/portal/service/ReverseConnectionService.kt#L384-L435)（cc3fa91b1584，sha256 41890f1b4a7d）
- [droidrun/mobilerun-portal · app/src/main/java/com/mobilerun/portal/state/ConnectionStateManager.kt:6](https://github.com/droidrun/mobilerun-portal/blob/cc3fa91b15847ca9f7cc9a5afdd6b8e1db7e4ec2/app/src/main/java/com/mobilerun/portal/state/ConnectionStateManager.kt#L6-L27)（cc3fa91b1584，sha256 89bbc326d25c）

## B04 · Text/tree privacy processing and screenshot masking form a pipeline with explicit failure conditions and timing limits

实现：When privacy mode is enabled, missing required detection readiness or inference failure throws a typed unavailable error. When disabled, values pass through. Flagged tree bounds are scaled/padded/clamped and blacked out before screenshot annotation and encoding.

边界：Tree parse and screenshot capture are separate; this implementation documents a timing gap. Masking known bounds is not proof all sensitive pixels were detected. Privacy opt-in behavior is not a safe default to assume for the new product.

新设计启发：The new evidence/model/preview policy needs explicit secret handling, capture provenance, refusal conditions and known limitations; relying only on password-field masking is insufficient.

- [danielealbano/android-remote-control-mcp · app/src/main/kotlin/com/danielealbano/androidremotecontrolmcp/privacy/PrivacyPipelineImpl.kt:10](https://github.com/danielealbano/android-remote-control-mcp/blob/16f39717ce0969aa81a4ec132ba1cad861ba46cc/app/src/main/kotlin/com/danielealbano/androidremotecontrolmcp/privacy/PrivacyPipelineImpl.kt#L10-L55)（16f39717ce09，sha256 559ee8986d00）
- [danielealbano/android-remote-control-mcp · app/src/main/kotlin/com/danielealbano/androidremotecontrolmcp/services/screencapture/ScreenshotRedactor.kt:11](https://github.com/danielealbano/android-remote-control-mcp/blob/16f39717ce0969aa81a4ec132ba1cad861ba46cc/app/src/main/kotlin/com/danielealbano/androidremotecontrolmcp/services/screencapture/ScreenshotRedactor.kt#L11-L68)（16f39717ce09，sha256 208e149d2481）
- [danielealbano/android-remote-control-mcp · app/src/main/kotlin/com/danielealbano/androidremotecontrolmcp/mcp/tools/ScreenIntrospectionTools.kt:175](https://github.com/danielealbano/android-remote-control-mcp/blob/16f39717ce0969aa81a4ec132ba1cad861ba46cc/app/src/main/kotlin/com/danielealbano/androidremotecontrolmcp/mcp/tools/ScreenIntrospectionTools.kt#L175-L248)（16f39717ce09，sha256 b484dc91c5f8）

## B05 · A native provider can have internal generation and teardown barriers without proving cross-host fencing

实现：Current WDA waits for active/committed termination before advancing a session generation; stale termination is guarded by that generation. Session kill atomically clears the active pointer and notifies the web server to abandon pending requests for the deleted session.

边界：These are within this WDA process/provider. They do not prove exclusion against another independent runner/machine, durable per-input completion, or business success. The action handler still returns a generic OK after performing W3C actions.

新设计启发：Retract blanket statements that iOS has no native generation mechanisms. Select and verify provider contracts explicitly; keep managed-host exclusivity and per-input certainty distinct.

- [appium/WebDriverAgent · WebDriverAgentLib/Routing/FBSession.m:129](https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Routing/FBSession.m#L129-L201)（3d6a4e03cdd6，sha256 9a5dd2a30830）
- [appium/WebDriverAgent · WebDriverAgentLib/Routing/FBSession.m:288](https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Routing/FBSession.m#L288-L348)（3d6a4e03cdd6，sha256 9a5dd2a30830）
- [appium/WebDriverAgent · WebDriverAgentLib/Routing/FBWebServer.m:180](https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Routing/FBWebServer.m#L180-L194)（3d6a4e03cdd6，sha256 9af0ff3fa830）
- [appium/WebDriverAgent · WebDriverAgentLib/Commands/FBTouchActionCommands.m:20](https://github.com/appium/WebDriverAgent/blob/3d6a4e03cdd673e540289c610f7e189f8ffea434/WebDriverAgentLib/Commands/FBTouchActionCommands.m#L20-L38)（3d6a4e03cdd6，sha256 796f24332670）

## B06 · Harmony lookup, event injection and IPC errors are distinct observable layers

实现：UiTest can refresh native windows while re-resolving a widget in its host window. Touch action decomposes and validates display before event injection. IPC transports apiId/caller object/params and separately returns exception data.

边界：The apiId is a method identity in this call shape, not evidence of a durable unique action command or exactly-once operation journal. The inspected methods alone do not establish when the target UI effect is visible.

新设计启发：A new provider should expose the actual native evidence and projection separately from higher-level request identity, deadline and effect checks.

- [openharmony/testfwk_arkxtest · uitest/core/ui_driver.cpp:257](https://github.com/openharmony/testfwk_arkxtest/blob/41ce78d5ceee6a9f32a556ee1f8c483f03a4fe48/uitest/core/ui_driver.cpp#L257-L287)（41ce78d5ceee，sha256 e8afb46230d6）
- [openharmony/testfwk_arkxtest · uitest/core/ui_driver.cpp:405](https://github.com/openharmony/testfwk_arkxtest/blob/41ce78d5ceee6a9f32a556ee1f8c483f03a4fe48/uitest/core/ui_driver.cpp#L405-L448)（41ce78d5ceee，sha256 e8afb46230d6）
- [openharmony/testfwk_arkxtest · uitest/connection/ipc_transactor.cpp:140](https://github.com/openharmony/testfwk_arkxtest/blob/41ce78d5ceee6a9f32a556ee1f8c483f03a4fe48/uitest/connection/ipc_transactor.cpp#L140-L162)（41ce78d5ceee，sha256 80bb6aff65f1）

## B07 · Execution scopes survive cancelled waits and retry decisions consume cleanup/pending-work state

实现：Midscene creates a resource scope per case; resource ancestry is separate from abort. Resource availability rejects reuse while cleanup or aborted work is pending. Collected-case reports include cleanup/pending operations; the workflow caller feeds them into retry decisions.

边界：The inspected paths are runtime-memory scope mechanisms, not a machine-wide durable lease or proof against arbitrary external processes. No runtime tests were executed.

新设计启发：Fresh architecture must preserve cancellation versus settlement as separate concepts. Evaluate adopting a suitable third-party runtime/library versus writing a custom engine rather than assuming all current framework logic is unsuitable.

- [web-infra-dev/midscene · packages/core/src/test-runner/engine/run-collected-case.ts:30](https://github.com/web-infra-dev/midscene/blob/b0dcc8dae938ce59b4e89593bda6d5ad1457548b/packages/core/src/test-runner/engine/run-collected-case.ts#L30-L115)（b0dcc8dae938，sha256 32896a8cce3a）
- [web-infra-dev/midscene · packages/core/src/test-runner/engine/run-collected-case.ts:183](https://github.com/web-infra-dev/midscene/blob/b0dcc8dae938ce59b4e89593bda6d5ad1457548b/packages/core/src/test-runner/engine/run-collected-case.ts#L183-L241)（b0dcc8dae938，sha256 32896a8cce3a）
- [web-infra-dev/midscene · packages/core/src/test-runner/engine/resource-operations.ts:146](https://github.com/web-infra-dev/midscene/blob/b0dcc8dae938ce59b4e89593bda6d5ad1457548b/packages/core/src/test-runner/engine/resource-operations.ts#L146-L211)（b0dcc8dae938，sha256 0c3e35aeb5e2）
- [web-infra-dev/midscene · packages/core/src/test-runner/engine/run-workflow-document.ts:118](https://github.com/web-infra-dev/midscene/blob/b0dcc8dae938ce59b4e89593bda6d5ad1457548b/packages/core/src/test-runner/engine/run-workflow-document.ts#L118-L155)（b0dcc8dae938，sha256 b8cd20f4513d）

## B08 · Report image loading has bounded shared work and lifetime-aware cancellation

实现：Midscene report timelines deduplicate loading by source and height, share subscribers, cancel underlying loads when all subscribers abort, and evict by byte and entry limits.

边界：This is report-thumbnail/UI memory behavior; it is not an evidence integrity scheme or a device-observation freshness guarantee.

新设计启发：Use a report-scoped image/data scheduler and explicit artifact identity in the new UI; do not let every mounted panel maintain its own unbounded image cache.

- [web-infra-dev/midscene · apps/report/src/components/timeline/timeline-image-store.ts:25](https://github.com/web-infra-dev/midscene/blob/b0dcc8dae938ce59b4e89593bda6d5ad1457548b/apps/report/src/components/timeline/timeline-image-store.ts#L25-L98)（b0dcc8dae938，sha256 740511977f92）

## B09 · Network session ownership, request metadata, rule matching and complete bodies are different

实现：Mockttp creates per-admin-session plugin instances and server lifetimes. Endpoint seen-requests waits on body-completion promises, whereas isPending may only inspect request count. TCP peer metadata is recorded as remote IP/port.

边界：Neither a rule count nor an IP/port is cryptographic device/App identity or a durable frozen evidence snapshot. The inspected admin session code is not our proposed durable resource authority.

新设计启发：Design network route scope, request completion, evidence sealing and independent business assertions separately; compare a TypeScript proxy composition with a separate Go service using concrete requirements.

- [httptoolkit/mockttp · src/admin/admin-server.ts:198](https://github.com/httptoolkit/mockttp/blob/cdb9feeb2f0840c0ecbc82b5977621445c02cab1/src/admin/admin-server.ts#L198-L231)（cdb9feeb2f08，sha256 5094d495e72e）
- [httptoolkit/mockttp · src/admin/admin-server.ts:367](https://github.com/httptoolkit/mockttp/blob/cdb9feeb2f0840c0ecbc82b5977621445c02cab1/src/admin/admin-server.ts#L367-L394)（cdb9feeb2f08，sha256 5094d495e72e）
- [httptoolkit/mockttp · src/server/mocked-endpoint.ts:7](https://github.com/httptoolkit/mockttp/blob/cdb9feeb2f0840c0ecbc82b5977621445c02cab1/src/server/mocked-endpoint.ts#L7-L34)（cdb9feeb2f08，sha256 4bc396206b59）
- [httptoolkit/mockttp · src/util/request-utils.ts:463](https://github.com/httptoolkit/mockttp/blob/cdb9feeb2f0840c0ecbc82b5977621445c02cab1/src/util/request-utils.ts#L463-L472)（cdb9feeb2f08，sha256 e71095fde747）

## B10 · Streaming capture paths cannot silently claim complete buffered HTTP bodies

实现：go-mitmproxy separates header/full-body addon hooks and stream modifiers. Flow.Stream explicitly bypasses buffered full-body Request/Response hooks. The entry creates a per-flow done channel and closes it when the handler exits.

边界：Flow termination is not necessarily successful complete body capture or a business assertion. Consumer evidence accounting still needs explicit truncation/stream/error states.

新设计启发：A fresh proxy evidence contract must specify stream completion and bounded capture; transport completion and rule activation alone cannot establish full evidence.

- [lqqyt2423/go-mitmproxy · proxy/addon.go:11](https://github.com/lqqyt2423/go-mitmproxy/blob/6efdf1b0d17258e5f437e04632676e16d4adaf84/proxy/addon.go#L11-L43)（6efdf1b0d172，sha256 752a53479d7e）
- [lqqyt2423/go-mitmproxy · proxy/flow.go:108](https://github.com/lqqyt2423/go-mitmproxy/blob/6efdf1b0d17258e5f437e04632676e16d4adaf84/proxy/flow.go#L108-L137)（6efdf1b0d172，sha256 14fd437d798d）
- [lqqyt2423/go-mitmproxy · proxy/entry.go:228](https://github.com/lqqyt2423/go-mitmproxy/blob/6efdf1b0d17258e5f437e04632676e16d4adaf84/proxy/entry.go#L228-L252)（6efdf1b0d172，sha256 d1167cf19e3d）

## B11 · A desktop agent conversation is not a durable run controller

实现：UI-TARS main creates a GUIAgent and publishes status/conversation updates over typed IPC. The stop route sets UI status END before abort/stop calls; the renderer separately stores session/chat records.

边界：The inspected path does not acknowledge durable native resource settlement before presenting END. Generic agent status/conversation state is not an independent business-test verdict. The error logger at runAgent.ts:206 receives the full settings object, so copying its logging pattern could expose configured credentials.

新设计启发：Use trace-linked visual action presentation and typed IPC if appropriate, while independently designing job/settlement truth and redacted errors.

- [bytedance/UI-TARS-desktop · apps/ui-tars/src/main/services/runAgent.ts:52](https://github.com/bytedance/UI-TARS-desktop/blob/3ac2cb8d946d78d5ff92ad17b318eaafa18c178c/apps/ui-tars/src/main/services/runAgent.ts#L52-L119)（3ac2cb8d946d，sha256 b9a87adcea41）
- [bytedance/UI-TARS-desktop · apps/ui-tars/src/main/services/runAgent.ts:197](https://github.com/bytedance/UI-TARS-desktop/blob/3ac2cb8d946d78d5ff92ad17b318eaafa18c178c/apps/ui-tars/src/main/services/runAgent.ts#L197-L225)（3ac2cb8d946d，sha256 b9a87adcea41）
- [bytedance/UI-TARS-desktop · apps/ui-tars/src/main/ipcRoutes/agent.ts:44](https://github.com/bytedance/UI-TARS-desktop/blob/3ac2cb8d946d78d5ff92ad17b318eaafa18c178c/apps/ui-tars/src/main/ipcRoutes/agent.ts#L44-L89)（3ac2cb8d946d，sha256 a30fa3be3828）
- [bytedance/UI-TARS-desktop · apps/ui-tars/src/renderer/src/store/session.ts:56](https://github.com/bytedance/UI-TARS-desktop/blob/3ac2cb8d946d78d5ff92ad17b318eaafa18c178c/apps/ui-tars/src/renderer/src/store/session.ts#L56-L98)（3ac2cb8d946d，sha256 f901001d541f）

## B12 · Device identity and transport choice are separate; an alternative iOS control backend has explicit capability gaps

实现：Phone-harness resolves Android hardware serial across ADB endpoints and refuses to substitute another device when the saved primary is unreachable. Its iPhone backend uses macOS iPhone Mirroring, checks live connection around actions, and lacks native tree/app inventory operations.

边界：The no-primary Android branch may choose a device by preference order, which is unsuitable to inherit for an explicit three-device test matrix. iPhone Mirroring is an alternative control surface, not proof of equivalent XCTest capability, headless reliability or App identity.

新设计启发：Evaluate mirroring as an explicitly limited backend rather than assuming WDA is the only conceivable route. New multi-device selection must remain explicit and hardware-bound.

- [ShawnPana/phone-harness · src/phone_harness/android.py:118](https://github.com/ShawnPana/phone-harness/blob/840d2966c3b551710be6cb7fb6a060e84bb7554c/src/phone_harness/android.py#L118-L149)（840d2966c3b5，sha256 7fbad6639ddd）
- [ShawnPana/phone-harness · src/phone_harness/android.py:239](https://github.com/ShawnPana/phone-harness/blob/840d2966c3b551710be6cb7fb6a060e84bb7554c/src/phone_harness/android.py#L239-L290)（840d2966c3b5，sha256 7fbad6639ddd）
- [ShawnPana/phone-harness · src/phone_harness/ios.py:1](https://github.com/ShawnPana/phone-harness/blob/840d2966c3b551710be6cb7fb6a060e84bb7554c/src/phone_harness/ios.py#L1-L22)（840d2966c3b5，sha256 edc04d7fc3e9）
- [ShawnPana/phone-harness · src/phone_harness/ios.py:47](https://github.com/ShawnPana/phone-harness/blob/840d2966c3b551710be6cb7fb6a060e84bb7554c/src/phone_harness/ios.py#L47-L88)（840d2966c3b5，sha256 edc04d7fc3e9）

## B13 · Worker, fixture and individual test-attempt lifetimes must be specified independently

实现：Playwright runs a list of tests through one worker; test-scoped fixture teardown runs after each test, while shared-suite hooks and worker cleanup have different boundaries. Fixture dependencies track use and teardown order.

边界：This is a browser-test-runner mechanism, not mobile lease safety or a process sandbox. Reusing or emulating it still requires a device/unknown-input contract.

新设计启发：Resolve the draft contradiction between one fresh worker per attempt and worker fixtures shared once per device. Compare using an established runner with a new device port against writing a custom runner; do not promise preserved hook semantics without a trace.

- [microsoft/playwright · packages/playwright/src/worker/workerMain.ts:240](https://github.com/microsoft/playwright/blob/b335271cdc2b57cac2be8ad37c5dd283ac6b8938/packages/playwright/src/worker/workerMain.ts#L240-L251)（b335271cdc2b，sha256 14c137911d81）
- [microsoft/playwright · packages/playwright/src/worker/workerMain.ts:426](https://github.com/microsoft/playwright/blob/b335271cdc2b57cac2be8ad37c5dd283ac6b8938/packages/playwright/src/worker/workerMain.ts#L426-L493)（b335271cdc2b，sha256 14c137911d81）
- [microsoft/playwright · packages/playwright/src/worker/fixtureRunner.ts:86](https://github.com/microsoft/playwright/blob/b335271cdc2b57cac2be8ad37c5dd283ac6b8938/packages/playwright/src/worker/fixtureRunner.ts#L86-L135)（b335271cdc2b，sha256 47723224c0b5）
- [microsoft/playwright · packages/playwright/src/worker/fixtureRunner.ts:213](https://github.com/microsoft/playwright/blob/b335271cdc2b57cac2be8ad37c5dd283ac6b8938/packages/playwright/src/worker/fixtureRunner.ts#L213-L230)（b335271cdc2b，sha256 47723224c0b5）

## B14 · A flow retry policy can distinguish test failures from infrastructure failures

实现：Maestro retries a sub-flow only for MaestroException in the inspected retry command; transport/JS/cancellation exceptions propagate. Android driver open installs and starts instrumentation, then waits for readiness; close performs device cleanup and closes the instrumentation/transport path.

边界：The exception classification and driver-specific behavior need independent validation; this is not blanket permission to replay acknowledged or uncertain mutations. No Maestro code was executed.

新设计启发：A clean new authoring model can offer explicit repeated test logic while prohibiting implicit retry of uncertain native work. Model and infrastructure failure categories should remain typed.

- [mobile-dev-inc/maestro · maestro-orchestra/src/main/java/maestro/orchestra/Orchestra.kt:990](https://github.com/mobile-dev-inc/maestro/blob/028c18b9ce7441c117f161da4dfe8007e46fa61d/maestro-orchestra/src/main/java/maestro/orchestra/Orchestra.kt#L990-L1014)（028c18b9ce74，sha256 3efa92a29b47）
- [mobile-dev-inc/maestro · maestro-client/src/main/java/maestro/drivers/AndroidDriver.kt:108](https://github.com/mobile-dev-inc/maestro/blob/028c18b9ce7441c117f161da4dfe8007e46fa61d/maestro-client/src/main/java/maestro/drivers/AndroidDriver.kt#L108-L133)（028c18b9ce74，sha256 9f6477cf4727）
- [mobile-dev-inc/maestro · maestro-client/src/main/java/maestro/drivers/AndroidDriver.kt:170](https://github.com/mobile-dev-inc/maestro/blob/028c18b9ce7441c117f161da4dfe8007e46fa61d/maestro-client/src/main/java/maestro/drivers/AndroidDriver.kt#L170-L197)（028c18b9ce74，sha256 9f6477cf4727）

## B15 · An iOS native runner can query identified commands, but a bounded in-memory journal is not durable exactly-once settlement

实现：Argent accepts identified commands before queueing, marks started and finished, serves status on the transport queue, and coalesces concurrent sends with the same in-flight ID. MainThreadGate retains busy/wedged status after a watchdog abandons main-thread work.

边界：CommandJournal stores 64 entries in memory; unknown/evicted IDs return notAccepted. Finished failed can describe a watchdog failure while native work still runs. Coalescing covers in-flight duplicates, not an immutable lifetime-wide input-hash identity. None of this proves survival across runner restart or safe resubmission after notAccepted.

新设计启发：Retract claims that per-command iOS queries are impossible. Design explicit boot/epoch, retention and native-settlement semantics; an absent cache entry cannot authorize replay.

- [software-mansion/argent · packages/ios-device-runner/ArgentRunner/ArgentRunnerUITests/CommandJournal.swift:3](https://github.com/software-mansion/argent/blob/f0e04a63e7f292e5f8b739430b05900406691b37/packages/ios-device-runner/ArgentRunner/ArgentRunnerUITests/CommandJournal.swift#L3-L134)（f0e04a63e7f2，sha256 74f78898972f）
- [software-mansion/argent · packages/ios-device-runner/ArgentRunner/ArgentRunnerUITests/ArgentRunnerSession.swift:178](https://github.com/software-mansion/argent/blob/f0e04a63e7f292e5f8b739430b05900406691b37/packages/ios-device-runner/ArgentRunner/ArgentRunnerUITests/ArgentRunnerSession.swift#L178-L267)（f0e04a63e7f2，sha256 7c8b06095ad3）
- [software-mansion/argent · packages/ios-device-runner/ArgentRunner/ArgentRunnerUITests/ArgentRunnerSession.swift:299](https://github.com/software-mansion/argent/blob/f0e04a63e7f292e5f8b739430b05900406691b37/packages/ios-device-runner/ArgentRunner/ArgentRunnerUITests/ArgentRunnerSession.swift#L299-L383)（f0e04a63e7f2，sha256 7c8b06095ad3）
- [software-mansion/argent · packages/ios-device-runner/ArgentRunner/ArgentRunnerUITests/MainThreadGate.swift:34](https://github.com/software-mansion/argent/blob/f0e04a63e7f292e5f8b739430b05900406691b37/packages/ios-device-runner/ArgentRunner/ArgentRunnerUITests/MainThreadGate.swift#L34-L99)（f0e04a63e7f2，sha256 f1afb053d015）

## B16 · Low-latency feedback and content-addressed element snapshots solve different problems from capture provenance

实现：Droidsight keeps decoded frames in a shared cache and returns post-input feedback without always dumping the native tree. Element snapshots hash node content; tap_element fetches a new hierarchy and checks the hash before using an indexed center.

边界：The feedback path accepts a running cache even when its timestamp is old and uses a fixed settling sleep. A content hash is not a unique capture/device/App identity and does not prove a frame was captured after an input. Snapshot checking is not atomic native input admission.

新设计启发：Consider native Rust decoding and low-round-trip tool results as alternatives, but specify exact capture identity and observation freshness separately from cache speed or visual stability.

- [edgecasehuman/droidsight · src/input.rs:20](https://github.com/edgecasehuman/droidsight/blob/acc44d942b4d679d8e5c49ea439b5c8c06868e99/src/input.rs#L20-L73)（acc44d942b4d，sha256 3a43dd8b6d1a）
- [edgecasehuman/droidsight · src/element_snapshots.rs:34](https://github.com/edgecasehuman/droidsight/blob/acc44d942b4d679d8e5c49ea439b5c8c06868e99/src/element_snapshots.rs#L34-L73)（acc44d942b4d，sha256 feff6b20e732）
- [edgecasehuman/droidsight · src/element_snapshots.rs:105](https://github.com/edgecasehuman/droidsight/blob/acc44d942b4d679d8e5c49ea439b5c8c06868e99/src/element_snapshots.rs#L105-L116)（acc44d942b4d，sha256 feff6b20e732）
- [edgecasehuman/droidsight · src/tools/vision.rs:298](https://github.com/edgecasehuman/droidsight/blob/acc44d942b4d679d8e5c49ea439b5c8c06868e99/src/tools/vision.rs#L298-L326)（acc44d942b4d，sha256 009fb5294f6d）
- [edgecasehuman/droidsight · src/stream.rs:12](https://github.com/edgecasehuman/droidsight/blob/acc44d942b4d679d8e5c49ea439b5c8c06868e99/src/stream.rs#L12-L51)（acc44d942b4d，sha256 8554ffb7bf27）

## B17 · Instrumented readiness is an optional different backend, not generic screen stability

实现：Detox wraps app-instrumented idling resources and requires repeated idle observations to reduce flapping; it also tracks in-flight network resources.

边界：This is white-box/RN/Espresso integration and is not automatically available to uninstrumented arbitrary apps or Harmony. It is not a business assertion.

新设计启发：Keep the new provider model open to optional app-instrumented readiness, while retaining explicit limitations for black-box native-tree or visual-only control.

- [wix/Detox · detox/android/detox/src/full/java/com/wix/detox/reactnative/idlingresources/StabilizedIdlingResource.kt:22](https://github.com/wix/Detox/blob/d80a57405142839dfe47ae95de6a191c42c3a7be/detox/android/detox/src/full/java/com/wix/detox/reactnative/idlingresources/StabilizedIdlingResource.kt#L22-L73)（d80a57405142，sha256 5d65b12fdb77）
- [wix/Detox · detox/android/detox/src/full/java/com/wix/detox/reactnative/idlingresources/network/NetworkIdlingResource.kt:18](https://github.com/wix/Detox/blob/d80a57405142839dfe47ae95de6a191c42c3a7be/detox/android/detox/src/full/java/com/wix/detox/reactnative/idlingresources/network/NetworkIdlingResource.kt#L18-L65)（d80a57405142，sha256 0e4d0eb993b5）

## B18 · Visual waiting can repeatedly observe without repeating a mutation

实现：Airtest loop_find captures a screen, matches a template with threshold/configuration and records the successful/last image, bounded by an explicit timeout and observation interval.

边界：Its general interval callback can perform arbitrary work; template matches alone do not establish App identity, unique native targets or business correctness. Pixel comparison results need explicit geometry and baseline policy. Its timeout is checked between attempts/callbacks; it does not establish a strict interruptible end-to-end deadline.

新设计启发：Provide separately typed observe/wait/check operations and budget them independently from input. Treat visual matching as a supported perception strategy with stated limits, not a substitute for all native semantics.

- [AirtestProject/Airtest · airtest/core/cv.py:40](https://github.com/AirtestProject/Airtest/blob/d729c631d2032521be1e2168a249a2a89d79af2a/airtest/core/cv.py#L40-L82)（d729c631d203，sha256 fe3bbcba49df）
- [AirtestProject/Airtest · airtest/core/cv.py:85](https://github.com/AirtestProject/Airtest/blob/d729c631d2032521be1e2168a249a2a89d79af2a/airtest/core/cv.py#L85-L125)（d729c631d203，sha256 fe3bbcba49df）

## B19 · Pixel comparison requires a frozen baseline and explicit comparison policy

实现：ODiff computes perceptual pixel differences with threshold, antialias and ignored-region options; layout changes take an explicit path. Its Playwright integration polls within a deadline and evaluates declared pixel-count/ratio tolerance against an expected image.

边界：Pixel similarity does not prove business semantics or native capture identity. The integration can be configured to ignore snapshots and return pass without comparison; the new product should not silently report disabled checks as verified. No performance benchmark was run.

新设计启发：Keep baseline identity, geometry/theme/App context, ignore masks and thresholds in the immutable test definition; separate intentional baseline approval from executing a visual check.

- [dmtrKovalenko/odiff · src/diff.zig:131](https://github.com/dmtrKovalenko/odiff/blob/6dd1e9629810042c03a81fc787f37b245772970a/src/diff.zig#L131-L150)（6dd1e9629810，sha256 6cfe7d23277e）
- [dmtrKovalenko/odiff · src/diff.zig:224](https://github.com/dmtrKovalenko/odiff/blob/6dd1e9629810042c03a81fc787f37b245772970a/src/diff.zig#L224-L284)（6dd1e9629810，sha256 6cfe7d23277e）
- [dmtrKovalenko/odiff · npm_packages/playwright-odiff/src/toHaveScreenshotOdiff.ts:125](https://github.com/dmtrKovalenko/odiff/blob/6dd1e9629810042c03a81fc787f37b245772970a/npm_packages/playwright-odiff/src/toHaveScreenshotOdiff.ts#L125-L155)（6dd1e9629810，sha256 d7bec5566e02）
- [dmtrKovalenko/odiff · npm_packages/playwright-odiff/src/toHaveScreenshotOdiff.ts:190](https://github.com/dmtrKovalenko/odiff/blob/6dd1e9629810042c03a81fc787f37b245772970a/npm_packages/playwright-odiff/src/toHaveScreenshotOdiff.ts#L190-L239)（6dd1e9629810，sha256 d7bec5566e02）
- [dmtrKovalenko/odiff · npm_packages/playwright-odiff/src/toHaveScreenshotOdiff.ts:312](https://github.com/dmtrKovalenko/odiff/blob/6dd1e9629810042c03a81fc787f37b245772970a/npm_packages/playwright-odiff/src/toHaveScreenshotOdiff.ts#L312-L322)（6dd1e9629810，sha256 d7bec5566e02）

## B20 · Stateful API testing records the provenance of generated transitions and separates full-response checks from retained payload size

实现：Schemathesis StepInput records whether linked parameters were actually applied; stateful step calls the API then independently validates the response. ScenarioRecorder links cases/parent transitions and separate check outcomes; oversized retained response bodies may be truncated after the live check path.

边界：This is an API-testing engine, not a mobile-control or native cleanup engine. Request generation and inferred links are not proof of App behavior. Persisted truncated artifacts must be labeled as such for reproducibility.

新设计启发：Consider schema/state-machine property tests for the new command/admission/network APIs and attach causal parentage to generated tests. Keep validation input completeness and retained/exported evidence policy explicit.

- [schemathesis/schemathesis · src/schemathesis/generation/stateful/state_machine.py:52](https://github.com/schemathesis/schemathesis/blob/d42240f5a6633ccdac05c2b0a800d2772184b8dd/src/schemathesis/generation/stateful/state_machine.py#L52-L99)（d42240f5a663，sha256 dd85c15c6334）
- [schemathesis/schemathesis · src/schemathesis/generation/stateful/state_machine.py:391](https://github.com/schemathesis/schemathesis/blob/d42240f5a6633ccdac05c2b0a800d2772184b8dd/src/schemathesis/generation/stateful/state_machine.py#L391-L448)（d42240f5a663，sha256 dd85c15c6334）
- [schemathesis/schemathesis · src/schemathesis/engine/recorder.py:100](https://github.com/schemathesis/schemathesis/blob/d42240f5a6633ccdac05c2b0a800d2772184b8dd/src/schemathesis/engine/recorder.py#L100-L124)（d42240f5a663，sha256 a50a1ed7eef6）
- [schemathesis/schemathesis · src/schemathesis/engine/recorder.py:135](https://github.com/schemathesis/schemathesis/blob/d42240f5a6633ccdac05c2b0a800d2772184b8dd/src/schemathesis/engine/recorder.py#L135-L163)（d42240f5a663，sha256 a50a1ed7eef6）

## B21 · Action caching and visual target checks can reduce model calls without establishing safe replay

实现：MobiAgent ActionTree selects cached exact/fuzzy actions, optionally checks target ROI changes, otherwise regenerates from the model, then calls env.execute. Target checking may be disabled; target_elem_changed returns false when no current screenshot exists.

边界：This inspected cache loop does not itself provide durable native settlement or an independent business-check gate. Similar task/ROI/content is not a guarantee that a previously acknowledged effect can be repeated safely. Surrounding environments were not fully audited.

新设计启发：Treat cached decisions as proposals subject to fresh context and the same new admission/receipt pipeline as uncached decisions. Unknown inputs must block both cached replay and model fallback.

- [IPADS-SAI/MobiAgent · agent_rr/action_cache/tree.py:351](https://github.com/IPADS-SAI/MobiAgent/blob/4ee794021bb34a8de4d00c52ca8fa6f0065a45ff/agent_rr/action_cache/tree.py#L351-L370)（4ee794021bb3，sha256 a72a1f56ad7b）
- [IPADS-SAI/MobiAgent · agent_rr/action_cache/tree.py:462](https://github.com/IPADS-SAI/MobiAgent/blob/4ee794021bb34a8de4d00c52ca8fa6f0065a45ff/agent_rr/action_cache/tree.py#L462-L510)（4ee794021bb3，sha256 a72a1f56ad7b）
- [IPADS-SAI/MobiAgent · agent_rr/action_cache/tree.py:539](https://github.com/IPADS-SAI/MobiAgent/blob/4ee794021bb34a8de4d00c52ca8fa6f0065a45ff/agent_rr/action_cache/tree.py#L539-L549)（4ee794021bb3，sha256 a72a1f56ad7b）

## B22 · A thin Harmony transport wrapper is not an owned-lifecycle or durable-operation protocol

实现：hmdriver2 creates an HDC forward/socket, sends request_id/api/args, then decodes the reply. Its receive path catches timeout/Unicode errors and can yield an empty response. release catches and logs cleanup exceptions. Service setup finds singleness UiTest processes by process text and has a kill path.

边界：An ID field and a socket reply do not establish durable idempotency, complete message framing, exclusive ownership or successful cleanup. Native agent binaries were not executed or qualified.

新设计启发：Design message framing, per-input identity and cleanup receipts explicitly. Do not adopt broad process-name cleanup or best-effort release as proof of ownership settlement.

- [codematrixer/hmdriver2 · hmdriver2/_client.py:28](https://github.com/codematrixer/hmdriver2/blob/3a7d6c43016274c607975bcc9f92a31d0c3248f8/hmdriver2/_client.py#L28-L81)（3a7d6c430162，sha256 bb7d9438467a）
- [codematrixer/hmdriver2 · hmdriver2/_client.py:98](https://github.com/codematrixer/hmdriver2/blob/3a7d6c43016274c607975bcc9f92a31d0c3248f8/hmdriver2/_client.py#L98-L118)（3a7d6c430162，sha256 bb7d9438467a）
- [codematrixer/hmdriver2 · hmdriver2/_client.py:141](https://github.com/codematrixer/hmdriver2/blob/3a7d6c43016274c607975bcc9f92a31d0c3248f8/hmdriver2/_client.py#L141-L165)（3a7d6c430162，sha256 bb7d9438467a）
- [codematrixer/hmdriver2 · hmdriver2/_client.py:234](https://github.com/codematrixer/hmdriver2/blob/3a7d6c43016274c607975bcc9f92a31d0c3248f8/hmdriver2/_client.py#L234-L252)（3a7d6c430162，sha256 bb7d9438467a）

## B23 · Native Android session validation and typed stale-element errors precede operation handlers

实现：Appium UIA2 SafeRequestHandler checks the request session against the active session, maps several error classes, and invokes a handler. Click resolves a cached element, clicks and waits for idle before returning a response.

边界：Session identity and idle return do not alone prove requested App/business outcome or exactly-once behavior after a lost transport reply. Its own server also contains compatibility routing, which the new Vilox product need not emulate.

新设计启发：A fresh Android provider can use platform libraries through a new contract with explicit session/target binding and outcome classes, without exposing old Vilox or whole WebDriver compatibility APIs.

- [appium/appium-uiautomator2-server · app/src/main/java/io/appium/uiautomator2/handler/request/SafeRequestHandler.java:37](https://github.com/appium/appium-uiautomator2-server/blob/56bf27a222b9aa242e6a40cf87825b78b443b7be/app/src/main/java/io/appium/uiautomator2/handler/request/SafeRequestHandler.java#L37-L71)（56bf27a222b9，sha256 e6a0d2f4950d）
- [appium/appium-uiautomator2-server · app/src/main/java/io/appium/uiautomator2/handler/Click.java:27](https://github.com/appium/appium-uiautomator2-server/blob/56bf27a222b9aa242e6a40cf87825b78b443b7be/app/src/main/java/io/appium/uiautomator2/handler/Click.java#L27-L39)（56bf27a222b9，sha256 6863c2c02d8b）

## B24 · Media sessions carry codec, geometry and packet time separately from control messages

实现：Scrcpy writes codec metadata, PTS/config/keyframe packet flags and video-session geometry. The host demuxer parses separate session and media packets; control messages have their own types.

边界：Media presentation time is not a business assertion or native action receipt, nor automatically a shared engine/device clock. The inspected stream protocol does not establish fresh observation bound to an arbitrary UI operation.

新设计启发：Select a media provider independently of the control/evidence protocol, and preserve stream generation, geometry and timing when constructing previews or captured evidence.

- [Genymobile/scrcpy · server/src/main/java/com/genymobile/scrcpy/device/Streamer.java:48](https://github.com/Genymobile/scrcpy/blob/a60891aea193d92e7e5c3942700eca63f9d19a5f/server/src/main/java/com/genymobile/scrcpy/device/Streamer.java#L48-L102)（a60891aea193，sha256 6e0183bd0373）
- [Genymobile/scrcpy · app/src/demuxer.c:70](https://github.com/Genymobile/scrcpy/blob/a60891aea193d92e7e5c3942700eca63f9d19a5f/app/src/demuxer.c#L70-L108)（a60891aea193，sha256 483737a3cab1）
- [Genymobile/scrcpy · app/src/control_msg.h:28](https://github.com/Genymobile/scrcpy/blob/a60891aea193d92e7e5c3942700eca63f9d19a5f/app/src/control_msg.h#L28-L51)（a60891aea193，sha256 3ec9c482131d）

## B25 · A proxy flow object exposes lifecycle and stream-storage choices, not a universal complete-evidence flag

实现：Mitmproxy separates streamed RequestData/end-of-message handling; streamed body retention is conditional. Flow stores protocol errors and explicit intercept/resume/kill state.

边界：Flow.kill source notes a limitation for in-transit flows; live=false cannot be used as proof every effect or transport has settled. The inspected code is a protocol engine, not a test-owned immutable evidence store.

新设计启发：Compare a Python proxy/addon composition as another viable technology, with explicit flow completeness, truncation, error and closure proofs in the new test contract.

- [mitmproxy/mitmproxy · mitmproxy/proxy/layers/http/__init__.py:290](https://github.com/mitmproxy/mitmproxy/blob/77355977e5ea540b51ed029a40ed1dc2f1c2ba7b/mitmproxy/proxy/layers/http/__init__.py#L290-L340)（77355977e5ea，sha256 0e7b3474f7fe）
- [mitmproxy/mitmproxy · mitmproxy/flow.py:224](https://github.com/mitmproxy/mitmproxy/blob/77355977e5ea540b51ed029a40ed1dc2f1c2ba7b/mitmproxy/flow.py#L224-L273)（77355977e5ea，sha256 8d251b95d9ee）
- [mitmproxy/mitmproxy · mitmproxy/flow.py:61](https://github.com/mitmproxy/mitmproxy/blob/77355977e5ea540b51ed029a40ed1dc2f1c2ba7b/mitmproxy/flow.py#L61-L74)（77355977e5ea，sha256 8d251b95d9ee）

## B26 · A visual regression product can separate image serving, API and storage, but deployment metadata is not its comparison implementation

实现：The VRT top-level repository composes independently versioned UI/API/migration images, imageUpload volumes and Postgres.

边界：This snapshot is deployment/documentation material; it does not contain the UI/API comparison implementation. No baseline-approval or VLM implementation claims are made from it. ODiff/Playwright provide the inspected visual comparison code in this review.

新设计启发：Separate local/offline report viewing from execution and choose the new product deployment footprint deliberately. Do not add a distributed service stack merely because another visual product uses one.

- [Visual-Regression-Tracker/Visual-Regression-Tracker · docker-compose.yml:1](https://github.com/Visual-Regression-Tracker/Visual-Regression-Tracker/blob/e133d6b0fa704779ac4eb008ed697bc630c3dd02/docker-compose.yml#L1-L81)（e133d6b0fa70，sha256 4ef9a44adca7）
