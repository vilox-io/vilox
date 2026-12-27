# Vilox 文档

[English README](../README.md) · [简体中文 README](../README.zh-CN.md)

## 开始使用

| 目标 | 操作入口 |
| --- | --- |
| 安装发布版 | 在配备 Apple 芯片的 Mac 上[安装并打开 Studio](../README.zh-CN.md#安装发布版)，按目标平台[准备一台模拟器](../README.zh-CN.md#快速开始)。 |
| 先看一次运行 | 从官方发布资产[安装并运行 Lab 示例](quickstart.md#运行示例)，或在 Studio 预览示例报告。 |
| 测试自己的 App | [从 Android APK 跑首条用例](quickstart.md#使用自己的-app)，或先[准备真机签名](device-signing-setup.md)。 |
| 排查失败 | [按运行 ID 查看证据](../README.zh-CN.md#studio-运行结果)，对照断言、截图和界面树，按[错误码](troubleshooting.md)排查。 |
| 接入自己的 CI | [在 Mac 运行节点执行用例](../README.zh-CN.md#ci)，保存 `--wait` 返回的 JSON，检查业务结果和清理错误。 |

本文档跟随 `main` 更新。安装器会取得最新公开稳定版，请按发布标签查看与所用版本对应的文档，并用 `vilox version` 核对 `runtime.buildId`。当前报告模型在 `matrix` 中按用例与设备聚合，在 `result.cells` 中保留每次执行，并分别记录业务状态、`cleanupErrors` 和 `evidenceIncomplete`。详情见[运行矩阵与历史](cli-and-mcp.md#运行矩阵与历史)。

## 功能指南

- [设备接入](devices.md)介绍连接方式、执行器准备和 CA 状态。
- [真机签名向导](device-signing-setup.md)手把手准备 iOS 和鸿蒙真机的签名材料（英文）。
- [编写用例](writing-cases.md)介绍 `@vilox/test` API、录制、编辑和断言。
- [抓包与 Mock](capture-and-mock.md)介绍系统代理、证书、流量查看以及 Mock 规则和场景。
- [CLI 和 MCP](cli-and-mcp.md)介绍脚本调用和 AI 宿主配置。
- [插件](plugins.md)介绍声明、安装和调用，并给出一个最小示例。
- [扩展源](catalog-sources.md)介绍如何接入社区或团队仓库，并为工作区选择用例源。
- [扩展模型](extension-model.md)说明依赖解析、版本锁定、资源挂载和历史复跑。

## 开发与发布

- [实现导航](architecture/implementation.md)按任务给出入口、状态所有者、调用链和验证方式，供维护者和 AI 助手使用。
- [产品与架构方向](architecture/product-direction.md)说明长期边界、Studio 保留清单与分步验收。
- [Device 集成](device-integration.md)说明如何选择签名执行器包和本地联调依赖。
- [源码构建](../README.zh-CN.md#源码构建)说明如何打包本地 Runtime 并验证安装。
- [完整 Lab 套件](https://github.com/vilox-io/vilox-lab#run-cases)使用独立仓库中的样例 App、测试后端和用例。按[设备验收步骤](../CONTRIBUTING.md#verify-device-behavior)记录运行 ID。
- [PR CI](../.github/workflows/ci.yml) 和[本地检查](../CONTRIBUTING.md#local-checks)列出贡献前的验证命令。
- [发布工作流](../.github/workflows/release.yml)和[发布指南](releasing.md)说明候选包构建、签名和发布。用户安装与升级见 [Runtime 指南](../packaging/upgrade.md)。

## 产品设计与验收

- [产品路线](product/README.md)与[视觉和交互](design/visual-and-interaction.md)说明各阶段解决的用户问题。
- [架构决策](architecture/decisions.md)与[验收标准](product/acceptance.md)说明状态语义、证据归属和验证方法。
- [产品边界](product-boundaries.md)说明 Studio 任务会话、插件与外部 AI 宿主的职责。
- [仓库结构](repository-layout.md)说明包清单、MCP 配置、skill、AI 协作规则和各构建目录的用途。
- [Agent loop 与目录契约](design-agent-loop-and-catalog.md)记录当前 agent loop 与 catalog 的设计决策。

## 命令参考

生成的[操作目录](../contracts/generated/operations.md)列出 Engine 方法、对应 CLI 命令与 MCP 工具。用 CLI 查看命令参数与必填项。

```sh
vilox help
vilox help run start
```
