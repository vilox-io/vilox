# T05 GitLab 发布验证

## 范围

实现位于 `engine/internal/publish/`。本卡未修改 contracts、`engine/internal/api/` 或其他线程文件，未 commit，未启停 Engine，未使用设备。

验证只写入 `xiqiang/vilox-cases`，项目 ID `55495`。`xiqiang/vilox-market` 只做了目录和分支只读检查。

## 静态检查

在 `engine/` 执行：

```text
gofmt -l ./internal/publish
go build ./internal/publish/...
go vet ./internal/publish/...
```

三条命令退出码均为 `0`，`gofmt -l` 无输出。该结果证明新增包可编译并通过目标包 vet，不代表全仓 Engine 构建或 API 接线验收。

在施工区根目录另执行 `python3 contracts/generate.py --check`，退出码为 `0`，输出已检查 20 个契约文件。本卡没有修改契约。

## 真实发布

验证程序位于 `work/market/t05/verify/main.go`。它先用 T07 `casepkg.BuildPackage` 生成 case 包，再经 `publish.CasePackageInput` 转成发布输入。命令如下，token 来自 `GITLAB_TOKEN`，未写入命令或证据：

```text
cd work/market/t05/verify
go run . -repo https://<GitLab>/xiqiang/vilox-cases.git
```

首次预览：

| 路径 | 动作 |
| --- | --- |
| `cases/test/case.json` | `add` |
| `cases/test/hello/README.md` | `add` |
| `cases/test/hello/hello.vilox.ts` | `add` |

GitLab 返回 `main` 为受保护分支，同时 `can_push=true`。预览记录的规则是：

```text
protected: true
direct-push: allowed
```

首次提交：

```text
5543b6c5422e5754e27b06ae19c66ad636aacb48
```

更新发布使用相同稳定 ID `test` 和新的包内容。第二次预览自动变为：

| 路径 | 动作 |
| --- | --- |
| `cases/test/case.json` | `modify` |
| `cases/test/hello/README.md` | `modify` |
| `cases/test/hello/hello.vilox.ts` | `modify` |

更新提交：

```text
1536792a67c77cd4374fe2efbbaf4df8419cfc5f
```

状态查询结果：

```json
{
  "commit": "1536792a67c77cd4374fe2efbbaf4df8419cfc5f",
  "status": "merged"
}
```

读取远端后的文件内容包含 `vilox publish verification update`，证明第二次提交改变了远端内容。GitLab 提交列表同时显示两次提交标题为 `test: publish case first` 和 `test: publish case update`。

完整程序和 GitLab 输出位于：

```text
work/market/t05/verify-output.json
work/market/t05/status-output.json
```

T07 的稳定 Case 单元是 `cases/<id>/`。本次稳定 ID 为 `test`，因此清单位于 `cases/test/case.json`，验收要求的 `hello` 内容位于 `cases/test/hello/`。

## 目录约定

| 类型 | 目标路径 | 适配入口 |
| --- | --- | --- |
| Case | `cases/<id>/case.json` 及包内文件 | `CasePackageInput(casepkg.PackageResult)` |
| Resource | `resources/<id>.json` | `ResourceInput(id, content)` |
| Plugin | `plugins/<id>/...` | `PluginDirectoryInput(id, directory)` |

预览逐个读取目标分支文件状态。已有文件选择 `update` 并记录 `last_commit_id`，不存在文件选择 `create`。提交阶段只发一次 Commits API `actions` 数组。这里用提交前状态转换 create/update；提交时发生的并发变更由 GitLab `last_commit_id` 拒绝并返回冲突，代码不会在失败后重试或改写动作。

## API 签名

```go
func ResolveCredential(ctx context.Context, workspaceID string, resolver WorkspaceEnvironment) (Credential, error)
func NewWorkspaceEnvironment(store *store.Store) WorkspaceEnvironment
func ResolveWorkspaceConfig(ctx context.Context, store WorkspaceStore, workspaceID string) (Config, error)

func CasePackageInput(result casepkg.PackageResult) (Input, error)
func ResourceInput(entryID string, content []byte) (Input, error)
func PluginDirectoryInput(entryID, root string) (Input, error)

func PreviewPublish(ctx context.Context, config Config, input Input) (Preview, error)
func Publish(ctx context.Context, config Config, preview Preview, input Input) (Result, error)
func Status(ctx context.Context, config Config, reference StatusReference) (Result, error)

func ValidateArtifacts(artifacts []Artifact) error
```

T12/T16 可用 `Preview` 的 `Contract` 直接填充 `catalog.plan` 的 `publishPreview`，用 `Result.Contract` 填充 `publishResult`。凭据解析优先读取指定工作区的环境变量文档 `GITLAB_TOKEN`，再从 Engine 进程环境读取。目标仓和分支可来自 `Input.TargetSource`、调用参数或工作区 `Policy["publish"]` 中的 `repository`、`branch`。token 不写入工作区策略。

## 契约缺口与未验证

- `PublishPreview.files` 只允许 `path` 和 `change`，没有制品字段。插件声明制品时，`ValidateArtifacts` 返回 `PUBLISH_ARTIFACT_PACKAGE_REGISTRY_REQUIRED`，`ArtifactPublisher` 留给 T14。预览契约当前无法显示该提示，需要 T01 决定是否扩字段。
- `PublishResult.status` 只有 `draft|merged|closed`。直接提交在发布分支上时使用 `merged` 表达已发布；分支上的未合入 commit 使用 `draft`。
- 真实主分支验证走直推。受保护且不能直推时的“建分支、提交、建 MR”路径只通过代码和定向编译检查，未在测试仓制造无权限场景。
- `xiqiang/vilox-market` 的 resource/plugin 真实写入未执行。目录路径适配和预览动作由同一套代码处理。
- 未接 Studio、CLI、MCP 或 `engine/internal/api/`，这些由 T12/T16 接线。
- 未验证 Package Registry 上传，首版只提供接口与错误分类。
