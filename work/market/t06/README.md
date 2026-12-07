# T06 资源挂载

## 交付范围

- `engine/internal/resources/types.go`：资源引用、目录快照、构建输入、挂载、来源、读取与 checkout 类型。
- `engine/internal/resources/catalog.go`：从 Git 仓 `resources/*.json` 读取资源引用。
- `engine/internal/resources/gitcache.go`：bare 仓缓存、精确提交读取、分支与子目录修订解析、worktree checkout。
- `engine/internal/resources/build.go`：通过插件 operation 调用构建定位能力。
- `engine/internal/resources/manager.go`：工作区独立挂载、版本策略解析、持久化和读取接口。
- `engine/internal/protocolsource/manager.go`：合并插件来源与工作区挂载来源，资源读取优先，构建修订覆盖插件解析结果。

没有修改契约。

## 资源引用格式

每个资源一个 `resources/<id>.json`：

```json
{
  "id": "bapis",
  "kind": "protocol",
  "name": "bapis protocol",
  "repository": "git@example:team/bapis.git",
  "directory": "bilibili",
  "defaultVersionPolicy": "follow-build",
  "description": "Protocol definitions used by the tested build"
}
```

字段约束：

- `id` 是稳定资源 ID，也是读取来源前缀。
- `kind` 是资源内容类型，例如 `code`、`protocol`、`mock-package`、`sample-data`、`knowledge`。
- `repository` 是 Git 可访问地址。
- `directory` 可选，表示仓库内挂载根目录。
- `defaultVersionPolicy` 是 `fixed`、`track-branch` 或 `follow-build`。
- `description` 保存发布者说明。

资源目录本身的提交由 `CatalogEntryRef.revision` 标识。上游资源的实际修订由 `ResourceBinding.resolvedRevision` 记录。

## 对外函数

```go
func NewRemoteCatalog(sourceID, repository, ref, cacheRoot string) (*RemoteCatalog, error)
func (catalog *RemoteCatalog) Read(ctx context.Context) (Catalog, error)

func New(root string, catalog CatalogReader, builds BuildResolver) *Manager
func (manager *Manager) Mount(ctx context.Context, workspace string, binding contracts.ResourceBinding) (Mount, error)
func (manager *Manager) Bindings(workspace string) ([]contracts.ResourceBinding, error)
func (manager *Manager) Sources(workspace string) ([]Source, error)
func (manager *Manager) ResolveBuild(ctx context.Context, workspace string, input BuildInput) (map[string]string, error)
func (manager *Manager) Read(ctx context.Context, workspace, input, revision, path string) (Content, error)
func (manager *Manager) ReadSource(ctx context.Context, workspace, sourceID, revision, path string) (Content, error)
func (manager *Manager) Checkout(ctx context.Context, workspace, input string) (Checkout, error)

type PluginBuildResolver struct {
    Plugins     extensions.Manager
    PluginID    string
    OperationID string
}
func (resolver PluginBuildResolver) Resolve(ctx context.Context, input BuildInput) (BuildResolution, error)
```

`Mount` 按 `input` 幂等替换。`fixed` 必须由调用方提供 `resolvedRevision`。`track-branch` 解析仓库默认分支 HEAD，并在声明 `directory` 时再取该目录最后一次提交。`follow-build` 在每次传入构建标识时重新解析，没有构建标识且尚无缓存修订时报 `BUILD_INPUT_REQUIRED`。

## 版本解析

- `fixed`：校验并缓存指定完整提交，后续读取该提交。
- `track-branch`：读取默认分支远端 HEAD。存在 `directory` 时，使用该提交上 `git rev-list -1 <commit> -- <directory>`。
- `follow-build`：调用插件 operation。T11 使用 `vilox-bilibili-buildsource` 的 `resolve.app`，由该 operation 执行 Fawkes 构建到 KNTR 提交、再读取 `MODULE.bazel` 的 bapis pin。资源层要求所有 `fallback` 均为 false，目标修订必须是完整提交，否则返回 `BUILD_REVISION_FALLBACK`、`BUILD_REVISION_NOT_FOUND` 或保留的 `BUILD_RESOLVE_FAILED` 插件错误。

插件 operation 的核心语义已由 T11 提供，资源层不复制第二套构建解析逻辑。

## protocolsource 衔接

新增以下可见入口：

```go
protocolsource.Manager.Resources = resourceManager
func (m *Manager) SourcesForWorkspace(workspace string) ([]SourceInfo, error)
```

- `Resolve` 合并挂载资源的精确修订，挂载资源覆盖同 ID 的插件来源修订。
- `Descriptor` 使用挂载资源的精确修订调用现有协议插件描述符命令。
- `Read` 对挂载来源的 `id:path` 先走资源读取，未挂载的来源保持原插件读取路径。
- 原有 `Sources()` 和插件声明来源保持不变，供未接工作区的调用方继续使用。

T16 接线时注入：

```go
resources.New(store.Root, catalogReader, resources.PluginBuildResolver{
    Plugins:     pluginManager,
    PluginID:    "vilox-bilibili-buildsource",
    OperationID: "resolve.app",
})
```

## 临时验证

验证输出在 `work/market/t06/verify/output.txt`。验证构造了本地 bapis 仓和本地资源目录仓，结果：

- fixed 挂载读取提交 `03e70adda34e6fe1e2a9bba89fb8fd5a0db14a4b` 的 `SampleV1`。
- bapis 新增提交后，track-branch 解析到 `66ea235679c112cecc3bbaacd40379f21738f79b`，文件读取和本地 checkout 都返回 `SampleV2`。
- follow-build 初始修订为空，mock 构建 `mock-42` 解析到 `03e70ad...`，切换到 `mock-43` 后重新解析到 `66ea235...` 并读取新内容。
- mock 返回 `fallback: true` 时得到 `BUILD_REVISION_FALLBACK: bapis`。
- `protocolsource.Read("bapis:sample.proto")` 和 `SourcesForWorkspace` 使用工作区挂载来源，返回 `mounted=true` 与精确修订 `66ea235...`。

最终定向 build/vet 已通过：

```sh
cd engine
go build ./internal/resources/... ./internal/protocolsource/...
go vet ./internal/resources/... ./internal/protocolsource/...
```

真实 Fawkes 权限、T11 operation 和 T08 运行绑定尚未联调。

## 未验证项

- 真实 GitLab 仓拉取和凭据权限错误展示。
- 真实 T11 `vilox-bilibili-buildsource` operation 与 T08 运行绑定链路。
- 远端服务拒绝按提交 SHA 执行 fetch 的兼容情况。
- Engine/API 接线由 T16 完成。
