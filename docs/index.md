# Vilox 文档

[English README](../README.md) · [简体中文 README](../README.zh-CN.md)

## 开始使用

- [安装](../README.zh-CN.md#安装)说明如何安装发布版或从源码构建本地 Runtime，并在浏览器中打开 Studio。
- [快速入门](quickstart.md)用自己的 Android APK 跑第一条用例，并在 Studio 中查看结果。
- [Vilox Lab](../lab/README.md)提供样例 App、本地测试后端和可运行的验收用例。

## 产品设计与验收

- [产品路线](product/README.md)与[视觉和交互](design/visual-and-interaction.md)说明各阶段解决的用户问题。
- [架构决策](architecture/decisions.md)与[验收标准](product/acceptance.md)说明状态语义、证据归属和验证方法。

## 功能指南

- [设备接入](devices.md)介绍连接方式、执行器准备和 CA 状态。
- [真机签名向导](device-signing-setup.md)手把手准备 iOS 和鸿蒙真机的签名材料（英文）。
- [编写用例](writing-cases.md)介绍 `@vilox/test` API、录制、编辑和断言。
- [抓包与 Mock](capture-and-mock.md)介绍系统代理、证书、流量查看以及 Mock 规则和场景。
- [CLI 和 MCP](cli-and-mcp.md)介绍脚本调用和 AI 宿主配置。
- [插件](plugins.md)介绍声明、安装和调用，并给出一个最小示例。
- [目录源](catalog-sources.md)介绍插件、用例、资源市场背后的 Git 仓库配置，以及工作区用例中心绑定。
- [产品边界](product-boundaries.md)说明 Studio 任务会话、插件与外部 AI 宿主的职责。
- [仓库结构](repository-layout.md)说明包清单、MCP 配置、skill、AI 协作规则和各构建目录的用途。
- [Agent loop 与目录契约](design-agent-loop-and-catalog.md)记录当前 agent loop 与 catalog 的设计决策。
- [发布 Vilox](releasing.md)说明 tag 驱动的发布流程、`engine/vX.Y.Z` 模块 tag 与发布 runner 的运维前提（英文）。
- [排查问题](troubleshooting.md)列出常见错误码的原因和处理办法。

## 命令参考

生成的[操作目录](../contracts/generated/operations.md)列出 Engine 方法、对应 CLI 命令与 MCP 工具。用 CLI 查看命令参数与必填项。

```sh
vilox help
vilox help run start
```
