# Vela

Vela 是 Android、iOS、HarmonyOS 三端智能测试产品。它可以把自然语言目标或已有用例变成可复核方案，也可以让模型在明确预算内探索真实 App；人工补充并确认检查项后，Vela 将探索轨迹冻结成确定性用例，再通过唯一执行引擎运行、留证、判定和回归。

证据优先是 Vela 的正确性原则。模型可以规划和选择受约束的语义动作，不能直接给业务通过结论；执行阶段只按冻结步骤和预期判定。

```text
Vela product (Desktop / CLI / MCP / Store)
├─ @vela/wright             intelligent testing engine
├─ @vela/device             Android / iOS / HarmonyOS drivers
├─ Vela Network             generic capture, mock and protocol engine
└─ @vela/profile-bilibili   independent Bilibili business profile
```

核心链路：

`TestRequest → TestPlan → RunSpec → RunAttempt → EvidenceBundle → TestReport`

智能探索链路：

`Goal → bounded ExplorationTrace → reviewed checks → frozen TestPlan → deterministic run`

## 快速开始

```sh
npm ci
npm run check
npm test
npm run test:network
npm run build
```

主要 CLI：

```sh
vela doctor
vela profiles
vela plan --file request.json
vela explore --file exploration.json
vela freeze --file freeze.json
vela run --plan PLAN_ID --device DEVICE_ID
vela regress --plan PLAN_ID --device DEVICE_ID --baseline REPORT_ID
vela report REPORT_ID
vela debug devices
vela mcp
```

Desktop、CLI 与 MCP 调用同一个 `Service` 和同一套领域合同。MCP 当前暴露 13 个产品工具，涵盖环境、设备、Profile、规划、探索、冻结、执行、回归、报告和受约束调试。

## 当前边界

- `@vela/device` 提供三端唯一 Driver，不做隐藏降级或未知动作重放。
- `@vela/wright` 提供唯一规划、探索、冻结、执行、判定与报告引擎。
- Vela Network 的核心只处理通用 HTTP、JSON、gRPC/PB、WebSocket、Mock 和证据归档；业务协议通过 Profile 注入。
- `@vela/profile-bilibili` 独立提供广告位、Fixture、Bilibili 协议扩展和业务判定。Generic 项目不加载这些语义。
- 当前自动网络代理接入 Android；iOS 与 HarmonyOS 的网络检查会明确标成 unsupported 或 inconclusive。
- 当前版本只读取自己的 0.5 合同和新 workspace，不包含旧 schema、迁移器或兼容运行时。

## 文档

- [产品设计](docs/PRODUCT.md)
- [架构、分层与代码组织](docs/ARCHITECTURE.md)
- [哔哩哔哩 Profile](docs/BILIBILI_AUTOMATION.md)
- [开发与三端验证](docs/DEVELOPMENT.md)
