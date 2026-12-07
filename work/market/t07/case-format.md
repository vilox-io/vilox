# Case 包格式

## 目录

Case 仓中的稳定单元是 `cases/<stable-id>/`。`stable-id` 只允许小写字母、数字、点、下划线和连字符，并以字母或数字开头。

```text
cases/<stable-id>/
  case.json
  <entry>.vilox.ts
  helpers/
  data/
  __baselines__/
  mocks/
```

`case.list` 从工作区根递归扫描 `.vilox.ts`，因此入口必须安装到 `cases/<stable-id>/` 下。Mock 文件在有效工作区中必须落到根级 `mocks/`，包内可以先放在 `mocks/` 子目录，由 `case.json` 的 `target` 指定最终位置。

`case.json` 自身由安装器隐式复制到 `cases/<stable-id>/case.json`，不列入 `files`。`files` 中的 `path` 相对包根，`target` 相对工作区根。入口的 `target` 必须位于 `cases/<stable-id>/` 内。共享依赖的 `target` 可以位于包外，例如 `mocks/<name>.mock.json`。

## case.json

```json
{
  "schemaVersion": 1,
  "id": "market-example",
  "app": {
    "id": "tv.danmaku.bili",
    "name": "哔哩哔哩",
    "platforms": ["android", "harmony"]
  },
  "entries": ["feed.vilox.ts"],
  "dependencies": [
    {
      "sourceId": "example-market",
      "kind": "plugin",
      "entryId": "bilibili-ad",
      "revision": "2026.12.7",
      "displayName": "Bilibili 广告插件",
      "version": "1.0.0"
    }
  ],
  "files": [
    {
      "path": "feed.vilox.ts",
      "target": "cases/market-example/feed.vilox.ts",
      "kind": "case"
    },
    {
      "path": "helpers/feed.ts",
      "target": "cases/market-example/helpers/feed.ts",
      "kind": "helper"
    },
    {
      "path": "mocks/market-feed.mock.json",
      "target": "mocks/market-feed.mock.json",
      "kind": "mock"
    }
  ]
}
```

字段定义：

| 字段 | 约束 |
| --- | --- |
| `schemaVersion` | 当前固定为 `1` |
| `id` | 稳定 ID，包升级时不变 |
| `app.id` | 被测 App 标识 |
| `app.name` | 可选展示名 |
| `app.platforms` | `android`、`ios`、`harmony`，至少一个且不得重复 |
| `entries` | 包内 `.vilox.ts` 相对路径，至少一个，必须出现在 `files` 中且 `kind=case` |
| `dependencies` | 插件和资源引用，元素沿用 T01 的 `CatalogEntryRef` 字段 |
| `files` | 发布与摘要的完整文件集合，`path` 和 `target` 均不得重复 |
| `authorConfirmations` | 静态收集无法确认的运行时项目，安装前需作者核对 |

`kind` 取值为 `case`、`helper`、`data`、`baseline`、`mock`。基线放在入口附近的 `__baselines__/` 下，保留相对路径层级。

## 收集

`Collect` 从入口文件出发做静态闭包：

- 跟随 `import`、`export ... from`、副作用 import 和字符串字面量 `require`。
- 复制导入链中的 TypeScript、JavaScript、JSON 及其他数据文件。
- 识别 `context.net.mock` 或 `mock` 的字符串名称，收集唯一文件名匹配的 `.mock.json` 和 `mocks/scenes.json`。
- 识别 `expect.visual` 的静态 baseline，并按 Engine 的根路径、`cases/`、`cases/__baselines__/` 回退顺序定位。
- 识别 `asset`、`data.json`、`data.csv`、`context.net.replay` 的静态资产路径。
- 对动态 `import`、动态 Mock 名称、动态数据路径和动态 baseline 写入 `authorConfirmations`，不猜测依赖。
- 静态相对 import 找不到文件时直接报 `CASE_IMPORT_NOT_FOUND`。

包内路径按所有已收集文件的公共父目录计算，并整体迁移到 `cases/<stable-id>/` 下，因此相对 import 不变。

## 安装与移除

安装输入一个已解包目录和工作区根目录。安装器先完成全部目标检查，再写入文件：

- 目标不存在时写入。
- 目标已存在且内容相同，标记为复用。
- 目标已存在且内容不同，列出全部冲突并以 `CASE_INSTALL_CONFLICT` 拒绝本次安装。
- 目标为符号链接或父目录逃出工作区时拒绝。

安装状态记录在 `.vilox/casepkg/installs/<stable-id>.json`，记录只用于移除和共享引用判断。移除时保留本地修改过的文件。共享依赖仍被其他已安装包的 `case.json` 或安装记录引用时保留，最后一个引用者移除且内容仍与安装时一致才删除。

同一 `target` 被多个包声明是合法的共享依赖；不同内容必须由发布者拆分目标路径或建立统一共享资源，安装器不做覆盖。

## 摘要与差异

`ContentDigest` 只读取 `case.json` 的 `files`。算法按 `path` 排序，对每个文件依次写入 `path + NUL + bytes + NUL`，最后输出 `sha256:<hex>`。仓内未列入清单的文件、Git 状态和 mtime 不参与摘要。

`Diff(baselinePackage, localWorkspaceRoot, upstreamPackage)` 比较安装基线、当前工作区和上游包：

- `local`：仅本地变化。
- `upstream`：仅上游变化。
- `conflicts`：双方都变化。双方最终内容相同时额外标记 `sameResult=true`。
- `added`、`modified`、`deleted` 按文件表示变化。

`case.json` 也参与差异，因此依赖、入口和 target 变化不会漏过升级预览。

## 示例

示例包位于 `work/market/t07/example-cases/cases/market-example/`。它包含入口、helper、JSON 数据和一个工作区根级 Mock，可直接用 `Install` 安装到临时工作区验证文件布局。

## Go API

```go
func Collect(casepkg.CollectRequest) (casepkg.Collection, error)
func BuildPackage(casepkg.Collection, packageDir string) (casepkg.PackageResult, error)
func LoadManifest(packageDir string) (casepkg.Manifest, error)
func ContentDigest(packageDir string) (string, error)
func Install(packageDir, workspaceRoot string) (casepkg.InstallResult, error)
func Remove(workspaceRoot, caseID string) (casepkg.RemoveResult, error)
func Diff(baselinePackageDir, localWorkspaceRoot, upstreamPackageDir string) (casepkg.DiffResult, error)
```

`Collection.Files` 同时保留包内 `Path`、工作区 `Target` 和本地 `Source`，供 T08 绑定运行依赖。`ContentDigest` 供 T05 发布清单和 T03 查新使用。T16 接线时以 `ConflictError.Conflicts` 直接返回安装冲突明细。
