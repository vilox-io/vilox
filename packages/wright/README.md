# `@vela/wright`

VelaWright 是 Vela 唯一的智能测试引擎。它负责：

- 从明确用例或 `PlanningModel` 生成 `TestPlan`；
- 用 `ExplorationModel` 在预算内探索设备；
- 将人工确认的检查和干净轨迹冻结为确定性计划；
- 通过 `@vela/device` 执行语义动作；
- 汇总设备与网络证据，生成 verdict 和回归报告。

模型可以选择允许的下一步，不能写业务 verdict。探索和确定性运行复用同一个 `CaseExecutor`，动作结果未知时不会重放。

公开端口包括 `ArtifactStore`、`DeviceProvider`、`TrafficProvider`、`PlanningModel`、`ExplorationModel` 和 `TestProfile`。Wright 不依赖 SQLite、Electron、具体模型供应商或业务 App。

```sh
npm run build -w @vela/wright
npm run check -w @vela/wright
```
