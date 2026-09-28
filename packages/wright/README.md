# Vela Wright

Vela 的测试执行库，包名 `@vela/wright`。设备连接、底层取树和派发由 `@vela/device` 提供；此包不连接 ADB、XCTest 或 HDC，不依赖桌面服务。

## 对外接口

- `@vela/wright`：`createPage` / `expect` 定位与断言接口、`executeCase`、`RegressionCase`、`RegressionSuite`、用例结果及退出码。
- `@vela/wright/test`：Playwright Test 的设备 fixture；提供 `device` 和 `screen` fixture；每个 worker 独占一个显式设备，同 worker 的 case 复用会话，不逐条冷启 App。`screen` 是手机定位器入口，不使用 Playwright 的浏览器 page。
- `@vela/wright/strategy`：可选决策器接口。模型输出 done 不能代替独立断言。
- `@vela/wright/cli`：提供 `regressionMain`，由统一 `vela` 入口装配。本库不安装第二个命令。

```ts
import {openDeviceSession} from '@vela/device';
import {executeCase} from '@vela/wright';
const device = await openDeviceSession('/absolute/device-workspace', {
  deviceId: 'SERIAL', appId: 'tv.danmaku.bili', owner: 'local-test', launch: 'reuse',
});
try {
  const result = await executeCase(device, {
    id: 'search-entry', title: '搜索入口', steps: [],
    checks: [{id: 'search', description: '搜索入口可见', source: '需求验收条件',
      condition: {selector: {text: '搜索'}, state: 'visible'}}],
  });
  console.log(result.verdict, result.checks);
} finally { await device.close(); }
```

也可以使用定位器式 API；点击返回设备回执，断言返回独立观察证据：

```ts
import {createPage, expect} from '@vela/wright';
const page = createPage(device);
await page.getByText('搜索').click();
const evidence = await expect(page.getByRole('textbox')).toBeVisible({
  source: '需求：点击搜索后出现输入框', timeoutMs: 5000,
});
```

匹配是精确匹配，目标不唯一必须用 `locator({text, within})` 限定范围，不默认点第一个。失败抛出 `AssertionError`，携带 failed / uncertain 等真实判定与证据。

```sh
vela case validate --file examples/regression/search-page.json
vela test suite.json --devices SERIAL1,SERIAL2
vela test goal-suite.json --device SERIAL --agent jev
```

最后一条由 Vela 显式注册 Jev 工厂，凭据仅从执行进程环境获取。Wright 核心不导入 Jev 或 GPT，也不为设备操作强制调用模型。其他程序可向 `executeCase` 注入实现 `ExecutionStrategy` 的策略。

用例当前面向哔哩哔哩；格式是 `vela.device-regression`。执行结果区分 passed/failed/blocked/uncertain/cancelled；树不完整、操作结果未知、模型无法决定都不能算通过。当前内置用例断言是 UI 状态；业务网络/PB/Mock 验证属于 Vela 工作台，尚未全部汇入这个 headless runner。

## 执行与证据边界

- `executeCase` 的 `timeoutMs` 是整条用例预算，涵盖显式步骤、模型决策和独立断言；不是每一步重新计算的超时。超时返回 uncertain，不补做后续步骤。
- 策略可接收第五个参数 `{signal, timeoutMs}`。即使策略忽略中止信号，迟到的决策也不会被执行；核心不能强制停止外部模型服务器的计算。
- 超时时若存在设备请求，发送取消，最多额外等待 1500 ms 确认。无法撤销已经派发的原生动作；Device 会保留未结束调用的占用，禁止另一任务接管。
- Playwright 硬超时比用例预算多 5000 ms，留给结果写入和取消确认，不作为额外操作预算。
- Device 等待和 Wright 复核共用 `evaluateCondition`；absent 表示匹配控件不在完整树中，隐藏不等于不存在。缺容器、不完整树、未知状态不会变成通过证据。
- 报告必须有独立断言快照；执行器失败、遗漏用例或缺少断言证据时不得汇总为 passed。

具体审查范围与剩余平台问题见[两层复核记录](../../docs/foundation/VELA-DEVICE-WRIGHT-REVIEW-20260928.md)。
