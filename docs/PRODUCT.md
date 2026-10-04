# Vela 产品设计

## 产品目标

Vela 服务哔哩哔哩广告研发和测试。用户提供验证目标、已有用例或需求材料，Vela 生成并冻结可执行方案，在明确选择的设备和 App 包上执行，保留设备、网络和判定证据，最后输出可比较的报告。

产品不维护通用移动自动化市场、知识库、任务编排平台或旧协议兼容层。需求分析、设备验证、广告数据构造和报告是同一产品中的四个阶段。

## 核心对象

| 对象 | 作用 |
| --- | --- |
| `TestRequest` | 用户目标、限制和需求来源 |
| `TestPlan` | 已复核的用例、步骤与固定预期 |
| `RunSpec` | 一次运行的方案、设备、App、场景和预算 |
| `RunAttempt` | 实际执行状态、用例结果和清理结果 |
| `EvidenceBundle` | 观察、动作回执、网络流与文件证据 |
| `TestReport` | 最终 verdict、各用例结果和回归变化 |

任何 `preconditions` 或 `unresolved` 未解决的用例都保持 blocked。模型只能生成候选方案，不能改变运行中的预期，也不能直接写通过结论。

## 三端能力

| 能力 | Android | iOS | HarmonyOS |
| --- | --- | --- | --- |
| UI 树、截图、语义动作 | Vela Helper / 系统能力 | WDA / XCTest | HDC / 官方 UiTest |
| 真机 | 支持 | 支持，需本机签名 WDA | 支持 |
| 模拟器 | 支持 | 支持 | 支持 |
| App 身份核对 | APK/PackageManager | Simulator 完整；真机安装清单 | BundleManager |
| 网络与 Mock | 支持 | 尚未接入 | 尚未接入 |
| 视频 | 支持 | Simulator 支持，真机未启用 | 尚未启用 |

不支持的证据会标成 `unsupported` 或 `inconclusive`，不会切换到另一个平台或 Driver 来制造通过。

## 工作台

桌面工作台只保留四个主页面：总览、测试方案、执行中心、证据报告。项目配置确定 App ID、平台、源码和可选模型；测试方案冻结后才能运行。运行必须选择一个在线设备，场景与网络采集显式绑定。

测试方案页既可导入含明确用例的 JSON，也可导入 XMind、Word 或表格作为需求证据。只有自然语言规划需要 ModelProvider；明确用例不依赖模型。

MCP 暴露 10 个产品级工具：doctor、devices、state、projects、scenarios、plan、run、regress、report、debug。CLI 使用同一 Service 和数据合同。

## 验收边界

Demo 用来验收 Vela Provider 的控件定位、输入、点击、滚动和状态回读。哔哩哔哩包用来验收真实业务。两类结果分开报告。模拟器与真机、静态检查与运行证据、安装成功与业务通过也分别记录。
