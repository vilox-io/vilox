# 用例与运行

用例是工作区内的 `*.vilox.ts` 文件，通常放在 `cases/`,沿用 `@vilox/test`。`requires` 是可选的
说明字段。Engine 会据其中的 `network` 声明准备批次代理。写给用户看的断言应来自需求、已有测试结论或用户口述;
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
vilox case record stop --recording-id RECORDING_ID    # 返回 {saved, path, source, skipped}
```

`case record start` 指定新路径时传 `createOnly: true`。已有文件传 `path` 和 `expectedVersion`，默认追加。
指定从 0 开始的 `fromStep` 时先回放至该步，再从该步之后插入。
`case record stop` 传 `discard: true` 取消。只有 `saved: true` 表示已写入，`skipped` 列出未能转成步骤的动作及原因。

`case.qualify --path ... --device-ids '["ID"]'` 是一次 `kind=qualify, repeat=2`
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

用 `run.get.matrix` 统计用例与设备组成的结果格。`result.cells` 保存每次执行，
同一格多次执行有通过也有失败时，矩阵标为 `unstable`。`queued` 和 `running`
表示尚未结束。终态包括 `passed`、`failed`、`unverified`、`unstable`、`blocked`、`interrupted`、
`skipped` 和 `cancelled`。`unverified` 表示证据或观察不足，无法判定通过或失败，不计入通过或失败；默认复跑会选择它。验收还要核对 `evidenceIncomplete` 和 `cleanupErrors`。

`runs/<runId>/` 保存 `run.json`、`result.json` 和 `inputs/files/` 下的执行时源码。
`<caseId>/<deviceId>/attempts/001/` 起逐次保存 `steps.jsonl`、截图、界面树、附件、
设备日志与流量。只有同一次执行的 `expect.rejection` 明确核对了失败步骤和错误码，
该步骤才属于预期拒绝。

- `vilox run cancel --run-id RUN_ID` 取消运行。
- `vilox run rerun --run-id RUN_ID` 创建新运行，默认复跑失败、不稳定、无法判定（`unverified`）、阻塞和中断格。
  可以用 `--cells` 指定格。默认 `--mode reproduce` 使用冻结输入，验证修改后的源码时使用 `--mode current`。
- `vilox run quality --limit 30` 按工作区查看声明版本、缺证和用例输入变化。只在能核对构建和覆盖范围时比较趋势。
- `vilox run impact --run-id RUN_ID` 收集当前工作区用例并预览受影响格。核对新增、已删除和未知项。只在有选中格时把同一组 cases、deviceIds、cells、project 和应用及场景参数交给预检与执行。
- `vilox run diagnose --run-id RUN_ID` 检查已结束运行的输入变化和待排查分组。先核实每组代表格的证据，保留缺证和未验证状态。
- `vilox run triage --run-id RUN_ID --cell-id CASE_ID/DEVICE_ID` 查看代表记录，
  加 `--attempt 2` 指定第二次执行。
- `vilox run export --run-id RUN_ID` 导出 `.vilox.zip` 复现包，`vilox run import --file FILE` 导入。

回归只跑已有用例不需要确认。新写用例或新 Mock 先给用户看计划;用户确认后再
保存和运行。失败时读取失败格步骤、截图、界面树、日志和流量,不要无依据重跑未知输入。
