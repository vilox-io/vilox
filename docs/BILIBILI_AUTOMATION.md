# 哔哩哔哩广告自动化

## 业务范围

Vela 的当前业务 profile 固定为 `bilibili`。测试方案必须描述广告位、触发条件、固定预期和所需证据。代码现状、历史样本或模型推断不能替代产品预期。

## Fixture 流程

1. 从本次完整抓包中选择成功响应作为 baseline。
2. gRPC/PB baseline 必须绑定 descriptor hash 与实测请求身份；JSON baseline 保留原始数字精度。
3. 从配置的 fixture 目录读取广告素材，记录文件 SHA256 和字段消费依据。
4. 通过 placement recipe 生成新 Scenario；场景显式绑定 case IDs。
5. 运行时只激活这一个 Scenario。不存在自动 fallback，也不会编辑旧场景。
6. 必需 Mock 未命中时用例 blocked；网络不完整时 verdict 为 inconclusive。

当前 recipe 覆盖播放页框下、暂停/结束页、评论、动态、搜索、热门、Story、天马、视频弹幕、直播 Tab、个人空间、PGC 和开屏/TopView 等已实现广告位。具体平台数据合同以代码中的 `placement-contracts.ts` 为准；当前自动网络注入只在 Android 验证。

## 判定

UI 检查使用语义树与当前 App 身份。网络检查要求完整观察窗。PB 缺失字段不会仅凭 JSON 键缺失判定，因为 presence 和默认值需要 descriptor。

Android H5 用例可显式执行 WebView `list → inspect → click/fill` 步骤。方案冻结 target URL、CSS selector 和 expected URL，运行时只接受该 URL 唯一对应的调试 target ID；页面、Frame、Shadow Root 或目标变化会停止，变更结果未知时不重放。iOS/Harmony 不会回退到这个通道。

View 广告曝光通过以下身份关联：`aid + creativeId + requestId + sourceId + resourceId`。天马曝光使用 Vela 注入 marker 与对应 rule ID。wise 上传必须出现在广告响应之后、完整解码并获得成功业务应答。Mock 命中、页面出现广告或单个 wise 请求都不能单独证明整条广告链通过。

视觉检查默认 inconclusive，直到有独立视觉审核或明确的像素比较合同。日志为空也不能证明事件没有发生。

## 三端业务验收

三端使用同一组用例标题、前置条件、步骤和期望；平台差异写进各自计划，不在 Driver 中隐藏。Android 可同时验收 UI、Mock、请求和展点；iOS/Harmony 当前先验收 UI 与业务状态。缺少相应网络证据的检查保持 unsupported/inconclusive。

每个平台先跑 Vela Demo 的 Provider 合同，再安装对应的哔哩哔哩 Debug 包跑真实业务。报告必须记录设备 ID、系统版本、包身份、Scenario、EvidenceBundle 和清理结果。
