# 历史研究摘录：MTest广告专用测试体系-基于KNTR本地master的设计决策-2026-09-23

本文件保留原日期的源码观察、实测或来源。原提案的“采用/推荐”只表示当时研究判断，不是当前实施义务。现行方向只见 [产品方案](../../../PRODUCT-PLAN.md) 与 [落实清单](../../../IMPLEMENTATION-MATRIX.md)。未重跑这些历史实验。

原文 SHA-256：6d0627cb4343a73e2767f4b317f2a933b1a0b0efc168ebc894c1f1db5a7985b4。

## 分析范围与证据限制

- 用户指定的本地 master：`8c54830c96548202005ae7f21868e452532f124c`，提交日期 2026-09-21，工作区检查为干净。
- 比本地已记录的 origin/master 落后 1094 个提交；没有 fetch/pull 或换分支。结论不冒充最新线上版本。
- 重点追踪 Android 天马上游、播放页框下宿主、共享 KMP 数据和曝光；iOS 只核对了框下模型的有限边界。不能推断三端行为相同。
- 仓库通过 Bazel module 引用 bapis，MODULE.bazel:351 指定 commit `abf30c9cfb9b8c931e32273465b26c472af0efc9`；本地没有旧式根目录 bapis/。本次没有拉取或构建这个协议依赖，也没有启用在线 BSR。
- 本轮无可调用的知了/Minions 工具，业务文章的最新规范未读取。仓库 `.knowledge/routes.json` 仅用于定位源代码，未当作业务标准。
- “每个场景、每个功能用了所有哪些字段”的完整清单尚未建立；下面给出已追踪的实例和应如何系统建立清单，不能把两条样例链称为全量完成。


## 1. 为什么只按 HTTP / gRPC 或只按 AdInfo 不成立

已核实至少四种边界：

| 实际形式 | 当前源码路径 | 对 Mock 的要求 |
|---|---|---|
| HTTP JSON 的网关 item + ad_info | FeedAdInfo / FeedExtra；AdPegasusData；AdPegasusParser | 保留外层卡片结构与宿主参数，不能只替换 ad_info |
| 广告 SourceContent PB → 显式 DTO 转换 | AdInfoExt.kt:47，AdMossHelper.kt:820 | 跟踪转换、默认值、presence 和平台差异 |
| 通用卡片 PB 内 extra bytes 存 JSON | KAdInfoWrapper.kt:10，末尾 decodeJsonExtra | 外层按 PB 编码，内部还需正确 JSON；不是一个扁平 PB 字段树 |
| 直接持有/消费生成 PB 及包装器 | AdPausedPageApi.kt:48、KSourceContentWrapper.kt:21 | 不强行假设所有字段都会转成同一 AdInfo DTO；桥接与生成模型也是有效消费路径 |

另外，SourceContent 常包在 `google.protobuf.Any` 中：AdMossHelper.kt:754 显式 unpack。框下 `cmUnderPlayer` 则解出另一个 `Tab2ExtraDto`，不能把它也当作 SourceContentDto。

生成的 Android/KMP/iOS 模型反映协议结构；真正的业务行为还受手写映射和消费逻辑影响。MTest 要绑定协议版本及目标平台的生成规则，不修改生成文件，也不认为“JSON 转 PB 成功”就证明 App 能正确消费。


## 2. 已找到的外层字段依赖

### 天马

- ApiService.kt:42 声明 GET `/x/v2/feed/index`。
- AdPegasusData.kt:54 起分别承载网关 `card_type`、`card_goto`、`goto`、`param`、`args`、`ad_info` 等；外层与广告内层不是同一对象。
- AdPegasusParser.kt:48 起先把外层 cardType 解析成 AdMode；失败会拒绝卡片。随后检查 adInfo、支持的 viewType、视频素材等，再将外层 cardType 写入 outerCardStyle。
- AdPegasusDataExt.kt:65 的渲染 adCardType 来自 `adInfo.extra.card.cardType`；`CM_SINGLE_V1`、`CM_V2` 等外层模式参与渲染选择，不能把几个不同层次的 card_type 都写成数字 3。
- AdExposePlugin.kt:100 起，从网关卡片外层读取 `param`、`args.upId`、`args.rid`、`args.tid`，加入曝光 ExtraParams。另依赖广告 isAdLoc、列表可见范围、顶部/底部裁剪、闪屏可见状态与配置开关。

因此，天马场景至少有“网关卡片路由字段、广告渲染字段、宿主上下文字段、曝光身份字段、素材字段、运行状态”六类输入。

### 播放页框下

- DetailAdService.kt:324 起区分 cmHalfPanel、cmUnderPlayer 与 sourceContentList 等分支。
- 同文件 :342 起，轮播间隔来自 adControl 配置，缺失时使用视频 duration 推导；另向框下传入 sourceContentItemList、avState、upperLiveInfo。
- AdMossHelper.kt:788 起，`SourceContentItem.av` 的统计文本、图标和 aid 转成 `SourceContent.Stat`，再附在广告对象上。这是从广告内容之外获取展示依赖的直接例子。
- MallHolderStyle5Kntr.kt:164 用宿主 mAvId 构造 reportable，:203 起传入 exposureEnabled、showUrls、show1sUrls；这些不都等于网关广告 JSON 的直接字段。
- iOS BBAdUgcUnderVideoModel.h 明确同时持有 sourceContent、statModel、liveModel、paramsGetter 等。仅凭共用一个广告协议，不能假设 iOS 可省略宿主上下文。

因此，Mock 数据单位应是“能使该广告位真实工作的网关场景”，不是单独抽出来的一段广告 JSON。


## 4. 曝光规则必须属于具体场景和生命周期

天马当前 Android 链路：AdExposePlugin → AdReportHelper.scrollIdleV2 → ExposeTask.reportExposeV2。通过可见性和场景条件后先 exposeAll，再排定 1000ms 后的 strictExposeAll；滚动会调用清理逻辑。AB 配置、遮挡与列表状态仍可能决定是否触发，不是“截到卡片就曝光”。

框下当前共享 Style5 相关链路：UnderPlayerReport.kt:23 创建曝光项，至少 1 像素可见、Duration.ZERO、take(1)；reportExposure 同一个回调里调用 fee.exposed 和 fee.strictExposed。show1sUrls 非空才另外创建 1 秒的 MMA 监测项。AdUnderPlayerCardScaffold 的 bindKey/remember/key 决定状态重建与曝光项生命期，宿主 exposureEnabled 还控制启用。

这两种行为没有被本次判断为谁对谁错，但足以证明**不能在 MTest 全局硬编码 strict_show=显示1秒**。当前代码说明“现在怎么做”，最新业务标准仍需需求或认可 case；二者矛盾时应报告差异，不能把代码自动当正确答案。

每份曝光 case 应固定：对象身份、可见性条件、开始/结束时间锚点、预期事件、次数、去重范围、允许上传延迟和退出/重进后的重置条件。区分 App 事件产生时刻与网络批次到达时刻。截图只能证明采样时刻可见，不能独自证明连续时长或完全无遮挡。
