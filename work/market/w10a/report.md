# W10a Go 插件安装时编译链路

## 交付

- 新增 `engine/internal/extensions/gobuild.go`。
- 导出签名：`func BuildGoPlugin(ctx context.Context, m Manager, sourceDir string, progress func(phase, detail string)) (packageDir string, err error)`。
- 未修改 `catalog.apply` 接线、contracts、其他 extensions 文件或 API。

## 验证

在 `engine/` 执行：

```sh
go build ./internal/extensions/
go vet ./internal/extensions/
```

两条命令均 exit 0。全 engine build 未执行，按线程约束等待集成。

## 实现

安装链路依次检查 `vendor/modules.txt`、Go 工具链和版本、缓存、编译、包目录发布。

- Go 优先取 `exec.LookPath("go")`，未找到时使用受管路径 `runtime/tools/go/bin/go`。
- 要求 `go version` 为 1.21 或更高。
- 缓存根为 `<Manager.Root>/plugin-build-cache/`。
- 编译命令在源码目录执行 `go build -o <staging>/<entrypoint> .`，环境设置 `GOFLAGS=-mod=vendor` 和 `CGO_ENABLED=0`。
- 编译失败返回 `PLUGIN_COMPILE_FAILED`，携带去除首尾空白后的 stderr 最后 4096 字节。
- 产物先在缓存根下的 staging 目录构造 `<entrypoint>` 和 `pkg/{vilox-plugin.json,<entrypoint>}`，文件和目录 fsync 后一次 `os.Rename` 发布缓存键目录。
- 缓存命中条件为缓存键目录下的 entrypoint 是普通可执行文件，返回缓存键目录下的 `pkg/`。

## 集成对齐

W10c 的 `toolchain.ManagedGoPath()` 当前不在工作区。`pathForManagedGo()` 暂按同一个 runtime root 计算 `tools/go/bin/go`，集成时将其函数体直接替换为 `toolchain.ManagedGoPath()`。

cache key 使用 manifest ID、manifest version、`runtime.GOOS`、`runtime.GOARCH` 和完整 `go version` 串。设计卡只写了 manifest version；只使用 version 会让不同插件在相同版本、平台和 Go 下共享同一个全局缓存目录，因此加入 manifest ID 区分来源。
