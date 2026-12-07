# T09/T10/T11 验证记录

日期：2026-12-06  
施工区：`/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/vilox-market`  
分支：`feature/market`

## 静态与编译

在 `extensions/bilibili` 执行：

```text
gofmt -l internal/bilibili/split_commands.go internal/bilibili/split_stream.go cmd/vilox-bilibili-ad/main.go cmd/vilox-bilibili-buildsource/main.go cmd/vilox-bilibili-protocol/main.go
go build ./...
go vet ./...
```

结果：

- `gofmt -l` 无输出
- `go build ./...` exit 0
- `go vet ./...` exit 0

在 worktree 根执行契约检查：

```text
python3 contracts/generate.py --check
Checked 20 files; deca5e30f31b48c76c83e7d44a3f50089ba29b8ecfb040c3c35da5434c3edc0f
```

结果：exit 0。该检查使用的是并行契约线程已经生成的 `resourceInputs / name / accepts / required` 契约；本线程没有修改契约文件。

## 三二进制命令集

临时目录：

```text
/tmp/vilox-t09-final.LdMz4n
```

### Ad

```text
$ /tmp/vilox-t09-final.LdMz4n/vilox-bilibili-ad --help
vilox bilibili-ad <command> [options]
Commands: ad correlate, ad query, wise audit
```

无效命令：

```text
$ /tmp/vilox-t09-final.LdMz4n/vilox-bilibili-ad unknown
vilox bilibili-ad <command> [options]
Commands: ad correlate, ad query, wise audit
AD_UNKNOWN_EXIT=64
```

### Protocol

```text
$ /tmp/vilox-t09-final.LdMz4n/vilox-bilibili-protocol --help
vilox bilibili-protocol <command> [options]
Commands: descriptor, bsr fetch, bsr references, flow decode, flow stream, schema compile, method resolve, grpc decode, grpc encode, headers decode, neuron decode, moss decode, moss rewrite, moss stream, export curl, export grpcurl, image preview
  -commit string
        protocol source commit for descriptor
  -descriptor string
        optional local FileDescriptorSet (.desc)
  -encoding string
        stream transport encoding for moss stream (default "identity")
```

无效命令：

```text
$ /tmp/vilox-t09-final.LdMz4n/vilox-bilibili-protocol unknown
vilox bilibili-protocol <command> [options]
Commands: descriptor, bsr fetch, bsr references, flow decode, flow stream, schema compile, method resolve, grpc decode, grpc encode, headers decode, neuron decode, moss decode, moss rewrite, moss stream, export curl, export grpcurl, image preview
PROTOCOL_UNKNOWN_EXIT=64
```

### Build source

```text
$ /tmp/vilox-t09-final.LdMz4n/vilox-bilibili-buildsource --help
vilox bilibili-buildsource <command> [options]
Commands: resolve-app, search, read, publish, neuron query, tapd read, fawkes download, prepare-descriptor
```

无效命令：

```text
$ /tmp/vilox-t09-final.LdMz4n/vilox-bilibili-buildsource unknown
vilox bilibili-buildsource <command> [options]
Commands: resolve-app, search, read, publish, neuron query, tapd read, fawkes download, prepare-descriptor
BUILDSOURCE_UNKNOWN_EXIT=64
```

## Manifest 结构检查

执行 JSON 解析和命令引用检查：

```text
MANIFEST vilox-bilibili-ad commands=3 operations=3
MANIFEST vilox-bilibili-buildsource commands=8 operations=7
MANIFEST vilox-bilibili-protocol commands=17 operations=14
```

检查内容：

- 三份 manifest 均可解析为 JSON
- operation ID 在三包之间无重复
- 每个 operation 的 `command` 在对应 manifest 的 `commands` 中存在
- 所有 `resourceInputs[].accepts` 都是非空字符串
- protocol decoder 声明的 `schemaPath` 文件存在
- decoder 的 `streamCommand` 在 commands 中存在
- buildsource 的 `resolveApp`、`descriptor` 命令都在 commands 中存在

## 无外部依赖执行抽查

广告关联替换保留了未命中的 64 位 JSON 整数：

```json
{"correlationId":"corr-1","body":{"ad_cb":"corr-1","requestId":"req-corr-1","large":9007199254740993}}
```

广告查询返回完整上报和计数：

```json
{"reports":[{"ad_cb":"corr-1","event":"show","x":1}],"count":1}
```

协议 proto 编译返回非空描述符：

```json
{"descriptorBytes":48}
```

无业务命中的 flow 解码返回明确的 `unsupported`，而不是伪造成功：

```json
{"schemaVersion":1,"flowId":"f-1","status":"unsupported","sections":[]}
```

空 Moss gRPC 输入正常结束，输出 0 字节。

flow stream 的 `init` 与 `end` 两帧均输出合法 JSONL，终帧为 `terminal=true`、`complete=true`：

```text
{"type":"init","flowId":"f-stream","sequence":"0","pending":false,"terminal":false,"complete":false,"sourceEvidenceIds":[],"output":{"flowId":"f-stream","schemaVersion":1,"sections":[],"status":"decoded"}}
{"type":"end","flowId":"f-stream","sequence":"0","pending":false,"terminal":true,"complete":true,"sourceEvidenceIds":[],"output":{"flowId":"f-stream","schemaVersion":1,"sections":[],"status":"decoded"}}
```

## 未验证项

- 未安装新包到工作区
- 未启动或停止 Engine
- 未运行真实设备用例
- 未构建最终发行 ZIP，留给 T14
- 未验证旧工作区 `plugin.call`/CLI 的自动迁移，留给 T16
