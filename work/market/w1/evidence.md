# W1 市场端到端验证证据

验证时间：2026-12-07（America/Los_Angeles）

工作区：`/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/vilox-market`

分支：`feature/market`

远端写操作仅使用：

- `https://git.bilibili.co/xiqiang/vilox-cases.git`

本任务未连接或操作任何手机、模拟器或设备执行器。

## 1. Engine 启动与停止

临时目录：

```text
/tmp/vilox-market-w1.PPlkFM
```

首次目录创建后，`runtime` 与 `state` 的权限必须为 `0700`。临时目录不能与：

```text
VILOX_RUNTIME_ROOT=/tmp/vilox-market-w1.PPlkFM/runtime
--state /tmp/vilox-market-w1.PPlkFM/state
```

重叠。Engine 与 CLI 都必须设置同一个 `VILOX_RUNTIME_ROOT`，否则 CLI 会读取用户默认 runtime 登记并连接到另一个 Engine。

启动方法：

```sh
W1_ROOT=/tmp/vilox-market-w1.PPlkFM
mkdir -p "$W1_ROOT/bin" "$W1_ROOT/runtime" "$W1_ROOT/state"
chmod 700 "$W1_ROOT/runtime" "$W1_ROOT/state"

cd engine
go build -o "$W1_ROOT/bin/vilox-engine" ./cmd/vilox-engine
go build -o "$W1_ROOT/bin/vilox" ./cmd/vilox

env \
  VILOX_RUNTIME_ROOT="$W1_ROOT/runtime" \
  GITLAB_TOKEN="$GITLAB_TOKEN" \
  "$W1_ROOT/bin/vilox-engine" --state "$W1_ROOT/state"
```

`GITLAB_TOKEN` 只从环境传入，未写入日志或本文档。

真实 ready 输出：

```json
{"operatorSocket":"/tmp/dev.vilox.runtime-503/108e943ed6073559.sock.operator","protocolVersion":"2.0.0","runtimeId":"runtime_f5d9e881d87853d41aa09afd87da36c0","socket":"/tmp/dev.vilox.runtime-503/108e943ed6073559.sock","status":"ready","storeId":"store_bcc17c72e831c6d5bf86a3d8c0af2035","webURL":""}
```

CLI 握手输出：

```json
{"runtimeId":"runtime_f5d9e881d87853d41aa09afd87da36c0","storeId":"store_bcc17c72e831c6d5bf86a3d8c0af2035","stateRoot":"/tmp/vilox-market-w1.PPlkFM/state","socket":"/tmp/dev.vilox.runtime-503/108e943ed6073559.sock","operatorSocket":"/tmp/dev.vilox.runtime-503/108e943ed6073559.sock.operator","pid":22948,"startedAt":"2026-12-07T09:02:34.692354Z","protocolVersion":"2.0.0","schemaHash":"f185ef3b30dbbf83e906615102e6d37c550c2777b2efa258f34d5dd1eddf8966","phase":"ready","inFlight":0}
```

停止方法：

```sh
env \
  VILOX_RUNTIME_ROOT="$W1_ROOT/runtime" \
  "$W1_ROOT/bin/vilox" --state "$W1_ROOT/state" \
  engine stop --drain --wait
```

真实停止输出：

```json
{"runtimeId":"runtime_f5d9e881d87853d41aa09afd87da36c0","storeId":"store_bcc17c72e831c6d5bf86a3d8c0af2035","stateRoot":"/tmp/vilox-market-w1.PPlkFM/state","socket":"/tmp/dev.vilox.runtime-503/108e943ed6073559.sock","operatorSocket":"/tmp/dev.vilox.runtime-503/108e943ed6073559.sock.operator","pid":22948,"startedAt":"2026-12-07T09:02:34.692354Z","protocolVersion":"2.0.0","schemaHash":"f185ef3b30dbbf83e906615102e6d37c550c2777b2efa258f34d5dd1eddf8966","phase":"stopped","inFlight":0}
```

停止后复查：

```text
stop exit=0
status exit=0
phase=stopped
temp processes: 无
temp sockets: 无
```

## 2. catalog.list 与 source 解析修复

首次真实 `catalog.list` 只返回 126 条 plugin：

```json
{"count":126,"bySource":[{"sourceId":"business-ad-skills","kind":"plugin","count":40},{"sourceId":"personal-skills","kind":"plugin","count":86}]}
```

症状：

- `vilox-cases` 已成功 clone 到 `state/catalog-cache/vilox-cases`，但 catalog 无 case。
- `vilox-market` 已成功 clone 到 `state/catalog-cache/vilox-market`，但 catalog 无 resource。
- case 仓实际文件是 `cases/test/case.json`。
- resource 仓实际文件是 `resources/kntr.json`、`resources/bapis.json`。

根因：

- `engine/internal/extensions/gitlabsource.go` 把所有 source 都当作 plugin marketplace，只读 `.claude-plugin/marketplace.json` 和 `.agents/plugins/marketplace.json`。
- catalog 编排层把 source error 合并进内部 source 记录，但 `catalog.list` 契约只返回 entries，因此这两类读取错误在 list 输出中不可见。

修法：

- 在 `readGitLabCatalog` 按 source kind 分派。
- case 使用现有 `casepkg.LoadManifest` 与 `casepkg.ContentDigest`。
- resource 使用 `resources/*.json` 的严格字段读取与 JSON 内容 SHA-256。
- 资源 catalog 的 `Reference` 增加内存中的内容修订，Mount 时按该摘要校验 `entryRef.revision`，不再把整仓 HEAD 当作单资源修订。

修复后真实 `catalog.list` 汇总：

```json
{
  "count": 129,
  "bySource": [
    {"sourceId":"business-ad-skills","kind":"plugin","count":40},
    {"sourceId":"personal-skills","kind":"plugin","count":86},
    {"sourceId":"vilox-cases","kind":"case","count":1},
    {"sourceId":"vilox-market","kind":"resource","count":2}
  ]
}
```

`vilox-cases` 条目：

```json
{
  "sourceId": "vilox-cases",
  "kind": "case",
  "entryId": "test",
  "revision": "sha256:e8a4cc0f5e3dcb9630ab7760b7b780a8b1129862a02ecf329061a8696fdf4beb",
  "displayName": "哔哩哔哩 · test",
  "components": [
    {"name":"case.json","path":"cases/test/case.json","type":"case"},
    {"name":"README.md","path":"cases/test/hello/README.md","type":"data"},
    {"name":"hello.vilox.ts","path":"cases/test/hello/hello.vilox.ts","type":"case"}
  ]
}
```

`vilox-market` 资源条目：

```json
[
  {
    "sourceId": "vilox-market",
    "kind": "resource",
    "entryId": "bapis",
    "revision": "sha256:55f7605c658679b68284ab01337a5e4eadab58ca7a8e04f3104109115dff52f4",
    "displayName": "bapis 协议",
    "version": "follow-build",
    "components": [{"name":"bapis 协议","path":"resources/bapis.json","type":"protocol"}]
  },
  {
    "sourceId": "vilox-market",
    "kind": "resource",
    "entryId": "kntr",
    "revision": "sha256:5e9af08a8d3caf0e0c8fd558194bb28f545eeb4a283db9fd71a9b29cb2716e79",
    "displayName": "KNTR 源码",
    "version": "follow-build",
    "components": [{"name":"KNTR 源码","path":"resources/kntr.json","type":"code"}]
  }
]
```

## 3. 发布 case

发布使用现有 `internal/publish.PreviewPublish`、`internal/publish.Publish` 与 `internal/casepkg`，目标是 `xiqiang/vilox-cases` 的 `main`。

首次发布 preview：

```json
{
  "files": [
    {"change":"add","path":"cases/e2e-hello/case.json"},
    {"change":"add","path":"cases/e2e-hello/hello.vilox.ts"}
  ],
  "targetSource": {
    "sourceId": "vilox-cases",
    "kind": "gitlab-cases",
    "repository": "https://git.bilibili.co/xiqiang/vilox-cases.git",
    "branch": "main",
    "manifestPath": "cases/e2e-hello/case.json",
    "enabled": true
  }
}
```

首次发布 result：

```json
{"commit":"15094165f1a03332f3b4e8fea659c9b62e112750","status":"merged"}
```

远端核实：

```text
15094165f1a03332f3b4e8fea659c9b62e112750	refs/heads/main
```

## 4. 乙视角发现与安装

创建干净工作区：

```json
{"workspaceId":"workspace_102232d396546559e7bcc463835283b4","name":"W1 B viewer","root":"/private/tmp/vilox-market-w1.PPlkFM/workspace-b"}
```

发布后先调用 `catalog.check` 强制刷新 catalog 缓存，再调用：

```sh
vilox --workspace workspace_102232d396546559e7bcc463835283b4 \
  catalog list --search e2e-hello --json
```

真实返回：

```json
{
  "sourceId": "vilox-cases",
  "kind": "case",
  "entryId": "e2e-hello",
  "revision": "sha256:2f27392d88f4d4f839ef88b7a64d7fe885c31fc7a033540a9b27e97cc7974962",
  "displayName": "哔哩哔哩 · e2e-hello",
  "components": [
    {"name":"case.json","path":"cases/e2e-hello/case.json","type":"case"},
    {"name":"hello.vilox.ts","path":"cases/e2e-hello/hello.vilox.ts","type":"case"}
  ]
}
```

`catalog.plan`：

```json
{
  "items": [
    {
      "entry": {
        "sourceId": "vilox-cases",
        "kind": "case",
        "entryId": "e2e-hello",
        "revision": "sha256:2f27392d88f4d4f839ef88b7a64d7fe885c31fc7a033540a9b27e97cc7974962"
      },
      "toRevision": "sha256:2f27392d88f4d4f839ef88b7a64d7fe885c31fc7a033540a9b27e97cc7974962",
      "action": "install",
      "conflicts": [],
      "missingPermissions": []
    }
  ],
  "bindings": []
}
```

`catalog.apply` 返回相同的 install plan。

工作区真实文件：

```text
/tmp/vilox-market-w1.PPlkFM/workspace-b/cases/e2e-hello/case.json
/tmp/vilox-market-w1.PPlkFM/workspace-b/cases/e2e-hello/hello.vilox.ts
/tmp/vilox-market-w1.PPlkFM/workspace-b/.vilox/casepkg/installs/e2e-hello.json
```

`case.list` 真实返回：

```json
[{"path":"cases/e2e-hello/hello.vilox.ts","title":"e2e hello","platforms":[],"verified":false}]
```

首次安装修复前，`catalog.apply` 只写 workspace selection，不调用 casepkg。修复后：

- API 为 case plan 提供 catalog cache 中的 `cases/<id>` 包目录。
- `extensions.Manager.CatalogApply` 在首次安装及修订变化时调用 `casepkg.Install`。
- case/resource selection 写入 `InstallBaseline`，供查新比较。

## 5. 查新

发布 case 更新：

```json
{
  "preview": [
    {"change":"modify","path":"cases/e2e-hello/case.json"},
    {"change":"modify","path":"cases/e2e-hello/hello.vilox.ts"}
  ],
  "result": {"commit":"9c6988a7c0d362bb4c04ac766d05a1879320bfc5","status":"merged"}
}
```

远端：

```text
9c6988a7c0d362bb4c04ac766d05a1879320bfc5	refs/heads/main
```

乙工作区 `catalog.check`：

```json
[
  {
    "entry": {
      "sourceId": "vilox-cases",
      "kind": "case",
      "entryId": "e2e-hello",
      "revision": "sha256:2f27392d88f4d4f839ef88b7a64d7fe885c31fc7a033540a9b27e97cc7974962"
    },
    "reason": "entry package content digest changed",
    "status": "update"
  }
]
```

升级 preview 真实返回：

```json
{
  "fromRevision": "sha256:2f27392d88f4d4f839ef88b7a64d7fe885c31fc7a033540a9b27e97cc7974962",
  "toRevision": "sha256:4a67daacb1750cae3ef32e9b2a5cbea7f88221cc4fc4d2d33d3243e14c75a956",
  "action": "upgrade",
  "conflicts": [],
  "missingPermissions": []
}
```

无关文件变更：

- commit：`2708ed3ff964a03d209458bf7d20acab94e402f7`
- 内容：只追加 case 仓根级 `README.md`
- 远端 `main` 已核实为该 commit

无关提交后对未变化的 `test` 做精确 check：

```json
[
  {
    "entry": {
      "sourceId": "vilox-cases",
      "kind": "case",
      "entryId": "test",
      "revision": "sha256:e8a4cc0f5e3dcb9630ab7760b7b780a8b1129862a02ecf329061a8696fdf4beb"
    },
    "reason": "entry package content digest matches the installed baseline",
    "status": "current"
  }
]
```

这说明查新按 case 清单内容摘要判断，不会因同仓无关 README 提交误报。

## 6. 资源挂载

`catalog.list --kind resource` 返回 `kntr`、`bapis`。将 `kntr` 以默认 `follow-build` 策略挂到乙工作区：

```json
{
  "input": "resource:kntr",
  "entryRef": {
    "sourceId": "vilox-market",
    "kind": "resource",
    "entryId": "kntr",
    "revision": "sha256:5e9af08a8d3caf0e0c8fd558194bb28f545eeb4a283db9fd71a9b29cb2716e79"
  },
  "versionPolicy": "follow-build"
}
```

`catalog.plan` 与 `catalog.apply` 均返回：

```json
{
  "action": "install",
  "conflicts": [],
  "missingPermissions": [],
  "bindings": [
    {
      "input": "resource:kntr",
      "entryRef": {
        "sourceId": "vilox-market",
        "kind": "resource",
        "entryId": "kntr",
        "revision": "sha256:5e9af08a8d3caf0e0c8fd558194bb28f545eeb4a283db9fd71a9b29cb2716e79"
      },
      "versionPolicy": "follow-build"
    }
  ]
}
```

持久化文件：

```text
/tmp/vilox-market-w1.PPlkFM/state/workspaces/workspace_102232d396546559e7bcc463835283b4/resources.json
```

真实内容包含：

```json
{
  "binding": {
    "input": "resource:kntr",
    "entryRef": {
      "sourceId": "vilox-market",
      "kind": "resource",
      "entryId": "kntr",
      "revision": "sha256:5e9af08a8d3caf0e0c8fd558194bb28f545eeb4a283db9fd71a9b29cb2716e79"
    },
    "versionPolicy": "follow-build"
  },
  "reference": {
    "id": "kntr",
    "kind": "code",
    "name": "KNTR 源码",
    "repository": "git@git.bilibili.co:app/kntr.git",
    "defaultVersionPolicy": "follow-build"
  }
}
```

修复前 Engine 没有创建或注入 `resources.Manager`，catalog.apply 只保存 selection binding。修复后：

- Engine 从同一组 preset catalog source 创建 resource catalog。
- `resources.Manager` 同时注入 protocol source 与 API server。
- catalog.apply 在保存 workspace selection 前调用 Mount，并把真实 binding 写回计划。

## 7. 修复文件

| 文件 | 症状 | 根因 | 修法 |
| --- | --- | --- | --- |
| `engine/internal/extensions/gitlabsource.go` | case/resource source 被吞掉 | 所有 source 都按 plugin marketplace 解析 | 按 kind 分派 case/resource/plugin 读取 |
| `engine/internal/extensions/workspace.go` | case plan 成功但工作区无文件 | CatalogApply 只改 selection | 调用 `casepkg.Install`，保存真实 InstallBaseline |
| `engine/internal/api/catalog_ops.go` | case 包目录没有进入 workspace package input | API 只映射 plugin 字段 | 为 case 条目传入 catalog cache 包目录 |
| `engine/internal/api/catalog.go` | API 没有 resource catalog | preset source 只服务 list 解析 | 从同一 preset 创建 `resources.RemoteCatalog` |
| `engine/internal/resources/types.go` | resource entry revision 与 Mount 校验不一致 | Mount 只接受整仓 HEAD | Reference 保存资源文件内容修订 |
| `engine/internal/resources/catalog.go` | resource 摘要未生成 | 资源读取只保留仓库 revision | 为每个 `resources/*.json` 计算 `sha256:` |
| `engine/internal/resources/manager.go` | 内容修订会被错误拒绝 | 固定比较 catalog 整仓 HEAD | 单资源有内容修订时按内容修订校验 |
| `engine/internal/api/server.go` | catalog.apply 无资源管理入口 | Server 未持有 resources manager | 增加 `Resources` |
| `engine/cmd/vilox-engine/engine.go` | 资源 Mount 能力未进入真实 Engine | manager 只存在于包级验证 | 创建并注入 resources manager |

## 8. 检查结果

最终检查：

```text
engine: go build ./...              exit 0
engine: go vet ./...                exit 0
engine: gofmt -l ./internal ./cmd   无输出
contracts/generate.py --check       exit 0（20 files）
git diff --check                    exit 0
```

验证局限：

- `follow-build` resource 已真实 Mount 并持久化，但未传构建标识，因此 `resolvedRevision` 为空符合现有资源语义。实际 KNTR / bapis 提交解析仍需在后续构建链路验证。
- case 更新后的 `catalog.plan` 已验证生成 `upgrade`。本次任务验收止于 update 查新，未执行 case 升级安装。
- 发布路径直接调用现有 `publish` 包完成，真实写入 `xiqiang/vilox-cases`。没有操作其他 GitLab 仓。
- 未连接设备，未验证 case 在设备上的执行结果。
