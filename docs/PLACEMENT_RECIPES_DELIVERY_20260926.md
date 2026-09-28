# 新增 14 个广告位范围的数据构造

本轮补的是可调用的数据构造、字段变体和运行时保护，不是把目录状态改成“通过”。原有天马、框下、Story 主流之外的 14 项现在都有数据入口；各入口仍有明确边界。

| 范围 | 已实现的载体 | 尚不能据此宣称 |
| --- | --- | --- |
| 开屏、TopView | list/show 配对，普通类型 0/旧类型 1 与 TopView 4，图片/视频素材，显式订单 ID 和秒级窗口 | 素材下载、缓存、频控、冷启已验收；不含所有实时/banner 形态 |
| 暂停广告 | ads.list，正确设置 PAUSE_TYPE_ADS，保留 bar | 所有播放状态和视频模块已通过 |
| 结束页 | half.ads 与 END_CM_HALF；relates 须为空 | 全部结束页形态已覆盖 |
| 搜索 | cm.jsonStr；按 goto 选择真实 FeedAdInfo 分支，同步外层 goto/linktype | 所有搜索卡型已通过；未知路由/缺少匹配分支不猜测 |
| 热门 | smallCoverV5 空位转 smallCoverV5Ad；Base64 JSON extra 解码、变体、重编码，渲染类型 95 | 所有热门卡型、平台已通过 |
| 动态 | 单个完整 dynamicList.list 卡及 extend.sourceContent | 转发内嵌广告链已适配 |
| 评论 | MainList 顶层 cm.sourceContent | 商品预取、商品卡等其他评论商业能力已适配 |
| 个人空间 | ad_source_content_v2，保留空间其他成员 | 所有橱窗、平台和历史计费事件已确认 |
| PGC | 已有 result.modules[].items[].source_content | 能凭空创建任意模块 |
| Story 优选、子卡 | 主流中的对应模块，独立变体；修复原先嵌套 ad_info 补丁被错误拦截的问题 | cart 服务、所有旅程与展点已验收 |
| 播放页弹幕 | 已观察到的 UGC /x/v2/dm/ad，绑定 aid、oid(cid)、type=1 | 自动打开 View hasDanmu/cid 门控，或证明时间窗曝光 |
| 直播 Tab | 已捕获的 banner_v1 卡位；完整 banner 载体和广告内容 | Android 渲染映射、房间/adstock 等跨接口链路已验收 |

## 具体变化

- 新增 scenario.placement / mtest_placement_fixture，scenario.splash / mtest_splash_fixture，并接入任务权限、原始抓包重读、用例归属、独立场景保存和现有编码入口。
- PB 基准不再只认识播放页 View；新增端点仍必须有匹配描述符、完整请求/响应及实测筛选字段。缺字段会明确拒绝，不猜默认分页、视频或账号身份。
- assert_unset 在实际响应修改前检查占用情况；不以 PB 普通标量默认值证明缺失。失败不会覆盖已有广告。专用开屏库存是显式 list/show 配对，不借此修改频控策略或清除 App 数据。
- 不替换整份网关响应；仅改声明的广告载体/字段，载体之外的数据及 PB 未知字段保留。完整卡位替换不保证该被替换卡内部旧字段保留。
- 素材目录支持新范围。搜索内层 JSON 被转换为明确的 PB 载体并保留来源 hash；空 jsonStr 模板和缺广告身份的空间模板不会冒充可用素材。大整数保持原值。
- 热门 extra 是 Base64 包装的 JSON 字节，不是普通对象或随意猜测的加密文本。其渲染 card_type 与计费 cardType 分开保留。
- 路由耦合字段和运行时标记字段不会静默吞掉用户变体：应走专用参数的改动会明确拒绝错误入口。
- 目录展示“部分定向注入”和“有通过运行”两套计数；新增数据能力当前限定 Android。iOS 筛选不会把 Android 适配算成可用。

## 源码和证据范围

使用既有 OOPS 查询入口定位源码，没有建立第二套知识索引。MTest 的 placement-contracts 是执行时端点/字段契约，不承担知识检索。

KNTR 本地 master：8c54830c96548202005ae7f21868e452532f124c，当时落后 origin/master 1094 个提交；没有宣称这是最新端代码。依据包括 AdPausedPageApi、BrpcSearchResultConverter、SearchAdItem.getAdInfoByGoto、AdSearchGoto、KAdInfoWrapper、AdHotTopicDataConverterProvider、SplashApiService/SplashOrder/SplashShowStrategy、VideoAdDanmakuApiService，以及对应静态测试数据。知了索引 outline 请求返回 EOF，本轮没有宣称完成在线知识核对。

旧 gradation_air 只读取数据和测试定义，没有执行其 pytest/Appium，也未成为运行依赖。原素材文件没有修改。

## 实际检查

- Node：212 项通过、1 项跳过，共 213 项。覆盖 14 个构造入口、作用域/归属、旧素材格式、变体耦合、占用保护、订单/时间窗与精度。
- Go 网络测试通过；显式传入本地真实 descriptor 执行了 TestPlacementPinnedDescriptor，暂停与结束半屏编码/注入/解码成功，64 位 ID 与未知字段保留，重复覆盖被拒绝。其他 PB 端点没有冒充已经用该 View 快照做了完整真实描述符验证。
- 14/14 类实际旧广告素材通过离线构造兼容检查。网关空位包络是模拟的，未激活网络规则，不是 14 条真机业务通过。结果：/tmp/mtest-product-completion/placement-real-fixtures-final.json。
- 类型检查、构建、打包和 git diff --check 通过；父任务检查实际代码及上下游，并按真实样本暴露的问题修复。
- 打开确切候选包，在独立工作空间核对目录：17 项具备部分数据能力、0 项有通过运行；iOS 过滤后数据能力计数为 0。候选窗口已关闭，原用户工作空间未迁移。

候选包：releases/placement-recipes-20260926/mac-arm64/MTest.app。

全量真机业务回归、上述范围外的卡型/旅程、iOS/Harmony，以及完整产品验收仍未完成。没有 95% 自动化或 Artemis 基准成功率结论。Git 未提交、未推送。
