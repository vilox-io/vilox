# Vilox 文档

Vilox 是本地优先的移动 App 验证工作台：把设备操作、用例、网络抓包和 Mock、运行证据放在同一个 Engine 上，供命令行（CLI）、MCP 和浏览器中的 Studio 使用。

首页会话是 Vilox 的移动验证任务执行 loop，不是通用 coding agent；插件商店当前是插件源、版本检测/更新和凭据注入，不是完整商城。外部 Codex/Pi 仍负责项目代码。

支持 Android、iOS、HarmonyOS 三端的模拟器和真机。

## 目录

- [quickstart.md](quickstart.md)：10 分钟上手。从源码构建，打开一台模拟器，装示例 App，跑通第一条用例，在 Studio 里看结果。
- [writing-cases.md](writing-cases.md)：`@vilox/test` 作者 API、录制、编辑、断言、`agent.check`。
- [capture-and-mock.md](capture-and-mock.md)：三端模拟器和真机的代理与 CA 设置、Mock 规则和场景、流量查看。
- [devices.md](devices.md)：三端模拟器和真机的连接方式、无线调试、执行器就绪与 CA 状态。
- [cli-and-mcp.md](cli-and-mcp.md)：CLI 与 MCP 的概念，以及如何接入 Codex / Claude。
- [plugins.md](plugins.md)：插件 manifest 的全部字段和一个最小插件示例。
- [product-boundaries.md](product-boundaries.md)：首页会话、插件商店与外部 agent 的产品边界。
- [contract-review-agent-loop-and-plugin-store.md](contract-review-agent-loop-and-plugin-store.md)：agent loop 与插件商店的契约缺口建议。
- [troubleshooting.md](troubleshooting.md)：常见错误码的原因和处理办法。

## 命令参考

CLI、MCP 与 Engine 方法一一对应。完整的方法、参数和结果定义不在文档里手写，见仓库生成的 [contracts/generated/operations.md](../contracts/generated/operations.md)；运行时也可以直接问 CLI：

```sh
vilox help
vilox help run start
```
