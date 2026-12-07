# W7 API / 契约收官证据

验证时间：2026-12-07（America/Los_Angeles）

施工区：

```text
/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/vilox-market
```

分支：`feature/market`

本线程未 commit，未操作设备。真实远端写操作只发生在
`xiqiang/vilox-cases` 测试仓。`GITLAB_TOKEN` 只从进程环境读取，未写入
文档或日志。

## 1. 五项修法

### catalog.plan 按上游包判据分流

`catalog.plan` 现在和 `catalog.apply` 共用 `splitCatalogPlan`。plugin 条目先检查
包根。存在 `vilox-plugin.json` 时继续走 T02。无根清单且变体来自
`claude-code`/`agents`、含 `.claude-plugin/plugin.json` 或
`.codex-plugin/plugin.json` 时走 AgentPackageManager。

Agent 包规划保持只读，检查 `ParseAgentPackage` 宿主声明和
`CheckAgentPackageDependencies`。无可用宿主形成
`agent-host-unavailable`。缺失外部 CLI 或账号配置写入
`missingPermissions`，apply 不会越过这些冲突。

### catalog.get 感知工作区

请求带 `workspaceId` 且工作区 selection 中存在该条目时，`catalog.get` 返回
selection 中实际安装的 revision，并在 `metadata.workspace` 返回
`workspaceId`、`installedRevision`、`installBaseline`、`enabled`。Agent 包同时
返回安装目录对应的 `hosts` 宿主状态。工作区没有该条目时继续返回目录最新
revision。

### 混合 apply 保留 publishResult

`applyNativeCatalogItems` 现在同时返回 native plan 和 `publishResult`。混合
apply 按请求顺序合并 Agent plan 与 native plan，并把 `publishResult` 放回最终
响应。

### plan 阶段真实发布预览

`catalog.plan` 遇到 publish 项时调用 W2 的
`PreviewPublishInput -> publish.PreviewPublish`，不再复制调用方传入的
`publishPreview`。返回真实的 `targetSource`、文件 add/modify 列表、
`branchRules`、`writer` 和 `authorConfirmations`。

caller 不传目标仓时，API 从条目所属 catalog source 填充 repository、branch
和 manifestPath，再由 GitLab project 响应归一化为真实目标仓。发布向导不再需要
样例仓。

### source 配置

W2 的 targetSource 链路已足够。本次把 catalog source 接入该链路的缺省目标，
真实 preview 返回 GitLab 项目规范地址、目标分支与 manifestPath，因此没有新增
第二个 source 方法或重复 source 契约。

## 2. 契约变更

仅修改 `contracts/schema.json` 的 `PublishPreview`：

```text
authorConfirmations: [
  {
    file: string,
    line: integer,
    reason: string
  }
]
```

该字段保持可选以兼容已有 Studio 构造器。真实 `catalog.plan` 在存在作者确认项时
返回非空数组；无确认项时为空。随后重新生成 20 个契约文件。catalog source
不需要新字段，现有 `PublishPreview.targetSource` 已承载真实发布目标。

## 3. 静态检查

```text
python3 contracts/generate.py
Generated 20 files; 8fcab4a9124cd42a8518889df8e042e82eb5783d498a0e763b83fbb70772a28a

python3 contracts/generate.py --check
Checked 20 files; 8fcab4a9124cd42a8518889df8e042e82eb5783d498a0e763b83fbb70772a28a
exit 0
```

```text
cd engine
go build ./...
go vet ./...
gofmt -l ./internal ./cmd
```

以上命令均 exit 0，`gofmt -l` 无输出。

```text
cd extensions/bilibili
go build ./...
go vet ./...
```

以上命令均 exit 0。

```text
cd studio
npm run -s check
```

exit 0。`worker` 的独立 check 未执行成功：该工作目录没有安装
`tsc`（`sh: tsc: command not found`），本卡验收清单也未要求 worker 检查。

## 4. 临时 Engine

```text
state: /tmp/vilox-market-w7.770ac2/state
runtime: /tmp/vilox-market-w7.770ac2/runtime
storeId: store_45b96a3a5bf6dfc55225e65a6f917803
workspace A: workspace_0ee6ebcd2db298671cef62a85275f90a
workspace B: workspace_e8809454817dd17d3e896546440e48d9
```

启动 ready：

```json
{"operatorSocket":"/tmp/dev.vilox.runtime-503/e6e451d56542cc64.sock.operator","protocolVersion":"2.0.0","runtimeId":"runtime_c22944eb2829caf750c4e078a9e33c4f","socket":"/tmp/dev.vilox.runtime-503/e6e451d56542cc64.sock","status":"ready","storeId":"store_45b96a3a5bf6dfc55225e65a6f917803","webURL":""}
```

## 5. plan 按 Agent / native 分流

真实 `catalog.plan` 同时请求：

```text
business-ad-skills/plugin/spark-job-diagnose  install
vilox-cases/case/test                         install
```

返回：

```json
{
  "items": [
    {
      "entry": {
        "sourceId": "business-ad-skills",
        "kind": "plugin",
        "entryId": "spark-job-diagnose",
        "revision": "e263f5378fed970d7324341b6a73d68f7e44c6344df5dd51c1d8b50e6ca2214a",
        "version": "1.0.0"
      },
      "toRevision": "e263f5378fed970d7324341b6a73d68f7e44c6344df5dd51c1d8b50e6ca2214a",
      "action": "install",
      "conflicts": [],
      "missingPermissions": []
    },
    {
      "entry": {
        "sourceId": "vilox-cases",
        "kind": "case",
        "entryId": "test",
        "revision": "sha256:709ce48b3e70ba67dc7f26b2a53784f3d3215a086c4476aa708fb30d1142f0ac"
      },
      "toRevision": "sha256:709ce48b3e70ba67dc7f26b2a53784f3d3215a086c4476aa708fb30d1142f0ac",
      "action": "install",
      "conflicts": [],
      "missingPermissions": []
    }
  ],
  "bindings": []
}
```

同计划 apply exit 0。工作区出现 Agent 包 Claude Code 投射：

```text
/tmp/vilox-market-w7.770ac2/workspace-a/.claude/skills/spark-job-diagnose
  -> /tmp/vilox-market-w7.770ac2/state/agent-packages/packages/business-ad-skills/spark-job-diagnose/e263f5378fed970d7324341b6a73d68f7e44c6344df5dd51c1d8b50e6ca2214a/skills/spark-job-diagnose
```

带工作区查询 Agent 详情：

```json
{
  "revision": "e263f5378fed970d7324341b6a73d68f7e44c6344df5dd51c1d8b50e6ca2214a",
  "metadata": {
    "workspace": {
      "installedRevision": "e263f5378fed970d7324341b6a73d68f7e44c6344df5dd51c1d8b50e6ca2214a",
      "installBaseline": "e263f5378fed970d7324341b6a73d68f7e44c6344df5dd51c1d8b50e6ca2214a",
      "enabled": true,
      "hosts": [
        {
          "host": "claude-code",
          "status": "ready",
          "scope": "project",
          "root": "/private/tmp/vilox-market-w7.770ac2/workspace-a/.claude"
        }
      ]
    }
  }
}
```

## 6. catalog.get 工作区 revision

先在 workspace A 安装 `vilox-cases/case/test` revision
`sha256:709ce48b3e70ba67dc7f26b2a53784f3d3215a086c4476aa708fb30d1142f0ac`。
发布后目录最新 revision 变为
`sha256:e18ad146b090e966d12225a4aa121bdb2b35a899050a55d37d7b08b63a4f997e`，
再在 workspace B 安装最新 revision。

对同一个 `catalog.get` 请求、同一个参数 revision，两个工作区返回：

```json
{
  "workspace": "workspace_0ee6ebcd2db298671cef62a85275f90a",
  "revision": "sha256:709ce48b3e70ba67dc7f26b2a53784f3d3215a086c4476aa708fb30d1142f0ac"
}
```

```json
{
  "workspace": "workspace_e8809454817dd17d3e896546440e48d9",
  "revision": "sha256:e18ad146b090e966d12225a4aa121bdb2b35a899050a55d37d7b08b63a4f997e"
}
```

不带 workspace：

```json
{
  "revision": "sha256:e18ad146b090e966d12225a4aa121bdb2b35a899050a55d37d7b08b63a4f997e",
  "metadata": null
}
```

这证明即将目录最新 revision 用于无工作区详情，带工作区时使用实际 selection。

## 7. plan 真实发布预览

case 加入动态 Mock 后，`catalog.plan` 返回：

```json
{
  "publishPreview": {
    "targetSource": {
      "sourceId": "vilox-cases",
      "kind": "gitlab-cases",
      "repository": "https://git.bilibili.co/xiqiang/vilox-cases.git",
      "branch": "main",
      "manifestPath": "cases/test/case.json",
      "enabled": true
    },
    "files": [
      {"change": "modify", "path": "cases/test/case.json"},
      {"change": "modify", "path": "cases/test/hello/README.md"},
      {"change": "modify", "path": "cases/test/hello/hello.vilox.ts"}
    ],
    "branchRules": [
      "protected: true",
      "direct-push: allowed"
    ],
    "authorConfirmations": [
      {
        "file": "cases/test/hello/hello.vilox.ts",
        "line": 4,
        "reason": "dynamic Mock reference requires author confirmation"
      }
    ],
    "writer": {
      "email": "xiqiang@bilibili.com",
      "id": "1676",
      "name": "席强"
    }
  }
}
```

该请求没有传 `publishPreview.targetSource`，仓库、分支和 manifestPath 由真实
catalog source 与 GitLab 项目响应生成。对同一 plan 直接 apply 返回：

```json
{
  "error": {
    "code": "PUBLISH_AUTHOR_CONFIRMATION_REQUIRED",
    "message": "cases/test/hello/hello.vilox.ts:4 dynamic Mock reference requires author confirmation"
  },
  "httpStatus": 200
}
```

确认项不会被计划响应或 apply 静默忽略。

## 8. 混合 apply 不丢 publishResult

移除需确认的动态 Mock，同一工作区再次 plan：

```text
agentpkg mount: business-ad-skills/plugin/spark-job-diagnose
native publish: vilox-cases/case/test
```

plan 的真实文件清单仍包含 `case.json`、`README.md`、`hello.vilox.ts`。
无需作者确认时 `authorConfirmations` 为空。

随后将 plan 结果传给 `catalog.apply`，exit 0：

```json
{
  "plan": {
    "items": [
      {
        "entry": {
          "sourceId": "business-ad-skills",
          "kind": "plugin",
          "entryId": "spark-job-diagnose",
          "revision": "e263f5378fed970d7324341b6a73d68f7e44c6344df5dd51c1d8b50e6ca2214a",
          "version": "1.0.0"
        },
        "fromRevision": "e263f5378fed970d7324341b6a73d68f7e44c6344df5dd51c1d8b50e6ca2214a",
        "toRevision": "e263f5378fed970d7324341b6a73d68f7e44c6344df5dd51c1d8b50e6ca2214a",
        "action": "mount",
        "conflicts": [],
        "missingPermissions": []
      },
      {
        "entry": {
          "sourceId": "vilox-cases",
          "kind": "case",
          "entryId": "test",
          "revision": "sha256:709ce48b3e70ba67dc7f26b2a53784f3d3215a086c4476aa708fb30d1142f0ac"
        },
        "action": "publish",
        "conflicts": [],
        "missingPermissions": []
      }
    ],
    "bindings": []
  },
  "publishResult": {
    "commit": "6fff95e45023927f313ce55d0b7ad7a8776d496f",
    "status": "merged"
  }
}
```

远端 commit 内容：

```text
$ git -C /tmp/vilox-market-w7.770ac2/state/catalog-cache/vilox-cases \
    show 6fff95e45023927f313ce55d0b7ad7a8776d496f:cases/test/hello/hello.vilox.ts

import { test } from "@vilox/test";

test("w7 mixed publish", async () => {});
```

这证明 native publish 已真实完成，并且混合路径把 `publishResult` 送入最终响应。

## 9. 未验证 / 边界

- 保护分支只验证了当前仓的 `direct-push: allowed` 路径，没有制造
  `merge-request-required` 的特殊仓库。
- `catalog.get` 的目录回退读取当前 catalog 最新条目。契约当前没有历史 entry
  索引，因此 `revision` 参数不用于检出旧目录内容，只用于请求身份兼容。
- Agent 包依赖检查将缺失的外部 CLI 和账号配置写入 plan
  `missingPermissions`。依赖检查器本身来自 W3，本卡未重写其候选 CLI 识别规则。
- 未验证其他生产仓、非测试项目凭据或设备执行链。

## 10. Engine 清理

验证完成后通过：

```text
vilox engine stop --drain --wait
```

停止结果 phase=`stopped`，schemaHash
`8fcab4a9124cd42a8518889df8e042e82eb5783d498a0e763b83fbb70772a28a`。
随后检查临时 Engine 进程和 socket 均不存在。
