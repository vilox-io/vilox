# 上游项目跟踪总表

最新追加：[原生输入与定向读取成本](../updates/2026-10-29-native-input-and-read-costs.md) · [精确来源](../updates/2026-10-29-native-input-and-read-costs.sources.json)：相同原模拟器完成 A／H1／返回 A／I1 小基准；iOS 长文本记录约减半，Harmony 标点改写已复现并用字面文本候选复测通过。Android 后续完整运行暴露坐标变换滞后，已追至 AOSP 服务缓存，最终资格检查仍进行中。没有将取回源码记成运行过上游产品。

最新追加：[Android 输入面同步与坐标失效](../updates/2026-10-29-android-input-surface.md)：保留 F 第二轮失败，最终 G3 在指针准入同步输入面，原搜索与三端三轮完整回归通过；198 次执行、630 项检查，无测试重试，阶段成本及性能限制单列。

本轮登记更新至 `2026-10-29` UTC。登记 **144 条公开仓库引用、142 个合并已知别名后的项目**，另列 5 项内部工具／业务资产。精确更新时间和字段事实以 [JSON 登记](../UPSTREAM-TRACKING.json) 为准；[返回固定入口](../README.md)。

新增[iOS 原生可见性与轮询周期](../updates/2026-10-29-ios-visibility-and-polling.md) · [固定来源](../updates/2026-10-29-ios-visibility-and-polling.sources.json)：主线程复核 WDA 当前 HEAD 的十份指定范围；原模拟器144对读取事实一致。逐节点可见性候选E已因完整长文本流程的原生读取错误被否决；保留一套批量采集与读取周期优化，最终 G3 三轮完整回归通过；iOS 墙钟约低 2.9%，不足以证明稳定显著提速。

新增[执行源码扩围与取舍](../updates/2026-10-28-execution-source-breadth.md) · [逐仓提交与实际选读范围](../updates/2026-10-28-execution-source-breadth.sources.json)：20 个远端 HEAD，补取成功 45 份文件、主线程选读其中 35 份的指定范围，另复核本轮已读的 5 份固定源码。合计 19 个项目有函数级来源，openatx/uiautomator2 本次仅核版本；新增 MobileNext 实际 iOS 依赖 devicekit-ios 后为 142 个项目。没有运行上游产品基准，不把已登记、选读、采用和设备通过混为一项。

新增[iOS 文本最终值证明](../updates/2026-10-29-ios-text-value-postconditions.md) · [固定来源与原始失败](../updates/2026-10-29-ios-text-value-postconditions.sources.json)：重新核对 WDA 当前 HEAD 的输入职责；修正本机执行器把焦点稳定与完整值混用的问题。491 项生产函数检查通过，新代码尚未换包做设备验收，原失败保留。

新增[鸿蒙真机输入成本](../updates/2026-10-29-harmony-physical-input-costs.md) · [固定来源与限制](../updates/2026-10-29-harmony-physical-input-costs.sources.json)：重新核对一个官方仓库的远端 HEAD、三份输入相关实现，并拆解同一真机的 49 段完整输入 SDK 序列。优化候选尚未实施，没有运行上游基准，项目总数不变。

新增[iOS 执行与实际采集成本复核](../updates/2026-10-28-ios-actionability-followup.md) · [固定提交和选读范围](../updates/2026-10-28-ios-actionability-followup.sources.json)：六个远端 HEAD、五个项目八份实现选读；单目标属性投影96对比较未获稳定收益，全树命中点预取32对比较四组均变慢，两项候选均未并入产品。另有四类原生采集共12次测量，未操作用户保留的真机、未启动共享引擎，项目总数不变。

后续补充Apple命中点／tap官方文档和真实弹窗采集；另有Engine未消费最终不可命中状态的确定缺口已在源码修正，设备全链验收仍待进行，不能等同于SwiftUI遮挡误报已解决。具体修复前后检查和未采用实验均在同篇记录。

新增[iOS 遮挡命中反例](../updates/2026-10-27-ios-native-hit-testing.md) · [固定来源与本机实现证据](../updates/2026-10-27-ios-native-hit-testing.sources.json)：复核 WDA 既有固定提交的三份接口／属性实现，并在原模拟器实际复现 hittable 目标误点遮挡层。首版命中接口是 Xcode 断言桩；修正版使用实际系统命中查询仍误点，同机独立标准 XCTest 点击也复现。候选已撤回，反例保持失败，未运行 WDA／Appium 或操作用户保留的真机，项目总数不变。

本轮增量：[Android SDK 通道与重新接入](../updates/2026-10-27-android-sdk-readiness.md) · [固定提交／选读范围](../updates/2026-10-27-android-sdk-readiness.sources.json)。复核2个既有项目的2份实现，未增加项目总数，未运行上游；R5源码与检查结果不冒充已安装设备证据。

后续已实际换装并验证 R5；当前增量为 [Harmony 生命周期与实际焦点](../updates/2026-10-27-harmony-lifecycle-focus.md) · [精确来源与负对照](../updates/2026-10-27-harmony-lifecycle-focus.sources.json)。读取官方 arkxtest 最新指定提交的两个等待函数，移除全局空闲作为后台完成的依据；R6 已构建换装，真机连续后台复测10/10、原模拟器1/1通过。完整矩阵中五台设备各22/22首次通过，vivo因USB中断保留未决，随后另一次完整重跑22/22通过；不拼接成单轮六台全部通过。[逐端运行与资源测量](../updates/2026-10-27-r6-runtime-measurements.md)已记录，未运行上游性能基准。另见 [iOS 系统弹窗复核](../updates/2026-10-27-ios-system-overlay.md)：人工授权后原网络六条实际首次全部通过；定向输入遮挡检测仍为研究项。

新增[原生 SDK 成本与取舍](../updates/2026-10-27-native-sdk-costs.md) · [固定来源](../updates/2026-10-27-native-sdk-costs.sources.json)：按 Engine 请求标识关联原 iOS 模拟器及真机的原生阶段，重新选读当前 WDA 的快照、可见性与缓存实现；原产品代码未改，未运行上游。

随后同源原六设备完整矩阵 `run_fb8a25e96cbd894eb06967f661e926b7` 已132/132首次通过、420项检查通过，954项必需关闭有证明；这次是同一Run全部完成，不拼接前轮结果。原断言、期限及重试零不变，六个父网络正式关闭。Engine平均单核31.97%、RSS峰值218.625MiB；不同窗口不能作实现提速归因。最新[逐端测量](../updates/2026-10-27-r6-runtime-measurements.md)保留前轮USB中断和旋转失败，不将回归通过等同于上游基准或性能极限。

本轮可靠性复核：[执行链与 WebView 所有者读取](../updates/2026-10-27-execution-reliability-and-webview.md) · [精确来源与选读范围](../updates/2026-10-27-execution-reliability-and-webview.sources.json)。初始核对 11 个远端 HEAD、取回 38 份文件，实际选读 27 份指定范围；后续 R4 运行对照及未完成项见[现行落实清单（旧入口已撤销）](../../IMPLEMENTATION-MATRIX.md)。新增独立的 appium-ios-device 来源，项目数变为 141；未运行上游，不扩大到全部项目。

本轮故障链复核：[后台／WebInspector／IPv6 代理／收尾准入](../updates/2026-10-26-native-failure-root-causes.md)。仅更新 WDA 与 go-ios 的远端检查和相关函数证据，未扩大审计范围。

本轮执行链实测：[同模拟器方案对照](../updates/2026-10-25-execution-pipeline-comparison.md) · [最新提交和选读边界](../updates/2026-10-25-execution-pipeline-comparison.sources.json)。14 个远端 HEAD、49 份取回文件，明确按函数登记选读；Vilox 两种采集方案各跑两轮三端热点。尚未完成全量回归和压力验证，上游性能未复现。

最新复核：[等待、输入与跨App通用性](../updates/2026-10-25-device-waiting-review.md) · [来源与实际选读范围](../updates/2026-10-25-device-waiting-review.sources.json)：补取28份，合计9仓45份取回文件；发现通用生命周期缺口，修订方案，未实施性能/生命周期整改。

最新专项：[设备执行底座性能](../updates/2026-10-25-device-execution-performance.md) · [固定来源](../updates/2026-10-25-device-execution-performance.sources.json) · [整体优化方案（历史研究摘录）](../history/excerpts/DEVICE-EXECUTION-PERFORMANCE-研究摘录.md)：7个远端HEAD、17份实现选读；本地既有三端基线计时分析，建议未实施，上游未运行。

最新补充：[OCR与视觉用途设计](../updates/2026-10-25-perception-routing.md)，新核对RapidOCR/PaddleOCR两个远端HEAD并读取指定文档；仅候选登记，未执行后端或比较性能。完整设计见[现行产品方案（旧入口已撤销）](../../PRODUCT-PLAN.md)。

新增 [Android 执行器宿主核对与失败探针](../updates/2026-10-24-android-executor-host-probe.md)：仅新核对1个仓库；未采用，未升级功能验收状态。以下三端远程批量检查保持其原日期和范围。

最新专项为主线程独立完成的[智能测试底座研究](../updates/2026-10-24-decision-driven-testing.md) · [固定提交与选读范围](../updates/2026-10-24-decision-driven-testing.sources.json)：11个远程HEAD、41份取回文件，10个项目选读实现，Eve仅定位/文件组织核对。已形成[现行产品方案（旧入口已撤销）](../../PRODUCT-PLAN.md)，未实施、未调用模型、未做设备测试。

前次主线程完成 [三端连接与操作结果研究](../updates/2026-10-23-device-connections-and-operation-results.md) · [逐仓提交、选读与边界](../updates/2026-10-23-device-connections-and-operation-results.sources.json)：134 个远程 HEAD、49 个相对可比旧记录发生变化，选取 30 个项目；28 个筛选归档与 Airtest/Poco 同提交文件补取。DITING 仅定位核对；另选读 go-ios 固定版本和 hypium-driver 发布包。没有实施本轮建议、执行上游或产生新设备验收。

远端 HEAD 是检查时的版本；取回文件不等于读完整仓库，只有 HEAD 回执也不算读过实现。原用户来源、历史记录和吸收／实施／验证回执保留，未逐项验证的状态不升级。

前轮 [执行机制研究](../EXECUTION-MECHANISMS-20261022.md) 及其 [来源记录](../EXECUTION-MECHANISMS-20261022.sources.json) 继续保留。状态：`三端连接选读`＝本轮明确路径／范围；`定位核对`＝本轮仅核项目定位；`执行机制选读`＝前轮读取；`fork 身份核实`＝仅同源关系；`接口方案`＝设计分析；`来源记录`／`历史来源`＝原选读；`版本登记`＝仅 HEAD。各状态都不自动代表实现／验收。最后版本按 checkedAt 取最新，旧回执保留。

## 抓包／Mock／HTTP／gRPC

| 项目 | 用户来源 | 最后检查 HEAD | 来源／吸收状态 |
| --- | --- | --- | --- |
| [bufbuild/protocompile](https://github.com/bufbuild/protocompile) | 调研补充 | [`b3c25bb4887d`](https://github.com/bufbuild/protocompile/commit/b3c25bb4887dd9881f865ffb9322f3707d055d1b) | 历史来源；实施／验收待逐项核对 |
| [elazarl/goproxy](https://github.com/elazarl/goproxy) | 调研补充 | [`a05e9220be0b`](https://github.com/elazarl/goproxy/commit/a05e9220be0b6fd84566bf0d5f5880be94f3db36) | 历史来源；实施／验收待逐项核对 |
| [envoyproxy/envoy](https://github.com/envoyproxy/envoy) | 调研补充 | [`5a6f9ca244c3`](https://github.com/envoyproxy/envoy/commit/5a6f9ca244c31365582913e35f056fecb181b6a6) | 历史来源；实施／验收待逐项核对 |
| [fullstorydev/grpcurl](https://github.com/fullstorydev/grpcurl) | 调研补充 | [`1bac0f73832f`](https://github.com/fullstorydev/grpcurl/commit/1bac0f73832fa58af6af5c4c19a581886e1fe7a0) | 历史来源；实施／验收待逐项核对 |
| [grpc/grpc](https://github.com/grpc/grpc) | 调研补充 | [`aa725a5afd3c`](https://github.com/grpc/grpc/commit/aa725a5afd3cea8ec29a86ec7611660943d01d2a) | 来源记录；实施／验收待逐项核对 |
| [grpc/proposal](https://github.com/grpc/proposal) | 精确链接 | [`f7a142880a77`](https://github.com/grpc/proposal/commit/f7a142880a77a61269277f02564973b3481f28ba) | 版本登记；实施／验收待逐项核对 |
| [httptoolkit/mockttp](https://github.com/httptoolkit/mockttp) | 调研补充 | [`10be5854b216`](https://github.com/httptoolkit/mockttp/commit/10be5854b2164bda550eadb6dd0a89ef83167a3e) | 来源记录；实施／验收待逐项核对 |
| [lqqyt2423/go-mitmproxy](https://github.com/lqqyt2423/go-mitmproxy) | 调研补充 | [`6efdf1b0d172`](https://github.com/lqqyt2423/go-mitmproxy/commit/6efdf1b0d17258e5f437e04632676e16d4adaf84) | 来源记录；实施／验收待逐项核对 |
| [mitmproxy/mitmproxy](https://github.com/mitmproxy/mitmproxy) | 调研补充 | [`7cb38827580f`](https://github.com/mitmproxy/mitmproxy/commit/7cb38827580fa8a87af28c43441ab11132747e4a) | 历史来源；实施／验收待逐项核对 |
| [mwitkow/grpc-proxy](https://github.com/mwitkow/grpc-proxy) | 调研补充 | [`2866842de9a5`](https://github.com/mwitkow/grpc-proxy/commit/2866842de9a5e5e7c4916394e68b30fab0b0c282) | 历史来源；实施／验收待逐项核对 |
| [protocolbuffers/protobuf-go](https://github.com/protocolbuffers/protobuf-go) | 调研补充 | [`df958731cf19`](https://github.com/protocolbuffers/protobuf-go/commit/df958731cf190b73dccd295b4ce4aeeaf989e345) | 历史来源；实施／验收待逐项核对 |
| [sinyu1012/proxypin-mcp-workbench](https://github.com/sinyu1012/proxypin-mcp-workbench) | 精确链接 | [`690db55bbf86`](https://github.com/sinyu1012/proxypin-mcp-workbench/commit/690db55bbf862bbebff66b9017273e515e6ef241) | 来源记录；实施／验收待逐项核对 |
| [sudorandom/fauxrpc](https://github.com/sudorandom/fauxrpc) | 调研补充 | [`8e5367077b1d`](https://github.com/sudorandom/fauxrpc/commit/8e5367077b1db46e922bbd95510da5ceced14a0b) | 历史来源；实施／验收待逐项核对 |

## 视觉回归

| 项目 | 用户来源 | 最后检查 HEAD | 来源／吸收状态 |
| --- | --- | --- | --- |
| [dmtrKovalenko/odiff](https://github.com/dmtrKovalenko/odiff) | 调研补充 | [`6dd1e9629810`](https://github.com/dmtrKovalenko/odiff/commit/6dd1e9629810042c03a81fc787f37b245772970a) | 历史来源；实施／验收待逐项核对 |
| [gemini-testing/looks-same](https://github.com/gemini-testing/looks-same) | 调研补充 | [`aa0be3758e68`](https://github.com/gemini-testing/looks-same/commit/aa0be3758e68c4f7658cf609e3bf09b74e56884b) | 历史来源；实施／验收待逐项核对 |
| [reg-viz/reg-suit](https://github.com/reg-viz/reg-suit) | 调研补充 | [`5c09c8eb1e35`](https://github.com/reg-viz/reg-suit/commit/5c09c8eb1e356d7e8145e5850e6de17b2b25a5a0) | 历史来源；实施／验收待逐项核对 |
| [Visual-Regression-Tracker/backend](https://github.com/Visual-Regression-Tracker/backend) | 调研补充 | [`bd315fb8bf3a`](https://github.com/Visual-Regression-Tracker/backend/commit/bd315fb8bf3a3a5223e5abda60456f53f353e689) | 历史来源；实施／验收待逐项核对 |
| [Visual-Regression-Tracker/Visual-Regression-Tracker](https://github.com/Visual-Regression-Tracker/Visual-Regression-Tracker) | 调研补充 | [`e133d6b0fa70`](https://github.com/Visual-Regression-Tracker/Visual-Regression-Tracker/commit/e133d6b0fa704779ac4eb008ed697bc630c3dd02) | 历史来源；实施／验收待逐项核对 |

## 客户端／UI 参考

| 项目 | 用户来源 | 最后检查 HEAD | 来源／吸收状态 |
| --- | --- | --- | --- |
| [chrisbanes/haze](https://github.com/chrisbanes/haze) | 精确链接 | [`04b843c72f37`](https://github.com/chrisbanes/haze/commit/04b843c72f3786d483b4798597324b002fa4e7a2) | 版本登记；实施／验收待逐项核对 |
| [Dimezis/BlurView](https://github.com/Dimezis/BlurView) | 精确链接 | [`16f4f05e417f`](https://github.com/Dimezis/BlurView/commit/16f4f05e417fe6a1838b7af4e0211906d0ea1510) | 版本登记；实施／验收待逐项核对 |
| [FletchMcKee/liquid](https://github.com/FletchMcKee/liquid) | 精确链接 | [`efaa06e80204`](https://github.com/FletchMcKee/liquid/commit/efaa06e802046e54f6d99df33a84c95f93ffdf5a) | 版本登记；实施／验收待逐项核对 |
| [lynx-family/lynx](https://github.com/lynx-family/lynx) | 精确链接 | [`47f8030181b4`](https://github.com/lynx-family/lynx/commit/47f8030181b436577d29ed2547ad17996fc4ec02) | 版本登记；实施／验收待逐项核对 |
| [yetone/magpie](https://github.com/yetone/magpie) | 精确链接 | [`a9a001a7a60d`](https://github.com/yetone/magpie/commit/a9a001a7a60d42b59ffe4c3e51d0a2743598fb7e) | 版本登记；实施／验收待逐项核对 |

## 其他会话提及，按需评估

| 项目 | 用户来源 | 最后检查 HEAD | 来源／吸收状态 |
| --- | --- | --- | --- |
| [bazelbuild/apple_support](https://github.com/bazelbuild/apple_support) | 精确链接 | [`24856d3a8703`](https://github.com/bazelbuild/apple_support/commit/24856d3a87033a58950bc9971382161964fb3cb9) | 版本登记；实施／验收待逐项核对 |
| [bazelbuild/buildtools](https://github.com/bazelbuild/buildtools) | 精确链接 | [`f8f588752d5c`](https://github.com/bazelbuild/buildtools/commit/f8f588752d5c23f5d288efa92b505082752eb9f7) | 版本登记；实施／验收待逐项核对 |
| [fscarmen/sing-box](https://github.com/fscarmen/sing-box) | 精确链接 | [`d7831dfb7731`](https://github.com/fscarmen/sing-box/commit/d7831dfb7731691103a83ff11b5529d2ef83c424) | 版本登记；实施／验收待逐项核对 |
| [kachetong1314/ninja](https://github.com/kachetong1314/ninja) | 精确链接 | [`eebe93153084`](https://github.com/kachetong1314/ninja/commit/eebe9315308444ee4f4e42605f052c777ebbcb1e) | 版本登记；实施／验收待逐项核对 |
| [QuantumNous/new-api](https://github.com/QuantumNous/new-api) | 精确链接 | [`33c61a24234a`](https://github.com/QuantumNous/new-api/commit/33c61a24234aa20cb10e8a644304322c476361de) | 版本登记；实施／验收待逐项核对 |
| [router-for-me/CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) | 精确链接 | [`8289ec4c71ad`](https://github.com/router-for-me/CLIProxyAPI/commit/8289ec4c71ad914d0612c2776352b76ba3d355a6) | 版本登记；实施／验收待逐项核对 |
| [WecomTeam/wecom-cli](https://github.com/WecomTeam/wecom-cli) | 精确链接 | [`55785fa0a5c9`](https://github.com/WecomTeam/wecom-cli/commit/55785fa0a5c922279533a5b5a836b44b56f65ce7) | 版本登记；实施／验收待逐项核对 |
| [Wei-Shaw/sub2api](https://github.com/Wei-Shaw/sub2api) | 精确链接 | [`37067e8e340e`](https://github.com/Wei-Shaw/sub2api/commit/37067e8e340e9440d173a92b4faa05e8ce58368f) | 版本登记；实施／验收待逐项核对 |
| [zyycn/codex-proxy-rs](https://github.com/zyycn/codex-proxy-rs) | 精确链接 | [`31974bc289b1`](https://github.com/zyycn/codex-proxy-rs/commit/31974bc289b13e65856cbfefc082941a84dc3a88) | 版本登记；实施／验收待逐项核对 |

## 原生设备／平台执行

| 项目 | 用户来源 | 最后检查 HEAD | 来源／吸收状态 |
| --- | --- | --- | --- |
| [mobile-next/devicekit-ios](https://github.com/mobile-next/devicekit-ios) | 调研补充／MobileNext 依赖 | [`9f0dd67710bf`](https://github.com/mobile-next/devicekit-ios/commit/9f0dd67710bf3a1847d990eb23adbbbdcbb46258) | 本轮执行机制选读；未采用或上游实测 |
| [openatx/android-uiautomator-server-jar](https://github.com/openatx/android-uiautomator-server-jar) | 调研补充 | [`1ebbe916835b`](https://github.com/openatx/android-uiautomator-server-jar/commit/1ebbe916835be9be298e619ffb859ddf157d09d1) | 本轮选读；自研只读探针失败，未采用 ；[等待/通用性复核](../updates/2026-10-25-device-waiting-review.md)，行为整改待实施 |
| [alibaba/tidevice](https://github.com/alibaba/tidevice) | 调研补充 | [`7bfd4d64da63`](https://github.com/alibaba/tidevice/commit/7bfd4d64da636500db688befbb64851078913589) | 三端连接选读；实施／验收待逐项核对 |
| [android/android-test](https://github.com/android/android-test) | 调研补充 | [`edea994e9ad1`](https://github.com/android/android-test/commit/edea994e9ad118c4ac6869c7105dcd06d66da7df) | 来源记录；实施／验收待逐项核对 |
| [appium/appium-adb](https://github.com/appium/appium-adb) | 调研补充 | [`ba7ad47f5e11`](https://github.com/appium/appium-adb/commit/ba7ad47f5e1187073d520fcec1ace112d5e6f826) | 三端连接选读；实施／验收待逐项核对 |
| [appium/appium-espresso-driver](https://github.com/appium/appium-espresso-driver) | 调研补充 | [`ad102f658b27`](https://github.com/appium/appium-espresso-driver/commit/ad102f658b27504a4855c0ef760ef82eaccd0931) | 来源记录；实施／验收待逐项核对 |
| [appium/appium-ios](https://github.com/appium/appium-ios) | 精确链接 | [`a41e1a5c4b0b`](https://github.com/appium/appium-ios/commit/a41e1a5c4b0b4419a75b7cfb45f20b2f2f81293c) | [DeviceHub 键盘偏好复核：2 份源码／说明](../updates/2026-10-28-simulator-keyboard-and-install-lifetime.md)；原模拟器正负对照，上游未运行 |
| [appium/appium-ios-device](https://github.com/appium/appium-ios-device) | 调研补充 | [`c0024af01a91`](https://github.com/appium/appium-ios-device/commit/c0024af01a91d9cd4a085e91039593b66fd98069) | [WebInspector 传输选读](../updates/2026-10-27-execution-reliability-and-webview.md)；上游未运行 |
| [appium/appium-remote-debugger](https://github.com/appium/appium-remote-debugger) | 精确链接 | [`cb98aa8766f7`](https://github.com/appium/appium-remote-debugger/commit/cb98aa8766f71a9baed712ee21e6779d8a812b4e) | 版本登记；实施／验收待逐项核对 |
| [appium/appium-uiautomator2-driver](https://github.com/appium/appium-uiautomator2-driver) | 调研补充 | [`8d0128ac9d57`](https://github.com/appium/appium-uiautomator2-driver/commit/8d0128ac9d5782aa3e9f0cf1c773805280970a91) | 三端连接选读；实施／验收待逐项核对 |
| [appium/appium-uiautomator2-server](https://github.com/appium/appium-uiautomator2-server) | 调研补充 | [`56bf27a222b9`](https://github.com/appium/appium-uiautomator2-server/commit/56bf27a222b9aa242e6a40cf87825b78b443b7be) | [执行机制选读：2 份／所列范围](../EXECUTION-MECHANISMS-20261022.md)；新建议未实施，未验收；本轮执行机制选读 |
| [appium/appium-xcuitest-driver](https://github.com/appium/appium-xcuitest-driver) | 调研补充 | [`77dfb1390ed3`](https://github.com/appium/appium-xcuitest-driver/commit/77dfb1390ed33914555bfeb37ace8c9ab2f57b28) | 三端连接选读；实施／验收待逐项核对 |
| [appium/WebDriverAgent](https://github.com/appium/WebDriverAgent) | 调研补充 | [`3d6a4e03cdd6`](https://github.com/appium/WebDriverAgent/commit/3d6a4e03cdd673e540289c610f7e189f8ffea434) | [本次 iOS 执行选读](../updates/2026-10-28-ios-actionability-followup.md)：范围、否定候选与采集实测见记录；未运行上游基准。历史轮次见 JSON 登记。；本轮执行机制选读 |
| [autodevice/swiftclicker](https://github.com/autodevice/swiftclicker) | 调研补充 | [`bc38bfc4ce76`](https://github.com/autodevice/swiftclicker/commit/bc38bfc4ce7610a6b9852b8758ca51edaa87fc2b) | 历史来源；实施／验收待逐项核对 |
| [codematrixer/hmdriver2](https://github.com/codematrixer/hmdriver2) | 调研补充 | [`3a7d6c430162`](https://github.com/codematrixer/hmdriver2/commit/3a7d6c43016274c607975bcc9f92a31d0c3248f8) | 历史来源；实施／验收待逐项核对；本轮执行机制选读 |
| [danielpaulus/go-ios](https://github.com/danielpaulus/go-ios) | 调研补充 | [`ca2c56d2c294`](https://github.com/danielpaulus/go-ios/commit/ca2c56d2c294ff702cadf4821edd30b069d3a264) | 三端连接选读；实施／验收待逐项核对 |
| [doronz88/pymobiledevice3](https://github.com/doronz88/pymobiledevice3) | 调研补充 | [`4b4e3c04b418`](https://github.com/doronz88/pymobiledevice3/commit/4b4e3c04b418d57f205924aae5e314979cc9ccb5) | 三端连接选读；实施／验收待逐项核对 |
| [facebook/idb](https://github.com/facebook/idb) | 调研补充 | [`6079df9f4413`](https://github.com/facebook/idb/commit/6079df9f441313b20b476e084b5a8747a14571bf) | 三端连接选读；实施／验收待逐项核对 |
| [Genymobile/scrcpy](https://github.com/Genymobile/scrcpy) | 调研补充 | [`a60891aea193`](https://github.com/Genymobile/scrcpy/commit/a60891aea193d92e7e5c3942700eca63f9d19a5f) | 三端连接选读；实施／验收待逐项核对 |
| [imoonkey/closepaw](https://github.com/imoonkey/closepaw) | 调研补充 | [`75dae2653f5a`](https://github.com/imoonkey/closepaw/commit/75dae2653f5a6b25d5df51ee7008b0f830de1536) | [执行机制选读：3 份／所列范围](../EXECUTION-MECHANISMS-20261022.md)；新建议未实施，未验收 |
| [libimobiledevice/libusbmuxd](https://github.com/libimobiledevice/libusbmuxd) | 调研补充 | [`93eb168bf6b0`](https://github.com/libimobiledevice/libusbmuxd/commit/93eb168bf6b07472d17781328c21df0c60300524) | 三端连接选读；实施／验收待逐项核对 |
| [mao026/hon-cli](https://github.com/mao026/hon-cli) | 调研补充 | [`ec8a1af07480`](https://github.com/mao026/hon-cli/commit/ec8a1af074800b08eb35dda3aa8697b14cb75f81) | 历史来源；实施／验收待逐项核对 |
| [mrx1203/hmdriver](https://github.com/mrx1203/hmdriver) | 调研补充 | [`1736d4830599`](https://github.com/mrx1203/hmdriver/commit/1736d48305995fa4acd1e6a9a31e42591cb80516) | 历史来源；实施／验收待逐项核对 |
| [openatx/adbutils](https://github.com/openatx/adbutils) | 调研补充 | [`2382f08ba939`](https://github.com/openatx/adbutils/commit/2382f08ba9394c6a3410ed25ffb89c02801850ec) | 三端连接选读；实施／验收待逐项核对 |
| [openatx/uiautomator2](https://github.com/openatx/uiautomator2) | 调研补充 | [`3adba4a59382`](https://github.com/openatx/uiautomator2/commit/3adba4a59382bf64cf0eee515f9d9102b5acff99) | 三端连接选读；实施／验收待逐项核对 ；[性能专项选读](../updates/2026-10-25-device-execution-performance.md)，建议未实施 ；[等待/通用性复核](../updates/2026-10-25-device-waiting-review.md)，行为整改待实施；本轮仅 HEAD |
| [openharmony/accessibility](https://github.com/openharmony/accessibility) | 调研补充 | [`3ffbe3513f07`](https://github.com/openharmony/accessibility/commit/3ffbe3513f07cb1df2bd98d74089582dff5eb33a) | 来源记录；实施／验收待逐项核对 |
| [openharmony/developtools_hdc](https://github.com/openharmony/developtools_hdc) | 调研补充 | [`8efffcf2fa2f`](https://github.com/openharmony/developtools_hdc/commit/8efffcf2fa2f5d4f997f2de8eb287432959417c8) | 三端连接选读；实施／验收待逐项核对 |
| [openharmony/testfwk_arkxtest](https://github.com/openharmony/testfwk_arkxtest) | 调研补充 | [`f59296c77aac`](https://github.com/openharmony/testfwk_arkxtest/commit/f59296c77aac5037a9335c317af58de3a0c22ecb) | [最新真机 SDK 成本和三份输入实现复核](../updates/2026-10-29-harmony-physical-input-costs.md)，候选未实施；既有连接、等待及生命周期研究见历史记录，未运行上游基准；本轮执行机制选读 |
| [openharmony/window_window_manager](https://github.com/openharmony/window_window_manager) | 调研补充 | [`8b0d8fe1b973`](https://github.com/openharmony/window_window_manager/commit/8b0d8fe1b973d865904c942c286b3d2a3b9b08e7) | 来源记录；实施／验收待逐项核对 |
| [OpenMinis/iCTRL](https://github.com/OpenMinis/iCTRL) | 精确链接／名称 | [`c1e4268859ba`](https://github.com/OpenMinis/iCTRL/commit/c1e4268859ba858d1579f7b846a56cb40641b7f6) | [本次 iOS 执行选读](../updates/2026-10-28-ios-actionability-followup.md)：范围、否定候选与采集实测见记录；未运行上游基准。历史轮次见 JSON 登记。；本轮执行机制选读 |
| [RedwindA/ictrl](https://github.com/RedwindA/ictrl) | 调研补充 | [`9fd0a7cc2081`](https://github.com/RedwindA/ictrl/commit/9fd0a7cc20819a1612f7d62ffbec5989d23f018e) | [fork 身份核实](../EXECUTION-MECHANISMS-20261022.md)；未深读实现 |
| [wix-incubator/DetoxSync](https://github.com/wix-incubator/DetoxSync) | 调研补充 | [`90f993520d80`](https://github.com/wix-incubator/DetoxSync/commit/90f993520d8076ba42c089527d236f8cd86b123b) | 来源记录；实施／验收待逐项核对 |
| [zhihu/appium-harmonyos-driver](https://github.com/zhihu/appium-harmonyos-driver) | 调研补充 | [`025ddf92f040`](https://github.com/zhihu/appium-harmonyos-driver/commit/025ddf92f040d40d300dd73a0febade5a833df68) | 三端连接选读；实施／验收待逐项核对 |
| [ziguiway/hmnextauto](https://github.com/ziguiway/hmnextauto) | 调研补充 | [`18f2cd59c4c8`](https://github.com/ziguiway/hmnextauto/commit/18f2cd59c4c8ea561c49f2c9f7e99f4cd58cc7e2) | 历史来源；实施／验收待逐项核对 |

## 测试／探索框架

| 项目 | 用户来源 | 最后检查 HEAD | 来源／吸收状态 |
| --- | --- | --- | --- |
| [AirtestProject/Airtest](https://github.com/AirtestProject/Airtest) | 调研补充 | [`d729c631d203`](https://github.com/AirtestProject/Airtest/commit/d729c631d2032521be1e2168a249a2a89d79af2a) | 三端连接选读；实施／验收待逐项核对；本轮执行机制选读 |
| [AirtestProject/Poco](https://github.com/AirtestProject/Poco) | 调研补充 | [`2481259f64c9`](https://github.com/AirtestProject/Poco/commit/2481259f64c9f9fd4c78a611bd57880558144113) | 三端连接选读；实施／验收待逐项核对；本轮执行机制选读 |
| [alipay/SoloPi](https://github.com/alipay/SoloPi) | 调研补充 | [`47d12f490448`](https://github.com/alipay/SoloPi/commit/47d12f4904488b9c4bab5db3b0d164a83df36519) | 历史来源；实施／验收待逐项核对 |
| [bytedance/Fastbot_Android](https://github.com/bytedance/Fastbot_Android) | 调研补充 | [`d057b99115ca`](https://github.com/bytedance/Fastbot_Android/commit/d057b99115caf0c315d2b3bd6950326f3a51045c) | 来源记录；实施／验收待逐项核对 |
| [codeceptjs/CodeceptJS](https://github.com/codeceptjs/CodeceptJS) | 调研补充 | [`0597db80b4e8`](https://github.com/codeceptjs/CodeceptJS/commit/0597db80b4e85e5f0f591ed18f3009e5e5c95d88) | [智能测试选读：1份取回／所列范围](../updates/2026-10-24-decision-driven-testing.md)；本轮建议未实施、未验收 |
| [ecnusse/Kea2](https://github.com/ecnusse/Kea2) | 调研补充 | [`a294f566527a`](https://github.com/ecnusse/Kea2/commit/a294f566527aacf629a0793c53e70fb020824d0e) | 历史来源；实施／验收待逐项核对 |
| [google-deepmind/android_env](https://github.com/google-deepmind/android_env) | 调研补充 | [`e0299c58e74e`](https://github.com/google-deepmind/android_env/commit/e0299c58e74e0648d3455e6c7ac06e7c5534f1eb) | 三端连接选读；实施／验收待逐项核对 |
| [honeynet/droidbot](https://github.com/honeynet/droidbot) | 调研补充 | [`cc4cc93cc539`](https://github.com/honeynet/droidbot/commit/cc4cc93cc53941ccc188c59ef45ab173e2347113) | 来源记录；实施／验收待逐项核对 |
| [hypothesisworks/hypothesis](https://github.com/hypothesisworks/hypothesis) | 调研补充 | [`5057a16cd98b`](https://github.com/hypothesisworks/hypothesis/commit/5057a16cd98bf2882848a031d3d50f1d25ba8b73) | 历史来源；实施／验收待逐项核对 |
| [leancodepl/patrol](https://github.com/leancodepl/patrol) | 调研补充 | [`c5defac580a6`](https://github.com/leancodepl/patrol/commit/c5defac580a619822a502836234c800697b153ff) | 来源记录；实施／验收待逐项核对 |
| [mobile-dev-inc/maestro](https://github.com/mobile-dev-inc/maestro) | 精确链接 | [`3fc4ef3fc408`](https://github.com/mobile-dev-inc/Maestro/commit/3fc4ef3fc408bc70ea9baf0bac0ff3e4b565710c) | [本次 iOS 执行选读](../updates/2026-10-28-ios-actionability-followup.md)：范围、否定候选与采集实测见记录；未运行上游基准。历史轮次见 JSON 登记。；本轮执行机制选读 |
| [schemathesis/schemathesis](https://github.com/schemathesis/schemathesis) | 调研补充 | [`24fb8ea613b2`](https://github.com/schemathesis/schemathesis/commit/24fb8ea613b28344c5ea80962292e252b334d525) | 历史来源；实施／验收待逐项核对 |
| [Tencent/GAutomator](https://github.com/Tencent/GAutomator) | 调研补充 | [`2d61ec1487e1`](https://github.com/Tencent/GAutomator/commit/2d61ec1487e1790ea11634e2fd69de6631b16e2b) | 历史来源；实施／验收待逐项核对 |
| [wix/Detox](https://github.com/wix/Detox) | 调研补充 | [`d80a57405142`](https://github.com/wix/Detox/commit/d80a57405142839dfe47ae95de6a191c42c3a7be) | 来源记录；实施／验收待逐项核对 |

## 设备管理／运行基础设施

| 项目 | 用户来源 | 最后检查 HEAD | 来源／吸收状态 |
| --- | --- | --- | --- |
| [DeviceFarmer/stf](https://github.com/DeviceFarmer/stf) | 调研补充 | [`e236d28fcd0a`](https://github.com/DeviceFarmer/stf/commit/e236d28fcd0a5bdac8a254875fc7a962a7ac95ea) | 三端连接选读；实施／验收待逐项核对 |
| [devicelab-dev/maestro-runner](https://github.com/devicelab-dev/maestro-runner) | 调研补充 | [`799b32a55714`](https://github.com/devicelab-dev/maestro-runner/commit/799b32a55714edc591c2dee0acb8890da13e520b) | 历史来源；实施／验收待逐项核对 |
| [firerpa/lamda](https://github.com/firerpa/lamda) | 调研补充 | [`a980a38130ba`](https://github.com/firerpa/lamda/commit/a980a38130ba00711311e509e3009301e8ff705a) | 历史来源；实施／验收待逐项核对 |

## CLI／MCP／作者接口

| 项目 | 用户来源 | 最后检查 HEAD | 来源／吸收状态 |
| --- | --- | --- | --- |
| [appium/appium-mcp](https://github.com/appium/appium-mcp) | 调研补充 | [`16c788058379`](https://github.com/appium/appium-mcp/commit/16c78805837943eb0daaddc2164a9d7cf1c57127) | 接口方案；实施／验收待逐项核对 |
| [autodevice/autodevice-js](https://github.com/autodevice/autodevice-js) | 调研补充 | [`e7dc45dc5fe9`](https://github.com/autodevice/autodevice-js/commit/e7dc45dc5fe998e6e8191262beb9003d40720beb) | 历史来源；实施／验收待逐项核对 |
| [browserbase/stagehand](https://github.com/browserbase/stagehand) | 调研补充 | [`8023f34161d6`](https://github.com/browserbase/stagehand/commit/8023f34161d650c196dc343d2c232fb5e129a826) | 来源记录；实施／验收待逐项核对 |
| [callstack/agent-device](https://github.com/callstack/agent-device)<br>别名：callstackincubator/agent-device | 名称 | [`f7dfbd37941f`](https://github.com/callstackincubator/agent-device/commit/f7dfbd37941f1806be6dd4f12ceb1baadc09028c) | [本次 iOS 执行选读](../updates/2026-10-28-ios-actionability-followup.md)：范围、否定候选与采集实测见记录；未运行上游基准。历史轮次见 JSON 登记。；本轮执行机制选读 |
| [itsmostafa/typesafe-mcp](https://github.com/itsmostafa/typesafe-mcp) | 精确链接 | [`fa9e4d0c88a2`](https://github.com/itsmostafa/typesafe-mcp/commit/fa9e4d0c88a288eae6a501918b1c3ce2dd236624) | 版本登记；实施／验收待逐项核对 |
| [jkudish/jev-mcp](https://github.com/jkudish/jev-mcp) | 精确链接 | [`6faa53961ade`](https://github.com/jkudish/jev-mcp/commit/6faa53961ade29edd0a9a2381ce74f84d64540b0) | 版本登记；实施／验收待逐项核对 |
| [microsoft/playwright](https://github.com/microsoft/playwright) | 调研补充 | [`f9a841f968dd`](https://github.com/microsoft/playwright/commit/f9a841f968dd9a4e315df2ec2930da1952971667) | [本次 iOS 执行选读](../updates/2026-10-28-ios-actionability-followup.md)：范围、否定候选与采集实测见记录；未运行上游基准。历史轮次见 JSON 登记。 |
| [microsoft/playwright-mcp](https://github.com/microsoft/playwright-mcp) | 调研补充 | [`0c4107acbecb`](https://github.com/microsoft/playwright-mcp/commit/0c4107acbecb75472b23c05c0e42471a0011874f) | 接口方案；实施／验收待逐项核对 |
| [mobile-next/mobile-mcp](https://github.com/mobile-next/mobile-mcp) | 精确链接／名称 | [`6c945971b6b1`](https://github.com/mobile-next/mobile-mcp/commit/6c945971b6b16832f7fa2a69ae23d33e8b9beb71) | 三端连接选读；实施／验收待逐项核对 ；[性能专项选读](../updates/2026-10-25-device-execution-performance.md)，建议未实施 ；[等待/通用性复核](../updates/2026-10-25-device-waiting-review.md)，行为整改待实施；本轮执行机制选读 |
| [mobile-next/mobilecli](https://github.com/mobile-next/mobilecli) | 精确链接／名称 | [`31e0f7d1ba4d`](https://github.com/mobile-next/mobilecli/commit/31e0f7d1ba4d088d945c35aabc90ea8d2a34345c) | 三端连接选读；实施／验收待逐项核对；本轮执行机制选读 |
| [mobile-next/mobilewright](https://github.com/mobile-next/mobilewright) | 精确链接／名称 | [`4c30df2922b2`](https://github.com/mobile-next/mobilewright/commit/4c30df2922b22e6ef57d733458359ab94721b2bc) | [智能测试选读：1份取回／所列范围](../updates/2026-10-24-decision-driven-testing.md)；本轮建议未实施、未验收；本轮执行机制选读 |

## 智能测试／Agent／工作流参考

| 项目 | 用户来源 | 最后检查 HEAD | 来源／吸收状态 |
| --- | --- | --- | --- |
| [0xNatoshi/jev-codex-router](https://github.com/0xNatoshi/jev-codex-router) | 精确链接 | [`8701ef788aa8`](https://github.com/0xNatoshi/jev-codex-router/commit/8701ef788aa8cb0948f299538747fb01029d32b8) | 版本登记；实施／验收待逐项核对 |
| [babelcloud/android_world_benchmark](https://github.com/babelcloud/android_world_benchmark) | 调研补充 | [`f788f4eb3cb9`](https://github.com/babelcloud/android_world_benchmark/commit/f788f4eb3cb91213b532112c9874e7d1d7eb796a) | 历史来源；实施／验收待逐项核对 |
| [babelcloud/gbox](https://github.com/babelcloud/gbox) | 调研补充 | [`2e83ee895086`](https://github.com/babelcloud/gbox/commit/2e83ee895086c285ab4957ae8531bb6532935a85) | 历史来源；实施／验收待逐项核对 |
| [bluechips-zhao/DITING](https://github.com/bluechips-zhao/DITING) | 精确链接／名称 | [`9b72f39bf562`](https://github.com/bluechips-zhao/DITING/commit/9b72f39bf562fce49db2d869b5f3800795ff9e9d) | 定位核对；实施／验收待逐项核对 |
| [bytedance/UI-TARS](https://github.com/bytedance/UI-TARS) | 调研补充 | [`582f3a7ea5d2`](https://github.com/bytedance/UI-TARS/commit/582f3a7ea5d285ee8ed9e2e84048d1ab01453c49) | 历史来源；实施／验收待逐项核对 |
| [bytedance/UI-TARS-desktop](https://github.com/bytedance/UI-TARS-desktop) | 调研补充 | [`3ac2cb8d946d`](https://github.com/bytedance/UI-TARS-desktop/commit/3ac2cb8d946d78d5ff92ad17b318eaafa18c178c) | 来源记录；实施／验收待逐项核对 |
| [danielealbano/android-remote-control-mcp](https://github.com/danielealbano/android-remote-control-mcp) | 调研补充 | [`c2c2c6e09e94`](https://github.com/danielealbano/android-remote-control-mcp/commit/c2c2c6e09e945dc2cb64b0ea653574f81e46c007) | 历史来源；实施／验收待逐项核对 |
| [devagrawal09/jev-review](https://github.com/devagrawal09/jev-review) | 精确链接 | [`31f89602797f`](https://github.com/devagrawal09/jev-review/commit/31f89602797fb7bea007f8a480bf368bf564954e) | 版本登记；实施／验收待逐项核对 |
| [droid-ash/finalrun-agent](https://github.com/droid-ash/finalrun-agent) | 调研补充 | [`6cdcae797833`](https://github.com/droid-ash/finalrun-agent/commit/6cdcae797833a953964c01d5a19ec7453f1d1c72) | 历史来源；实施／验收待逐项核对 |
| [droidrun/mobile-jev](https://github.com/droidrun/mobile-jev) | 精确链接 | [`395fc222beac`](https://github.com/droidrun/mobile-jev/commit/395fc222beac4f059f9a0beb337d114a2b066e99) | [智能测试选读：2份取回／所列范围](../updates/2026-10-24-decision-driven-testing.md)；本轮建议未实施、未验收 |
| [droidrun/mobilerun](https://github.com/droidrun/mobilerun)<br>别名：droidrun/droidrun | 精确链接／名称 | [`11dcdebdec9e`](https://github.com/droidrun/mobilerun/commit/11dcdebdec9ea99f172dd7e80af7ba1eadbeb6c8) | 三端连接选读；实施／验收待逐项核对；本轮执行机制选读 |
| [droidrun/mobilerun-portal](https://github.com/droidrun/mobilerun-portal) | 调研补充 | [`4962c54cb1c5`](https://github.com/droidrun/mobilerun-portal/commit/4962c54cb1c5a2b5b2f68e228bb91ffb33d2b113) | 三端连接选读；实施／验收待逐项核对 ；[性能专项选读](../updates/2026-10-25-device-execution-performance.md)，建议未实施 ；[等待/通用性复核](../updates/2026-10-25-device-waiting-review.md)，行为整改待实施；本轮执行机制选读 |
| [edgecasehuman/droidsight](https://github.com/edgecasehuman/droidsight) | 调研补充 | [`acc44d942b4d`](https://github.com/edgecasehuman/droidsight/commit/acc44d942b4d679d8e5c49ea439b5c8c06868e99) | 历史来源；实施／验收待逐项核对 |
| [ellipsis-dev/blink](https://github.com/ellipsis-dev/blink) | 精确链接 | [`a621ede75649`](https://github.com/ellipsis-dev/blink/commit/a621ede75649303a933828c18c27ad800bb43ef0) | 版本登记；实施／验收待逐项核对 |
| [Fox-Islam/android-agent](https://github.com/Fox-Islam/android-agent) | 调研补充 | [`178423903409`](https://github.com/Fox-Islam/android-agent/commit/178423903409b8310eeb2d8017526a3b74f363a5) | [执行机制选读：4 份／所列范围](../EXECUTION-MECHANISMS-20261022.md)；新建议未实施，未验收 |
| [google-research/android_world](https://github.com/google-research/android_world) | 调研补充 | [`55ddaf5edc6f`](https://github.com/google-research/android_world/commit/55ddaf5edc6f6c25673aed343907d5b9dca66f84) | [智能测试选读：3份取回／所列范围](../updates/2026-10-24-decision-driven-testing.md)；本轮建议未实施、未验收；本轮执行机制选读 |
| [google/Accessibility-Test-Framework-for-Android](https://github.com/google/Accessibility-Test-Framework-for-Android) | 调研补充 | [`c65cab02b2a8`](https://github.com/google/Accessibility-Test-Framework-for-Android/commit/c65cab02b2a845c29c3da100d6adefd345a144e3) | 历史来源；实施／验收待逐项核对 |
| [google/artemis](https://github.com/google/artemis) | 精确链接／名称 | [`351ca8422f7b`](https://github.com/google/artemis/commit/351ca8422f7b5b54e80a9c1ce03a222e02415b6b) | [智能测试选读：5份取回／所列范围](../updates/2026-10-24-decision-driven-testing.md)；本轮建议未实施、未验收；本轮执行机制选读 |
| [heyjunpenn/awesome-jev](https://github.com/heyjunpenn/awesome-jev) | 精确链接 | [`119d8cf59d7f`](https://github.com/heyjunpenn/awesome-jev/commit/119d8cf59d7faf059b4e09c12db2039f1d84ad61) | 版本登记；实施／验收待逐项核对 |
| [HuolalaTech/hadice](https://github.com/HuolalaTech/hadice) | 精确链接 | [`5b1cfdb2f6a7`](https://github.com/HuolalaTech/hadice/commit/5b1cfdb2f6a7365f5ef118cf0d7d60d4f1c95b25) | 来源记录；实施／验收待逐项核对 |
| [IPADS-SAI/MobiAgent](https://github.com/IPADS-SAI/MobiAgent) | 精确链接 | [`4ee794021bb3`](https://github.com/IPADS-SAI/MobiAgent/commit/4ee794021bb34a8de4d00c52ca8fa6f0065a45ff) | 历史来源；实施／验收待逐项核对；本轮执行机制选读 |
| [jerryjliu/docjev](https://github.com/jerryjliu/docjev) | 精确链接 | [`c7abe276a970`](https://github.com/jerryjliu/docjev/commit/c7abe276a970605feb9cb8b27513365b6c10726e) | 版本登记；实施／验收待逐项核对 |
| [leeguooooo/iphone-use](https://github.com/leeguooooo/iphone-use) | 精确链接／名称 | [`18b3e1999587`](https://github.com/leeguooooo/iphone-use/commit/18b3e199958754b0c89c1b226cfcb2111e5b6e1a) | 三端连接选读；实施／验收待逐项核对；本轮执行机制选读 |
| [lycorp-jp/sim-use](https://github.com/lycorp-jp/sim-use) | 调研补充 | [`c02295edfd2f`](https://github.com/lycorp-jp/sim-use/commit/c02295edfd2f442249b869096dda3dc7bfcd308d) | 历史来源；实施／验收待逐项核对 |
| [MadeAgents/mobile-use](https://github.com/MadeAgents/mobile-use) | 调研补充 | [`babec07fd0e5`](https://github.com/MadeAgents/mobile-use/commit/babec07fd0e5faa7e7bcc7d3d0ee2320f6b83347) | 来源记录；实施／验收待逐项核对 |
| [minitap-ai/mobile-use](https://github.com/minitap-ai/mobile-use) | 精确链接 | [`88daffb20281`](https://github.com/minitap-ai/mobile-use/commit/88daffb20281e0f0a4bb5c5049005c078f63cad6) | 历史来源；实施／验收待逐项核对 |
| [modstart-lib/linkandroid](https://github.com/modstart-lib/linkandroid) | 精确链接 | [`e5b710882493`](https://github.com/modstart-lib/linkandroid/commit/e5b710882493ea2f7a0e940fee9c8f839c6d6bd9) | 来源记录；实施／验收待逐项核对 |
| [nano-muse/nanoMuse](https://github.com/nano-muse/nanoMuse) | 精确链接 | [`65a95a965c0c`](https://github.com/nano-muse/nanoMuse/commit/65a95a965c0ce4682639551099b6b5b504b46912) | 来源记录；实施／验收待逐项核对 |
| [perixtar/jev-e2e](https://github.com/perixtar/jev-e2e) | 调研补充 | [`509f63767975`](https://github.com/perixtar/jev-e2e/commit/509f6376797563cf8ce140a3eb21b74a82c4f668) | [智能测试选读：3份取回／所列范围](../updates/2026-10-24-decision-driven-testing.md)；本轮建议未实施、未验收 |
| [qkal/Canny](https://github.com/qkal/Canny) | 精确链接 | [`f2c5e5377944`](https://github.com/qkal/Canny/commit/f2c5e53779445d60dc4a09d2dbced2308fccb820) | 版本登记；实施／验收待逐项核对 |
| [ShawnPana/phone-harness](https://github.com/ShawnPana/phone-harness) | 精确链接 | [`a80f8845e125`](https://github.com/ShawnPana/phone-harness/commit/a80f8845e125269545bbf462967fe7b620691422) | 历史来源；实施／验收待逐项核对 |
| [sheng1111/MobileAgent](https://github.com/sheng1111/MobileAgent) | 调研补充 | [`97505750f6f6`](https://github.com/sheng1111/MobileAgent/commit/97505750f6f6b5547c172ff81c7e0ae97fc30154) | [执行机制选读：2 份／所列范围](../EXECUTION-MECHANISMS-20261022.md)；新建议未实施，未验收 |
| [simular-ai/Agent-S](https://github.com/simular-ai/Agent-S) | 调研补充 | [`0fff0e634869`](https://github.com/simular-ai/Agent-S/commit/0fff0e634869dab72027435b4586e62300185d41) | 来源记录；实施／验收待逐项核对 |
| [software-mansion/argent](https://github.com/software-mansion/argent) | 调研补充 | [`9565991fb18f`](https://github.com/software-mansion/argent/commit/9565991fb18fc9bc1d04dd3c54ba49e697317f85) | 历史来源；实施／验收待逐项核对 |
| [takahirom/arbigent](https://github.com/takahirom/arbigent) | 调研补充 | [`f28f63d32bb5`](https://github.com/takahirom/arbigent/commit/f28f63d32bb5b1aa5482b26b7cc60e8f89cdd5c8) | 历史来源；实施／验收待逐项核对 |
| [TencentQQGYLab/AppAgent](https://github.com/TencentQQGYLab/AppAgent) | 精确链接 | [`2c1900422caf`](https://github.com/TencentQQGYLab/AppAgent/commit/2c1900422caf6f9e94e96d5dd984b530e5a5fbf8) | 来源记录；实施／验收待逐项核对 |
| [tester-army/e2e](https://github.com/tester-army/e2e) | 精确链接 | [`69e123b17e04`](https://github.com/tester-army/e2e/commit/69e123b17e04ed624df16d32f3b1ef95ce22c083) | [智能测试选读：11份取回／所列范围](../updates/2026-10-24-decision-driven-testing.md)；本轮建议未实施、未验收 |
| [TianyuCodings/JevHarness](https://github.com/TianyuCodings/JevHarness) | 精确链接 | [`d7676033c34c`](https://github.com/TianyuCodings/JevHarness/commit/d7676033c34c0e5636829b769d3641a2e61580f1) | 版本登记；实施／验收待逐项核对 |
| [vercel/eve](https://github.com/vercel/eve) | 调研补充 | [`9f73f9dbe584`](https://github.com/vercel/eve/commit/9f73f9dbe5841253657b9037614cb43887937fe8) | [定位核对：2份取回／所列范围](../updates/2026-10-24-decision-driven-testing.md)；本轮建议未实施、未验收 |
| [vostride/agent-qa](https://github.com/vostride/agent-qa) | 调研补充 | [`312bd13be5a6`](https://github.com/vostride/agent-qa/commit/312bd13be5a6969f8e680e026faa6aaf20a0ce8b) | 历史来源；实施／验收待逐项核对 |
| [web-infra-dev/midscene](https://github.com/web-infra-dev/midscene) | 调研补充 | [`5ba6f2382c1c`](https://github.com/web-infra-dev/midscene/commit/5ba6f2382c1c8020c8538850900a88cb831cad13) | [智能测试选读：7份取回／所列范围](../updates/2026-10-24-decision-driven-testing.md)；本轮建议未实施、未验收 |
| [wuyoscar/jev-skill](https://github.com/wuyoscar/jev-skill) | 精确链接 | [`86b19a2c9856`](https://github.com/wuyoscar/jev-skill/commit/86b19a2c9856cc908ad29b5cf02ff1c4e7323c09) | 版本登记；实施／验收待逐项核对 |
| [X-PLUG/MobileAgent](https://github.com/X-PLUG/MobileAgent) | 精确链接 | [`11cea575561f`](https://github.com/X-PLUG/MobileAgent/commit/11cea575561fb7800b5fb6b6cafa56f7a91de11f) | 来源记录；实施／验收待逐项核对 |
| [xinwang-nwpu/jev-mobile](https://github.com/xinwang-nwpu/jev-mobile) | 精确链接 | [`679a90a955d7`](https://github.com/xinwang-nwpu/jev-mobile/commit/679a90a955d72e6f11bbfcc2d17bb39185c536f4) | 历史来源；实施／验收待逐项核对 |
| [zai-org/Open-AutoGLM](https://github.com/zai-org/Open-AutoGLM) | 调研补充 | [`86f55382982f`](https://github.com/zai-org/Open-AutoGLM/commit/86f55382982fb054e8fc98ca80609dff8a2cdc3c) | 来源记录；实施／验收待逐项核对 |
| [zhongerxin/iPhone-use](https://github.com/zhongerxin/iPhone-use) | 精确链接／名称 | [`3ce9c080534e`](https://github.com/zhongerxin/iPhone-use/commit/3ce9c080534e89fab91a237bf1c53a4a7e9d80a7) | 来源记录；实施／验收待逐项核对 |

## 界面感知／文字识别

| 项目 | 用户来源 | 最后检查 HEAD | 来源／吸收状态 |
| --- | --- | --- | --- |
| [RapidAI/RapidOCR](https://github.com/RapidAI/RapidOCR) | 调研补充 | [`cee004f994a3`](https://github.com/RapidAI/RapidOCR/commit/cee004f994a32f6cbb860e8d3de846a729ecec64) | 官方用法文档核对；后端选型、实施及验收均未完成 |
| [PaddlePaddle/PaddleOCR](https://github.com/PaddlePaddle/PaddleOCR) | 调研补充 | [`dab3fe353790`](https://github.com/PaddlePaddle/PaddleOCR/commit/dab3fe35379033fdcb2d0e9572fac0b36c9a9ebf) | 官方用法文档核对；后端选型、实施及验收均未完成 |

## 内部与业务参考

以下不计入公开项目数，不在本登记展开私有仓库地址、账号或业务代码。

| 对象 | 研究用途 | 当前登记边界 |
| --- | --- | --- |
| 哥布林 / GoblinX | 内部设备、抓包、Mock 与视觉调试参考 | 历史研究已记录；本轮未核实远端最新源码 |
| bmitmproxy | 内部抓包代理与 Mock 工作流参考 | 内部工具，不能冒称公开 GitHub 项目 |
| Hassan | 编辑、应用 Mock 的 VS Code 工作流参考 | 内部插件，精确版本／来源需从本地安装与研究记录核实 |
| gradation_air | 用户场景与用例迁移的实际资产 | 内部业务测试资产，不是通用底座依赖 |
| OOPS | 知识读取、代码宿主与测试产品边界 | 保留独立研究对象，不据此合并产品 |

## 每次跟踪的输出

- 上次读过的提交 → 新 HEAD；列出相关提交和关键路径、范围、检查时间。
- 具体机制与收益、采用／调整／不采用的理由；框架包装器与实际设备执行层分别取证。
- 实施时另关联实际源文件、最终差异和针对性验收；源码调研不自动记为已吸收。
- 原未知结果与旧回执保留，新通过不改写旧事实；构建不代替设备、模型或性能验收。
