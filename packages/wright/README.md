# `@vela/wright`

VelaWright 是 Vela 唯一的智能测试引擎。它负责：

- 向测试作者提供 `test`、fixtures、hooks、Locator、auto-wait 与 `expect`；
- 通过 Inspector/codegen 将临时 `elementId` 转成稳定 Locator 代码；
- 从明确用例或 `PlanningModel` 生成 `TestPlan`；
- 用 `ExplorationModel` 在预算内探索设备；
- 将人工确认的检查和干净轨迹冻结为确定性计划；
- 通过 `@vela/device` 执行语义动作；
- 汇总设备与网络证据，生成 verdict 和回归报告。

动作模型可以选择允许的下一步，`done` 不能作为测试通过依据。显式 `agent.check` 可调用独立上下文的视觉复核；业务协议断言仍由确定性规则判定。探索和确定性运行复用同一个 `CaseExecutor`，动作结果未知时不会重放。

普通测试项目只导入 `@vela/wright`，不需要单独导入 Device 或选择 Profile。
公开集成端口包括 `ArtifactStore`、`DeviceAllocator`、`TrafficProvider`、
`PlanningModel`、`ExplorationModel`、`ObservationReviewer` 和 `TestProfile`。Wright 不依赖 SQLite、
Electron、具体模型供应商或业务 App。

```sh
npm run build -w @vela/wright
npm run check -w @vela/wright
```

代码测试在运行期执行，不在列举/收集时预运行。hooks 在每次尝试内执行，动作和断言通过宿主的同一 CaseExecutor 完成。测试代码运行在有界 Worker 线程中；这不是不可信代码沙箱。

`vela status` / `workspace.state.activeOperations` 返回 `{id, kind}`，kind 为 run、suite 或 exploration。`vela cancel OPERATION_ID` 取消对应任务；取消 suite 同时停止排队目标和重试。系统等在途原生调用结束后才清理设备。

`vela status` 的 `pendingCleanup` 是当前进程可重试的清理，`pendingRecovery.devices` 是进程退出后保留的设备归属；使用其中的 `id` 执行 `vela cleanup ID`。恢复会核对遗留代理和持久资源清单，只有返回 `released:true` 才能复用设备。`released:false` 会给出 `unresolved`；不会自动续跑旧用例或清除未知状态。原生 Driver、录像或子进程未确认关闭时仍阻止新测试。

### 测试资源生命周期

```ts
import {test as base, expect} from '@vela/wright';
import {mkdtemp, rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import path from 'node:path';

const test = base.extend<{scratchDir: string}>({
  scratchDir: {
    deps: [],
    async setup({}, use) {
      const directory = await mkdtemp(path.join(tmpdir(), 'vela-test-'));
      try { await use(directory); }
      finally { await rm(directory, {recursive: true, force: true}); }
    },
  },
});

test('显示欢迎页', async ({screen, scratchDir}) => {
  await expect(screen.getByText('Welcome')).toBeVisible();
});
```

`test.extend` 注册的 fixture 都在每次尝试中建立，显式 `deps` 决定建立顺序；`await use(value)` 挂起资源提供方，hooks 和测试结束后按反序释放。依赖可引用内置 fixture 或本次扩展的其他 fixture；循环、缺失依赖、重名和未声明的依赖访问会失败。当前不提供 worker 共享 fixture 或惰性 fixture。

每个文件有独立顶层 hook；`test.beforeEach/afterEach` 可使用扩展 fixture。只为已进入的 describe 层运行 afterEach。setup、hook 或测试失败仍清理已建立的 fixture。取消/超时后禁止新的设备动作，但继续本地资源清理；整段 teardown 由 `teardownTimeoutMs` 限制（默认 5000）。超过期限的 Worker 会终止，外部资源是否释放不能由终止推断。

报告分别记录设备 `cleanup` 与用户代码 `codeCleanup`。代码清理失败或未知时停止后续用例，且不重试；可确认清理完整的断言失败才可重试，重试会重新建立 fixture，并重新执行受失败依赖阻塞的用例。

### 智能观察与检查

```ts
base('打开详情并检查布局', async ({agent, screen}) => {
  await agent.act('打开列表第一项的详情');
  await expect(screen.getByText('详情')).toBeVisible();
  await agent.check('详情标题完整可见，且没有被导航栏遮挡');
});
```

`agent.check` 的期望在测试源码中声明，结果复核只接收最新观察和期望，不接收动作模型的历史或完成结论，也没有动作工具。目前可以使用同一配置模型的单独请求，不代表两个不同模型达成共识。视觉判定在报告中标记 `model_review`，属于概率判断；能用 Locator/协议准确断言的条件应优先采用确定性断言。

树节点数量、文本长度和总量截断均显式标记；截图作为图像输入发送。无复核能力、截图缺失或因秘密输入禁止截图、观察身份不符、模型超时/输出错误时均为 inconclusive。当前只接通 OpenAI Responses 适配器；本地协议测试不证明真实模型准确率。
