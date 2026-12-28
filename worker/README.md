# @vilox/test

`@vilox/test` 是 Vilox 内置的 TypeScript 用例作者 API 和执行运行时，随 Engine 载荷提供，不从 npm 单独安装。用例是工作区中的普通 `.vilox.ts` 文件；Studio、CLI 和 MCP 保存的是同一份源码。

## 用例形状

先在工作区登记各端被测 App。需要配置项目策略和安装包时，在 `vilox.config.ts` 中填写与工作区一致的 ID：

```ts
import { defineConfig } from '@vilox/test';

export default defineConfig({
  app: {
    android: { id: 'com.example.app' },
    ios: { id: 'com.example.app' },
    harmony: { id: 'com.example.app' },
  },
});
```

`cases/search.vilox.ts` 写具体用例：

```ts
import { expect, test } from '@vilox/test';

test('搜索出结果', {
  timeoutMs: 60000,
  requires: { result: 'ui' },
}, async ctx => {
  await ctx.app.launch();
  await ctx.ui.getByTestId('search-input').fill('Vilox');
  await ctx.ui.key('Enter');
  await expect(ctx.ui.getByText('Vilox result'), 'result').toBeVisible();
});
```

`requires` 描述要检查的事实，断言由用例代码执行。Engine 会据其中的 `network` 声明提前为设备批次准备代理。`timeoutMs` 约束整段用例；断言默认使用项目配置中的等待期限。

## 定位与等待

优先使用业务源码暴露的稳定 `id`、`testTag` 或 accessibility id，其次是文本和角色；坐标只用于确实没有语义目标的场景。

```ts
const submit = ctx.ui.getByTestId('submit');
await submit.waitFor({ state: 'visible', timeoutMs: 10000 });
await submit.click();
await ctx.ui.getByText('删除', { exact: true }).click();
```

`waitFor` 等待真实目标出现或明确消失。不要求整屏静止；只有点击前目标位置仍在变化时，Engine 才等待连续读取一致。目标不存在或读取不到画面时直接失败，不重放未知输入。

系统权限、ANR 和 SpringBoard 弹窗按工作区配置自动处理并记录到运行证据；业务 App 自己的弹层留给用例。需要手工处理时把 `systemDialogs` 设为 `manual`。

## 常用操作

`Locator` 提供 `click()`、`fill()`、`type()`、`clear()`、`longPress()`、`doubleTap()`、`dragTo()`、`pinch()`、`scroll()` 和 `scrollIntoViewIfNeeded()`。`fill()` 替换内容，`type()` 默认追加；需要确认最终值时读取 `inputValue()` 或写明确的 UI 断言。

`ctx.ui` 还提供低层 `tapPoint`、`swipe`、`drag`、`pinch`、`key`、`observe` 和 `keyboardVisible()`。`ctx.app.launch()`、`terminate()` 和 `background()` 管理被测 App。

WebView 通过 `ctx.web` 访问，DOM 元素同样使用定位器；跨 frame 和 shadow root 的边界按真实文档归属处理，失效对象不能继续接受输入。

## 断言

- `expect(locator, id).toBeVisible()`、`.toHaveText()`、`.toEqual()`：读取当前原生或 DOM 事实。
- `expect.uiState('keyboard', { property: 'keyboardVisible' }).toEqual(true)`：读取明确的键盘状态。
- `expect(ctx.net.request(match), id).toHaveBeenCalled()`：检查已捕获请求。
- `ctx.agent.check(expectation, id)`：视觉断言；结果在报告中标为“模型判断”。

模型可参与任务规划、探索决策、用例编写和 `agent.check` 的视觉判断。普通 selector 操作、UI/网络断言和画面健康检查不调用模型。

## 网络与 Mock

当前场景存储在工作区 `mocks/`。用例可以在本次尝试内临时声明 Mock，优先于当前场景，尝试结束自动撤销：

```ts
await ctx.net.mock('api.example.com/search', 'empty');
```

也可以声明完整规则数组。`handle.stop()` 提前撤销这一次声明；未显式停止的声明会随本次尝试清理。

请求等待至少出现一次，不证明总数。需要精确次数时，用 `ctx.net.record()` 包住真实动作和完成条件，停止后再读取该固定窗口：

```ts
const recording = await ctx.net.record({ match: { method: 'POST', path: '/orders' } });
await ctx.ui.getByTestId('submit-order').click();
await ctx.ui.getByTestId('order-success').waitFor();
const closed = await recording.stop();
await expect(ctx.net.request({ method: 'POST', path: '/orders' }), 'order-request')
  .toHaveBeenCalled({ recordingId: closed.recordingId, times: 1 });
```

`ctx.net.capture()` 返回第一条完整匹配请求；`ctx.net.decode()` 按插件或显式协议描述符解码 flow。请求体匹配中的缺失字段与 `null` 不等价，数组逐元素比较。

## 数据与视觉参考图

注册阶段通过 `asset(path)` 读取的文件随运行输入归档。执行阶段从暂存的输入目录读取资产，动态计算的路径应在注册时读取，确保文件进入归档。`test.each(data.csv(...))` 可以展开数据行。参考图随用例包的 `references/` 目录发布。使用 `ctx.agent.check("广告标题可读且操作按钮未遮挡", "card", { reference: "card" })`，详见[用例指南](../docs/writing-cases.md)。

作者编译、模块加载或执行错误保留原始阶段、消息和栈，公开错误码与详细诊断分开返回。普通 Node 进程不能直接执行这些文件；用例必须由 Vilox 的收集与运行路径执行。
