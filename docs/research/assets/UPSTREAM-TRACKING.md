# 上游项目跟踪总表

更新于 `2026-10-22T17:58:07.778207+00:00`。登记 **130 条公开仓库引用、128 个合并已知别名后的项目**，另列 5 项内部工具／业务资产。字段事实以 [JSON 登记](../UPSTREAM-TRACKING.json) 为准；[返回固定入口](../README.md)。

远端 HEAD 是检查时的版本；来源文件记录实际取回／读过的提交。历史源码研究不自动算成当前最新，只有 HEAD 回执也不算读过实现。吸收与验证尚未逐项挂到具体改动时，保持待核对。这里只登记，不自动执行上游代码。

本轮重新取回 15 个远程仓库，深读 55 份文件的明确范围；98 份取回文件不能全算读过，fork 不能算独立实现。新增 closepaw、android-agent、MobileAgent 与 iCTRL fork 四个仓库条目，保留原 124 项及全部用户来源。详见 [执行机制深读](../EXECUTION-MECHANISMS-20261022.md) · [逐仓版本、读取范围与判断](../EXECUTION-MECHANISMS-20261022.sources.json)。新建议尚未由本研究实施，未跑上游／设备／性能验收。

状态：`执行机制选读`＝本轮明确路径／行范围的源码分析，采用／不采用逐项见报告；`fork 身份核实`＝只核同源关系，未深读 fork 实现；`接口方案`＝接口对照与建议，未实施；`来源记录`＝选定路径的历史研究；`历史来源`＝原 79 条引用中的固定旧版来源；`版本登记`＝仅确认 HEAD。实施与验收须另有证据。最后检查按 `checkedAt` 取最新，旧回执保留。

## 抓包／Mock／HTTP／gRPC

| 项目 | 用户来源 | 最后检查 HEAD | 来源／吸收状态 |
| --- | --- | --- | --- |
| [bufbuild/protocompile](https://github.com/bufbuild/protocompile) | 调研补充 | [`56248e843b50`](https://github.com/bufbuild/protocompile/commit/56248e843b5056e34c2665ee98515013b5165b45) | 历史来源；实施／验收待逐项核对 |
| [elazarl/goproxy](https://github.com/elazarl/goproxy) | 调研补充 | [`a05e9220be0b`](https://github.com/elazarl/goproxy/commit/a05e9220be0b6fd84566bf0d5f5880be94f3db36) | 历史来源；实施／验收待逐项核对 |
| [envoyproxy/envoy](https://github.com/envoyproxy/envoy) | 调研补充 | [`36cfbfb5d179`](https://github.com/envoyproxy/envoy/commit/36cfbfb5d1795326561aaee5a4796e83407fc494) | 历史来源；实施／验收待逐项核对 |
| [fullstorydev/grpcurl](https://github.com/fullstorydev/grpcurl) | 调研补充 | [`1bac0f73832f`](https://github.com/fullstorydev/grpcurl/commit/1bac0f73832fa58af6af5c4c19a581886e1fe7a0) | 历史来源；实施／验收待逐项核对 |
| [grpc/grpc](https://github.com/grpc/grpc) | 调研补充 | [`e2542a83cc36`](https://github.com/grpc/grpc/commit/e2542a83cc3626c2dda4cc9426cb4e4d271dc0e5) | 来源记录；实施／验收待逐项核对 |
| [grpc/proposal](https://github.com/grpc/proposal) | 精确链接 | [`f7a142880a77`](https://github.com/grpc/proposal/commit/f7a142880a77a61269277f02564973b3481f28ba) | 版本登记；实施／验收待逐项核对 |
| [httptoolkit/mockttp](https://github.com/httptoolkit/mockttp) | 调研补充 | [`7a5a46c0e35e`](https://github.com/httptoolkit/mockttp/commit/7a5a46c0e35e21958e70e14f52c4717b35f365e3) | 来源记录；实施／验收待逐项核对 |
| [lqqyt2423/go-mitmproxy](https://github.com/lqqyt2423/go-mitmproxy) | 调研补充 | [`6efdf1b0d172`](https://github.com/lqqyt2423/go-mitmproxy/commit/6efdf1b0d17258e5f437e04632676e16d4adaf84) | 来源记录；实施／验收待逐项核对 |
| [mitmproxy/mitmproxy](https://github.com/mitmproxy/mitmproxy) | 调研补充 | [`f6c166c1e696`](https://github.com/mitmproxy/mitmproxy/commit/f6c166c1e69638f55090bd59da27714c47edba1b) | 历史来源；实施／验收待逐项核对 |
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
| [Visual-Regression-Tracker/backend](https://github.com/Visual-Regression-Tracker/backend) | 调研补充 | [`73dc6af5fb3f`](https://github.com/Visual-Regression-Tracker/backend/commit/73dc6af5fb3ff6abdd775a2955a8f7dbf0659b5e) | 历史来源；实施／验收待逐项核对 |
| [Visual-Regression-Tracker/Visual-Regression-Tracker](https://github.com/Visual-Regression-Tracker/Visual-Regression-Tracker) | 调研补充 | [`e133d6b0fa70`](https://github.com/Visual-Regression-Tracker/Visual-Regression-Tracker/commit/e133d6b0fa704779ac4eb008ed697bc630c3dd02) | 历史来源；实施／验收待逐项核对 |

## 客户端／UI 参考

| 项目 | 用户来源 | 最后检查 HEAD | 来源／吸收状态 |
| --- | --- | --- | --- |
| [chrisbanes/haze](https://github.com/chrisbanes/haze) | 精确链接 | [`03e1ab9efea5`](https://github.com/chrisbanes/haze/commit/03e1ab9efea5ab23dba3f8b93afbcc3cb732fe2f) | 版本登记；实施／验收待逐项核对 |
| [Dimezis/BlurView](https://github.com/Dimezis/BlurView) | 精确链接 | [`16f4f05e417f`](https://github.com/Dimezis/BlurView/commit/16f4f05e417fe6a1838b7af4e0211906d0ea1510) | 版本登记；实施／验收待逐项核对 |
| [FletchMcKee/liquid](https://github.com/FletchMcKee/liquid) | 精确链接 | [`efaa06e80204`](https://github.com/FletchMcKee/liquid/commit/efaa06e802046e54f6d99df33a84c95f93ffdf5a) | 版本登记；实施／验收待逐项核对 |
| [lynx-family/lynx](https://github.com/lynx-family/lynx) | 精确链接 | [`d3b4fa714127`](https://github.com/lynx-family/lynx/commit/d3b4fa714127b17da40093c6bc3044eff242d76b) | 版本登记；实施／验收待逐项核对 |
| [yetone/magpie](https://github.com/yetone/magpie) | 精确链接 | [`ea6be1592706`](https://github.com/yetone/magpie/commit/ea6be1592706ea4a0dd6cd526acec0b5d1fb967e) | 版本登记；实施／验收待逐项核对 |

## 其他会话提及，按需评估

| 项目 | 用户来源 | 最后检查 HEAD | 来源／吸收状态 |
| --- | --- | --- | --- |
| [bazelbuild/apple_support](https://github.com/bazelbuild/apple_support) | 精确链接 | [`d4595d8f6688`](https://github.com/bazelbuild/apple_support/commit/d4595d8f66887617b084a57279544c9e6f2e9261) | 版本登记；实施／验收待逐项核对 |
| [bazelbuild/buildtools](https://github.com/bazelbuild/buildtools) | 精确链接 | [`f8f588752d5c`](https://github.com/bazelbuild/buildtools/commit/f8f588752d5c23f5d288efa92b505082752eb9f7) | 版本登记；实施／验收待逐项核对 |
| [fscarmen/sing-box](https://github.com/fscarmen/sing-box) | 精确链接 | [`f44a437b55b9`](https://github.com/fscarmen/sing-box/commit/f44a437b55b9a2c97c1e1d45f253b9425a560d6c) | 版本登记；实施／验收待逐项核对 |
| [kachetong1314/ninja](https://github.com/kachetong1314/ninja) | 精确链接 | [`eebe93153084`](https://github.com/kachetong1314/ninja/commit/eebe9315308444ee4f4e42605f052c777ebbcb1e) | 版本登记；实施／验收待逐项核对 |
| [QuantumNous/new-api](https://github.com/QuantumNous/new-api) | 精确链接 | [`0c2af9780e45`](https://github.com/QuantumNous/new-api/commit/0c2af9780e45f6f9073528fb0fcbdcd64b5d9495) | 版本登记；实施／验收待逐项核对 |
| [router-for-me/CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) | 精确链接 | [`0db190255716`](https://github.com/router-for-me/CLIProxyAPI/commit/0db19025571684b198a2ef508f99b41c717337e8) | 版本登记；实施／验收待逐项核对 |
| [WecomTeam/wecom-cli](https://github.com/WecomTeam/wecom-cli) | 精确链接 | [`55785fa0a5c9`](https://github.com/WecomTeam/wecom-cli/commit/55785fa0a5c922279533a5b5a836b44b56f65ce7) | 版本登记；实施／验收待逐项核对 |
| [Wei-Shaw/sub2api](https://github.com/Wei-Shaw/sub2api) | 精确链接 | [`dba770d56a0e`](https://github.com/Wei-Shaw/sub2api/commit/dba770d56a0ee0ae5bad1b3dc5e11614d323163c) | 版本登记；实施／验收待逐项核对 |
| [zyycn/codex-proxy-rs](https://github.com/zyycn/codex-proxy-rs) | 精确链接 | [`28fa655c2681`](https://github.com/zyycn/codex-proxy-rs/commit/28fa655c26815402652bc29242ac9e09c218300e) | 版本登记；实施／验收待逐项核对 |

## 原生设备／平台执行

| 项目 | 用户来源 | 最后检查 HEAD | 来源／吸收状态 |
| --- | --- | --- | --- |
| [android/android-test](https://github.com/android/android-test) | 调研补充 | [`edea994e9ad1`](https://github.com/android/android-test/commit/edea994e9ad118c4ac6869c7105dcd06d66da7df) | 来源记录；实施／验收待逐项核对 |
| [appium/appium-espresso-driver](https://github.com/appium/appium-espresso-driver) | 调研补充 | [`ab9cc482c60d`](https://github.com/appium/appium-espresso-driver/commit/ab9cc482c60dded1b6554b9d3c0d50a08781cacf) | 来源记录；实施／验收待逐项核对 |
| [appium/appium-ios](https://github.com/appium/appium-ios) | 精确链接 | [`5aee653f4d14`](https://github.com/appium/appium-ios/commit/5aee653f4d140155a8cb833d41ad2becf2dc37b6) | [执行机制选读：2 份／所列范围](../EXECUTION-MECHANISMS-20261022.md)；新建议未实施，未验收 |
| [appium/appium-remote-debugger](https://github.com/appium/appium-remote-debugger) | 精确链接 | [`cb98aa8766f7`](https://github.com/appium/appium-remote-debugger/commit/cb98aa8766f71a9baed712ee21e6779d8a812b4e) | 版本登记；实施／验收待逐项核对 |
| [appium/appium-uiautomator2-server](https://github.com/appium/appium-uiautomator2-server) | 调研补充 | [`56bf27a222b9`](https://github.com/appium/appium-uiautomator2-server/commit/56bf27a222b9aa242e6a40cf87825b78b443b7be) | [执行机制选读：2 份／所列范围](../EXECUTION-MECHANISMS-20261022.md)；新建议未实施，未验收 |
| [appium/appium-xcuitest-driver](https://github.com/appium/appium-xcuitest-driver) | 调研补充 | [`71ab559399ef`](https://github.com/appium/appium-xcuitest-driver/commit/71ab559399ef0a88a337cfe781af9e1a8ba4205b) | 历史来源；实施／验收待逐项核对 |
| [appium/WebDriverAgent](https://github.com/appium/WebDriverAgent) | 调研补充 | [`3d6a4e03cdd6`](https://github.com/appium/WebDriverAgent/commit/3d6a4e03cdd673e540289c610f7e189f8ffea434) | 来源记录；实施／验收待逐项核对 |
| [autodevice/swiftclicker](https://github.com/autodevice/swiftclicker) | 调研补充 | [`bc38bfc4ce76`](https://github.com/autodevice/swiftclicker/commit/bc38bfc4ce7610a6b9852b8758ca51edaa87fc2b) | 历史来源；实施／验收待逐项核对 |
| [codematrixer/hmdriver2](https://github.com/codematrixer/hmdriver2) | 调研补充 | [`3a7d6c430162`](https://github.com/codematrixer/hmdriver2/commit/3a7d6c43016274c607975bcc9f92a31d0c3248f8) | 历史来源；实施／验收待逐项核对 |
| [danielpaulus/go-ios](https://github.com/danielpaulus/go-ios) | 调研补充 | [`ca2c56d2c294`](https://github.com/danielpaulus/go-ios/commit/ca2c56d2c294ff702cadf4821edd30b069d3a264) | 历史来源；实施／验收待逐项核对 |
| [doronz88/pymobiledevice3](https://github.com/doronz88/pymobiledevice3) | 调研补充 | [`aa202727ca73`](https://github.com/doronz88/pymobiledevice3/commit/aa202727ca73834214d49824190771aca3b12a18) | 历史来源；实施／验收待逐项核对 |
| [facebook/idb](https://github.com/facebook/idb) | 调研补充 | [`2b55c11ed9e1`](https://github.com/facebook/idb/commit/2b55c11ed9e1ccd80de46a76f5b470b6c0d29321) | 接口方案；实施／验收待逐项核对 |
| [Genymobile/scrcpy](https://github.com/Genymobile/scrcpy) | 调研补充 | [`a60891aea193`](https://github.com/Genymobile/scrcpy/commit/a60891aea193d92e7e5c3942700eca63f9d19a5f) | 来源记录；实施／验收待逐项核对 |
| [imoonkey/closepaw](https://github.com/imoonkey/closepaw) | 自主检索 | [`75dae2653f5a`](https://github.com/imoonkey/closepaw/commit/75dae2653f5a6b25d5df51ee7008b0f830de1536) | [执行机制选读：3 份／所列范围](../EXECUTION-MECHANISMS-20261022.md)；新建议未实施，未验收 |
| [mao026/hon-cli](https://github.com/mao026/hon-cli) | 调研补充 | [`ec8a1af07480`](https://github.com/mao026/hon-cli/commit/ec8a1af074800b08eb35dda3aa8697b14cb75f81) | 历史来源；实施／验收待逐项核对 |
| [mrx1203/hmdriver](https://github.com/mrx1203/hmdriver) | 调研补充 | [`1736d4830599`](https://github.com/mrx1203/hmdriver/commit/1736d48305995fa4acd1e6a9a31e42591cb80516) | 历史来源；实施／验收待逐项核对 |
| [openatx/uiautomator2](https://github.com/openatx/uiautomator2) | 调研补充 | [`bad641e7a861`](https://github.com/openatx/uiautomator2/commit/bad641e7a8614836833f11ee9a4e07fec1c151c3) | 接口方案；实施／验收待逐项核对 |
| [openharmony/accessibility](https://github.com/openharmony/accessibility) | 调研补充 | [`3ffbe3513f07`](https://github.com/openharmony/accessibility/commit/3ffbe3513f07cb1df2bd98d74089582dff5eb33a) | 来源记录；实施／验收待逐项核对 |
| [openharmony/developtools_hdc](https://github.com/openharmony/developtools_hdc) | 调研补充 | [`8efffcf2fa2f`](https://github.com/openharmony/developtools_hdc/commit/8efffcf2fa2f5d4f997f2de8eb287432959417c8) | 历史来源；实施／验收待逐项核对 |
| [openharmony/testfwk_arkxtest](https://github.com/openharmony/testfwk_arkxtest) | 调研补充 | [`2663426adad3`](https://github.com/openharmony/testfwk_arkxtest/commit/2663426adad3c9c2cecdb75f0e5d23c852cf82d1) | 来源记录；实施／验收待逐项核对 |
| [openharmony/window_window_manager](https://github.com/openharmony/window_window_manager) | 调研补充 | [`8b0d8fe1b973`](https://github.com/openharmony/window_window_manager/commit/8b0d8fe1b973d865904c942c286b3d2a3b9b08e7) | 来源记录；实施／验收待逐项核对 |
| [OpenMinis/iCTRL](https://github.com/OpenMinis/iCTRL) | 精确链接／名称 | [`874f528759b1`](https://github.com/OpenMinis/iCTRL/commit/874f528759b1b977971a06cc4a3594d169eb77b9) | [执行机制选读：6 份／所列范围](../EXECUTION-MECHANISMS-20261022.md)；新建议未实施，未验收 |
| [RedwindA/ictrl](https://github.com/RedwindA/ictrl)<br>fork：OpenMinis/iCTRL（同源，非独立实现） | 调研补充 | [`9fd0a7cc2081`](https://github.com/RedwindA/ictrl/commit/9fd0a7cc20819a1612f7d62ffbec5989d23f018e) | [fork 身份核实](../EXECUTION-MECHANISMS-20261022.md)；未深读实现 |
| [wix-incubator/DetoxSync](https://github.com/wix-incubator/DetoxSync) | 调研补充 | [`90f993520d80`](https://github.com/wix-incubator/DetoxSync/commit/90f993520d8076ba42c089527d236f8cd86b123b) | 来源记录；实施／验收待逐项核对 |
| [zhihu/appium-harmonyos-driver](https://github.com/zhihu/appium-harmonyos-driver) | 调研补充 | [`025ddf92f040`](https://github.com/zhihu/appium-harmonyos-driver/commit/025ddf92f040d40d300dd73a0febade5a833df68) | 历史来源；实施／验收待逐项核对 |
| [ziguiway/hmnextauto](https://github.com/ziguiway/hmnextauto) | 调研补充 | [`18f2cd59c4c8`](https://github.com/ziguiway/hmnextauto/commit/18f2cd59c4c8ea561c49f2c9f7e99f4cd58cc7e2) | 历史来源；实施／验收待逐项核对 |

## 测试／探索框架

| 项目 | 用户来源 | 最后检查 HEAD | 来源／吸收状态 |
| --- | --- | --- | --- |
| [AirtestProject/Airtest](https://github.com/AirtestProject/Airtest) | 调研补充 | [`d729c631d203`](https://github.com/AirtestProject/Airtest/commit/d729c631d2032521be1e2168a249a2a89d79af2a) | 接口方案；实施／验收待逐项核对 |
| [AirtestProject/Poco](https://github.com/AirtestProject/Poco) | 调研补充 | [`2481259f64c9`](https://github.com/AirtestProject/Poco/commit/2481259f64c9f9fd4c78a611bd57880558144113) | 来源记录；实施／验收待逐项核对 |
| [alipay/SoloPi](https://github.com/alipay/SoloPi) | 调研补充 | [`47d12f490448`](https://github.com/alipay/SoloPi/commit/47d12f4904488b9c4bab5db3b0d164a83df36519) | 历史来源；实施／验收待逐项核对 |
| [bytedance/Fastbot_Android](https://github.com/bytedance/Fastbot_Android) | 调研补充 | [`d057b99115ca`](https://github.com/bytedance/Fastbot_Android/commit/d057b99115caf0c315d2b3bd6950326f3a51045c) | 来源记录；实施／验收待逐项核对 |
| [ecnusse/Kea2](https://github.com/ecnusse/Kea2) | 调研补充 | [`a294f566527a`](https://github.com/ecnusse/Kea2/commit/a294f566527aacf629a0793c53e70fb020824d0e) | 历史来源；实施／验收待逐项核对 |
| [honeynet/droidbot](https://github.com/honeynet/droidbot) | 调研补充 | [`cc4cc93cc539`](https://github.com/honeynet/droidbot/commit/cc4cc93cc53941ccc188c59ef45ab173e2347113) | 来源记录；实施／验收待逐项核对 |
| [hypothesisworks/hypothesis](https://github.com/hypothesisworks/hypothesis) | 调研补充 | [`8735162943b3`](https://github.com/hypothesisworks/hypothesis/commit/8735162943b3416f3dab37360a75961684b1e08a) | 历史来源；实施／验收待逐项核对 |
| [leancodepl/patrol](https://github.com/leancodepl/patrol) | 调研补充 | [`13c176c53c3a`](https://github.com/leancodepl/patrol/commit/13c176c53c3a3832361eb54842b03dbd30748eb9) | 来源记录；实施／验收待逐项核对 |
| [mobile-dev-inc/maestro](https://github.com/mobile-dev-inc/maestro) | 精确链接 | [`6468ea39a993`](https://github.com/mobile-dev-inc/maestro/commit/6468ea39a9930f3ceda2581470f6ea7af8dfe81e) | [执行机制选读：5 份／所列范围](../EXECUTION-MECHANISMS-20261022.md)；新建议未实施，未验收 |
| [schemathesis/schemathesis](https://github.com/schemathesis/schemathesis) | 调研补充 | [`f81ecb2762fb`](https://github.com/schemathesis/schemathesis/commit/f81ecb2762fb6f124ca5647a6744ccb44e0dc682) | 历史来源；实施／验收待逐项核对 |
| [Tencent/GAutomator](https://github.com/Tencent/GAutomator) | 调研补充 | [`2d61ec1487e1`](https://github.com/Tencent/GAutomator/commit/2d61ec1487e1790ea11634e2fd69de6631b16e2b) | 历史来源；实施／验收待逐项核对 |
| [wix/Detox](https://github.com/wix/Detox) | 调研补充 | [`d80a57405142`](https://github.com/wix/Detox/commit/d80a57405142839dfe47ae95de6a191c42c3a7be) | 来源记录；实施／验收待逐项核对 |

## 设备管理／运行基础设施

| 项目 | 用户来源 | 最后检查 HEAD | 来源／吸收状态 |
| --- | --- | --- | --- |
| [DeviceFarmer/stf](https://github.com/DeviceFarmer/stf) | 调研补充 | [`be79c0c9546c`](https://github.com/DeviceFarmer/stf/commit/be79c0c9546ceb2da761c9ff2ada29d68c1f5f23) | 来源记录；实施／验收待逐项核对 |
| [devicelab-dev/maestro-runner](https://github.com/devicelab-dev/maestro-runner) | 调研补充 | [`a83e0f7db625`](https://github.com/devicelab-dev/maestro-runner/commit/a83e0f7db62537bc90ea9daa22501d05f3177b2e) | 历史来源；实施／验收待逐项核对 |
| [firerpa/lamda](https://github.com/firerpa/lamda) | 调研补充 | [`a980a38130ba`](https://github.com/firerpa/lamda/commit/a980a38130ba00711311e509e3009301e8ff705a) | 历史来源；实施／验收待逐项核对 |

## CLI／MCP／作者接口

| 项目 | 用户来源 | 最后检查 HEAD | 来源／吸收状态 |
| --- | --- | --- | --- |
| [appium/appium-mcp](https://github.com/appium/appium-mcp) | 调研补充 | [`85ae0c7702f4`](https://github.com/appium/appium-mcp/commit/85ae0c7702f4f752fa7eeb5f0f329326aee7ff1b) | 接口方案；实施／验收待逐项核对 |
| [autodevice/autodevice-js](https://github.com/autodevice/autodevice-js) | 调研补充 | [`e7dc45dc5fe9`](https://github.com/autodevice/autodevice-js/commit/e7dc45dc5fe998e6e8191262beb9003d40720beb) | 历史来源；实施／验收待逐项核对 |
| [browserbase/stagehand](https://github.com/browserbase/stagehand) | 调研补充 | [`6aec9d16a8f5`](https://github.com/browserbase/stagehand/commit/6aec9d16a8f503d0e81f22b92ff15a01205c4db2) | 来源记录；实施／验收待逐项核对 |
| [callstack/agent-device](https://github.com/callstack/agent-device)<br>别名：callstackincubator/agent-device | 名称 | [`483a130bd2f0`](https://github.com/callstack/agent-device/commit/483a130bd2f006c6c98fafd6ab6241c5fb0fbefd) | [执行机制选读：10 份／所列范围](../EXECUTION-MECHANISMS-20261022.md)；新建议未实施，未验收 |
| [itsmostafa/typesafe-mcp](https://github.com/itsmostafa/typesafe-mcp) | 精确链接 | [`993e068b0b9a`](https://github.com/itsmostafa/typesafe-mcp/commit/993e068b0b9a0790f42a57b9f404bec4a7443aa2) | 版本登记；实施／验收待逐项核对 |
| [jkudish/jev-mcp](https://github.com/jkudish/jev-mcp) | 精确链接 | [`6faa53961ade`](https://github.com/jkudish/jev-mcp/commit/6faa53961ade29edd0a9a2381ce74f84d64540b0) | 版本登记；实施／验收待逐项核对 |
| [microsoft/playwright](https://github.com/microsoft/playwright) | 调研补充 | [`ca7ca36145b8`](https://github.com/microsoft/playwright/commit/ca7ca36145b84183cf423c2a099bd7e9cd8b1cb3) | 来源记录；实施／验收待逐项核对 |
| [microsoft/playwright-mcp](https://github.com/microsoft/playwright-mcp) | 调研补充 | [`ab6d67cbf8b6`](https://github.com/microsoft/playwright-mcp/commit/ab6d67cbf8b619338f096980806fdbe29432cc4d) | 接口方案；实施／验收待逐项核对 |
| [mobile-next/mobile-mcp](https://github.com/mobile-next/mobile-mcp) | 精确链接／名称 | [`c659f8ee3487`](https://github.com/mobile-next/mobile-mcp/commit/c659f8ee34873a832adea7daca9c69172d887e70) | [执行机制选读：2 份／所列范围](../EXECUTION-MECHANISMS-20261022.md)；新建议未实施，未验收 |
| [mobile-next/mobilecli](https://github.com/mobile-next/mobilecli) | 精确链接／名称 | [`31e0f7d1ba4d`](https://github.com/mobile-next/mobilecli/commit/31e0f7d1ba4d088d945c35aabc90ea8d2a34345c) | [执行机制选读：3 份／所列范围](../EXECUTION-MECHANISMS-20261022.md)；新建议未实施，未验收 |
| [mobile-next/mobilewright](https://github.com/mobile-next/mobilewright) | 精确链接／名称 | [`9f5db7b0a9a8`](https://github.com/mobile-next/mobilewright/commit/9f5db7b0a9a84b505b493d96c1d7d84fd0da1d3d) | 接口方案；实施／验收待逐项核对 |

## 智能测试／Agent／工作流参考

| 项目 | 用户来源 | 最后检查 HEAD | 来源／吸收状态 |
| --- | --- | --- | --- |
| [0xNatoshi/jev-codex-router](https://github.com/0xNatoshi/jev-codex-router) | 精确链接 | [`8701ef788aa8`](https://github.com/0xNatoshi/jev-codex-router/commit/8701ef788aa8cb0948f299538747fb01029d32b8) | 版本登记；实施／验收待逐项核对 |
| [babelcloud/android_world_benchmark](https://github.com/babelcloud/android_world_benchmark) | 调研补充 | [`f788f4eb3cb9`](https://github.com/babelcloud/android_world_benchmark/commit/f788f4eb3cb91213b532112c9874e7d1d7eb796a) | 历史来源；实施／验收待逐项核对 |
| [babelcloud/gbox](https://github.com/babelcloud/gbox) | 调研补充 | [`2e83ee895086`](https://github.com/babelcloud/gbox/commit/2e83ee895086c285ab4957ae8531bb6532935a85) | 历史来源；实施／验收待逐项核对 |
| [bluechips-zhao/DITING](https://github.com/bluechips-zhao/DITING) | 精确链接／名称 | [`f12b9c956005`](https://github.com/bluechips-zhao/DITING/commit/f12b9c956005605ce2203c3dbe3670897d13d8c4) | 来源记录；实施／验收待逐项核对 |
| [bytedance/UI-TARS](https://github.com/bytedance/UI-TARS) | 调研补充 | [`582f3a7ea5d2`](https://github.com/bytedance/UI-TARS/commit/582f3a7ea5d285ee8ed9e2e84048d1ab01453c49) | 历史来源；实施／验收待逐项核对 |
| [bytedance/UI-TARS-desktop](https://github.com/bytedance/UI-TARS-desktop) | 调研补充 | [`3ac2cb8d946d`](https://github.com/bytedance/UI-TARS-desktop/commit/3ac2cb8d946d78d5ff92ad17b318eaafa18c178c) | 来源记录；实施／验收待逐项核对 |
| [danielealbano/android-remote-control-mcp](https://github.com/danielealbano/android-remote-control-mcp) | 调研补充 | [`379ba1870e8d`](https://github.com/danielealbano/android-remote-control-mcp/commit/379ba1870e8d004ab363b303e67f32319ada4f3a) | 历史来源；实施／验收待逐项核对 |
| [devagrawal09/jev-review](https://github.com/devagrawal09/jev-review) | 精确链接 | [`31f89602797f`](https://github.com/devagrawal09/jev-review/commit/31f89602797fb7bea007f8a480bf368bf564954e) | 版本登记；实施／验收待逐项核对 |
| [droid-ash/finalrun-agent](https://github.com/droid-ash/finalrun-agent) | 调研补充 | [`6cdcae797833`](https://github.com/droid-ash/finalrun-agent/commit/6cdcae797833a953964c01d5a19ec7453f1d1c72) | 历史来源；实施／验收待逐项核对 |
| [droidrun/mobile-jev](https://github.com/droidrun/mobile-jev) | 精确链接 | [`395fc222beac`](https://github.com/droidrun/mobile-jev/commit/395fc222beac4f059f9a0beb337d114a2b066e99) | 历史来源；实施／验收待逐项核对 |
| [droidrun/mobilerun](https://github.com/droidrun/mobilerun)<br>别名：droidrun/droidrun | 精确链接／名称 | [`301856138c6e`](https://github.com/droidrun/mobilerun/commit/301856138c6edeb2ae692bfab85b279ace520e59) | [执行机制选读：3 份／所列范围](../EXECUTION-MECHANISMS-20261022.md)；新建议未实施，未验收 |
| [droidrun/mobilerun-portal](https://github.com/droidrun/mobilerun-portal) | 调研补充 | [`da4e384d10f9`](https://github.com/droidrun/mobilerun-portal/commit/da4e384d10f9d6bfa26f8f0c7b653f7eae34caaf) | [执行机制选读：2 份／所列范围](../EXECUTION-MECHANISMS-20261022.md)；新建议未实施，未验收 |
| [edgecasehuman/droidsight](https://github.com/edgecasehuman/droidsight) | 调研补充 | [`acc44d942b4d`](https://github.com/edgecasehuman/droidsight/commit/acc44d942b4d679d8e5c49ea439b5c8c06868e99) | 历史来源；实施／验收待逐项核对 |
| [ellipsis-dev/blink](https://github.com/ellipsis-dev/blink) | 精确链接 | [`a621ede75649`](https://github.com/ellipsis-dev/blink/commit/a621ede75649303a933828c18c27ad800bb43ef0) | 版本登记；实施／验收待逐项核对 |
| [Fox-Islam/android-agent](https://github.com/Fox-Islam/android-agent) | 自主检索 | [`178423903409`](https://github.com/Fox-Islam/android-agent/commit/178423903409b8310eeb2d8017526a3b74f363a5) | [执行机制选读：4 份／所列范围](../EXECUTION-MECHANISMS-20261022.md)；新建议未实施，未验收 |
| [google-research/android_world](https://github.com/google-research/android_world) | 调研补充 | [`f8e78c0ab0bb`](https://github.com/google-research/android_world/commit/f8e78c0ab0bb8b5daa681afd0296ed0193a98f1f) | [执行机制选读：2 份／所列范围](../EXECUTION-MECHANISMS-20261022.md)；新建议未实施，未验收 |
| [google/Accessibility-Test-Framework-for-Android](https://github.com/google/Accessibility-Test-Framework-for-Android) | 调研补充 | [`c65cab02b2a8`](https://github.com/google/Accessibility-Test-Framework-for-Android/commit/c65cab02b2a845c29c3da100d6adefd345a144e3) | 历史来源；实施／验收待逐项核对 |
| [google/artemis](https://github.com/google/artemis) | 精确链接／名称 | [`351ca8422f7b`](https://github.com/google/artemis/commit/351ca8422f7b5b54e80a9c1ce03a222e02415b6b) | [执行机制选读：9 份／所列范围](../EXECUTION-MECHANISMS-20261022.md)；新建议未实施，未验收 |
| [heyjunpenn/awesome-jev](https://github.com/heyjunpenn/awesome-jev) | 精确链接 | [`119d8cf59d7f`](https://github.com/heyjunpenn/awesome-jev/commit/119d8cf59d7faf059b4e09c12db2039f1d84ad61) | 版本登记；实施／验收待逐项核对 |
| [HuolalaTech/hadice](https://github.com/HuolalaTech/hadice) | 精确链接 | [`c81d1bfb5929`](https://github.com/HuolalaTech/hadice/commit/c81d1bfb59292c1fcc34ba06958db380c1ef2ea1) | 来源记录；实施／验收待逐项核对 |
| [IPADS-SAI/MobiAgent](https://github.com/IPADS-SAI/MobiAgent) | 精确链接 | [`4ee794021bb3`](https://github.com/IPADS-SAI/MobiAgent/commit/4ee794021bb34a8de4d00c52ca8fa6f0065a45ff) | 历史来源；实施／验收待逐项核对 |
| [jerryjliu/docjev](https://github.com/jerryjliu/docjev) | 精确链接 | [`c7abe276a970`](https://github.com/jerryjliu/docjev/commit/c7abe276a970605feb9cb8b27513365b6c10726e) | 版本登记；实施／验收待逐项核对 |
| [leeguooooo/iphone-use](https://github.com/leeguooooo/iphone-use) | 精确链接／名称 | [`642f5255959e`](https://github.com/leeguooooo/iphone-use/commit/642f5255959e6050e288167ee15791efb87ace68) | 接口方案；实施／验收待逐项核对 |
| [lycorp-jp/sim-use](https://github.com/lycorp-jp/sim-use) | 调研补充 | [`c02295edfd2f`](https://github.com/lycorp-jp/sim-use/commit/c02295edfd2f442249b869096dda3dc7bfcd308d) | 历史来源；实施／验收待逐项核对 |
| [MadeAgents/mobile-use](https://github.com/MadeAgents/mobile-use) | 调研补充 | [`babec07fd0e5`](https://github.com/MadeAgents/mobile-use/commit/babec07fd0e5faa7e7bcc7d3d0ee2320f6b83347) | 来源记录；实施／验收待逐项核对 |
| [minitap-ai/mobile-use](https://github.com/minitap-ai/mobile-use) | 精确链接 | [`88daffb20281`](https://github.com/minitap-ai/mobile-use/commit/88daffb20281e0f0a4bb5c5049005c078f63cad6) | 历史来源；实施／验收待逐项核对 |
| [modstart-lib/linkandroid](https://github.com/modstart-lib/linkandroid) | 精确链接 | [`b57ffba4ed5a`](https://github.com/modstart-lib/linkandroid/commit/b57ffba4ed5a0e7d99b3b77594fa6ce0e4b24e06) | 来源记录；实施／验收待逐项核对 |
| [nano-muse/nanoMuse](https://github.com/nano-muse/nanoMuse) | 精确链接 | [`d72659e702ef`](https://github.com/nano-muse/nanoMuse/commit/d72659e702ef9bd4a3bf911e927615ab51632236) | 来源记录；实施／验收待逐项核对 |
| [qkal/Canny](https://github.com/qkal/Canny) | 精确链接 | [`f2c5e5377944`](https://github.com/qkal/Canny/commit/f2c5e53779445d60dc4a09d2dbced2308fccb820) | 版本登记；实施／验收待逐项核对 |
| [ShawnPana/phone-harness](https://github.com/ShawnPana/phone-harness) | 精确链接 | [`840d2966c3b5`](https://github.com/ShawnPana/phone-harness/commit/840d2966c3b551710be6cb7fb6a060e84bb7554c) | 历史来源；实施／验收待逐项核对 |
| [sheng1111/MobileAgent](https://github.com/sheng1111/MobileAgent) | 调研补充 | [`97505750f6f6`](https://github.com/sheng1111/MobileAgent/commit/97505750f6f6b5547c172ff81c7e0ae97fc30154) | [执行机制选读：2 份／所列范围](../EXECUTION-MECHANISMS-20261022.md)；新建议未实施，未验收 |
| [simular-ai/Agent-S](https://github.com/simular-ai/Agent-S) | 调研补充 | [`0fff0e634869`](https://github.com/simular-ai/Agent-S/commit/0fff0e634869dab72027435b4586e62300185d41) | 来源记录；实施／验收待逐项核对 |
| [software-mansion/argent](https://github.com/software-mansion/argent) | 调研补充 | [`0b6d95f5fe4b`](https://github.com/software-mansion/argent/commit/0b6d95f5fe4bad9cbc5a2abd1eb6a3590a424dbb) | 历史来源；实施／验收待逐项核对 |
| [takahirom/arbigent](https://github.com/takahirom/arbigent) | 调研补充 | [`f28f63d32bb5`](https://github.com/takahirom/arbigent/commit/f28f63d32bb5b1aa5482b26b7cc60e8f89cdd5c8) | 历史来源；实施／验收待逐项核对 |
| [TencentQQGYLab/AppAgent](https://github.com/TencentQQGYLab/AppAgent) | 精确链接 | [`2c1900422caf`](https://github.com/TencentQQGYLab/AppAgent/commit/2c1900422caf6f9e94e96d5dd984b530e5a5fbf8) | 来源记录；实施／验收待逐项核对 |
| [tester-army/e2e](https://github.com/tester-army/e2e) | 精确链接 | [`72abdddd961e`](https://github.com/tester-army/e2e/commit/72abdddd961e2e3a7d24c973eeb2783bea43ee47) | 历史来源；实施／验收待逐项核对 |
| [TianyuCodings/JevHarness](https://github.com/TianyuCodings/JevHarness) | 精确链接 | [`d7676033c34c`](https://github.com/TianyuCodings/JevHarness/commit/d7676033c34c0e5636829b769d3641a2e61580f1) | 版本登记；实施／验收待逐项核对 |
| [vostride/agent-qa](https://github.com/vostride/agent-qa) | 调研补充 | [`22636e183bb4`](https://github.com/vostride/agent-qa/commit/22636e183bb4ee4528bf90db676837369a498e8f) | 历史来源；实施／验收待逐项核对 |
| [web-infra-dev/midscene](https://github.com/web-infra-dev/midscene) | 调研补充 | [`049af95f2fc1`](https://github.com/web-infra-dev/midscene/commit/049af95f2fc10c25a4ac404fe79c4715bd036451) | 接口方案；实施／验收待逐项核对 |
| [wuyoscar/jev-skill](https://github.com/wuyoscar/jev-skill) | 精确链接 | [`86b19a2c9856`](https://github.com/wuyoscar/jev-skill/commit/86b19a2c9856cc908ad29b5cf02ff1c4e7323c09) | 版本登记；实施／验收待逐项核对 |
| [X-PLUG/MobileAgent](https://github.com/X-PLUG/MobileAgent) | 精确链接 | [`11cea575561f`](https://github.com/X-PLUG/MobileAgent/commit/11cea575561fb7800b5fb6b6cafa56f7a91de11f) | 来源记录；实施／验收待逐项核对 |
| [xinwang-nwpu/jev-mobile](https://github.com/xinwang-nwpu/jev-mobile) | 精确链接 | [`679a90a955d7`](https://github.com/xinwang-nwpu/jev-mobile/commit/679a90a955d72e6f11bbfcc2d17bb39185c536f4) | 历史来源；实施／验收待逐项核对 |
| [zai-org/Open-AutoGLM](https://github.com/zai-org/Open-AutoGLM) | 调研补充 | [`86f55382982f`](https://github.com/zai-org/Open-AutoGLM/commit/86f55382982fb054e8fc98ca80609dff8a2cdc3c) | 来源记录；实施／验收待逐项核对 |
| [zhongerxin/iPhone-use](https://github.com/zhongerxin/iPhone-use) | 精确链接／名称 | [`80006885df81`](https://github.com/zhongerxin/iPhone-use/commit/80006885df81531ce7a874b3b0df65980e25e59b) | 来源记录；实施／验收待逐项核对 |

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

- 上次读过的提交 → 新 HEAD；列出相关提交和关键路径，记录检查时间。
- 对 Vilox 的具体收益、风险与采用判断；相似功能不等于可直接复制。
- 若实施，关联实际源文件、最终差异与针对性验证；若暂不实施，写清理由。
- 保留原问题与旧回执；新通过不能覆盖原未知结果，构建不能代替设备／模型／性能验收。
