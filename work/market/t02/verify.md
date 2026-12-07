# T02 工作区安装验证

## 编译

在 `engine/` 执行：

```text
go build ./internal/extensions/...
go vet ./internal/extensions/...
```

两条命令退出码均为 0。

## 验证程序

验证入口：`work/market/t02/verify/main.go`

运行命令：

```text
cd work/market/t02/verify
go run .
```

实际输出：

```json
{
  "versions": [
    "1.0.0",
    "2.0.0"
  ],
  "a": {
    "resolvedVersion": "1.0.0",
    "acquiredVersion": "1.0.0",
    "enabled": true
  },
  "b": {
    "resolvedVersion": "2.0.0",
    "acquiredVersion": "2.0.0",
    "enabled": true
  },
  "afterBDisable": {
    "resolvedVersion": "1.0.0",
    "acquiredVersion": "1.0.0",
    "enabled": true,
    "acquireError": "PLUGIN_DISABLED"
  },
  "concurrentReads": 40,
  "concurrentWrites": 2,
  "legacyPlan": {
    "items": [
      {
        "entry": {
          "sourceId": "test-source",
          "kind": "plugin",
          "entryId": "plugin-x",
          "revision": "revision-v2",
          "displayName": "Plugin X 2",
          "version": "2.0.0"
        },
        "toRevision": "revision-v2",
        "action": "mount",
        "conflicts": [],
        "missingPermissions": []
      }
    ],
    "bindings": []
  },
  "conflictPlan": {
    "items": [
      {
        "entry": {
          "sourceId": "test-source",
          "kind": "plugin",
          "entryId": "plugin-x",
          "revision": "revision-v2",
          "displayName": "Plugin X 2",
          "version": "2.0.0"
        },
        "toRevision": "revision-v2",
        "action": "mount",
        "conflicts": [
          {
            "code": "incompatible-plugin-version",
            "entries": [
              {
                "sourceId": "cases",
                "kind": "case",
                "entryId": "case-one",
                "revision": "case-rev-one"
              },
              {
                "sourceId": "cases",
                "kind": "case",
                "entryId": "case-two",
                "revision": "case-rev-two"
              }
            ],
            "message": "同一插件的 Case 依赖声明了不兼容版本"
          }
        ],
        "missingPermissions": []
      }
    ],
    "bindings": []
  },
  "globalActive": "2.0.0",
  "failureError": "PLUGIN_COMMAND_CONFLICT",
  "failureSelections": 0,
  "afterRuntimeReset": {
    "resolvedVersion": "1.0.0",
    "acquiredVersion": "1.0.0",
    "enabled": true
  }
}
```

`failureSelections=0` 来自一次中途失败验证：计划包含两个待安装插件，第一个安装成功，第二个因命令冲突失败；失败后工作区选择仍为空。该结果证明选择写入发生在全部安装之后，不证明失败安装产生的本机不可变制品会被回收。

## 接口

```go
func (m Manager) Versions(id string) ([]Installed, error)
func (m Manager) WorkspaceSelection(ctx context.Context, workspaceID string) (WorkspaceSelection, error)
func (m Manager) ResolveWorkspace(ctx context.Context, workspaceID, entryID string) (WorkspaceEntry, error)
func (m Manager) AcquireWorkspace(ctx context.Context, workspaceID, entryID string) (Installed, func(), error)
func (m Manager) WorkspaceRunBindings(ctx context.Context, workspaceID string) (contracts.RunBindings, error)
func (m Manager) CatalogPlan(ctx context.Context, workspaceID string, requested contracts.CatalogPlan, input WorkspaceCatalogInput) (contracts.CatalogPlan, error)
func (m Manager) CatalogApply(ctx context.Context, workspaceID string, requested contracts.CatalogPlan, packages []WorkspaceCatalogPackage) (contracts.CatalogPlan, error)
```

旧 `List`、`Enable`、`Acquire`、`Install`、`Update`、`Remove` 签名未变。旧调用继续操作 registry 的当前活动版本，工作区租用通过 `AcquireWorkspace` 精确选择版本。

## 迁移预览

`CatalogPlan` 直接读取现有 SQLite 工作区文档中的 `Workspace.Plugins []string`。该字段没有显式版本，T02 将其与当前活动已装版本的版本号和内容摘要比较：

- 内容摘要与目标目录条目一致时返回 `action=mount`，表示保留当前本机制品并挂入工作区。
- 版本或摘要不同，且目标已装时返回 `upgrade`。
- 目标版本尚未安装时返回 `install`。

## 工作区存储

选择记录存放在现有 `engine/internal/store` 的工作区文档 `Policy.extensionSelection` 中，内容包含条目、启停状态、选中版本与修订、首次安装内容摘要以及资源绑定。写入使用工作区文档当前 `revision` 作为前置条件，因此同一工作区发生并发更新时返回 `WORKSPACE_SELECTION_CONFLICT`，不会覆盖更新后的工作区文档；不同工作区使用不同文档。

T16 接线时需要构造 `extensions.Manager{Root: s.Store.Root, WorkspaceStore: s.Store}`。未设置 `WorkspaceStore` 时，工作区 API 返回 `WORKSPACE_STORE_REQUIRED`。

## 契约缺口

`CatalogPlanItem.action` 没有 `keep` 或 `reuse`。本次把“复用本机已有制品”和“旧工作区保持当前版本”映射为 `mount`，因为契约已有该动作，且其语义是让已存在的本机制品进入工作区。若产品要求响应中显式出现 `keep`，需要 T01 调整契约。

`CatalogEntryRef` 和 `CatalogPlan` 不含 Case 的插件版本要求、权限要求或资源格式声明。因此 T02 通过 `WorkspaceCatalogInput.Requirements`、`WorkspaceCatalogPackage.MissingPermissions` 接收 T04/T07 已解析的数据，并由 T02 汇总冲突和未满足项，没有另建持久化契约。

## 未验证

- 未接线 `engine/internal/api/`，未验证 Studio/CLI/MCP 入口。
- 未与 T04 的真实上游下载流程联调；当前 apply 验证的是已解包目录和既有本机制品。
- 已调用现有 `ResetRuntimeState` 验证工作区选择在运行态清理后仍在；未验证新 Engine 进程打开同一状态根时的入口接线。
- 未验证同一工作区的两个 apply 同时安装时的制品阶段；选择写入使用 revision 前置条件，后写者会得到 `WORKSPACE_SELECTION_CONFLICT`。
