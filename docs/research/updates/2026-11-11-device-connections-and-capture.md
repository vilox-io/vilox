# 设备连接、二维码与抓包准备：既有研究和本次源码对照

日期：2026-11-11，America/Los_Angeles。本文件是调研更新，不另立产品方案；采用判断不等于功能已经实施或设备验收通过。精确提交、哈希、实际选读行范围和来源性质见[来源记录](2026-11-11-device-connections-and-capture.sources.json)。

## 当前采用路线与验证边界

交付路线是一个 Studio 内嵌宿主和同一 Engine：Android 两端及 Harmony 真机走 Agent VPN，iPhone 走 Agent PacketTunnel 到电脑的加密 IP 隧道，iOS 模拟器按 App 来源接入宿主捕获。Harmony 模拟器的 Lab 由准备流程自动创建本机 HTTPS 夹具的 HDC 反向路由，同一 NetworkTestSession 负责捕获、Mock 和退出。封存 Lab 66/66 证明夹具范围内的能力。B 站天马及老搜索确已通过临时显式代理命中 Mock，当时测试脚本填写了模拟器 WLAN 代理，业务自动接入仍待验收。

华为的 [VPN 开发指南](https://developer.huawei.com/consumer/cn/doc/harmonyos-guides/net-vpnextension/) 要求新 VPN 先取得系统授权。已测 API 22、23 镜像报找不到 `com.huawei.hmos.vpndialog/VpnServiceExtAbility`，API 24 手机镜像也未找到对应 HAP。DevEco 的[网络工具栏](https://developer.huawei.com/consumer/cn/doc/harmonyos-guides/ide-emulator-more-features/)支持第三方抓包代理，但公开 [Emulator CLI](https://developer.huawei.com/consumer/en/doc/harmonyos-guides/ide-emulator-command-line/) 的 `-config` 没有指定运行实例、查询原网络模式及恢复的完整接口。

可定向验证 [OpenHarmony 的 `network-cfg`](https://raw.githubusercontent.com/openharmony/docs/master/en/application-dev/tools/network-cfg.md)。当前镜像存在该工具，官方合同限定已连接的 Wi-Fi，文档提供写入和取消。是否能在该镜像上生效、是否可读取并无损恢复原配置、B 站实际请求能否进入 Vilox，都需要实证。产品接入需要绑定到具体模拟器和网络，在任何业务输入前证明接入，结束后恢复并读回。业务测试定义只声明范围，地址由会话分配。这条候选路径的范围是遵循代理的 HTTP(S) 客户端。

iPhone 新路径已有 Agent App、内嵌 PacketTunnel、独立 XCTest 控制组件、电脑载体与共同抓包／Mock 数据面。匹配的调试 Profile 已用于真机签名。已装版能读回真机抓包准备，原系统 VPN 授权也显示已完成、权限已授予。最新一次关闭因 Apple 报该 iPhone 不可用而未派发 Stop；USB 同时未发现这台手机。VPN 实际启动、IP 流量、HTTPS／Mock 和最终配置恢复仍待验收。

同一 NetworkSession 保留首次配置 baseline 和独立配置 lease，各用例使用独立 owner、token、完整计划及真实停止证明；同一批准策略内不反复要求系统添加 VPN。每条用例停止后可保留 inactive 配置，整轮结束再用独立恢复请求归还原配置，不能把单条 Stop 或电脑 socket 已关写成配置已恢复。计划同时约束电脑身份、公钥指纹、设备源、CA 指纹、MTU、DNS 和实际连接范围。公共证书材料入口不具备 VPN 流量源身份。

已交付版本曾在 Android、iOS、Harmony 三个模拟器分别通过 Lab 网络组 8/8，共 168 项检查。iOS 按 Lab App 捕获，Harmony 按选定 VM 捕获，三端抓包和夹具路由均已关闭。此结果不代表其他安装版本、真机或目标业务 App 的 HTTPS 信任。前期 Mock 切换故障及旧 iPhone 代理事务保留原结论；安装和运行证据统一见[落实清单](../../requirements.json)。

鸿蒙模拟器的 B 站原生搜索实测再次验证了这条边界：抓包已取得 VM 来源，较早一台模拟器上 Agent 读回同一 CA 在当前用户证书库启用，但受测客户端仍在下游 TLS 握手拒绝该 CA。`grpc.biliapi.net` 和 `app.bilibili.com` 均有同类拒绝，未解密出 SearchAll。该结果不能作为卡片渲染的判定。先用目标包实际请求验证信任，再运行共享 Mock 业务组；不要求重复安装证书或绕开 App 校验。

换装的 8.52.0 HAP 自带 `module.json` 标明 `debug: true`、`buildMode: debug`，原生 `libignet.so` 也含额外 CA 配置键。这些是包内事实，不代表调试信任已经生效。同一新模拟器、同一已启用 CA，Lab 真实 HTTPS 与 Mock 通过 4/4；B 站原生搜索 96 已提交，`grpc.biliapi.net` 仍返回 79 次客户端 `unknown certificate authority`，SearchAll 未进入抓包解码层。详见[落实清单](../../requirements.json)的 `replacementPackage852.confirmedCAAndTLS`。

可交给 B 站鸿蒙网络维护方验证的切入点是 IgHttp 的**首次启动配置**。KNTR `919cd771c82d` 中，`IgnetConfig.ts` 先把 HTTP 配置交给 `HttpServer`，再创建 RPC Engine；`MossTask.ets:195–208` 读 DD 的默认键，普通 Debug 和系统代理监视均不等于设置了信任根。`bili_ignet 0.0.51` 的 [GrpcClient.cpp:446–456](https://git.bilibili.co/app-public/ignet/-/blob/cd916e01a28d4be44f3abb12e56fb7b4c82ba204/rpc/GrpcClient.cpp#L446-456) 创建 Ignet 安全通道，所用 [gRPC transport:1661–1675](https://git.bilibili.co/app-public/grpc/-/blob/0126b3bc2092d6a71b2ac4fc39510331795398f2/src/core/ext/transport/ignet/transport/ignet_transport.cc#L1661-1675) 在无显式 Engine 时走 `IgHttp_Init_Engine(nullptr)`。`bili_ighttp 0.0.116` 的 [HttpEngine.cpp:44–74](https://git.bilibili.co/app-public/http/-/blob/b52f001f5c8fa0ef8df1d5ced3b80f377dd0be42/core/HttpEngine.cpp#L44-74) 只在首次创建时读取配置；[HttpSecurity.cpp:81–180](https://git.bilibili.co/app-public/http/-/blob/b52f001f5c8fa0ef8df1d5ced3b80f377dd0be42/core/security/HttpSecurity.cpp#L81-180) 在额外根加载启用后读取 `ighttp_uat_certs_path` 指向的证书**目录**，默认用户证书目录则是 Android 路径。未找到这份 HAP 有能在启动前提交相应配置、同时验证证书链及主机名的本地入口；不能用源码推断其运行时 DD 值或判定钉扎。

下一份测试包的验收条件：仅在内部测试构建早期加载这一张公开 CA，保留既有根库、完整链和主机名校验，不改域名、路由或原请求。主应用在 `MossTask.ets:146` 把 `getIgnetConfigs()` 传给 `NetworkRuntime.init`；后者在 `RuntimeHelper.ts:84–92` 只允许初始化一次。测试 CA 路径须在这次调用前准备好，并确认其键经 `IgnetConfig.init` 的默认键过滤后仍进入实际 HTTP Engine 配置。提供运行时加载回执，并用正常域名成功、错误主机名和无关测试 CA 失败做对照；真实 SearchAll 解码、Mock 命中和 96 卡断言应在同一次原生测试中分别留证。通过后再跑 89、58。无需更改线上 DD、Mac 信任或模拟器系统信任策略。

已装模拟器包的原生库也确认了上述调用链：`GrpcClient::createChannel` 使用 Ignet 安全通道，通道把连接交给 IgHttp；`HttpSecurity::initRootStoreOnce` 连接到系统根、用户根和测试根三个加载函数。用户根加载函数实际引用的目录表仅有 `/data/misc/user/0/cacerts-added`，是 Android 的用户 CA 路径；`ighttp_uat_certs_path` 则进入独立的测试根加载函数。此证据确认编译产物的信任入口，不能反推运行中的开关值。长期修复归 Ignet 的鸿蒙适配：通过鸿蒙证书服务使用实际用户信任，按平台许可接入。定向验收先用明确加载测试 CA 的内部包；Vilox 不向系统证书目录写文件。见[已装包调查](../../../.checks/proxy-research-20261111/stable-source-lab/post-cleanup-six-targets/resumed-20261114/current-delivery/harmony-entry-hap-852/harmony-search-trust-input-audit.json)。

鸿蒙执行器清理：OpenHarmony 固定版本的 [`aa test`](https://github.com/openharmony/ability_ability_runtime/blob/6c18fdc9bdef6cfcf5888517cd8ed9448584f6e8/tools/aa/src/ability_command.cpp#L2684-L2736) 先调用 `StartUserTest`，再由 `TestObserver` 等结果。单看 `aa` 的 PID 还在，不能区分启动尚未完成和启动完成后仍在等待；也不能据此判断原 Runner 或 SDK 已停止。新设计优先使用三端已有的会话 `stop/status/open`，只在连接失效且没有直接停止凭据时检查实际执行源。真机原占用已在一次获准重启后正式释放，随后正常安装并接入；这仍不能证明同一次开机内的异常执行会话总能正常退出。

鸿蒙真机 VPN 扩展：DevEco SDK 的 `VpnExtensionAbility` 把 `onCreate(want)` 定义为启动初始化入口。OpenHarmony 固定源码也将[启动 `onCreate`](https://github.com/openharmony/communication_netmanager_ext/blob/33ae274cda339343f1338640429d80daa3514b26/frameworks/native/vpnextension/src/js_vpn_extension.cpp#L277-L301) 与[命令 `onRequest`](https://github.com/openharmony/communication_netmanager_ext/blob/33ae274cda339343f1338640429d80daa3514b26/frameworks/native/vpnextension/src/js_vpn_extension.cpp#L413-L428) 分开。Vilox 在两个入口接收启动参数，由同一准入检查只接受当前、已提交系统授权的请求；缺少启动归属的初始化和重复命令都不能另开一个 VPN。更新后，真机同一次开机内建立了限定 B 站的 VPN，实际 HTTPS SearchAll 命中 96 Mock，四项检查全通过，网络和执行资源均关闭。这个结果不替代上述模拟器 TLS 对照。

当前部署的鸿蒙对照：真机和模拟器均报 B 站 8.52.0，设备清单不证明两个包的字节或运行配置相同。真机走 Agent VPN，模拟器走宿主选定 VM 捕获；两次测试共享 Engine 的抓包 CA。模拟器已提交原生搜索，但 `grpc.biliapi.net` 发送 48 次下游 `unknown certificate authority`，没有一条 SearchAll 进入 HTTP 解码。同一模拟器的 Lab 系统 HTTP 客户端经相同 VM 捕获，登录、账号、资料三条 HTTPS 均为 200，资料 Mock 命中。可确认的是现有模拟器包的 B 站请求链没有接受这张 CA，尚不能确认运行时信任配置为何与真机不同；下一轮应拿保留证书链及主机名验证、明确加载测试 CA 的包，仅重跑 96。

以下选型段落保留研究时序和原始失败，涉及“候选”“重新选型”“工具栏代理”的描述已被本节当前路线取代，不作为用户操作指南或当前验收结论。

## 本轮范围与来源性质

总登记仍为 2026-10-29 历史基线：**144 条仓库引用、142 个合并别名后的公开项目**，另有 5 项内部／业务参考。11 月 11 日核心记录为固定提交的 34 文件／10 仓，其后追加 Reqable、HTTPToolkit 多仓、mitmproxy_rs、ipb 与官方平台依据。登记、实际选读、实现与设备验收分别记录；本轮没有审完全部 142 仓最新源码，也不把闭源产品资料算成其核心源码。四篇文章只是新增线索。

2026-11-14 已对历史登记逐项分流，定位 54 个与本次连接／无线／扫码／抓包／证书／Mock 直接相关的条目。10 月 23 日实际选读的 30 个项目中，有 17 个未被 11 月 11 日明确仓库条目接回；这是文档衔接缺口，不代表从未研究。覆盖审计另固定请求 11 个文件，9 个成功并选读，2 个 TLS EOF 失败保留旧证据，不计为已读。别名、多仓 MobileNext 和两个 iphone-use 分别保留；详细逐项覆盖、取舍及未核范围见[覆盖审计](../../../.checks/proxy-research-20261111/stable-source-lab/post-cleanup-six-targets/resumed-20261114/research-final-coverage-audit/coverage.md)。

后续有界接回把 `17` 个 Nov-11 明示链路缺口与 `linkandroid`、`ShawnPana/phone-harness`、`zhongerxin/iPhone-use`、`OpenMinis/iCTRL` 合为 `21` 个直连对象：其中 `11` 个使用本轮固定提交源码读，`10` 个复用更早的固定文件证据。这个 `21` 不是另一份“全部历史项目”分子，也不是 `142` 仓深读完成数。Nov-11 三个基础公开来源与十个追加公开定位另行按 `3 + 10 = 13` 次出现、`10` 个唯一仓库对账，没有倒改 2026-10-29 的 `142` 项目历史登记。逐对象提交、路径、行范围、URL、SHA-256、许可和处置见[直连账本](../../../.checks/proxy-research-20261111/stable-source-lab/post-cleanup-six-targets/resumed-20261114/ds-current-completion-audit/direct-relevance-20261114.json)与[登记对账](../../../.checks/proxy-research-20261111/stable-source-lab/post-cleanup-six-targets/resumed-20261114/ds-current-completion-audit/registry-reconciliation-20261114.json)。

本轮在原先 22 份文件、4 个仓库之外，继续核对 MobileNext 的 mobile-mcp、mobilecli、DeviceKit，以及 MobileRun、Portal、iCTRL 的 12 份文件，合计 34 份文件、10 个仓库。TestSprite 的大型命令文件和 tester-army 的缓存文件只读列出的函数范围，没有审完整仓或运行上游工具。固定提交表示此次检查的对象，不代表未来最新版本。

四篇微信文章由主线程在浏览器中读完并提供映射；普通 HTTP 抓取返回验证码页，不把这些 HTML 当正文。Shopify 对应英文原文另从官网核对。文章里的成功率、功能宣传和源码事实分别记录；本轮不产生 Vilox 设备或性能验收。

| 用户文章 | 对应对象 | 本轮能够核实的范围 |
| --- | --- | --- |
| [文章一](https://mp.weixin.qq.com/s/EngNjFzSpNh6RaQL1mSZ6g) | [KnifeLemon/Droidline](https://github.com/KnifeLemon/Droidline) | Agent 配对格式、会话缓存、配对界面、代理控制和 server 的部分入口。没有审完 native 输入与 VPN 数据面。 |
| [文章二](https://mp.weixin.qq.com/s/17GYyUnPEy5_hjGW3BA6FA) | [Shopify 移动 E2E 工程案例](https://shopify.engineering/mobile-e2e-testing) | Appium 上的约束式 API、逐步断言、OCR／图像定位和失败可视化。不是另一个已公开源码的独立驱动。 |
| [文章三](https://mp.weixin.qq.com/s/MIj5Jwf8YGO8UzVCZFVyFw) | [TestSprite/testsprite-cli](https://github.com/TestSprite/testsprite-cli) | CLI 发起远端 run、等待结果，以及本地网络隧道的所有权。没有据此取得或审查其云执行引擎。 |
| [文章四](https://mp.weixin.qq.com/s/paLQXX0KjjuXJTF8-_giow) | [tester-army/e2e](https://github.com/tester-army/e2e) | mobile 包组合 agent-device、声明式定位，以及按步骤缓存的部分准入／失效逻辑。不是完全独立的底层驱动。 |

## 三种连接材料必须分清

| 事情 | 实际建立的关系 | 二维码能做什么 | 不能据此声称什么 |
| --- | --- | --- | --- |
| 平台调试配对 | Android ADB、Apple 调试信任／签名／Developer Mode、Harmony HDC 与系统许可 | 可以减少地址／配对码输入；是否有这种入口取决于平台官方能力 | Agent 扫码不能消除系统 Trust、开发签名或 HDC／ADB 前提。 |
| Agent 控制配对 | 手机 Agent 与指定控制端、会话及连接的绑定 | 携带控制端地址和配对信息，让用户确认连接对象 | 不等于平台调试配对，也不等于 HTTPS 抓包 CA 已安装。 |
| CA／代理准备材料 | 公共 CA、可达代理地址、设备侧配置说明 | 打开材料页或传递代理配置，减少手抄 | 下载不是安装；安装不是完整信任；信任不是目标 App 接受该 CA 或真正经过代理。 |

Droidline 的 [QrUri.kt](https://github.com/KnifeLemon/Droidline/blob/aad11470c2e2bef46600876073320f925945c469/agent/app/src/main/java/dev/droidline/agent/link/QrUri.kt#L21-L68) 解析 `droidline://pair` 中的控制端、公钥、地址和配对信息；[配对界面](https://github.com/KnifeLemon/Droidline/blob/aad11470c2e2bef46600876073320f925945c469/agent/app/src/main/java/dev/droidline/agent/ui/PairScreen.kt#L77-L185) 把扫码、深链确认和附近控制端分开。这是 Agent 连接体验的参考，不能改名当成 ADB 的无线配对。

HTTPToolkit 的 [ProxySetup.kt](https://github.com/httptoolkit/httptoolkit-android/blob/53d7e356b1872d9ad20716113fc01b9388bdf4c3/app/src/main/java/tech/httptoolkit/android/ProxySetup.kt#L31-L150) 从连接 URI 读取代理候选地址和 CA 公钥指纹，探测可达端点并核对下载到的公共证书。它所校验的是公钥指纹，Vilox 当前稳定 CA 材料使用确切证书 DER 的哈希；二者不是同一身份规则。配置探测成功仍不是目标 App 的真实请求证明。

## 本次新增源码：采用与不采用

### Droidline：连接体验可学，动作重放不能照抄

[Session.kt](https://github.com/KnifeLemon/Droidline/blob/aad11470c2e2bef46600876073320f925945c469/agent/app/src/main/java/dev/droidline/agent/link/Session.kt#L11-L95) 将消息序号、ACK、发送缓冲和命令缓存留在连接之外；ACK 回退时会清命令缓存。可借鉴连接重建不重建全部 UI 状态、明确显示控制端和连接阶段，但这段内存缓存不能证明持久化的恰好一次执行，更不能授权 Vilox 自动重放结果未知的输入。

[ProxyController.kt](https://github.com/KnifeLemon/Droidline/blob/aad11470c2e2bef46600876073320f925945c469/agent/app/src/main/java/dev/droidline/agent/vpn/ProxyController.kt#L32-L100) 检查 API 29、App 列表和 VPN 许可，探测上游后启动本地代理／VPN，并在失败时收回自己拥有的对象。采用清楚的接入前提和关闭归属；不采用其单一全局代理状态替代 Vilox 的多设备／多捕获会话绑定。`proxy_check` 的 Agent 自身 IP 探测也不能代替普通目标 App 的 TLS 事实。

[server.go](https://github.com/KnifeLemon/Droidline/blob/aad11470c2e2bef46600876073320f925945c469/server/internal/server/server.go#L43-L112) 和 [HTTP 入口](https://github.com/KnifeLemon/Droidline/blob/aad11470c2e2bef46600876073320f925945c469/server/internal/server/server.go#L235-L326) 展示多入口共用 Hub 的组织方式。吸收的是统一所有者；没有理由为 Vilox 再新增一个 Agent Hub 进程或默认公开监听端口。

### Shopify：把易写错的步骤约束起来，不把视觉定成唯一答案

官网案例报告从 50% 提升到 98% 稳定率，指标是该团队个别测试成功次数占总运行次数；这是 Shopify 自报，未在 Vilox 重现。其组合是在 Appium 上增加受限 API、每步后置断言、可复用片段和标注视频，再以 PaddleOCR／OpenCV 辅助视觉查找。[工程原文](https://shopify.engineering/mobile-e2e-testing)

采用方向是：每步声明预期结果，失败指向当前步骤，保留观察和实际动作依据，跨环境运行相同用例。没有依据把视觉固定为所有 App 的首选，也不把对方 `UNSAFE_testID` 的产品取舍照搬为 Vilox 对控件树／DOM 的降级。速度、可见性和误定位需要按目标 App 与平台分别测量；用更长 sleep 保绿不属于吸收成果。

### TestSprite：公开 CLI 是服务客户端，不等于公开了执行底座

[test.ts 的真实派发](https://github.com/TestSprite/testsprite-cli/blob/1d95e701d7f3ff2b23724019d220f001e56eec72/src/commands/test.ts#L8458-L8555) 先准备可选隧道，再调用 `triggerRunWithMeta`，之后 [pollRunUntilTerminal](https://github.com/TestSprite/testsprite-cli/blob/1d95e701d7f3ff2b23724019d220f001e56eec72/src/commands/test.ts#L8788-L8825) 消费远端 run。当前选读能够证明 CLI 的职责，不能证明仓库包含完整云执行器或其设备可靠性。

[tunnel-session.ts](https://github.com/TestSprite/testsprite-cli/blob/1d95e701d7f3ff2b23724019d220f001e56eec72/src/lib/tunnel-session.ts#L280-L370) 区分自己创建与借用的隧道，关闭时只处理自身所有权。其设计说明指出：已派发 run 固定绑定旧隧道身份，重建一个新身份不能修复该 run。采用绑定与清理范围必须一致的原则；不为 Vilox 引入必需的云执行服务、云隧道凭据流程或原生输入自动重试。

### tester-army：作者层、驱动层和缓存层要分清

[mobile/actions.ts](https://github.com/tester-army/e2e/blob/00e19d6aa8926e6304c17fded8334978390bd466/packages/mobile/src/actions.ts#L1-L94) 经 `AgentDeviceClient` 执行触摸；[locate.ts](https://github.com/tester-army/e2e/blob/00e19d6aa8926e6304c17fded8334978390bd466/packages/mobile/src/locate.ts#L1-L168) 在一份投影快照上做查询，把轮询和严格性留给 runner。可借鉴声明式查找和职责分层，不把缺失状态当 false、缩短 Android ID 的回退或两次 press 当成跨平台可靠双击合同。

[step-cache.ts](https://github.com/tester-army/e2e/blob/00e19d6aa8926e6304c17fded8334978390bd466/packages/e2e/src/agent/step-cache.ts#L224-L274) 明确缓存只拥有 trace；dispatch 拥有预算、语法和 verdict。[结束处理](https://github.com/tester-army/e2e/blob/00e19d6aa8926e6304c17fded8334978390bd466/packages/e2e/src/agent/step-cache.ts#L320-L392) 区分失败、无判定、完整回放与新记录。值得吸收可检查的缓存前置和失效原因；本次没有审完重定位／replay 执行器，不据此宣称 Vilox 已支持同等缓存，或允许用命中缓存代替新的业务断言。

### HTTPToolkit：配置辅助、VPN 和证书信任是不同事实

[ProxyVpnService.kt](https://github.com/httptoolkit/httptoolkit-android/blob/53d7e356b1872d9ad20716113fc01b9388bdf4c3/app/src/main/java/tech/httptoolkit/android/ProxyVpnService.kt#L191-L271) 在同一 VPN Builder 上使用 TUN 默认路由，并在 API 29+ 声明 HTTP 代理；[关闭](https://github.com/httptoolkit/httptoolkit-android/blob/53d7e356b1872d9ad20716113fc01b9388bdf4c3/app/src/main/java/tech/httptoolkit/android/ProxyVpnService.kt#L328-L355) 收回 runnable 和接口。该组合照顾遵循代理设置和直接走网络的客户端，不需要先失败再篡改目标 URL 重试。其通常采用排除 App 的模式，Genymotion 分支才列允许 App；Vilox 必须保持所选 App 范围，不能照搬全设备默认捕获。

[CertDownloads.kt](https://github.com/httptoolkit/httptoolkit-android/blob/53d7e356b1872d9ad20716113fc01b9388bdf4c3/app/src/main/java/tech/httptoolkit/android/CertDownloads.kt#L20-L124) 管理本 App 导出的公共 CA 文件；[证书库查询](https://github.com/httptoolkit/httptoolkit-android/blob/53d7e356b1872d9ad20716113fc01b9388bdf4c3/app/src/main/java/tech/httptoolkit/android/ProxySetup.kt#L170-L198) 区分系统／用户存储。采用可追溯、可复用的 CA 安装材料和明确准备状态；下载文件去重不等于系统已安装 Profile 身份稳定。自定义 TLS 栈、证书固定和 App 的用户 CA 策略仍需实际请求验证。

### 配对入口的具体实现：平台协议、控制连接和材料分发分开

[LinkAndroid 的无线配对界面](https://github.com/modstart-lib/linkandroid/blob/b57ffba4ed5a0e7d99b3b77594fa6ce0e4b24e06/src/pages/Device/DeviceWirelessPairingDialog.vue#L40-L100)生成 `WIFI:T:ADB;S:ADBQR-connectPhoneOverWifi;P:…;;`，等待手机扫码并调用自己的 `scannerConnect`；[六位码界面](https://github.com/modstart-lib/linkandroid/blob/b57ffba4ed5a0e7d99b3b77594fa6ce0e4b24e06/src/pages/Device/DevicePairingCodeDialog.vue#L59-L85)分别收集配对端口、连接端口和六位码，先执行 ADB `pair` 再连接。这证明桌面端可以做一个产品特定的 ADB QR 辅助入口，但该 payload、工具调用和生命周期不构成 Android 系统统一接口，更不构成三端 Agent 协议。项目所选文件为 Apache-2.0。

[phone-harness 的 Android 后端](https://github.com/phone-harness/phone-harness/blob/840d2966c3b551710be6cb7fb6a060e84bb7554c/src/phone_harness/android.py#L10-L27)使用 ADB，USB 与 Wi-Fi 都走手机自己的开发者路径；[mDNS 解析](https://github.com/phone-harness/phone-harness/blob/840d2966c3b551710be6cb7fb6a060e84bb7554c/src/phone_harness/android.py#L133-L150)区分 `_adb-tls-pairing` 与 `_adb-tls-connect`，以硬件 serial 保持设备身份。它的 [iPhone 后端](https://github.com/phone-harness/phone-harness/blob/840d2966c3b551710be6cb7fb6a060e84bb7554c/src/phone_harness/ios.py#L1-L44)是 Mac iPhone Mirroring 适配器，并把不存在的能力显式报告为 `Unsupported`，不是同一 phone wire protocol。新 LICENSE 抓取仍失败，因此不能把历史“MIT-form”摘要当成 fresh 许可结论。

[zhongerxin/iPhone-use 的 WDA client](https://github.com/zhongerxin/iPhone-use/blob/80006885df81531ce7a874b3b0df65980e25e59b/server/wda_client.py#L28-L109)限定本机 HTTP loopback，USB 先转发到该端点；读请求最多重建一次传输，未知完成的写请求不自动重放。[PhoneController 的不确定动作处理](https://github.com/zhongerxin/iPhone-use/blob/80006885df81531ce7a874b3b0df65980e25e59b/server/wda_controller.py#L60-L75)要求重新观察实际状态并禁止复用原动作，作为控制面恢复边界。这里的 HTTP 是 WDA 控制通道，不是业务 HTTPS TLS 抓包；所选文件为 MIT。

## 继续复核此前点名的项目

### MobileNext：发现、系统配对和控制就绪分开

本轮新增四份固定提交文件。mobilecli 的 [iOS 枚举](https://github.com/mobile-next/mobilecli/blob/c7045feeaab5e729cd9833c9c2306bd487b7c090/devices/ios.go#L1-L195) 按 UDID 合并 USB／网络记录，但读取信息失败的锁定或未信任设备会被略过；聚合枚举允许一端失败后返回其他端。Vilox 应吸收硬件去重与故障隔离，同时保留“不受信任／锁定／平台枚举失败”的明确事实，不能把它们变成设备不存在，更不能把 online 当 Agent 已就绪。

[mobile-mcp 的 CLI 包装](https://github.com/mobile-next/mobile-mcp/blob/ad3b42336d89717313af45176c48538bea6ec363/src/mobilecli.ts#L1-L272) 可参考薄适配器组织；本轮所读路径没有建立可引用的扫码或首次系统配对实现。这是选读范围的限制，不是认定整仓没有该能力。[DeviceKit IOText](https://github.com/mobile-next/devicekit-ios/blob/8bb4bd238633baeb31f781a0826808fcaec1453d/DeviceKitTests/JSONRPC/Handlers/IOText.swift#L1-L94) 在合成输入后直接返回 success，没有目标字段最终值证据；Vilox 不采用固定 sleep、忽略键盘等待错误或把 dispatch 成功当文本正确。clear 后 type 的复合输入仍需保留部分完成事实。

### MobileRun／Portal：连接恢复不能替代原动作结果

[MobileRun driver 入口](https://github.com/droidrun/mobilerun/blob/e34004270a9d7b68824b94a3a5ba6698cefea69d/mobilerun/tools/driver/__init__.py) 将真正驱动放在外部 mobilerun_core_local，当前公开 CLI 装配代码不能证明外部驱动的重试和结果语义。没有跟到该依赖的部分保持未核实。

[Portal generation gate](https://github.com/droidrun/mobilerun-portal/blob/49d92110ed9faeaad4c8f65b681c4a3012b1de25/app/src/main/java/com/mobilerun/portal/service/ReverseWebSocketGenerationGate.kt) 与 [执行前 socket 检查](https://github.com/droidrun/mobilerun-portal/blob/49d92110ed9faeaad4c8f65b681c4a3012b1de25/app/src/main/java/com/mobilerun/portal/service/ReverseConnectionService.kt#L999-L1086) 值得吸收：旧连接排队的命令开始前会被拒绝，重连回调不污染新 generation。检查之后已经开始的动作不会因此撤销；动作完成而 socket 关闭时，响应可能丢失。因此只能恢复通道，不能重放无回执输入或凭新连接把原操作标成成功／取消。这些控制 WebSocket 代码也不构成业务 HTTPS 解密证据。

### iCTRL：批准配对、邻居发现和加密控制是控制层能力

[iCTRL /pair](https://github.com/OpenMinis/iCTRL/blob/c1e4268859ba858d1579f7b846a56cb40641b7f6/iCTRLKit/JSONRPCServer.swift#L796-L856) 要求设备批准，明文密钥授予仅 loopback，LAN 模式使用 X25519；[RPC 入口](https://github.com/OpenMinis/iCTRL/blob/c1e4268859ba858d1579f7b846a56cb40641b7f6/iCTRLKit/JSONRPCServer.swift#L1009-L1100) 先验证加密 envelope 再派发。所读 RunnerClient 是同设备 loopback 客户端，401 会清除密钥并要求重新批准，不自动重放操作。

本轮补齐 [AuthManager](https://github.com/OpenMinis/iCTRL/blob/c1e4268859ba858d1579f7b846a56cb40641b7f6/iCTRLKit/AuthManager.swift#L41-L208)：设备批准超时为 60 秒，拒绝或超时后冷却 15 秒，loopback 与远端各有独立槽位，批准后才生成会话密钥；[envelope 验证](https://github.com/OpenMinis/iCTRL/blob/c1e4268859ba858d1579f7b846a56cb40641b7f6/iCTRLKit/AuthManager.swift#L230-L313)还限制 ±120 秒时间窗、拒绝重放 nonce，并对回复使用同一密钥封装。`NearbyService` 与 CLI 的[固定提交读](https://github.com/OpenMinis/iCTRL/blob/c1e4268859ba858d1579f7b846a56cb40641b7f6/iCTRLKit/NearbyService.swift#L116-L186)建立了 AWDL 上的 `_ictrl._tcp` 和普通 LAN Bonjour 注册；[CLI 浏览](https://github.com/OpenMinis/iCTRL/blob/c1e4268859ba858d1579f7b846a56cb40641b7f6/cli/nearby.c#L1-L114)限定 Apple AWDL 与 link-local IPv6。[PairingFileStore](https://github.com/OpenMinis/iCTRL/blob/c1e4268859ba858d1579f7b846a56cb40641b7f6/iCTRLApp/DDI/PairingFileStore.swift#L5-L13)还明确区分 RemotePairing 文件与 lockdown pairing record。

这些证据把此前的认证、无线发现和配对文件“未知”收回为已选读的 Apple 控制层能力，但边界仍是 iCTRL 自己的设备批准与 AWDL/LAN 发现。它不证明 Vilox 需要复制一套通用三端 Agent scanner，不证明普通 iOS 系统调试配对，也不把加密 RPC 当业务 HTTPS TLS 抓包。

### 官方无线能力决定入口

Android 11+ 官方无线调试提供配对码与“Pair device with QR code”两个平台入口，配对和连接仍是两个 mDNS 服务。[Android 官方说明](https://developer.android.com/studio/run/device.html)、[ADB TLS 无线协议](https://android.googlesource.com/platform/packages/modules/adb/+/HEAD/docs/dev/adb_wifi.md)。Apple 的网络调试依赖既有 Xcode 配对和 Bonjour／指定 IP，[Xcode 官方说明](https://help.apple.com/xcode/mac/current/en.lproj/dev3e2f4ee6d.html)；Harmony 继续按当前 [官方 HDC](https://github.com/openharmony/developtools_hdc) 与系统版本提供的能力。不能把 Android 的扫码格式、默认端口或信任状态强行套到另外两端。

本轮的 Android 官方页面 fresh read 失败，只保留既有官方事实，不把它升级成本轮成功抓取。当前 Vilox 选读路径明确了 pairing service、六位码、ADB `pair` 和随后的 connect service；没有把 Android 官方 QR 无线调试入口纳入当前验收卡。因此只能说“若当前 Goal 要求 Android 官方 QR 调试，该子流程还需范围决定与实现”，不能据此推导三端自建 Agent scanner，也不能把现有六位码配对判成整体失效。

## 既有研究如何接回来

以下保留历史报告的取舍；MobileNext／MobileRun／Portal／iCTRL 已在上节追加当前固定提交选读，其余项目不表示本轮重新读取最新源码。逐文件提交和哈希沿用原来源记录；不能把原先的“待实施”直接改成当前完成。

| 相关项目 | 原报告确认的机制／边界 | 本轮保留的判断 |
| --- | --- | --- |
| MobileNext mobile-mcp／mobilecli／DeviceKit、MobileRun／Portal | CLI/MCP 与设备服务分层；Portal 反向 WS 可重连，但相关 ID 并非可查询的持久终态；部分驱动有重发或固定等待 | 共用 Engine 能力；传输恢复和动作结果分开。不能因为上游会重发便默认 Vilox 可重放未知输入。 |
| iCTRL、Maestro、Appium | 常驻执行器、UI 串行、按需连接和启动／动作分层；超时不等于系统操作取消 | 复用暖连接，减少重复采集；没有实测不宣传更快，不将 status 当原动作回执。 |
| go-ios、pymobiledevice3、USBMux | 设备身份、USB／网络、CoreDevice／RSD、Runner 生命周期不同；模拟器不是 USBMux 真机 | 统一 Engine 能力合同，保留平台官方载体和系统前提。 |
| HDC、arkxtest | USB serial 与网络 connectKey 不同；HDC 转发和设备内 UiTest IPC 不同；API 版本不同 | 使用公开 HDC／系统接口；不用私有 channel 协议强行消灭转发，不以模拟器结果覆盖真机。 |
| mitmproxy、go-mitmproxy、Mockttp | header/body/stream/error/WS 生命周期与规则阶段值得比较；H2 本身不能证明结构化 gRPC 编辑／流式隔离已完成 | 保留独立网络领域和每会话 Mock 绑定，选择内核需靠合同和基准，不按语言或宣传断言最快。 |
| ProxyPin Workbench | 流量→API 资产→Mock 编辑／命中解释；单例 Mock 和切项目停止原捕获的边界 | 吸收完整编辑闭环；不照搬全局单例或另建第二个 Mock 状态所有者。 |

2026-11-14 补回的具体机制与取舍如下。固定文件复读仅证明列出的提交和行范围；其余引用历史选读，不外推当前上游全量支持。新抓取原文、SHA 和精确行范围见[来源索引](../../../.checks/proxy-research-20261111/stable-source-lab/post-cleanup-six-targets/resumed-20261114/research-final-coverage-audit/primary-sources.json)。

| 相关项目 | 本轮核对级别 | 对 Vilox 的取舍 |
| --- | --- | --- |
| agent-device | 固定提交传输层复读 | 借鉴区分未写出请求与已派发；恢复传输不等于可重放未知输入。 |
| leeguooooo/iphone-use；zhongerxin/iPhone-use | 两者均固定提交选读；`zhongerxin` 的 WDA client/controller 已本轮补读 | 身份、载体和控制就绪分别核实；两个仓库独立登记，保留控制 HTTP 与业务 TLS 的边界。 |
| MobileNext mobilewright | 固定提交 driver 复读；mobile-mcp/mobilecli 已有本轮选读 | SDK/CLI 经 mobilecli server 派发，不能把多个包装层算成多个独立设备底座。 |
| scrcpy；adbutils | 固定提交 ADB tunnel／transport 复读 | 选择具体设备载体、绑定转发资源和关闭所有权；连接失败不自动重发业务输入。 |
| hadice | 固定提交 Harmony UiTest/HDC 初始化复读 | 平台版本、设备服务和电脑转发分层；不照搬忽略旧服务停止错误或固定五分钟 RPC 预算。 |
| Airtest；Poco | 固定提交 iOS session 重试／Android instrumentation 保活复读 | 可参考暖连接；不照搬恢复 session 后重发动作或每秒无条件重启服务。 |
| uiautomator2、tidevice、libusbmuxd、DeviceFarmer、idb | 引用历史逐文件证据；libusbmuxd 经原始固定提交读取成功 | 保留设备存在、服务 socket、Runner 和 worker 生命周期边界；不宣称本轮审完最新实现。 |
| zhihu Harmony driver、hmdriver2、Appium iOS／remote-debugger／ios-device | 引用历史逐文件证据 | 设备／WebView 控制与网络抓包分开；不把 WebInspector 通道当成 VPN。 |
| linkandroid、phone-harness | 两者已补固定提交连接层源码；`linkandroid` 的 QR/六位码和 `phone-harness` 的 Android ADB/iOS Mirroring 后端已核对 | 可参考配对/连接分层、硬件 serial 身份和不存在的操作显式报告；不把它们提升为统一手机协议或抓包内核。`phone-harness` 新 license 读取失败，不冒称许可已重新确认。 |
| go-mitmproxy、mitmproxy、Mockttp、ProxyPin Workbench | 保留历史选读与已有追加来源 | 共用当前 Engine 网络内核，吸收流量到规则编辑／命中闭环；不再引入并行 Mock 所有者。 |
| Envoy、goproxy、grpc-proxy、grpcurl、fauxrpc、protobuf／protocompile | 登记范围核对，未据此选用新实现 | 本次不替换既有网络核心；这些条目不能证明结构化 gRPC 编辑、流式 Mock 或性能资格。 |

Reqable 官方主仓 README 明确核心闭源，公开 MCP 另计；Charles、Proxyman 是产品文档，Shopify 是工程案例。Droidline 尚未审完 native 输入／VPN 数据面，MobileRun 的外置 driver 仍保留为具体未知；iCTRL 的认证、邻居服务和配对文件现已按固定提交选读，未知范围缩为未选读的电脑端调用链与恰好一次业务语义。本轮不因包装层公开便推定这些底层已核实，当前方案也没有依赖这些未审实现。

主要历史入口：[三端连接／无线／操作结果](2026-10-23-device-connections-and-operation-results.md)、[执行源码扩围](2026-10-28-execution-source-breadth.md)、[网络与并发研究](../CURRENT-SOURCE-REASSESSMENT-20261021.md#网络录制和-macweb按用户场景判断)。本轮没有运行 mitmproxy／HTTPToolkit 与 Vilox 的同负载对比，不发布吞吐、CPU 或稳定率排名。

## 同类产品六端接入：Agent 能统一到哪里

**统一 Agent 接入电脑、共用 Engine 的抓包和 Mock 能力是合理产品方向；“六端运行同一种设备 VPN”不成立。** 不能再把 Vilox 尚未实现的 iOS 设备隧道说成 iOS 只能手填代理，也不能只统一按钮而保留多套需要用户手工编排的生命周期。本节是父线程复核官方文档和选读源码后的方案判断，不表示新增路径已安装或通过。

| 产品 | 官方可核查的实际路径 | 对 Vilox 的意义 |
| --- | --- | --- |
| [Reqable 协同](https://reqable.com/en-US/docs/getting-started/collaboration/) | Android／iOS 手机 App 通过 VPN 把流量转给电脑；扫码或同 LAN 发现，取得电脑公共 CA。Android 可选 App；iOS 不提供同等 App 归因。CA 同步后仍须系统安装。 | 证明 iPhone 设备 App 协同电脑可做，不能再把手填 Wi-Fi 代理当唯一方案。核心闭源，不冒称已审到其隧道协议。 |
| [HTTP Toolkit Android](https://httptoolkit.com/docs/guides/android/)／[iOS](https://httptoolkit.com/docs/guides/ios/) | Android 设备和支持的模拟器用 App/VPN，经 ADB 或 QR 配置；普通 iOS 路线仍是 Wi-Fi HTTP 代理。Android QR 含候选地址、端口及 CA 公钥指纹，iOS QR 只引导取公共 CA。 | 同一产品可以统一入口而使用不同适配。扫码不是系统调试配对、CA 安装或实际 TLS 已通的代名词。 |
| [Proxyman iOS](https://proxyman.com/docs/proxyman-ios/vpn-and-proxyman-certificate)／[电脑抓 iPhone](https://proxyman.com/docs/debug-devices/ios-device) | iOS 独立 App 使用本地 VPN/MITM；电脑抓 iPhone 的教程仍用 Wi-Fi 代理。另有 [Mac 透明网络扩展](https://proxyman.com/docs/advanced-features/network-extension)。 | 手机本地分析、电脑协同、宿主捕获是不同部署，不因都叫抓包就当作同一隧道。 |
| [Charles iOS](https://www.charlesproxy.com/documentation/ios/)／[系统配置](https://www.charlesproxy.com/documentation/configuration/browser-and-system-configuration/) | iOS App 可在手机抓包、分享会话；传统桌面路径仍需设备代理。Huawei 另有[纯 HarmonyOS Next 使用 Charles 的官方教程](https://developer.huawei.com/consumer/cn/doc/harmonyos-faqs/network-kit-faq-0005/)。 | 不能说 Charles 只支持 Android 兼容壳；这也不证明有 Charles 原生鸿蒙 VPN Agent。 |
| [mitmproxy](https://docs.mitmproxy.org/stable/concepts/modes/) | 远端设备可用 WireGuard 客户端接电脑用户态服务；本机 App 另用按进程选择的 local capture。Mac 源码用 NETransparentProxyProvider 和实际 audit-token 进程信息筛选，再转给核心。 | 统一的是电脑处理核心和会话；远端隧道与 Mac 本地捕获分别实现。不把其 broad network rules 直接当成 Vilox 已满足“不影响 Mac”的证明。 |

### 收敛后的目标架构

手机端保留 Vilox Agent，电脑端保留 Vilox Studio，Engine 拥有共同的连接和网络会话。用户不需要另装、打开或编排第二个 Capture App。若最终选择 Mac 网络扩展，应嵌入 Studio，由 CLI 调用同一已安装主程序的无界面入口；它是实现候选，不是用户要求。该候选的源码、生产编译和结构检查已完成父审，尚未完成匹配宿主签名、安装和捕获验收。重新选型期间未修改 Apple 账号，也未安装或启用这份新候选。

正常准备不要求抄写 IP／端口：iPhone 由 Engine 自动交付连接材料，Agent 建立到 Engine 的真实远端隧道。Agent 控制二维码仍只是独立的产品候选；CA/Profile 材料二维码是另一用途，二者都不能被“缺少通用三端 scanner”概括。iOS 模拟器由所选设备驱动电脑适配器。首次系统 VPN 和 CA 安装／信任确认仍须按平台完成。iPhone 隧道现已进入构建与交付资格检查，尚未取得真机 VPN 验收证据；旧自动 Wi-Fi 代理失败与未确认恢复保留其原始结果，不由新路径覆盖。

后续实际读回修正了本次 Mac 配置的故障归因：`a9bebe43…` 组件创建的 `ios_simulator_capture_60b2ac…` 是具体 `NEAppProxyProviderManager`，只出现在 AppProxy loader，Tunnel loader 返回零。原库存守卫错误要求两类 loader 数量和内容完全相同，造成 status、关闭和保存后读回都报异常；不能将这一结果继续归为错误 packet manager。源码已按各类型独立检查，保留具体类型、唯一性、原配置字节与 App 范围检查，父审和 Swift 生产构建通过。原配置在确认未连接、原 writer 已退出且精确字节匹配后，已用原签名身份公开 API 关闭并移除；随后正式 `network.close` 返回 closed，原会话 ended、来源 closed，原 configure 失败及事件缺口保留。清理前后 Mac canary 均 HTTP 200。收据在 `source-retirement-acceptance/current-failed-app-proxy-exact-cleanup/`。这些事实不证明 AppProxy 的 profile-origin 合规、实际作用域捕获或 Mock 通过；此前 `8336708c…` 的独立 packet 配置事件保留其原身份，不能混为本次原因。

```mermaid
flowchart LR
  Mobile["支持 VPN 的设备 Agent"] --> Engine["同一 Engine
TLS / 抓包 / Mock / 录制"]
  Adapter["模拟器官方代理或电脑捕获适配"] --> Engine
  Studio["Studio / CLI / MCP"] --> Session["同一设备与 NetworkSession"]
  Session --> Mobile
  Session --> Adapter
```

| 目标 | 统一流程下的接入选择 | 仍须证明的事项 |
| --- | --- | --- |
| Android 真机、模拟器 | Agent 的平台 VPN 接入同一 Engine | 实际 App 范围、TLS、Mock、断线及原资源关闭；不能用控制连接代替数据链路。 |
| Harmony 真机 | Agent 的 VpnExtensionAbility 接入同一 Engine | 同一授权请求交接、TUN 双向转发及生命周期；按当前系统／SDK 核对包名范围。 |
| iPhone | 当前默认采用真实 Agent PacketTunnel → 电脑加密 IP 隧道，复用同一 Engine | App、内嵌扩展、独立控制组件和网关已构建；已有匹配签名且真机安装清单可见 Agent。原 Agent 控制请求尚无可读受理回执，实际 VPN、TLS 和 Mock 未验收。不要求手填 IP／端口，旧 Wi-Fi 代理恢复单独记录。 |
| iOS 模拟器 | 电脑侧适配进入同一 Engine，并由同一会话管理 | 2016 Apple DTS 说明模拟器不具备设备 NE provider 基础设施；这是历史官方依据，不冒充当前实测。当前仍须验证精确模拟器 App 归因与无关 Mac 联网。 |
| Harmony 模拟器 | 使用官方实例清单、监听端口和 kernel birth time，把选定的 VM 进程作为宿主透明捕获来源 | Huawei 当前 Network Kit 正文明示模拟器不支持 VPN。当前实现不经设备 VPN，也不依赖工具栏系统代理 writer；选中 VM 的真实 TLS／Mock、范围隔离和关闭仍须以匹配安装包验收。 |

### 按六端能力重新选型，不预设网络扩展

本次用户再次明确：Android、iOS、Harmony 的真机和模拟器都必须实现抓包／代理，没有指定必须使用网络扩展。共同核心与统一体验保留，Mac 的技术选择重新比较，不把早期自行附加的“所有流量必须 UID 归属”当作用户要求。范围按实际接入呈现；扩大到共享宿主的真实配置测试仍须取得对应授权。

| 接入方式 | 适用目标与复用 | 选择依据 |
| --- | --- | --- |
| Agent 设备隧道 | Android 两端、Harmony 真机已有实现；iPhone 已补原生 PacketTunnel 和实际远端 IP 数据通道源码。复用 Engine 的 `vpncarrier`／`vpntunnel` 和同一抓包／`Mock` 核心 | 电脑自动交付端点，不要求抄写 IP／端口。若另设 Agent 控制二维码，它是独立可选入口；平台配对与 CA/Profile 材料二维码分别验收。iPhone 的签名和 Agent 安装不代表 VPN 接入通过。 |
| 官方显式 HTTP(S) 代理 | 仅作为旧版 Harmony 工具栏代理和 iOS 共享宿主对照候选，不是当前 Harmony 模拟器默认来源；iPhone 自动 Wi-Fi 代理也已被 Agent PacketTunnel 替代 | Charles 官方明确 Simulator 继承 Mac 系统代理。地址可自动写入；共享范围、完整原值恢复、其他 App 联网和忽略代理的网络栈各有独立证据边界 |
| 宿主选择性流捕获 | iOS 模拟器需要覆盖忽略系统代理的栈或独立来源时的候选 | mitmproxy 的 macOS 实现使用透明 NE；它与当前 per-App AppProxy 不同。额外部署／授权与进程映射必须有收益和实际证明，不能因已有代码就先选它 |

父线程决定先准备标准 HTTP(S) 代理的最小对照，再按当前 App 的真实捕获／Mock、Mac 同时联网和精确恢复结果选择 iOS 模拟器的正常路线。标准代理不能覆盖必需请求时继续解决，不把失败改成“不适用”；也不同时铺开多套默认生命周期。PAC 只能按 URL／host 分流，不能证明单模拟器归属；`DIRECT` 绕过时不算抓包或 Mock 通过。环境变量、证书安装和 App 内仅观测 SDK 均不能替代完整接入证据。该对照尚未实施，不能据本节把六端标为已通过。

两份 Sol high 子线程报告已由父线程逐项复核，保存于 `architecture-options-reassessment/ios-simulator/report.md` 与 `architecture-options-reassessment/six-targets/assessment.md`；官方依据包括 [Charles 系统／Simulator 代理](https://www.charlesproxy.com/documentation/configuration/browser-and-system-configuration/)、[Proxyman Simulator 准备](https://proxyman.com/docs/debug-devices/ios-simulator)、[Proxyman 可选透明扩展](https://proxyman.com/docs/advanced-features/network-extension)、[mitmproxy 多接入模式](https://docs.mitmproxy.org/stable/concepts/modes/) 与前述 Huawei 官方模拟器说明。两份比较报告本身仅为研究和源码审查，没有对候选做设备或性能验收。

父线程随后完成了不修改系统代理的窄对照：只给诊断客户端的 URLSession 设置实际 Engine loopback 代理。用户授权安装当前 Engine 的唯一稳定 CA（SHA-256 `87ebccb7…`），已在当前用户 login keychain 仅授予 SSL 根信任，未导出私钥。系统 SSL 验证通过；普通 `example.com` 的系统客户端经 Engine HTTP／HTTPS 均返回 200，正式 Flow 留存 HTTPS，独立原联网也为 200，所有诊断 Session 正常关闭。`www.apple.com` 的失败 SecTrust 则明确给出 pinning 要求不满足，证书链根与已安装 CA 完全相同；不能继续归因为未安装 CA，也不能绕过校验或硬编码域名放行。共享 Mac 模式尚须解决和呈现这类客户端的覆盖／旁路策略及原上游保持，不能把普通站点通过外推成 Mac 所有服务均不受影响。实际收据见 `architecture-options-reassessment/ios-simulator/mac-ca-install/`。这里没有启用 Mac 系统代理，没有完成模拟器三请求／Mock／恢复验收。

统一流程为选择设备、发现或配对、完成必要系统授权、开始抓包／Mock、停止归还。控制连接、业务流量通道和电脑到源站的出站路径分别保留事实，IP／端口由实际路由生成和更新；网络隔离、首次系统信任等无法完成时说明具体原因，不要求业务 case 固定某个 IP。USB 与无线决定载体，不意味着必须更换抓包核心；无线调试和抓包配对仍是不同关系。

### iOS 能力边界的更正

[Apple TN3134](https://developer.apple.com/documentation/technotes/tn3134-network-extension-provider-deployment)的常规分发规则要求按 App VPN 使用受管设备和 MDM 安装的目标。与此同时，[NETunnelProviderManager 的 Testing Per-App VPN](https://developer.apple.com/documentation/networkextension/netunnelprovidermanager)明确提供开发例外：VPN 宿主使用 Development profile，在 Info.plist 中配置 NETestAppMapping，配合匹配 VPNUUID 的 applayer profile。Distribution profile 不采用这个测试键。文档没有要求映射数组中的每个目标 App 也使用开发签名。此前“所有按 App VPN 都必须 MDM”的绝对表述不完整，不能继续用它阻止本机开发专项验证，也不能把专项当成常规分发能力。

[Apple TN3120](https://developer.apple.com/documentation/technotes/tn3120-expected-use-cases-for-network-extension-packet-tunnel-providers)支持数据经真实隧道送往远端网络。Vilox 的设备隧道若采用该路线，应让电脑成为真实网关，共用已有 HTTP/TLS/Mock 处理，不照搬不受支持的本地代理监听设计。连接范围捕获必须明确呈现并获准，不凭域名、目的 IP 或 Lab 标记伪造第三方 App 归属。

另一个独立根因是 Mac AppProxy 创建：当前[官方说明](https://developer.apple.com/documentation/networkextension/neappproxyprovidermanager)要求从 applayer profile 创建后加载，不能靠直接实例化保存。新鲜实验在 preferences_saved 后 loading_preferences 失败，未进入连接；单宿主打包成功不能改判该失败。Profile 的手工安装能力也不证明当前 iOS 模拟器匹配已可用。原失败配置及网络会话仍待精确归属清理。

本节父审材料在 `.checks/proxy-research-20261111/competitor-agent-capture-comparison/`：Reqable／HTTP Toolkit 17 份固定选读文件、Apple／Huawei 官方平台记录，以及父线程实际读取的 Proxyman／Charles／mitmproxy 文档和固定 macOS provider 源码。临时源码 checkout 已删除，保留选读原文与哈希。研究没有运行竞品、改变系统代理或产生性能／六端验收结果。

## 当前 Vilox 源码已具备与仍有差距的部分

本表分别列出源码、安装和实际设备证据；局部通过不能替代尚未完成的六端整套验收。

| 项目 | 当前可核对事实 | 采用状态和剩余边界 |
| --- | --- | --- |
| 三端连接 | Android `device_stream.go` 打开选定 ADB transport 的流；iOS 真机验证已配对 UDID 后开 USBMux，模拟器走 shared-host；Harmony 使用有归属的官方 forward | 已有平台分层源码。此处检查的是 device-stream carrier，不能代替所有控制／网络路径审计或六端重连验收。 |
| 无线入口 | `device.wireless.discover/pair/connect` 按平台使用官方发现／配对／连接工具；控制载体与物理设备归属分开 | vivo 和鸿蒙真机均已在真实拔掉 USB 后完成原 Lab 14/14，分别见 `post-cleanup-six-targets/vivo-unplugged-parent-acceptance.json` 与鸿蒙无线收据；这不保证当前仍在线。iPhone 在 Apple 明确 wired 的对照中仍在测试入口前断开，不能归因为仅无线故障。实际 carrier 校验和 UI 表达正在按 Apple 原始事实修正，尚未验收；不从 USB 硬件存在推定测试走 USB。 |
| Android VPN 代理声明 | `VpnCaptureService.kt:40–55` 在选定 App allowlist 的同一双栈 VPN 上按 API 29 声明现有代理端点 | 源码已存在；声明复用现有端点，不要求改写 App 的 URL／域名／header。普通代理流与 TUN 流的覆盖和来源不能伪造，实际抓包由原定义验收。 |
| iOS CA 安装材料 | `iospreparation/materials.go:39–53` 的外层 Profile 和内层 root 身份都由确切 CA 决定，guide 另带 plan/App/session 信息 | 本轮已修正并冻结；同 CA 两 plan 材料字节相同、换 CA 身份变化的独立材料解析已完成。父审／交付状态由主线程记录，不算设备安装或 App TLS 通过。 |
| 信任／网络配置 | 材料返回的 `Installed`、`TrustVerified`、`ProfileSigned` 不因生成 QR／Profile 自动变 true；plan 明确 pinning／自定义栈限制 | 已有事实分层；材料不能自动改 Mac 全局网络或取消 Apple／Android 系统授权。 |
| 同一 CA 复用 | Engine host CA 身份与捕获 session 分开，结束单个捕获不要求卸掉仍被其他会话使用的相同 CA | 材料层已收敛。已有设备上是否确实安装该证书、是否开启信任、特定 App 是否接受仍需对应证据。 |
| 真实材料页与二维码 | 新 `netplane/capture_materials.go` 复用原会话 listener，继承 source-IP／原批准范围；确切 CA、Profile、说明和 QR 都是公共静态材料，首次 HTTP 下载避免 CA 信任循环 | 源码完成并经父审；已安装 Engine 的原会话材料API与实际HTTP GET/HEAD通过。vivo用实际二维码安装同一CA后抓到真实HTTPS响应；该证据不推广为所有App的TLS信任或UID归属。无设备可达路由时保留下载与原因，不提供假 QR。 |
| Harmony 首次系统授权交接 | 原 consent request 通过已准备执行器的官方 AbilityDelegator 打开 Agent 面板；实际前台确认领取原持久化请求，Stop 与一次 SDK 派发共用准入锁 | 原请求的系统授权交接已有实际证据，无需额外Agent内确认。本轮真机原会话取得5条实际HTTPS HTTP200；唯一原Stop完成，TUN及producers关闭，事件19/19且restoreVerified，父审收据为 `harmony-current-native-capture/active-proof/parent-actual-acceptance.json`。仅证明该连接捕获和正常关闭，不提升为UID级归属或完整B站业务；原未知Stop及其正式退休保留历史身份。 |
| iPhone 自动 Wi-Fi 代理 | 当前已交付 typed原值/目标计划、精确授权、持久phase和原native child、保存后重开读回、原值恢复 | 已交付实现按原安装和源码收据保留；fresh真实apply/保存读回/恢复仍待实际验收。中文已观察布局及可恢复Off/无认证Manual基线有明确支持边界，不能用历史explicit-proxy流量或人工勾选替代配置证明。 |
| Harmony 模拟器 VM 宿主捕获 | `session_capture.go:991-1006` 把模拟器选择为 connection-scope host capture；`runtime_inventory.go:273-334` 用官方实例清单、HDC/local carrier、listener 和 kernel birth time 绑定确切 VM；`host_capture.go:1111-1135` 冻结 `exactVMProcess`，`host_capture_bridge.go:38-209` 与 `host_source_retirement.go:14-45,176-215` 持有 Engine ingress、事件游标及原 entry／registry 关闭；`iossimcapture/Configuration.swift:5-44,86-114`、`Controller.swift:589-738` 和 `Provider.swift:124-177,556-596` 再次核对 host boot、PID birth、签名与 audit token | 当前 carrier 源码已实现，旧官方工具栏 live-proxy writer／原值恢复不再是本 Goal 必需路径。R4 的 HMSim 8/8 只是 Lab host-route，不等于选中完整 VM 的真实 TLS、Mock、无关 Mac App 排除和正常关闭验收；R5 已安装并启动 Engine，但该 lane 的运行行为仍待验。R5 installer 内嵌 Provider SHA-256 为 `300a3d33…`，当前 worktree 最终读回为 `ea2fe27f…`；后验 worktree 变化不能归到已安装 R5，必须另行构建/验收。`capture_materials.go:130-134` 的用户文案仍称其为旧工具栏代理，属于待父审修正的陈旧说明，不是捕获能力未实现。 |
| 平台配对与二维码 | Android 当前选读路径是 mDNS、六位码、ADB pair/connect；Apple/HDC 走各自系统配对，CA/Profile 材料二维码另有真实路由约束。Droidline 的 Agent QR 和 HTTPToolkit 的配置 QR 属于不同用途 | 三端共用的是流程边界，不是同一 payload 或自建 scanner 合同。Android 官方 QR 调试入口只在当前 Goal 明确要求时才成为有界子流程；不新增恢复旁路或伪造通用协议。 |
| 作者层可靠性 | Shopify 的逐步断言和 tester-army 的缓存分工提供设计参照 | 本轮仅研究，没有把新缓存／视觉优先策略写成产品能力，也未改变用例预期、超时或 verdict。 |

无线实测补充：父线程通过原执行器和已授权Settings范围读取Harmony真机的无线调试页，未切换开发者模式或无线开关，未调用可能重启设备的`tmode`，检查后恢复原B站前台并正常关闭手工占用。系统给出的真实端口用于一次正式`device.wireless.connect`，结果`HARMONY_WIRELESS_CONNECTION_UNCONFIRMED`；当前仍只有USB/local carrier，不能写成无线已通。官方[HDC指南](https://developer.huawei.com/consumer/en/doc/harmonyos-guides/hdc/)提供系统无线调试页流程；本次实际收据为`wireless-functional-closeout/harmony-current-readonly/parent-actual-wireless-inspection.json`。

历史 R5 诊断安装保存在 `r5-transport-owner-diagnostics/after-codex-restart-install.stdout.json`。该收据证明当时 Engine 已启动，不能证明 Studio UI 或设备行为。现用版本和实际测试结果见[落实清单](../../requirements.json)；R4、R5 收据只支撑各自历史结论。

macOS作用域AppProxy组件 build8336708c85b3fbd148901f6361a57e6842386ead47a0171258d13e6de4e38632/version161.30.52已安装，OS注册enabled=true、awaitingUserApproval=false，activation返回finished，无需新approval；这只是注册元数据证明。首个capture `ios_simulator_capture_fa072471fde6843234153cdcf031841b`、configure `ios_simulator_configure_3ab0a08b1f0f9db92bde49a5ef3913ff` terminal failed，`PROVIDER_TRANSITION_UNCONFIRMED`，后续typed AppProxy status为installedConfiguration=false，仅表示该typed路径未找到匹配配置，不表示OS没有配置。`network-extension-configure.log`明确按packet-tunnel寻找provider、0 registrations并setup error；本轮误建generic packet manager仍未清理，UUID `18D233F2-AA2F-4760-AD79-3FE9670E0645` 仅来自日志，尚无严格typed持久读回或清理证明。当前没有capture、Mock、作用域隔离或关闭闭环通过证据。三条Mac canary HTTP200出现在capture未成功时，只证明当时基本联网。收据为上述目录的 `new-extension-activation-status.json`、`actual-configure-receipt.json`、`new-controller-after-configure-status.json` 和 `mac-internet-before-capture.json`。CONNECT proof及source-retirement/iOS factory仍在修查，未列实际验收完成。

同目录 `manager-construction-readonly-probe.txt` 的memory-only结果为：`forPerAppVPN` 返回 `NETunnelProviderManager`，concrete init返回 `NEAppProxyProviderManager`。这只证明内存对象类型，不能证明持久化、重载类型或OS运行有效；父线程拟进行严格typed持久读回实验，当前未验。[Apple NEAppProxyProviderManager文档](https://developer.apple.com/documentation/networkextension/neappproxyprovidermanager)规定App Proxy配置由 `com.apple.vpn.managed.applayer` profile创建；[Apple官方AppLayerVPN schema](https://github.com/apple/device-management/blob/release/mdm/profiles/com.apple.vpn.managed.applayer.yaml#L16-L24)对macOS明确允许manual install，因此不能将Mac方案概括为MDM必需。内存实验不覆盖该平台约束；此处仅修正能力边界，不增加profile fallback，也不把配置或运行实验标成通过。

原Android准备 `prepare_d0cfa0f27d9c73205a77adc561dfc5eb` 已正式resources_closed。私有cleanup-only源观察修复已交付，原独立导入收据保留；唯一授权正常重启后，以原内核boot retirement、sealed binding及原route absent正式关闭原capture/endpoint/route并释放hold，见 `startup-inventory-runtime/android-sim-authorized-reboot/actual-closure-acceptance.json`。原native结果、游标、Stop intent与封存报告未改，不把退休证明伪造成原Stop成功。唯一重启授权已消费，8GB/GPU host及数据保留；新prepare990bf早先ready后执行新Run，后续为needs_attention，原来源/hold仍待结算；早先ready不代表当前可执行或业务通过。

Android发现补充：本机ADB的`mdns services`为空，而macOS公开Bonjour同时读到原vivo的`_adb-tls-connect._tcp`广播，并经同interface解析到当时的`192.168.1.4:43319`，旧记录为`192.168.1.8:45421`。这是发现来源的实际差异；新端点的一次正式连接仍返回未确认并列offline，不能把广播、旧配对历史或地址解析判为无线控制通过。Mac Android发现已实现以公开DNS-SD API为常规来源，其他系统保留ADB来源；源码父审与Engine构建通过后，ad010安装物已通过正式发现入口实际读到同一个vivo新地址；证据见 `wireless-functional-closeout/android-after-no-pair-page/bonjour-discovery-repair/actual-installed-discovery.json`。这只证明发现，不证明配对或无线控制。诊断见 `wireless-functional-closeout/android-after-no-pair-page/parent-current-assessment.json`。本段发现收据为有界历史快照，后续实际交付状态以`docs/requirements.json`的当前验收账本为准。

HDC握手研究按官方固定提交[8efffcf2fa2f5d4f997f2de8eb287432959417c8](https://github.com/openharmony/developtools_hdc/blob/8efffcf2fa2f5d4f997f2de8eb287432959417c8/src/common/session.cpp#L1264-L1325)追踪：host向phone hdcd先写握手，手机accept后等待；本地CLI到host-server的server-first通道是另一条连接。纯TCP接受或recv静默不能识别手机HDC，也不能证明VPN干扰；两条路由TCP接受不等于HDC/native成功。公开参考源码3.2.0g与已装SDK API24/6.1.1.125中的HDC3.0.0b不同，商业手机daemon的精确源码亦未确认。来源、版本与范围见 `wireless-functional-closeout/harmony-bound-route-comparison/protocol-readonly-diagnostic-plan.json`；不提供手工握手、raw retry或由静默增加新连接。

后续HMSim `run_a0a6cb4514aabef8ae853bdc001c150e` 与独立iOS7476 `run_6ddca0687b7b7fa11ec3f48aef090c43` 各自完整57/57、219检查，分别719和731项必需资源及所属网络／路由关闭，父审见各自 `harmony-sim-full-after-system-startup-diagnosis/parent-actual-acceptance.json`、`ios-ordinary-preinput-full-current/parent-actual-acceptance.json`。原三目标、9bc full56pass/1undetermined及先前失败／unknown保留原Run；不推定iPhone、六端完整业务、HMSim选中 VM 的宿主捕获运行时验收或旧系统launch冻结已根治。

Android旧net33cb的Stop/TUN/producers及173/173水位按原收据保留。`run_d8e1160069d9f3b62fc08510e0cac769`仍为3pass/1undetermined/23未执行，原ACK超时与观察中断不改判；其原capture/endpoint/route/hold已正式闭合，storedBody SHA256仍为473ba9e621f602444d6235e1d17a33d47fc4f4c905b1b36f03f65c4f7bf46529。后续 `run_5c99f25411c081ab336b2a3159cc6844` 已封存并cancel：5项整项pass、1项作者窗口完整性错误、1项ADB握手中断、20项未执行；原报告未改，新hold_70a3e9eb3c4c58b7c56e2ead87268212仍unresolved，必须由原来源正式结算。证据在 `startup-inventory-runtime/android-sim-business-current/run-after-formal-cancel.json`、`native-runtime-disconnect-audit.json`、`closure-after-new-runtime-readonly.json`；旧Run资源闭合不能证明新Run或Android全绿。剩余M1 HMSim选中 VM 的 capture／TLS／Mock／关闭、M2 iPhone fresh代理、M3无线、M4新Run原来源结算、M5原70/oracle及M6固定六端父审分别保留，不要求全Lab重跑，六个总flag均false。

材料核查收据位于 `.checks/proxy-research-20261111/stable-ca-materials/`；原核查文件哈希和范围在来源 JSON 中。独立材料生成使用隔离的本地事实，不操作设备、运行中 Engine、DB 或系统代理。

### iPhone 测试通道研究补充：ipb

新增核对 [ipbtools/ipb 固定提交的协议研究](https://github.com/ipbtools/ipb/blob/8c227a10710dad479852aa0203de729fed57471b/docs/protocol.md)，选读 XCTest 控制通道、USB 对照与 serialized handoff 章节，并核对 README、MIT 许可证。它记录过原生 Xcode 在测试入口前 DTX 拒绝／Runner 74，以及另一控制通道能推进到自动化授权的实例。其重要排查约束是：`Socket will not be closed` 的 handoff 和原 harness disconnect 也出现在成功控制链路，不能单凭该日志判定连接被误关。

这是项目作者的实际协议研究，涉及私有协议；不是 Apple 官方保证、未执行或引入其代码，也不能证明本机故障同因。本机最新 instrumented 尝试仅证明 Runner 启动后约 18 秒 IDE 断开、尚未进入 Vilox test；该次没有此前其他尝试的 peer-refused 行。源文件检查未见新增 ObjC load/constructor，性能改动在业务快照／动作函数中，现有证据不足以指认它造成启动中断。固定文件哈希与选读范围见 sources JSON 的 `iosDTXBootstrapResearch`；当前根因仍待进一步有区分力的诊断。

## 许可和验收边界

### iOS 真机捕获替代方案：Apple 官方限制复核

本轮另读取 Apple 的 Packet Tunnel、App Proxy、部署条件、Packet Tunnel 预期用途和 VPN 部署说明。iOS 真机除 Wi-Fi 系统代理外可使用到远端网关的 Packet Tunnel；它不是任意 App 的无条件独立代理。按 App Packet Tunnel 的常规分发要求受管理设备，目标 App 由 MDM 安装；iOS App Proxy 的常规部署同样受管。开发签名宿主另有 NETestAppMapping/profile 专项例外，见上节，不能一概说所有开发测试都必须 MDM。普通开发签名设备的目的 IP 路由不能证明某个第三方 App 的身份。macOS 透明代理只列于 macOS，不能直接复用到 iPhone。[Apple 部署条件](https://developer.apple.com/documentation/technotes/tn3134-network-extension-provider-deployment)、[VPN 部署说明](https://support.apple.com/guide/deployment/vpn-overview-depae3d361d0/web)

Apple 要求 Packet Tunnel 将匹配路由的数据送往远端隧道网络，不支持把它用作本地代理监听器或选择性接管后任意绕行代理。Vilox 当前新增的 iOS 设备隧道以 Engine 为真实网关并表达目的路由／连接范围，继续复用实际 CA、HTTP/TLS、Mock 与关闭所有权；不复制 Android 本地 TUN 转代理实现，也不把用户安装 CA 当成所有 App 已信任。[Packet Tunnel API](https://developer.apple.com/documentation/networkextension/nepackettunnelprovider)、[Apple 支持和不支持的用途](https://developer.apple.com/documentation/technotes/tn3120-expected-use-cases-for-network-extension-packet-tunnel-providers)

功能统一按准备、必要系统授权、捕获／Mock、真实状态及停止归还验收，不要求三端采用同一种 VPN 或相同界面。Harmony 额外 Agent 内确认已由原请求前台交接实现替代；Harmony 模拟器按实际 VM 的宿主来源捕获。iPhone PacketTunnel 的签名资格与设备上的 VPN 验收分开记录；旧 Wi-Fi 代理事务未确认的恢复义务仍保留。纯 UI 统一改动已按用户纠正撤回。官方正文、提取文本和 SHA 保存在 `.checks/proxy-research-20261111/ios-capture-alternatives/fetch-receipt.json`；未创建 MDM，也未用研究授权扩大抓包范围。

本轮是机制研究和独立材料修正，没有复制上述项目的实现代码。Droidline、iCTRL、libusbmuxd 的所选文件分别是 MIT、Apache-2.0、LGPL-2.1-or-later；TestSprite CLI 和本次读到的 tester-army 根目录、mobile、e2e 包均为 Apache-2.0；HTTP Toolkit Android/Server/UI 为 AGPL-3.0，公开 website 内容为 MIT。`ShawnPana/phone-harness` 的新 license 读取三次均失败，历史摘要只作历史证据；`mitmproxy_rs` 的 license 仍未知。具体引入代码时仍按所引文件及依赖核对通知和许可，源码开放范围也不能扩展到未公开的云服务。

上游研究本身没有运行上游或改动设备、App 请求和 Mac 全局代理，也没有比较同负载性能。后续实施及本地检查另列于上表和落实清单；平台调试配对、可选 Agent 控制配对、CA/Profile 材料二维码、无线 carrier 和 App TLS 分别按真实路径验收，不能用“调研过”、同一二维码或隔离检查代替。

原Android抓包源的独立读取已有实际证据：旧host transport关闭后，ad010通过限定为status/events的原源观察器导入19100条事件，原Stop request、native active/TUN未关闭事实及已封存报告保持原样。同步恢复在本次积压中占用258600毫秒，使最初的CLI启动确认超时；Engine最终ready，不能把该超时写成已退出。启动改为只核对本地owner/record/closure的修正正在准备，完整原请求观察与有限高水位分页仍属于既有状态/关闭流程，不用新后台重试替代。证据见 `source-observer-bonjour-runtime/actual-original-source-import.json`；具体新版本交付状态仍以当前验收账本为准。

后续精确清理补充：父线程核对原configure input SHA f49bdc8c、唯一持久配置SHA dac5162a与原capture/session/binding，签名一次性恢复工具实际完成禁用、保存读回、断开、删除及generic inventory absence；原网络会话正式close:true。证据为 `macos-scoped-app-proxy-repair/configure-repair/original-packet-retire.stdout` 和 `old-network-close.json`。该结果不改原configure失败，也不证明provider正常drain。新版a9bebe43组件已沿原证书/profile签名，严格typed持久读回实验尚未安装运行。

### 配置仍在等待系统保存时关闭抓包

实际发现的产品缺陷是：正式关闭没有向原 bootstrap 配置进程登记取消意图；原系统保存稍后返回后，进程仍可能继续连接与派发。修正由原会话和原配置进程共同承担：Engine 只登记同一 bootstrap Add 的取消，进程在保存回调返回后核对完整 registry 身份；未派发 Provider 请求时，新建配置删除自身，复用配置恢复原先已关闭的配置。已经派发的原请求继续按原结果和正常关闭处理，不用取消意图冒充原请求未执行。共享运行中的 Provider 不因某条 Add 被取消而整体删除。

[Apple 保存 API](https://developer.apple.com/documentation/networkextension/nevpnmanager/savetopreferences(completionhandler:))通过完成回调返回保存结果；此调用没有返回一个可取消保存的句柄。登记取消不等于立即中止系统保存，更不等于资源已经关闭。原进程、配置读回、Provider 退出和连接资源仍须分别给出实际结束证据。当前实现与父审收据见 `stable-source-lab/post-cleanup-six-targets/mac-configure-cancel-owner-audit/`；旧 PID48749 的已加载代码不会被源码修正改变，原未确认结果保留，不能用新构建声称旧保存已回滚。新关闭链路尚待完整打包、安装与实际验收。
