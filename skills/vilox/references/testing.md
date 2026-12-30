# 用例与运行

## 参考图交付

需要参考图的用例由作者将图片和清单一起提交。执行者使用已安装的用例包。缺图时报告检查点、平台和包版本。只有明确的创作或迁移任务才使用 `referenceDeviceId`，普通调试与回归省略此字段。原图评审单张上限 4 MiB。

先核对 `case.list` 的 `diagnostic` 与 `visualChecks`，区分缺图、无效图、纯语义和视觉定位。`images` 按平台给出实际选用的共享图或专属图，`invalidOn` 标出损坏的图。更新已有图用完成的历史步骤和原版本执行 `case.reference`。提供目标 `sourceId` 调用 `catalog.referenceChanges`，可用 `entryId` 限定包。检查 `added`、`modified`、`missingLocal` 与 `problem`。发布预览使用 `catalog.plan`，排除 `unchanged`。发布由本机操作员提交 `catalog.apply`。查询回执用 `catalog.publishStatus`，提供目标 `sourceId`，再传 `commit` 或 `mergeRequest` 其中一项。`partial` 或 `unknown` 都先到远端核查已有分支、提交与合并请求，Engine 不会自动重发。

## 从需求编写原生界面用例

前提：目标设备已出现在 `device.list` 且完成授权的 `device prepare`；用例从确定的起始页面开始，进入目标界面前先用 `context.app.terminate()`/`context.app.launch()` 或页面导航回到起点。先读适用的 `case.read` 样例或用 `device.observe`（`projection: "tree"`）读取实际界面树，核对目标 ID 和可见文案。下例中的 `profile-name`、`profile-title` 等 ID 需要换成被测应用的实际标识。测试只操作本地 UI 时，把 `network: { proxyOptional: true }` 放在测试选项顶层。`requires` 的键对应断言的 obligationId，值描述证据来源。

```ts
import { expect, test } from "@vilox/test";

test("编辑后显示已保存的名称", {
  id: "profile.rename",
  platforms: ["android"],
  runtimeKinds: ["simulator"],
  network: { proxyOptional: true },
  requires: { title: "ui", readback: "value" },
}, async ctx => {
  const name = ctx.ui.getByTestId("profile-name");
  const text = "夏天";
  await name.fill(text);
  await expect(ctx.ui.getByTestId("profile-title"), "title").toHaveText(text);
  await expect(await name.inputValue(), "readback").toEqual(text);
});
```

- `fill(text)` 替换原文，`type(text)` 可用于追加。原生输入框读回用 `await locator.inputValue()` 配合 `expect(...).toEqual(...)`；`toHaveValue` 只属于 WebView 定位器。界面文字用 `expect(locator, 'obligation').toHaveText(...)`。
- 长度按产品要求计算。若约定 UTF-16 代码单元，直接取独立输入常量的 `text.length`。组合字符、表情和零宽连接符可能占多个代码单元。用预先准备的输入和业务规则给出期望，避免从实际输出反推。
- 如果在执行中动态注册 HTTPS Mock 或网络回放，在测试选项填写 `network: { requiresTls: true }`，使预检能提前判断证书条件。
- 每次保存后执行 `case.check` 再预检。页面展示、实际读回或网络断言以运行证据为准。按错误行修正 SDK 调用，保留需求中的所有断言。

## 批量执行

- `case.list` 传 `collect:true` 查看注册用例和 `visualChecks`。动态引用需人工核实。通过 `run.preflight` 检查每个适用格的 `readiness` 和 `reasons`，并取得 `confirmation`。
- 仅执行就绪项时用 `ready` 的三组数组覆盖原请求的 `cases`、`deviceIds`、`cells`，去掉 `referenceDeviceId`，并按选中的 `caseId` 与 `deviceId` 过滤 `confirmation.cells`；启动时同时提交 `confirmation`。经用户授权建图时改用 `authoring`，预检和执行须选同一参考设备。复用 `confirmation` 须保持同一工作区、输入和配对，否则返回 `RUN_PREFLIGHT_CHANGED`，需要重新预检。任一组为空时停止该组派发。
- 只有用户明确允许设备证书信任未知时，才将 `includingUnconfirmedCa.ready` 整组用于普通运行，或将 `includingUnconfirmedCa.authoring` 整组用于指定作者设备。它们已含严格组，并按原用例和设备顺序排列；同样按选中配对过滤 `confirmation.cells`。每次只取同一份报告中的一个非空选择。
- `BUILD_INPUT_UNCONFIRMED` 表示有资源跟随构建。核实被测包的构建号或完整提交，用 `app.build` 或 `app.commit` 重新预检。调试、启动和整文件验证沿用同一 `app`、`appId`、`project` 和 `scene`。`case.check.scopes` 给出每组平台和设备类型约束，验证时每台设备须满足所有约束。
- 用 `run.pause` 等当前格执行结束并释放设备，`run.get` 的 `run.phase=paused` 后用 `run.resume`。两者均传 `runId`。取消或进程中断后，查询 `run.get.remainingCells`。用户要求继续剩余时传 `{"runId":"RUN_ID","remainingOnly":true}` 给 `run.rerun`。Engine 会重查关联归档并排除已补格。`RUN_REMAINING_EMPTY` 表示无需派发。原始 `RUN_NOT_DISPATCHED` 只记录首轮情况。
- 用 `run.diagnose` 选择具有相同证据的失败组，把该组每个成员的 `caseId` 和 `deviceId` 作为 `cells` 传给 `run.rerun`。本机 `current` 沿用原项目、显式场景和构建条件，重新解析当前用例与绑定。`reproduce` 使用归档输入。诊断组的失败步骤与参照轨迹的首个差异可能不同，核对证据后分别报告首轮与复验。

## 可执行循环

AI 宿主通过同一 Engine 查找、编写和复验用例。
设备命令要求目标设备已出现在 `device.list` 且 `state` 为 `idle`，未准备时先
`device prepare --device-id DEVICE_ID`。

1. 定位工作区与用例：`vilox workspace list` 取工作区 ID，`vilox case list`
   或 `vilox case list --app-id APP_ID` 枚举用例，`--collect true` 同时收集
   TypeScript 里注册的测试及其平台约束。优先用 `--path cases/shop/cart.vilox.ts`
   指定入口，或用 `--search cart --limit 20 --offset 0` 查找标题、测试 ID 或参考图。
   结果页满时递增 `offset`。截断的返回值不能用作执行选择。
2. 读取并编辑：`vilox case read --path ...` 取得 `version`；
   `vilox case save` 新建传 `--create-only true`，编辑传 `--expected-version VERSION`。
3. 静态检查：`vilox case check --path ...` 返回 `{ok, errors}`，
   `errors` 各项带 `line` 与 `message`。`usesVision` 表示源码使用模型检查，
   用这类断言的工作区必须先有可用模型绑定（`model.get`）。
4. 预检：`vilox run preflight --cases '[...]' --device-ids '[...]'` 返回
   `{cells, checks, readiness, ready, authoring, confirmation}`，`checks` 按 `level`（ok/warning/blocked/unknown）标注
   设备与应用条件；`blocked` 时先解决再启动。预检与启动使用同一组
   `cases`/`deviceIds`/`cells`/`project`/`app`/`scene`，并把 `confirmation` 交回
   `run.start`（`case.qualify` 同样接受）；只跑就绪子集时先按 `caseId` 与 `deviceId` 过滤 `confirmation.cells`。
5. 执行：`vilox run start` 返回 `{runId}`，CLI 的 `--wait` 轮询到终态；
   MCP 调用者用 `run.get` 轮询。`vilox case qualify --path ... --device-ids '["ID"]'`
   是固定 `repeat=2` 的无模型运行，返回 `{runId}`，同样用 `run.get` 等终态。
6. 诊断：`vilox run diagnose --run-id RUN_ID` 把已结束运行按 `category`/`code`
   分组并给出 `nextCheck`；`vilox run triage --run-id RUN_ID --cell-id
   'CASE_ID/DEVICE_ID' [--attempt N]` 读取代表记录的失败步与证据路径。
   `cellId` 来自 `matrix` 里每格的 `caseId/deviceId`，`caseId` 是
   `casePath#testId` 的形式。
7. 修复与复验：改用例后 `vilox run rerun --run-id RUN_ID --mode current`
   用当前源码重收集输入；验证冻结原输入时用默认 `reproduce`。
   `--cells '[{"caseId":"...","deviceId":"..."}]'` 限定具体格，
   同时省略 `cells` 和 `remainingOnly` 时复跑失败、不稳定、无法判定、阻塞和中断格。
8. 变更后回归：对一个已完成的基准运行执行 `vilox run impact --run-id RUN_ID`，
   对照归档快照收集当前用例并预览受影响格。返回的
   `cases`/`deviceIds`/`cells`/`project`/`app`/`scene`
   先交给 `run.preflight`，再把 `confirmation`（按最终选择过滤）随同一组参数交给
   `run.start`，且只在有选中格时执行。

本地配置要求：需要工作区的方法传 `--workspace WORKSPACE_ID` 或设
`VILOX_WORKSPACE`；用例对被测 App 的引用依赖工作区 `apps` 映射或
`vilox.config.ts` 的 `app.<平台>.id`；运行需要目标平台 SDK 环境
（`ANDROID_HOME`、iOS 工具链、`OHOS_BASE_SDK_HOME`）和已连接设备。

用例是工作区内的 `*.vilox.ts` 文件，通常放在 `cases/`,沿用 `@vilox/test`。`requires` 是可选的
说明字段。Engine 会据其中的 `network` 声明准备批次代理。写给用户看的断言应来自需求、已有测试结论或用户口述。
代码只用于入口、选择器和 Mock 目标。

```sh
vilox case list
vilox case read --path cases/pause.vilox.ts
vilox case save --path cases/pause.vilox.ts --expected-version VERSION --source "$(cat cases/pause.vilox.ts)"
vilox case save --path cases/new.vilox.ts --create-only true --source "$(cat new.vilox.ts)"
vilox case check --path cases/pause.vilox.ts
```

`case.read` 返回 `{path, source, version, editable}`,只对顶层线性 `await` 调用附加
`steps`;含循环、条件或公共函数时 `editable=false`,走代码视图。`case.save`
接受完整 `source`,或接受 `steps`(线性步骤数组,保留文件头和测试标题重新生成
测试体),两者互斥。新建传 `createOnly: true`。编辑时把所依据的 `case.read` 或上次保存结果的
`version` 作为 `expectedVersion`，冲突后先保留本地修改，重读并核对差异。`case.check` 做类型检查并返回 `{ok, errors}`。

录制真实设备操作生成用例:

```sh
vilox case record start --device DEVICE_ID            # 返回 {recordingId, state}
vilox case record get --recording-id RECORDING_ID     # 准备状态或失败原因
vilox case record stop --recording-id RECORDING_ID    # 返回 {saved, path, source, skipped}
```

`case record start` 指定新路径时传 `createOnly: true`。已有文件传 `path` 和 `expectedVersion`，默认追加。
指定从 0 开始的 `fromStep` 时先回放至该步，再从该步之后插入。
`case record stop` 传 `discard: true` 取消。只有 `saved: true` 表示已写入，`skipped` 列出未能转成步骤的动作及原因。

多应用工作区在预检、调试和验证时指定同一个 `--application`。`vilox case qualify --path ... --device-ids '["ID"]'` 是一次 `kind=qualify, repeat=2`
的运行,不调用模型,返回 `{runId}`;验证结论以运行结果为准,不另存验证状态。
`run.review` 以 `current`（runId、cellId、attempt、step）和 `expectation` 对归档画面独立复核。`run.reviews` 用 `frame` 查看历史。仅在用户明确更新时使用 `case.reference`，传 `frame` 和步骤记录的 `expectedVersion`。新建本地运行可指定 `referenceDeviceId` 建立缺失参考图，仍需另一次运行比对。
`case.history` 读用例的
git 历史或指定提交的内容;`case.delete` 删除用例文件。

## 运行与证据

```sh
vilox run start --cases '["cases/pause.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait
vilox run list
vilox run get --run-id RUN_ID
```

`run.start` 的 `cases` 是工作区相对路径,可追加 `#testName` 只跑文件中的一个
测试;`deviceIds` 默认每台设备每用例运行一格，传 `cells` 可限定具体配对。可选 `repeat`、`scene`(运行期间激活的
Mock 场景)、`project`、`app`。返回 `{runId}`;CLI 加 `--wait` 会等到运行结束再输出。

`run.get` 传 `includeComparisons: true` 可获得已结束运行逐格的 `comparisons`（`segment`、`reason`、`providers`、`stable`）及设备比较分段；进行中的运行不返回比较结果。

用 `run.get.matrix` 统计用例与设备组成的结果格。`result.cells` 保存每次执行，
同一格多次执行有通过也有失败时，矩阵标为 `unstable`。`queued` 和 `running`
表示尚未结束。终态包括 `passed`、`failed`、`unverified`、`unstable`、`blocked`、`interrupted`、
`skipped` 和 `cancelled`。`unverified` 表示证据或观察不足，无法判定通过或失败，不计入通过或失败；默认复跑会选择它。验收还要核对 `evidenceIncomplete` 和 `cleanupErrors`。

`runs/<runId>/` 保存 `run.json`、`result.json` 和 `inputs/files/` 下的执行时源码。
`<caseId>/<deviceId>/attempts/001/` 起逐次保存 `steps.jsonl`、截图、界面树、附件、
设备日志与流量。只有同一次执行的 `expect.rejection` 明确核对了失败步骤和错误码，
该步骤才属于预期拒绝。

- `vilox run cancel --run-id RUN_ID` 取消运行。用 `vilox run rerun --run-id RUN_ID --remaining-only true` 补跑仍未派发的格。
- `vilox run rerun --run-id RUN_ID` 创建新运行，默认复跑失败、不稳定、无法判定（`unverified`）、阻塞和中断格。
  可以用 `--cells` 指定格。默认 `--mode reproduce` 使用冻结输入，验证修改后的源码时使用 `--mode current`。
- `vilox run quality --limit 30` 按工作区查看声明版本、缺证和用例输入变化。只在能核对构建和覆盖范围时比较趋势。
- `vilox run impact --run-id RUN_ID` 收集当前工作区用例并预览受影响格。核对新增、已删除和未知项。只在有选中格时把同一组 cases、deviceIds、cells、project 和应用及场景参数交给预检，再把预检返回并按需过滤的 `confirmation` 随最终选择交给执行。
- `vilox run diagnose --run-id RUN_ID` 检查已结束运行的输入变化和待排查分组。先核实每组代表格的证据，保留缺证和未验证状态。
- `vilox run triage --run-id RUN_ID --cell-id CASE_ID/DEVICE_ID` 查看代表记录，
  加 `--attempt 2` 指定第二次执行。
- `vilox run report --run-id RUN_ID` 读取已结束运行的版本化报告视图（`RunReport`），可按 `cells` 限定格并包含全部尝试、脱敏错误码和证据引用；独立 JUnit 示例 `sdk/plugin/examples/junit` 把该 JSON 转为 JUnit XML，读取报告不会触发对外通知。
- `vilox run export --run-id RUN_ID` 导出 `.vilox.zip` 复现包，`vilox run import --file FILE` 导入。

回归只跑已有用例不需要确认。新写用例或新 Mock 先给用户看计划;用户确认后再
保存和运行。失败时读取失败格步骤、截图、界面树、日志和流量,不要无依据重跑未知输入。
