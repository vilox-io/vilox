# Desktop native-asset package acceptance — 2026-09-28

## Result

**PASS for local macOS arm64 directory-package and local Go-worker validation.** This is not device-runtime, signing, notarization, or release acceptance.

The machine-readable result is [`desktop-package-acceptance.json`](../../../work/vela-enterprise-goal/desktop-package/desktop-package-acceptance.json). Package build logs are in the same output directory (`package-build.log`, `ios-helper-build.log`, and `package-test.log`).

Artifact tested: [`Vela.app`](../../../work/vela-enterprise-goal/desktop-package/artifacts/mac-arm64/Vela.app).

## Native staging validation and recovery

- `scripts/stage-device-assets.mjs` validates simulator bundle `Info.plist` files, each declared `CFBundleExecutable`, and Mach-O headers across both simulator products. This includes the WDA runner, WDA `.xctest` and frameworks, and the first-party iOS helper host, test runner, `.xctest`, and frameworks.
- Both `.xctestrun` files must define the expected hosted UI-test target and resolve their test host, test bundle, UI target app (where applicable), and required dependent products to existing products in the simulator output. Unsupported, wrong, or missing target references fail staging.
- Native assets are built and verified in an isolated temporary tree before replacement. A replacement failure restores the prior tree when possible. If replacement and rollback both fail, the original remains in a uniquely named `.native-assets-backup-*` directory and the error reports its recoverable path.
- The isolated persistent regression suite passed **13/13 tests**, including missing WDA testbundle plist/executable, missing WDA framework plist/executable, missing first-party testbundle plist/executable, invalid `.xctestrun` references for both simulator products, stale/unsafe provenance, deterministic staging, successful rollback, and failed replacement plus failed rollback.
- Two consecutive staging runs produced byte-identical inventory files (`packages/device/assets/inventory.json`); each run staged and verified 265 inventory files. The SHA-256 of the current inventory, computed with `shasum -a 256`, is `e922f1c216e1e990ccfeeadb3dd224e92e5e28f1c887a60474799ad9cbd49d80`.

## Packaged layout and evidence

- `Contents/Resources/native-assets` is the shared external asset root; `@vela/device/assets` is excluded from `app.asar`. `bin/mtest-network` remains a separate resource.
- The staged allowlist contains **265 files**; the packaged native tree contains **266**, including `inventory.json`. File paths, sizes, and SHA-256 hashes matched.
- Included assets: Android helper APK/metadata, simulator-only MTest bridge products, simulator WDA, Harmony `aarch64` and `x86_64` drivers, and six upstream notices/provenance files.
- Android APK SHA-256: `ca9b2c9e567d7df04fc90e5789ba4bc15b3a948185d19f72720b165355b39f3f`.
- Both simulator runner executables contain `arm64` and `x86_64` slices. Their `.xctestrun` metadata and simulator product locations are present in the staged inventory.
- Harmony ELF machine IDs are `183` (`aarch64`) and `62` (`x86_64`); both binaries match their metadata hashes.
- Physical-device products and signing-material file types were excluded from staged assets, packaged resources, and `app.asar`.
- The app executable and Go worker are arm64. All **10** public `@vela/device` and `@vela/wright` package entry points resolved and imported from within `app.asar`; the acceptance list is cross-checked against both packaged `exports` maps so new public exports cannot be silently omitted.
- In Electron's `ELECTRON_RUN_AS_NODE` mode, the packaged worker started, returned healthy status and an empty flow result, then stopped cleanly. It used a temporary `VELA_HOME` and localhost-only requests; no global proxy setting was changed.

## Commands and validation evidence

- `npm run test:native-staging` — **13/13 passed** in isolated temporary fixtures.
- `npm run stage:device` — run twice; both staged 265 files and produced byte-identical inventory files. This two-run comparison established byte identity/stability; it did not compute SHA-256.
- `shasum -a 256 packages/device/assets/inventory.json` — current inventory SHA-256: `e922f1c216e1e990ccfeeadb3dd224e92e5e28f1c887a60474799ad9cbd49d80`.
- `npm run test:desktop-package` — **7/7 acceptance checks passed** against the existing `.app`; checked inventory/provenance, arm64 artifacts, all 10 packaged public entry points, exclusions, and local worker lifecycle/health.
- `node --check scripts/stage-device-assets.mjs`, `node --check scripts/test-native-staging.mjs`, `node --check scripts/test-desktop-package.mjs`, package JSON parsing, and `git diff --check` — passed.

The `.app` was produced by the earlier package acceptance run recorded in the output logs (`npm run build:ios-helper`, `npm run package:mac`). No native rebuild or app repackaging was run for this staging repair; the existing artifact was retested.

## Limitations

- No physical device, Android emulator, or iOS simulator was used. A parent-owned CoreSimulator/MTestBridgeHost process was already running; it was not used, launched, or stopped by these checks. Inventory validation does not establish device-runtime acceptance.
- The directory artifact is unsigned, was not notarized, and was not deployed.
- The earlier build emitted non-blocking Vite large-chunk and missing-package-author warnings; packaging and acceptance completed successfully.

## Superseding product-path artifact: 2026-09-29

The artifact described above is historical. The current standard product uses simulator WDA and system HDC/UiTest, excludes the retired iOS helper and experimental Harmony HAP, and stages 242 native files plus inventory. `release/desktop/mac-arm64/Vela.app` was rebuilt from current source and passed 7 package checks, 12 current staging tests and actual Electron three-platform workspace/missing-app handling. Packaged session, visual-review, service and CLI module bytes match current local compiled modules. See [SIMULATOR-REACCEPTANCE-20260929.md](SIMULATOR-REACCEPTANCE-20260929.md) for report paths, scope and remaining release/runtime limits.


## TLS诊断与结果consumer最终复核（2026-09-29）

最新细节见 [TLS诊断验收](TLS-DIAGNOSTICS-ACCEPTANCE-20260929.md)。532/532完整配置Node套件零跳过通过、HostRunner进程夹具13项通过；最初的空闲夹具启动期限失败已保存。最新Mac包7项检查通过，8个后端模块、全部98个网页产物和Go程序逐字节匹配；包内真实历史回读四阶段及三个显式模拟器的工作台检查通过，页面异常为0、正常关闭。TLS检查结果独立保存/展示诊断，不会发送虚假的HTTP请求读取。

Android真实Bilibili抓包仍未解码业务响应，正确保留前置未建立结论，未安装CA；证书授权、iOS/Harmony Bilibili模拟器应用及完整广告自主链路等门槛仍未完成，不能视为完整企业级验收通过。


## 最新WebView与握手边界补充

最终完整配置Node539/539、零失败零跳过；Android Demo实际DOM10项及超时后同文档会话接管通过，cleanupErrors为空。最终Mac包8项、9compiled模块+98网页文件+Go字节对应、包内历史4阶段及3平台环境通过。父级直接复核实际最终源代码和报告；完整目标仍未完成。详细事实与限制以[WebView验收](WEBVIEW-GUARDS-ACCEPTANCE-20260929.md)和[TLS最新增量](TLS-DIAGNOSTICS-ACCEPTANCE-20260929.md)为准。


## 最新共享WebView接口与分发验收

最终共享SDK/CLI/MCP的list/inspect/click/fill接入同一DeviceRuntime/Driver；父级最终源码复核发现的目标前置失败分类与inventory范围问题已修复。548/548完整配置Node零跳过、25项相关检查、源码实际Android14项与原HostSessions10项/实际延迟回调恢复通过。Mac包8项通过，8后端+44device JavaScript+98web+Go字节对应；独立3tgz消费者352文件对应、strict类型通过、安装后的SDK/CLI/MCP实际Android14项通过。当前包内历史4阶段和3平台环境通过，未签名/部署。细节与失败记录见[WEBVIEW-PARITY-ACCEPTANCE-20260929.md](WEBVIEW-PARITY-ACCEPTANCE-20260929.md)，该文档更新了此前SDK/CLI缺失状态；此前报告保留为历史证据。完整目标仍未完成；CA授权、iOS/Harmony Bilibili应用和真实广告自主链路仍未通过。桌面人用DOM面板、长期压力等独立门槛继续推进。


## 最新桌面WebView人用面板验收

同一手动会话的页面列表、明确target、DOM读取、click/fill、空值、Shadow/iframe和受控恢复现已接入桌面侧栏；HTTP仅对真实ActionRejectedError标记派发前拒绝，其他不确定失败阻断修改。父级复核后修正重新读取失败保留旧节点的问题，最终源码与真实Mac包各11阶段通过，549/549完整配置Node零跳过。Mac包8检查、9后端+44device JS+98web+Go逐字节匹配；3平台明确禁用iOS/Harmony WebView且无相应操作，包内历史4阶段再次通过。所有会话/服务/测试准备daemon清理与路由恢复已核对。

详细证据与范围以[DESKTOP-WEBVIEW-ACCEPTANCE-20260929.md](DESKTOP-WEBVIEW-ACCEPTANCE-20260929.md)为准。UI使用隔离readonly展示夹具关联真实Demo会话，产品work.create仍正确拒绝Demo；不得把它当Bilibili产品准入/广告业务验收。完整目标仍未完成；指定CA授权与iOS/Harmony Bilibili应用未收到，文件/日志API、长期压力、崩溃与共享资源、同条件上游比较等总清单继续保留。


## 最新进程崩溃与转发恢复验收（2026-09-30）

以 [进程崩溃与转发验收](DEVICE-CRASH-ACCEPTANCE-20260930.md) 为最新证据。AndroidDriver 的 helper/CDP 转发增加持久化 owner/分配状态与精确三元组清理；真实崩溃复现的6条泄漏已修复，未知分配明确阻断，原生/旧系统/WebView路径不吞掉所有权错误。父级复核发现的问题已修复并重新检查最终状态。当前主机完整配置 Node558/558 零跳过；源码和独立安装后各4个进程故障边界通过，安装后的SDK/CLI/MCP14项与实际Mac包WebView11阶段通过，Mac包8检查通过。9相关后端+45设备JS+98网页+Go逐字节对应，3tgz全部360安装文件与来源对应，未发布/部署。

原菜单目标偶发拒绝、未知分配一键恢复、原生命令子进程/断电/其他平台崩溃、长期压力和同条件上游比较仍未通过。原生菜单失败、分配错误曾被隐藏为超时、构建与子进程并行干扰及所有原始报告均保留，不当作产品通过。真实Bilibili完整广告自主链、指定CA授权、iOS/Harmony模拟器Bilibili应用与文件/日志API等完整门槛不因此通过；完整目标ACTIVE。
