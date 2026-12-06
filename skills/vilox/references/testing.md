# 用例与运行

用例是工作区里的 `cases/**/*.vilox.ts`,沿用 `@vilox/test`。`requires` 是可选的
说明字段,不做运行校验。写给用户看的断言应来自需求、已有测试结论或用户口述;
代码只用于入口、选择器和 Mock 目标。

```sh
vilox case list
vilox case read --path cases/pause.vilox.ts
vilox case save --path cases/pause.vilox.ts --source "$(cat cases/pause.vilox.ts)"
vilox case check --path cases/pause.vilox.ts
```

`case.read` 返回 `{path, source, editable}`,只对顶层线性 `await` 调用附加
`steps`;含循环、条件或公共函数时 `editable=false`,走代码视图。`case.save`
接受完整 `source`,或接受 `steps`(线性步骤数组,保留文件头和测试标题重新生成
测试体),两者互斥。`case.check` 做类型检查并返回 `{ok, errors}`。

录制真实设备操作生成用例:

```sh
vilox case record start --device DEVICE_ID            # 返回 {recordingId, state}
vilox case record stop --recording-id RECORDING_ID    # 返回 {path, source, skipped}
```

`case record start` 可传 `path` 写入既有用例,或传 `fromStep` 先回放到某一步再接着录。
`case record stop` 的 `skipped` 列出未能转成步骤的动作及原因。

`case.qualify --path ... --device-ids '["ID"]'` 是一次 `kind=qualify, repeat=2`
的运行,不调用模型,返回 `{runId}`;验证结论以运行结果为准,不另存验证状态。
`case.baseline` 把某次运行某一步的截图存为用例基线;`case.history` 读用例的
git 历史或指定提交的内容;`case.delete` 删除用例文件。

## 运行与证据

```sh
vilox run start --cases '["cases/pause.vilox.ts"]' --device-ids '["DEVICE_ID"]' --wait
vilox run list
vilox run get --run-id RUN_ID
```

`run.start` 的 `cases` 是工作区相对路径,可追加 `#testName` 只跑文件中的一个
测试;`deviceIds` 每台设备每用例运行一格。可选 `repeat`、`scene`(运行期间激活的
Mock 场景)、`project`、`app`。返回 `{runId}`;CLI 加 `--wait` 会等到运行结束再输出。

`run.json`、`result.json`、每一步的 `steps.jsonl`、截图、失败或断言步骤的
界面树、设备日志和流量摘要都在 `runs/<runId>/`。状态只有
`queued/running/passed/failed/skipped/cancelled`。设备断开、抓包中断或读不到画面
都是 `failed`,不要伪造通过。

运行控制与复现:

- `run.cancel --run-id` 取消;`run.step --run-id --action pause|continue|next`
  暂停、继续或单步。
- `run.rerun --run-id` 重跑失败格,或用 `cells`(`[{caseId, deviceId}]`)指定格,
  返回新 `{runId}`。
- `run.triage --run-id --cell-id` 汇总失败格的证据(截图、界面树、日志、流量)
  供定位。
- `run.export --run-id` 导出 `.vilox.zip` 复现包,`run.import --file` 导入。

回归只跑已有用例不需要确认。新写用例或新 Mock 先给用户看计划;用户确认后再
保存和运行。失败时读取失败格步骤、截图、界面树、日志和流量,不要无依据重跑未知输入。
