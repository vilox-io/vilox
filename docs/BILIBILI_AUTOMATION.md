# `@vela/profile-bilibili`

## 业务边界

Bilibili 是 Vela 的可选第一方业务 Profile，不是 Wright 或 Network 核心的一部分。项目只有显式选择 `profileId: "bilibili"` 后，才会获得广告位、Fixture、Bilibili 协议扩展和广告业务判定。没有 `profileId` 的项目直接使用 Wright Core，并拒绝这些业务数据与检查。

TypeScript 实现位于 `packages/profile-bilibili/`，Go 协议实现位于 `network/providers/bilibili/`。Product 组合层在该可选包已安装时注册它；Wright 与 Network Core 不导入 Bilibili。

## Profile 提供的能力

- 广告位目录、数据合同和 Scenario recipe；
- 从完整抓包生成只读 Baseline；
- 读取并记录 Fixture 文件哈希与字段来源；
- 冻结本地 bapis descriptor snapshot；
- Bilibili metadata Header 解码；
- wise/mobile 事件 ACK、View Guard、Feed/Story 注入；
- View 与 Feed 广告身份到 wise 上传的关联；
- `bilibili.view_ad_exposure` 与 `bilibili.feed_ad_exposure` verdict。

普通 UI、前台、网络数量、字段和 Mock 命中检查继续使用 Wright 通用合同。

## Fixture 流程

1. 从本次完整抓包中选择成功响应作为 Baseline。
2. gRPC/PB Baseline 必须绑定 descriptor hash 与实测请求身份；JSON 保留无损数字。
3. 从项目配置的 Fixture root 读取素材并记录 SHA256。
4. Placement recipe 生成不可变 Scenario，显式绑定 case IDs。
5. Wright 校验 Project/Profile/Case/Scenario，Network 再按 `profileId` 校验业务协议扩展。
6. 运行时只激活选中的 Scenario。必需 Mock 未命中为 blocked；网络或 TLS 证据不完整为 inconclusive。

当前 recipe 覆盖代码中已声明的播放页框下、暂停/结束页、评论、动态、搜索、热门、Story、天马、视频弹幕、直播 Tab、个人空间、PGC、开屏与 TopView 等广告位。具体合同以 `placement-contracts.ts` 和 `placement-recipes.ts` 为准。

## 协议与素材输入

安装 Vela 不需要其他内部工具或旧测试工程。JSON 流量与通用 UI 测试无需 bapis。
PB 测试由项目明确指定 `.pb` descriptor 或 `.proto`/`vela-proto-source` manifest。
`protocol.local-bapis` 是可选的开发导入：输入为 `{projectId, sourceRoot}`，其中
`sourceRoot` 必须指向一个干净的 bapis 源码仓库根目录。Vela 导出指定 Git 提交、
拒绝链接到外部文件的源码，使用包内 Network/protocompile 编译器冻结全部传递依赖
和动态 Any 类型，再按 descriptor SHA-256 保存。无需外部 protoc 或 Python PB 模块。

Fixture 只读取项目显式配置的 `fixtureRoots`；这些目录可保存用户提供的 JSON 样本，
默认不寻找其他工具、其他工程或它们的安装目录。

## 业务判定

View 曝光使用 `aid + creativeId + requestId + sourceId + resourceId` 关联广告响应和后续 wise 上传。Feed 曝光使用本次注入 marker、rule ID 与广告身份关联。wise 请求必须在广告响应后出现、完整解码并获得成功业务应答。

以下事实都不能单独证明广告链通过：

- Mock 命中；
- 页面出现广告；
- 只捕获一个 wise 请求；
- 网络中没有看到失败事件；
- 模型认为流程已完成。

相关 host 出现 TLS 拦截失败、流量归档丢失、请求/响应不完整、身份不唯一或 descriptor 不匹配时，Profile 返回 inconclusive 或 blocked，不把缺失证据当作零事件。

## 三端业务验收

三端共享用例目标和预期，平台差异写入各自计划。Android 当前可验收 UI、Mock、PB/JSON 和展点；iOS/HarmonyOS 当前验收 UI 与可观察业务状态，依赖网络的检查保持 unsupported 或 inconclusive。

每个平台先运行 `dev.vela.demo` 验证 Device 合同，再运行对应 Bilibili Debug 包验证真实业务。报告必须记录设备 ID、系统版本、包身份、Scenario、EvidenceBundle 和清理状态。
