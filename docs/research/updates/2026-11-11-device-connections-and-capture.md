# 设备连接、二维码与抓包准备：既有研究和本次源码对照

日期：2026-11-11，America/Los_Angeles。本文件是调研更新，不另立产品方案；采用判断不等于功能已经实施或设备验收通过。精确提交、哈希、实际选读行范围和来源性质见[来源记录](2026-11-11-device-connections-and-capture.sources.json)。

## 本轮范围与来源性质

总表当前登记 **144 条仓库引用、142 个合并别名后的公开项目**，另有 5 项内部／业务参考；这是登记规模。本轮没有重新检查全部 142 个项目的远端 HEAD。四篇文章对应三个公开仓库和一个 Shopify 工程案例，另核 HTTPToolkit Android，实际选读的是固定提交文件的指定范围。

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

## 继续复核此前点名的项目

### MobileNext：发现、系统配对和控制就绪分开

本轮新增四份固定提交文件。mobilecli 的 [iOS 枚举](https://github.com/mobile-next/mobilecli/blob/c7045feeaab5e729cd9833c9c2306bd487b7c090/devices/ios.go#L1-L195) 按 UDID 合并 USB／网络记录，但读取信息失败的锁定或未信任设备会被略过；聚合枚举允许一端失败后返回其他端。Vilox 应吸收硬件去重与故障隔离，同时保留“不受信任／锁定／平台枚举失败”的明确事实，不能把它们变成设备不存在，更不能把 online 当 Agent 已就绪。

[mobile-mcp 的 CLI 包装](https://github.com/mobile-next/mobile-mcp/blob/ad3b42336d89717313af45176c48538bea6ec363/src/mobilecli.ts#L1-L272) 可参考薄适配器组织；本轮所读路径没有建立可引用的扫码或首次系统配对实现。这是选读范围的限制，不是认定整仓没有该能力。[DeviceKit IOText](https://github.com/mobile-next/devicekit-ios/blob/8bb4bd238633baeb31f781a0826808fcaec1453d/DeviceKitTests/JSONRPC/Handlers/IOText.swift#L1-L94) 在合成输入后直接返回 success，没有目标字段最终值证据；Vilox 不采用固定 sleep、忽略键盘等待错误或把 dispatch 成功当文本正确。clear 后 type 的复合输入仍需保留部分完成事实。

### MobileRun／Portal：连接恢复不能替代原动作结果

[MobileRun driver 入口](https://github.com/droidrun/mobilerun/blob/e34004270a9d7b68824b94a3a5ba6698cefea69d/mobilerun/tools/driver/__init__.py) 将真正驱动放在外部 mobilerun_core_local，当前公开 CLI 装配代码不能证明外部驱动的重试和结果语义。没有跟到该依赖的部分保持未核实。

[Portal generation gate](https://github.com/droidrun/mobilerun-portal/blob/49d92110ed9faeaad4c8f65b681c4a3012b1de25/app/src/main/java/com/mobilerun/portal/service/ReverseWebSocketGenerationGate.kt) 与 [执行前 socket 检查](https://github.com/droidrun/mobilerun-portal/blob/49d92110ed9faeaad4c8f65b681c4a3012b1de25/app/src/main/java/com/mobilerun/portal/service/ReverseConnectionService.kt#L999-L1086) 值得吸收：旧连接排队的命令开始前会被拒绝，重连回调不污染新 generation。检查之后已经开始的动作不会因此撤销；动作完成而 socket 关闭时，响应可能丢失。因此只能恢复通道，不能重放无回执输入或凭新连接把原操作标成成功／取消。这些控制 WebSocket 代码也不构成业务 HTTPS 解密证据。

### iCTRL：批准配对和加密控制是控制层能力

[iCTRL /pair](https://github.com/OpenMinis/iCTRL/blob/c1e4268859ba858d1579f7b846a56cb40641b7f6/iCTRLKit/JSONRPCServer.swift#L796-L856) 要求设备批准，明文密钥授予仅 loopback，LAN 模式使用 X25519；[RPC 入口](https://github.com/OpenMinis/iCTRL/blob/c1e4268859ba858d1579f7b846a56cb40641b7f6/iCTRLKit/JSONRPCServer.swift#L1009-L1100) 先验证加密 envelope 再派发。所读 RunnerClient 是同设备 loopback 客户端，401 会清除密钥并要求重新批准，不自动重放操作。没有读取 AuthManager、电脑无线客户端和 NearbyAdvertiser，不能声称完整无线／二维码或恰好一次执行已核实；控制加密也不等于业务 TLS 抓包。

### 官方无线能力决定入口

Android 11+ 官方无线调试支持配对码与二维码，配对和连接是两个 mDNS 服务；Vilox 的首次接入不能反过来要求已经准备好 Agent。[Android 官方说明](https://developer.android.com/studio/run/device.html)、[ADB TLS 无线协议](https://android.googlesource.com/platform/packages/modules/adb/+/HEAD/docs/dev/adb_wifi.md)。Apple 的网络调试依赖既有 Xcode 配对和 Bonjour／指定 IP，[Xcode 官方说明](https://help.apple.com/xcode/mac/current/en.lproj/dev3e2f4ee6d.html)；Harmony 继续按当前 [官方 HDC](https://github.com/openharmony/developtools_hdc) 与系统版本提供的能力。不能把 Android 的扫码格式、默认端口或信任状态强行套到另外两端。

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

主要历史入口：[三端连接／无线／操作结果](2026-10-23-device-connections-and-operation-results.md)、[执行源码扩围](2026-10-28-execution-source-breadth.md)、[网络与并发研究](../CURRENT-SOURCE-REASSESSMENT-20261021.md#网络录制和-macweb按用户场景判断)。本轮没有运行 mitmproxy／HTTPToolkit 与 Vilox 的同负载对比，不发布吞吐、CPU 或稳定率排名。

## 当前 Vilox 源码已具备与仍有差距的部分

本表分别列出源码、安装和实际设备证据；局部通过不能替代尚未完成的六端整套验收。

| 项目 | 当前可核对事实 | 采用状态和剩余边界 |
| --- | --- | --- |
| 三端连接 | Android `device_stream.go` 打开选定 ADB transport 的流；iOS 真机验证已配对 UDID 后开 USBMux，模拟器走 shared-host；Harmony 使用有归属的官方 forward | 已有平台分层源码。此处检查的是 device-stream carrier，不能代替所有控制／网络路径审计或六端重连验收。 |
| 无线入口 | `device.wireless.discover/pair/connect` 按必选 platform 接到 Android ADB、iOS CoreDevice、Harmony HDC，使用共用 Wireless* 状态；首次平台接入无需 Agent。已准备执行连接的载体切换独立为 `device.connection.switchWireless`，原混入其中的配对步骤及旧公共别名删除 | 三端源码、CLI/MCP/Studio 接线和生产构建完成并经父审；当前同源运行包已换装，正式发现读回区分了 Android 无服务、iPhone 已配对 USB、鸿蒙 USB 与本地模拟器。实际无线／首次配对仍未验收。iOS 仅已配对且实际 wireless 才成功，Harmony 不自动调用可能重启设备的 tmode；材料二维码与系统配对仍是不同用途。 |
| Android VPN 代理声明 | `VpnCaptureService.kt:40–55` 在选定 App allowlist 的同一双栈 VPN 上按 API 29 声明现有代理端点 | 源码已存在；声明复用现有端点，不要求改写 App 的 URL／域名／header。普通代理流与 TUN 流的覆盖和来源不能伪造，实际抓包由原定义验收。 |
| iOS CA 安装材料 | `iospreparation/materials.go:39–53` 的外层 Profile 和内层 root 身份都由确切 CA 决定，guide 另带 plan/App/session 信息 | 本轮已修正并冻结；同 CA 两 plan 材料字节相同、换 CA 身份变化的独立材料解析已完成。父审／交付状态由主线程记录，不算设备安装或 App TLS 通过。 |
| 信任／网络配置 | 材料返回的 `Installed`、`TrustVerified`、`ProfileSigned` 不因生成 QR／Profile 自动变 true；plan 明确 pinning／自定义栈限制 | 已有事实分层；材料不能自动改 Mac 全局网络或取消 Apple／Android 系统授权。 |
| 同一 CA 复用 | Engine host CA 身份与捕获 session 分开，结束单个捕获不要求卸掉仍被其他会话使用的相同 CA | 材料层已收敛。已有设备上是否确实安装该证书、是否开启信任、特定 App 是否接受仍需对应证据。 |
| 真实材料页与二维码 | 新 `netplane/capture_materials.go` 复用原会话 listener，继承 source-IP／原批准范围；确切 CA、Profile、说明和 QR 都是公共静态材料，首次 HTTP 下载避免 CA 信任循环 | 源码完成并经父审；已安装 Engine 的原会话材料API与实际HTTP GET/HEAD通过。vivo用实际二维码安装同一CA后抓到真实HTTPS响应；该证据不推广为所有App的TLS信任或UID归属。无设备可达路由时保留下载与原因，不提供假 QR。 |
| Harmony 首次系统授权交接 | 原 consent request 通过已准备执行器的官方 AbilityDelegator 打开 Agent 面板；实际前台确认领取原持久化请求，Stop 与一次 SDK 派发共用准入锁 | 同源 HAP 已构建、父审并实际安装；原请求自动前台交接后 systemConsent observed、捕获 active，实际 HTTPS 已返回200。新生命周期包一次正常关闭3.51秒，原 Stop completed、TUN与生产者退休、水位19/19；原未知 Stop 的历史保留，并以独立正式 source retirement 关闭旧会话。 |
| 更顺手的配对体验 | Droidline Agent QR 与 HTTPToolkit 配置 QR 均有值得借鉴的入口 | 调研建议；本轮未新增 Vilox 跨六端扫码配对合同，也没有为此增加新服务、凭据或恢复旁路。 |
| 作者层可靠性 | Shopify 的逐步断言和 tester-army 的缓存分工提供设计参照 | 本轮仅研究，没有把新缓存／视觉优先策略写成产品能力，也未改变用例预期、超时或 verdict。 |

材料核查收据位于 `.checks/proxy-research-20261111/stable-ca-materials/`；当前文件哈希和范围在来源 JSON 中。独立材料生成使用隔离的本地事实，不操作设备、运行中 Engine、DB 或系统代理。

## 许可和验收边界

### iOS 真机捕获替代方案：Apple 官方限制复核

本轮另读取 Apple 的 Packet Tunnel、App Proxy、部署条件、Packet Tunnel 预期用途和 VPN 部署说明。iOS 真机除 Wi-Fi 系统代理外可使用到远端网关的 Packet Tunnel；它不是任意 App 的无条件独立代理。按 App Packet Tunnel 要求受管理设备，目标 App 也须由 MDM 安装；iOS App Proxy 同样限制于受管理部署。普通开发签名设备的目的 IP 路由不能证明某个第三方 App 的身份。macOS 透明代理只列于 macOS，不能直接复用到 iPhone。[Apple 部署条件](https://developer.apple.com/documentation/technotes/tn3134-network-extension-provider-deployment)、[VPN 部署说明](https://support.apple.com/guide/deployment/vpn-overview-depae3d361d0/web)

Apple 要求 Packet Tunnel 将匹配路由的数据送往远端隧道网络，不支持把它用作本地代理监听器或选择性接管后任意绕行代理。因此若 Vilox 后续增加 iOS 设备隧道，应以 Engine 为真实网关并表达目的路由／设备范围，继续复用实际 CA、HTTP/TLS、Mock 与关闭所有权；不复制 Android 本地 TUN 转代理实现，也不把用户安装 CA 当成所有 App 已信任。[Packet Tunnel API](https://developer.apple.com/documentation/networkextension/nepackettunnelprovider)、[Apple 支持和不支持的用途](https://developer.apple.com/documentation/technotes/tn3120-expected-use-cases-for-network-extension-packet-tunnel-providers)

功能统一的近期缺口是 Harmony 多出一次 Agent 内确认、普通 iOS 真机代理准备依赖人工配置，以及当前 iOS 未实现设备 VPN；不是三端缺少相同标题／按钮。纯 UI 统一改动已按用户纠正撤回。官方正文、提取文本和 SHA 保存在 `.checks/proxy-research-20261111/ios-capture-alternatives/fetch-receipt.json`。这是能力和方案证据，不是 iOS 隧道安装、按 App 捕获或六端业务通过证据；没有创建 MDM、注册新能力或扩大抓包范围。

本轮是机制研究和独立材料修正，没有复制上述项目的实现代码。Droidline 为 MIT；TestSprite CLI 和本次读到的 tester-army 根目录、mobile、e2e 包均为 Apache-2.0；HTTPToolkit Android 为 AGPL-3.0，不能把其公开源码当作无条件可直接嵌入的实现。具体引入代码时仍按所引文件及依赖核对通知和许可，源码开放范围也不能扩展到未公开的云服务。

上游研究本身没有运行上游或改动设备、App 请求和 Mac 全局代理，也没有比较同负载性能。后续实施及本地检查另列于上表和落实清单；跨设备扫码、无线配对和 App TLS 均须按真实路径验收，不能用“调研过”或隔离检查代替。
