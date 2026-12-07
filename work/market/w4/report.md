# W4 resourceInputs 资源注入

## 结论

采用 A：把加工后的 `protobuf-descriptor-set` 以标准 base64 字符串注入操作已有的 `descriptorBase64` input。

依据：

- `flow.decode` 与 `export.grpcurl` 已把描述符作为 stdin JSON 内容，而不是文件路径。
- `export.grpcurl` 的 input 已声明 `descriptorBase64`，且 resource input required。
- Engine 到 CLI 插件的跨进程边界已经是 JSON stdin；内容注入不需要让插件读取 Engine 私有 checkout 路径。
- 路径注入会把资源缓存生命周期和跨进程文件权限暴露给插件，不符合现有 protocol operation 的内容型输入契约。

核实过程中发现任务前提有一处偏差：`extensions/bilibili/plugins/protocol/vilox-plugin.json` 的 `flow.decode` 已有 `descriptorBase64`，但 `grpc.decode` 当时没有，协议 CLI 也没有读取 stdin 中的该字段。W4 已补齐所有声明 `protobuf-descriptor-set` 的 operation input，并让协议 CLI 在命令解析前提取内容、构造 descriptor registry。

## 加工层

Engine 不直接依赖插件内的 `descriptors.go`。新包 `engine/internal/resourceinjection` 编排以下链路：

1. 从 `resources.Manager.Checkout` 取得 run 绑定精确修订对应的本地 checkout。
2. 验证 checkout 的 entry 与 revision 都等于 `bindings.json` 中的绑定值。
3. 从引用目录收集 primary `.proto` roots，并从仓库根 `third_party/` 收集 import closure。
4. 调用同一插件、同一绑定版本的现有 `schema.compile` operation，把 `{sources, roots}` 交给插件编译器。
5. 校验插件输出的 base64 与 `FileDescriptorSet`，按精确绑定身份原子缓存。
6. 把规范 base64 内容注入操作的 `descriptorBase64`，再执行 operation input schema 验证与插件命令。

缓存身份包含：

- plugin ID 与精确 plugin version
- compiler operation
- resource source ID、entry ID、catalog entry revision
- resolved resource commit
- version policy

缓存路径为 `<resource-root>/processed/protobuf-descriptor-set/<identity-sha256>.desc`。同身份的并行调用使用同路径文件锁，只有第一笔执行编译，后续读取同一产物。

## 契约缺口

当前 `ResourceInput` 只有 `name / accepts / required / description`，没有声明注入目标，因此 W4 暂用集中的临时映射：

```text
accepts=protobuf-descriptor-set
compiler=schema.compile
injectAs=descriptorBase64
```

这个映射只处理当前真实协议资源，且会在目标 input 未声明 string 属性时明确报 `RESOURCE_INPUT_FIELD_UNDECLARED`，不会静默跳过。要把该临时映射移出 Engine，需要 T01 增加可选字段：

```json
"injectAs": {
  "type": "string",
  "minLength": 1,
  "pattern": "^[A-Za-z_][A-Za-z0-9_]*$",
  "description": "Operation input property that receives the processed resource."
}
```

为了兼容已有 schemaVersion 2 manifest，建议 `injectAs` 在 schema 中可选，`ResourceInput` 对象的 required 数组继续保持 `name / accepts`。Engine 在资源实际绑定时若缺少 `injectAs` 返回 `RESOURCE_INPUT_INJECT_TARGET_REQUIRED`。生成 Go 契约时增加：

```go
InjectAs string `json:"injectAs,omitempty"`
```

契约落地后删除当前临时映射。

若后续要支持 `protobuf-descriptor-set` 以外的格式，还需要单独声明 processor operation，例如：

```json
"transform": {
  "operation": "schema.compile"
}
```

本次没有为抽象扩展新增第二套 transform 契约。当前 protobuf processor 复用协议插件已有的 `schema.compile`。

## 文件

- `engine/internal/resourceinjection/manager.go`：checkout、proto closure、插件编译、精确修订缓存、字段注入。
- `engine/internal/resources/types.go`：checkout 增加仓库根路径，保留引用目录路径。
- `engine/internal/resources/manager.go`：返回经 symlink 校验的 checkout root。
- `engine/internal/orchestrator/ops.go`：`pluginCall` 在 input schema 验证前执行 resource injection。
- `extensions/bilibili/internal/bilibili/split_commands.go`：协议 operation 提取并消费 stdin `descriptorBase64`。
- `extensions/bilibili/plugins/protocol/vilox-plugin.json`：所有 descriptor resource operation 声明 `descriptorBase64`。
- `work/market/w4/verify/main.go`：真实插件、真实 git checkout、真实 proto、缓存和 decode harness。
- `work/market/w4/verify/result.json`：最近一次成功结果。

未修改 `contracts/`，未 commit，未启动 Engine，未操作设备。

## 验证

定向与全量检查：

```text
cd engine
go build ./...                         exit 0
go vet ./...                           exit 0
gofmt -l ./internal ./cmd              无输出

cd extensions/bilibili
go build ./...                         exit 0
go vet ./...                           exit 0
gofmt -l ./internal ./cmd              无输出
```

Harness：

```text
cd work/market/w4/verify
go run -mod=mod .
```

结果：

- 本地 bapis fixture commit：`10b8d9a65730b09eed707cf709b404c81db8ba9b`
- `lab/proto/lab.proto`：真实 primary proto。
- `bilibili/closure.proto` import `google/protobuf/empty.proto`，后者位于 checkout 仓库根 `third_party/`，验证 import closure 不局限于引用目录。
- checkout：`run-3646110928/resource-state/git/checkouts/bapis/10b8d9a65730b09eed707cf709b404c81db8ba9b/bilibili`
- 描述符：733 bytes。
- 注入字段：`descriptorBase64`。
- 第二次注入前临时移走编译器 executable，仍成功并从同缓存返回，证明精确修订缓存命中且不需要再次执行插件编译。
- 实际 `grpc.decode` 输出 `vilox.lab.v1.EchoRequest`，消息为 `{"message":"hello"}`。
- 实际 `export.grpcurl` 输出 `grpcurl -protoset 'request.desc' -d @ 'grpc.example:443' 'vilox.lab.v1.Lab/Echo' < 'request.json'`。

证据文件：`work/market/w4/verify/result.json`。

## 未验证

- 没有启动完整 Engine，因此未覆盖 `cellRun`、step record、workspace selection 和设备上下文组合；`pluginCall` 已编译，实际注入函数由 harness 直接调用。
- 没有用真实 GitLab bapis 仓和完整远端 proto 集验证网络、凭据和全部 `third_party` 内容。
- 没有设备执行、用例运行或 UI 验收。
- T01 尚未增加 `injectAs`，当前 protobuf 临时映射仍需在契约落地后删除。
