# W6 发布链完整性验证

验证时间：2026-12-07（America/Los_Angeles）

施工区：

```text
/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/vilox-market
```

分支：`feature/market`

代码基线：`3ced26b321136deb7a8cfc2bf78ae5e84b1fbcb3`

本线程未 commit。代码改动仅在本线程授权的
`engine/internal/api/publish_ops.go`、`engine/internal/casepkg/` 和
`work/market/w6/`。未操作设备。真实写操作只发生在
`xiqiang/vilox-cases` 测试仓。`GITLAB_TOKEN` 仅从环境读取，未写入文档或日志。

## 1. 修法

### 1.1 Case 发布使用工作区实时编辑

`engine/internal/api/publish_ops.go` 的原实现从 catalog cache 读取案例目录。现在
`ApplyPublishInput` 和 `PreviewPublishInput` 对 case 调用
`workspaceCasePublishInput`，执行以下链路：

```text
workspace cases/<id>/case.json
  -> casepkg.Collect
  -> casepkg.BuildPackage
  -> publish.CasePackageInput
  -> publish.PreviewPublish / publish.Publish
```

同时修正了 case 发布路径错误。原 `publishInput` 把 case 当作 plugin 读取
`Variants`，真实结果为空并返回 `PUBLISH_SOURCE_AMBIGUOUS`。现在 case 直接读取
`catalog-cache/<sourceId>/cases/<entryId>`。

`casepkg.Collect` 以入口公共目录生成包内路径，会把
`hello/README.md`、`hello/hello.vilox.ts` 扁平化为根文件。发布构造层现在按
`cases/<id>` 重新归一化路径，并把工作区 `case.json` 声明但代码未直接引用的
data 文件补入 collection。

动态 import、dynamic Mock、dynamic data 和视觉基线确认由
`casepkg.Collect` 返回。当前 apply 遇到这些 confirmation 返回
`PUBLISH_AUTHOR_CONFIRMATION_REQUIRED`，不会发布不确定内容。

### 1.2 Case 升级按安装基线判定

原 `casepkg.Install` 只比较本地文件与上游新文件。任何上游内容变化都会被当作
本地冲突，因此干净 case 无法升级。

现在 `Install` 读取 `.vilox/casepkg/installs/<id>.json`：

| 本地状态 | 结果 |
| --- | --- |
| 本地摘要等于上游摘要 | `reused` |
| 本地摘要等于安装基线摘要 | 覆盖为新上游并更新基线与 install record |
| 本地摘要既不等于基线也不等于上游 | 返回冲突 |

冲突结果携带 baseline、local、upstream 三个摘要。apply 在写文件前完成全部冲突
检查，冲突时不会覆盖任何案例文件。

## 2. 静态检查

```text
cd engine
go build ./...
go vet ./...
gofmt -l ./internal ./cmd
```

以上命令均 exit 0，`gofmt` 无输出。

```text
python3 contracts/generate.py --check
Checked 20 files; f185ef3b30dbbf83e906615102e6d37c550c2777b2efa258f34d5dd1eddf8966
```

命令 exit 0。本线程未修改 contracts。

## 3. 工作区实时发布

首个临时 Engine：

```text
root: /tmp/vilox-market-w6.hNO0ha
workspaceId: workspace_541f70771a337f015e88c64a58e96900
```

先安装 `vilox-cases/test`，再在工作区
`cases/test/hello/README.md` 追加：

```text
W6_LIVE_EDIT_2026_12_07T09_17_56Z
```

本地目录原本包含：

```text
cases/test/case.json
cases/test/hello/README.md
cases/test/hello/hello.vilox.ts
```

发布前远端 `main`：

```text
2708ed3ff964a03d209458bf7d20acab94e402f7	refs/heads/main
```

发布成功产生：

```text
12f616d742c9d0fc7db1cea870e929435bcb3881	refs/heads/main
```

在 commit `12f616d742c9d0fc7db1cea870e929435bcb3881` 读取
`cases/test/hello/README.md`：

```text
vilox publish verification update
W6_LIVE_EDIT_2026_12_07T09_17_56Z
```

同一 commit 的 `cases/test/case.json` 保留：

```json
{
  "entries": ["hello/hello.vilox.ts"],
  "files": [
    {"path":"hello/README.md","target":"cases/test/hello/README.md","kind":"data"},
    {"path":"hello/hello.vilox.ts","target":"cases/test/hello/hello.vilox.ts","kind":"case"}
  ]
}
```

这证明发布输入来自工作区实时文件，而不是 catalog cache 中未编辑的旧包。

归一化修复前的一次试验提交 `96c43d5` 曾留下根级
`cases/test/hello.vilox.ts`。后续删除提交：

```text
a8a7c2ce7adebc611ad0e6c5883d67d1cb4bdd66	w6 remove flattened test artifact
```

最终 `cases/test` 树只有：

```text
cases/test/case.json
cases/test/hello/README.md
cases/test/hello/hello.vilox.ts
```

根级旧文件请求现在返回 HTTP 404。

## 4. 混合 plan 一次 apply

为避免前面迭代状态影响，使用全新 Engine state：

```text
root: /tmp/vilox-market-w6mixed.Qsm4VS
workspaceId: workspace_05f7e859386f53d9264a34bfbaad9ad2
plan: work/market/w6/plans/mixed-final.json
```

工作区预先放入 `cases/test`，并把入口改为：

```typescript
test("mixed live publish", async () => {});
```

同一计划包含：

```text
case install: vilox-cases/e2e-hello
agentpkg install: business-ad-skills/business-cli
case publish: vilox-cases/test
```

发布前远端 `main`：

```text
f81aa2194b320ce62e1560b6ccde6458e0c5decc	refs/heads/main
```

`catalog.apply` exit 0。真实响应：

```json
{
  "plan": {
    "items": [
      {
        "entry": {
          "sourceId": "vilox-cases",
          "kind": "case",
          "entryId": "e2e-hello",
          "revision": "sha256:35180d1333c371dea4bf75dbdb0ad1cec61d901aa11ba0353f25b96e52503681"
        },
        "toRevision": "sha256:35180d1333c371dea4bf75dbdb0ad1cec61d901aa11ba0353f25b96e52503681",
        "action": "install",
        "conflicts": [],
        "missingPermissions": []
      },
      {
        "entry": {
          "sourceId": "business-ad-skills",
          "kind": "plugin",
          "entryId": "business-cli",
          "revision": "cd8915a695fd6c186c3d99ec8e1d703f0f040c412b0b04a55eb262097cf9ea6d",
          "version": "0.2.0"
        },
        "toRevision": "cd8915a695fd6c186c3d99ec8e1d703f0f040c412b0b04a55eb262097cf9ea6d",
        "action": "install",
        "conflicts": [],
        "missingPermissions": []
      },
      {
        "entry": {
          "sourceId": "vilox-cases",
          "kind": "case",
          "entryId": "test",
          "revision": "sha256:0eed977d338f3ad44c95a65073c263d4c2fd896996cc39e6b2ec648482dae12a"
        },
        "action": "publish",
        "conflicts": [],
        "missingPermissions": []
      }
    ],
    "bindings": [],
    "publishPreview": {
      "targetSource": {
        "sourceId": "vilox-cases",
        "kind": "gitlab-cases",
        "repository": "https://git.bilibili.co/xiqiang/vilox-cases.git",
        "branch": "main",
        "manifestPath": "cases/test/case.json",
        "enabled": true
      },
      "files": [],
      "branchRules": [],
      "writer": {"id": "caller", "name": "caller"}
    }
  }
}
```

发布产生：

```text
bfe585bd183a85e1ca46e6c6cd308ffc29d89b7c	publish case test
```

远端 `cases/test/hello/hello.vilox.ts`：

```typescript
import { test } from "@vilox/test";

test("mixed live publish", async () => {});
```

文件落位：

```text
/tmp/vilox-market-w6mixed.Qsm4VS/workspace/cases/e2e-hello/case.json
/tmp/vilox-market-w6mixed.Qsm4VS/workspace/cases/e2e-hello/hello.vilox.ts
/tmp/vilox-market-w6mixed.Qsm4VS/workspace/.claude/skills/business-cli
/tmp/vilox-market-w6mixed.Qsm4VS/workspace/.claude/commands/business-cli/mule-cleanup.md
```

Agent 包 library：

```text
/tmp/vilox-market-w6mixed.Qsm4VS/state/agent-packages/packages/business-ad-skills/business-cli/cd8915a695fd6c186c3d99ec8e1d703f0f040c412b0b04a55eb262097cf9ea6d/
```

两个 `.claude` 入口均是指向上述 revision 目录的符号链接。case 与 agentpkg
落点互不覆盖。

`catalog.check`：

```json
[
  {
    "entry": {
      "sourceId": "business-ad-skills",
      "kind": "plugin",
      "entryId": "business-cli",
      "revision": "cd8915a695fd6c186c3d99ec8e1d703f0f040c412b0b04a55eb262097cf9ea6d"
    },
    "reason": "entry package content digest matches the installed baseline",
    "status": "current"
  },
  {
    "entry": {
      "sourceId": "vilox-cases",
      "kind": "case",
      "entryId": "e2e-hello",
      "revision": "sha256:35180d1333c371dea4bf75dbdb0ad1cec61d901aa11ba0353f25b96e52503681"
    },
    "reason": "entry package content digest matches the installed baseline",
    "status": "current"
  }
]
```

底层三类动作都已执行。混合响应仍缺 `publishResult`，原因见第 7 节。

## 5. 干净 Case 升级

对 `vilox-cases/e2e-hello` 推送上游提交：

```text
6bbee2de2b00482ba20f8b2ada7bde5ef72a6199	w6 case upgrade e2e-hello
```

本地文本从 `e2e hello updated` 变为：

```typescript
import { test, expect } from "@vilox/test";

test("e2e hello", async ({ ui }) => {
  await expect(ui.text("e2e hello upgraded")).toBeVisible();
});
```

`catalog.check` 返回：

```json
[
  {
    "entry": {
      "sourceId": "vilox-cases",
      "kind": "case",
      "entryId": "e2e-hello",
      "revision": "sha256:4a67daacb1750cae3ef32e9b2a5cbea7f88221cc4fc4d2d33d3243e14c75a956"
    },
    "reason": "entry package content digest changed",
    "status": "update"
  }
]
```

新 catalog revision：

```text
sha256:35180d1333c371dea4bf75dbdb0ad1cec61d901aa11ba0353f25b96e52503681
```

`catalog.plan` 产生无冲突 upgrade。`catalog.apply` exit 0，返回相同 plan。升级后：

```text
workspace/cases/e2e-hello/hello.vilox.ts
  e2e hello upgraded

workspace/.vilox/casepkg/installs/e2e-hello.json
  Digest sha256:c28e86f1825ffb4d24dd7b9a33901403144594caf2c7df4ef18f5de440106ee1
```

再次 `catalog.check`：

```json
[
  {
    "entry": {
      "sourceId": "vilox-cases",
      "kind": "case",
      "entryId": "e2e-hello",
      "revision": "sha256:35180d1333c371dea4bf75dbdb0ad1cec61d901aa11ba0353f25b96e52503681"
    },
    "reason": "entry package content digest matches the installed baseline",
    "status": "current"
  }
]
```

## 6. 本地编辑与上游更新冲突

先把 `vilox-cases/test` 升级到 revision
`sha256:2aecc8f895fc2dd91ccf7fc54e7ce46ca2cf77a30649dc8cd242b3e45df11768`。
随后本地入口改为：

```typescript
test("local selector edit", async () => {});
```

在测试仓推送不同上游内容：

```text
f81aa2194b320ce62e1560b6ccde6458e0c5decc	w6 upstream selector edit
```

`catalog.check` 返回 `update`。apply 在写入前停止：

```json
{
  "error": {
    "code": "CASE_INSTALL_CONFLICT",
    "message": "cases/test/hello/hello.vilox.ts (baseline=sha256:c34f6e4390d7c0a99bfffc4fe78967947f46b750c84e97f60682a89572fc4d40 local=sha256:5bcca751773282545b0f1660b2f49ec4d9f66224a13bed9847184636af46108b upstream=sha256:20abf815cd397ab95b00f6887b9a474b3e8caf5392e1c43ceba0795110f9d6f0)"
  }
}
```

冲突后本地文件仍为：

```typescript
test("local selector edit", async () => {});
```

这证明没有无声覆盖。当前 API 提供的是三方摘要，没有文本 unified diff。

## 7. Author confirmation 与剩余接线

在工作区入口加入：

```typescript
const mockName = "dynamic";
await context.net.mock(mockName);
```

`catalog.plan` 的真实返回仍是：

```json
{
  "items": [
    {
      "entry": {
        "sourceId": "vilox-cases",
        "kind": "case",
        "entryId": "test",
        "revision": "sha256:0eed977d338f3ad44c95a65073c263d4c2fd896996cc39e6b2ec648482dae12a"
      },
      "action": "publish",
      "conflicts": [],
      "missingPermissions": []
    }
  ],
  "bindings": [],
  "publishPreview": {
    "targetSource": {
      "sourceId": "vilox-cases",
      "kind": "gitlab-cases",
      "repository": "https://git.bilibili.co/xiqiang/vilox-cases.git",
      "branch": "main",
      "manifestPath": "cases/test/case.json",
      "enabled": true
    },
    "files": [],
    "branchRules": [],
    "writer": {"id": "caller", "name": "caller"}
  }
}
```

plan 中没有文件列表和 author confirmation。apply 正确拒绝：

```json
{
  "error": {
    "code": "PUBLISH_AUTHOR_CONFIRMATION_REQUIRED",
    "message": "cases/test/hello/hello.vilox.ts:5 dynamic Mock reference requires author confirmation"
  }
}
```

被拒绝的 apply 没有推进远端 `main`。

完成 workspace root 的符号链接展开修正后，用同一临时 Engine 把入口改为：

```typescript
test("final canonical publish", async () => {});
```

再次 apply 同一个 publish-only plan，真实返回：

```json
{
  "plan": {
    "items": [
      {
        "entry": {
          "sourceId": "vilox-cases",
          "kind": "case",
          "entryId": "test",
          "revision": "sha256:0eed977d338f3ad44c95a65073c263d4c2fd896996cc39e6b2ec648482dae12a"
        },
        "action": "publish",
        "conflicts": [],
        "missingPermissions": []
      }
    ],
    "bindings": [],
    "publishPreview": {
      "targetSource": {
        "sourceId": "vilox-cases",
        "kind": "gitlab-cases",
        "repository": "https://git.bilibili.co/xiqiang/vilox-cases.git",
        "branch": "main",
        "manifestPath": "cases/test/case.json",
        "enabled": true
      },
      "files": [],
      "branchRules": [],
      "writer": {"id": "caller", "name": "caller"}
    }
  },
  "publishResult": {
    "commit": "7c7dfec2e6830cfddbf930bb08323fd4c05ed7ca",
    "status": "merged"
  }
}
```

远端 `main` 前进到：

```text
7c7dfec2e6830cfddbf930bb08323fd4c05ed7ca	refs/heads/main
```

`cases/test/hello/hello.vilox.ts`：

```typescript
import { test } from "@vilox/test";

test("final canonical publish", async () => {});
```

最终远端 `cases/test` 树仍是 `case.json`、`hello/README.md`、
`hello/hello.vilox.ts`，没有重新出现根级扁平文件。这次成功发布发生在最终代码
和最后一次 `go build` / `go vet` / `gofmt` 之后。

以下两项必须由本线程边界外的 owner 联调：

1. `contracts/schema.json` 的 `PublishPreview` 需要增加
   `authorConfirmations`，元素字段与 `casepkg.AuthorConfirmation` 对齐。
   `catalog_ops.go` 的 `catalogPlan` 必须在 plan 阶段用真实 workspace ID 构造
   publish input，调用真实 preview，并把 `files`、`branchRules`、
   `authorConfirmations` 写回 `plan.PublishPreview`。当前 `catalogPlan` 只是复制
   调用方传入的 preview。
2. `agentpkg_apply.go` 的混合分支丢弃了 native apply 返回的
   `publishResult`。第 4 节混合 apply 实际完成发布并产生 `bfe585b`，但响应只有
   `plan`。混合路径需要把 native 结果中的 `publishResult` 合并回最终响应。

当前 plan 不会预检本地编辑与上游更新的冲突，冲突只在实际 apply 时由
`casepkg.Install` 返回。若要求 plan 阶段展示内容级三方差异，还需要 owner 决定
baseline 内容快照的持久化位置，并接线现有 `casepkg.Diff`。

## 8. Engine 清理

两个临时 Engine 均通过 `engine stop --drain --wait` 停止，返回
`phase: stopped`。

清理后检查：

```text
temp *.sock: 无
temp Engine processes: 无
```
