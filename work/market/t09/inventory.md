# T09/T10/T11 聚合插件拆包盘点

## 盘点范围

- 施工区：`/Users/aeatho/Documents/Codex/2026-09-21/https-github-com-tianyucodings-jevharness-https/vilox-market`
- 分支：`feature/market`
- 旧包：`extensions/bilibili`，插件 ID `vilox-bilibili`，版本 `1.4.0`
- 已通读：`extensions/bilibili/internal/bilibili/**/*.go`、`cmd/vilox-bilibili/*.go`、`vilox-plugin.json`、`build.py`
- 归属原则：旧聚合包保持原样；三个新包只复用同一 Go module 的 `internal/bilibili` 和 `internal/netplane`，业务实现不复制

## 操作与实现映射

| 旧 operation / capability | 实现位置 | 主要内部依赖 | 新归属 |
| --- | --- | --- | --- |
| `fawkes.download` / `fawkes download` | `internal/bilibili/fawkes.go` | `loadConfig`、`connection`、`headerValue`、MCP HTTP 读取、唯一产物下载 | buildsource |
| `tapd.read` / `tapd read` | `internal/bilibili/services.go` | `loadConfig`、`connection`、`headerValue`、`httpJSON` | buildsource |
| `context.search` / `search` | `internal/bilibili/sources.go`、`gitrepo.go`、`services.go` | `openRepo`、`resolve`、`grep`、`bapisPinnedCommit`、`zhiliaoSearch`、`SearchResult` | buildsource |
| `context.read` / `read` | `internal/bilibili/sources.go`、`gitrepo.go`、`services.go` | `parseRef`、`openRepo`、`show`、`zhiliaoRead`、`ReadOutput` | buildsource |
| `context.publish` / `publish` | `internal/bilibili/services.go` | `zhiliaoConnection`、`zhiliaoHeaders`、`httpJSON`、`PublishInput` | buildsource |
| `resolve.app` / `resolve-app` | `internal/bilibili/sources.go` | `openRepo`、`fawkesBuildCommit`、`gitRepo.resolve`、`bapisPinnedCommit`、`Resolution` | buildsource |
| `neuron.query` / `neuron query` | `internal/bilibili/neuron_query.go`、`neuron.go`、`recordio.go`、`schema.go`、`internal/netplane` | `NewNeuronDecoder`、`QueryRecordIO`、`ReadRecordIO`、内嵌 proto schema | buildsource |
| `ad.correlate` / `ad correlate` | `internal/bilibili/correlation.go` | `CorrelationInput`、JSON Patch、关联 ID 生成 | ad |
| `ad.query` / `ad query` | `internal/bilibili/correlation.go`、`advertising.go` | `AdvertisingReport`、`AdvertisingQuery`、无精度损失 JSON 比较 | ad |
| `wise.audit` / `wise audit` | `internal/bilibili/wise.go`、`internal/netplane/content.go` | `WiseAuditInput`、`WiseKinds`、HTTP 内容解码、无损数字比较 | ad |
| `bsr.fetch` / `bsr fetch` | `internal/bilibili/remote.go` | `RemoteClient`、protobuf wire、`DescriptorBundle`、`DescriptorSource` | protocol |
| `bsr.references` / `bsr references` | `internal/bilibili/remote.go` | `RemoteClient`、protobuf wire | protocol |
| `descriptor` / `descriptor` | `internal/bilibili/sources.go`、`descriptors.go`、`gitrepo.go` | `CompileDescriptor`、`CompileBapis`、`ProtocolSchemas`、描述符缓存 | protocol |
| `prepare-descriptor` / `prepare-descriptor` | 同 `descriptor` | 复用 `CompileDescriptor`，只提供构建定位包满足 bapis source 声明的缓存命令 | buildsource |
| `flow.decode` / `flow decode` | `cmd/vilox-bilibili/flow_decode.go`；新入口复用 `internal/bilibili/split_commands.go` 中同算法 | `FlowDecodeInput`、`Flow`、`DescriptorBundle`、`Protocol`、`Netplane`、`NeuronDecoder`、`DecodeAdvertising` | protocol |
| `grpc.decode` / `grpc decode` | `cmd/vilox-bilibili/main.go`；新入口复用 `split_commands.go` | `RegistryBytesCLI`、`Protocol.Decode`、`MethodMessage`、`netplane.DecodeGRPC` | protocol |
| `grpc.encode` / `grpc encode` | 同 `grpc.decode` | `Protocol.Encode`、`netplane.EncodeGRPC`、`Protocol.MethodMessage` | protocol |
| `headers.decode` / `headers decode` | `internal/bilibili/protocol.go` | `Protocol.DecodeHeaders`、`headerMessages` | protocol |
| `method.resolve` / `method resolve` | `internal/bilibili/protocol.go` | `MethodName`、`MethodMessage`、`protoregistry.Files` | protocol |
| `schema.compile` / `schema compile` | `cmd/vilox-bilibili/main.go`；新入口复用 `split_commands.go` | `netplane.CompileProto`、protobuf descriptor protos | protocol |
| `export.curl` / `export curl` | `internal/bilibili/export.go` | `Protocol.ExportCommand`、`Flow`、`ExportInput` | protocol |
| `export.grpcurl` / `export grpcurl` | `internal/bilibili/export.go` | `Protocol.ExportCommand`、描述符导入、gRPC 请求解码 | protocol |
| `image.preview` / `image preview` | `internal/bilibili/export.go` | `AVIFPreview`、AVIF container 校验 | protocol |
| `moss.decode` / `moss decode` | `internal/bilibili/moss.go` | `Protocol.DecodeMoss`、`BroadcastFrame`、`FrameOption`、`Any` | protocol |
| `moss.rewrite` / `moss rewrite` | `internal/bilibili/moss.go` | `Protocol.RewriteMoss`、动态 proto message | protocol |
| `neuron.decode` / `neuron decode` | `internal/bilibili/neuron.go`、`recordio.go`、`schema.go`、`internal/netplane` | `NewNeuronDecoder`、`DecodeRecordIO`、`ReadRecordIO` | protocol |
| `flow stream` | `cmd/vilox-bilibili/flow_stream.go`、`moss_feed.go`、`moss_websocket.go`；新入口复用 `internal/bilibili/split_stream.go` 中同算法 | `extensions.DecoderStreamCursor`、`DecoderStreamRequest/Response`、`Protocol.DecodeMoss`、WebSocket permessage-deflate 状态 | protocol |
| `moss stream` | `cmd/vilox-bilibili/moss_stream.go`；新入口复用 `split_stream.go` | `netplane.NewGRPCReader`、`Protocol.DecodeMoss` | protocol |
| `environment.plan` / `environment plan` | `internal/bilibili/environment.go` | hosts 解析、覆盖、染色头、`netplane` 校验 | 旧聚合包 |
| `environment resolve` | `internal/bilibili/environment_resolve.go`、`remote.go` | `PlanEnvironment`、`RemoteClient.HassanHosts`、环境缓存 | 旧聚合包 |
| `hassan.fetch` / `hassan fetch` | `internal/bilibili/remote.go` | `RemoteClient.HassanHosts`、`PlanEnvironment` | 旧聚合包 |
| `hassan.rules` / `hassan rules` | `internal/bilibili/remote.go` | `RemoteClient.HassanRules`、分页读取 | 旧聚合包 |
| `hassan.import` / `hassan import` | `internal/bilibili/import.go`、`cmd/vilox-bilibili/main.go` | `Protocol.HassanLibrary`、Hassan 读取、Mock library 转换 | 旧聚合包 |
| `migration.legacy` / `legacy import` | `internal/bilibili/import.go`、`cmd/vilox-bilibili/main.go` | `Protocol.LegacyLibrary`、目录 Mock 转换 | 旧聚合包 |
| `mock.error` / `mock error` | `internal/bilibili/mock.go`、`protocol.go` | `Protocol.ErrorMock`、`NetworkMockResponse` | 旧聚合包 |
| `goblin.invoke` / `goblin` | `cmd/vilox-bilibili/goblin.go`、`internal/bilibili/appsdk/client.go`、`internal/toolchain` | 设备转发、App 内 SDK JSON-RPC、工具发现 | 旧聚合包 |

旧 manifest 的 `actions` 是旧 `plugin.call` 名称，不是另一套业务实现。新三包以 `operations` 和稳定的 operation ID 为主，T16 把旧 `plugin.call` action 映射到新 operation。

## 三包共享依赖

| 共享内容 | 使用方 | 处理判断 |
| --- | --- | --- |
| `bilibili.Protocol`、`DescriptorBundle`、`DescriptorContext` | protocol、buildsource neuron 解码、旧 flow/Hassan | 继续在 `internal/bilibili` 共享，不复制 |
| `bilibili.Flow`、`FlowDetails`、`FlowSection` | protocol flow 证据、旧聚合包 | 继续共享类型；新 entrypoint 只新增组合胶水 |
| `netplane.Schemas`、`CompileProto`、`DecodeGRPC`、`EncodeGRPC`、HTTP content codec | protocol、buildsource neuron 解码、旧包 | 继续 import 同一 internal package |
| `loadConfig`、`connection`、`headerValue`、`httpClient` | buildsource Fawkes/TAPD/知了、旧 remote/Hassan | 继续共享；三包使用同一 `~/.vilox/bilibili/config.json` |
| `openRepo`、`gitRepo`、`bapisPinnedCommit`、`CompileBapis` | buildsource source 定位、protocol descriptor | 继续共享；包层面归属不等于代码要拆分 |
| `NeuronDecoder`、`NeuronQuery`、`RecordIO` | buildsource query、protocol decode、protocol flow、旧 aggregate | 继续共享，避免两份解析逻辑 |
| `AdvertisingKind`、`DecodeAdvertising` | ad 包、protocol flow decode、旧包 | 留在 `internal/bilibili`，只按 operation 分发到 ad/protocol |
| `flow.schema.json`、`context.schema.json` | protocol decoder | 包资源必须相对 protocol manifest 存在，因此新增了 protocol 目录内的文件副本；Go 业务代码不复制 |
| 新 `split_commands.go`、`split_stream.go` | 三个新 entrypoint | 这是新包的 CLI 组合胶水；旧 `main` 代码保持原样，不修改旧入口 |

## 新包 manifest 草稿（已落盘）

| 插件 ID | CLI `command` | entrypoint | commands | operations |
| --- | --- | --- | --- | --- |
| `vilox-bilibili-ad` | `bilibili-ad` | `vilox-bilibili-ad` | 3 | 3 |
| `vilox-bilibili-protocol` | `bilibili-protocol` | `vilox-bilibili-protocol` | 17 | 14 |
| `vilox-bilibili-buildsource` | `bilibili-buildsource` | `vilox-bilibili-buildsource` | 8 | 7 |

实际 manifest 路径：

- `extensions/bilibili/plugins/ad/vilox-plugin.json`
- `extensions/bilibili/plugins/protocol/vilox-plugin.json`
- `extensions/bilibili/plugins/buildsource/vilox-plugin.json`

`protocol` 包具有 `flow-details` decoder，`schemaPath` 和 `contextSchema` 都位于自己的包目录；`flow stream` 已重新接上新二进制。协议 operation 的 `resourceInputs` 使用 T01 当前契约的 `name/accepts/required` 结构，格式统一为 `protobuf-descriptor-set`，未要求 schema 的 `schema.compile` 与图片预览不声明资源输入。

`buildsource` 声明 `bapis` 为 protocol source。当前 Engine manifest 校验要求任何 protocol source 所在包同时声明 `descriptor` command，因此该包提供 `prepare-descriptor`，执行同一个 `CompileDescriptor` 内部实现。用户侧继续在 protocol 包使用 `descriptor`。这不是第二套描述符实现，后续 T16 应把旧 `descriptor` 命令按协议包归属迁移，把 bapis source 的缓存准备映射到 buildsource 的 `prepare-descriptor`。

## 不建议迁移的旧接入

- `environment.*`、`hassan.*`、`legacy import` 保留原聚合包，符合设计中的可选 Hassan / 旧 Mock 接入。
- `mock error` 继续依赖旧 Mock 契约，保留原聚合包。
- `goblin` 继续依赖设备转发和 App SDK，属于可选工具，不在本次三包范围。
- 旧聚合包的 `actions` 和旧 `plugin.call` 继续兼容，不在本线程删除或改 id。

## 覆盖率

- 旧 manifest 有 35 个 command：27 个已由三新包复用，8 个留在旧聚合包。
- 旧 manifest 有 29 个 operation：22 个已由三新包覆盖，7 个继续留在旧包；新增正式 operation 为 `resolve.app`、`export.grpcurl` 两个，连同拆分后的 operation 共 24 个。
- 旧 manifest 有 21 个 action：未复制到新包，统一由 T16 建立 `old action -> new operation` 映射。
- `rules_store.py`/gradair 用例不在本市场拆包线程内；本线程只处理 B站插件包的现状盘点与三包施工，没有修改 gradair 专线。

## T14 / T16 交接

### T14 打包

- 使用三个新 entrypoint 分别构建 `vilox-bilibili-ad`、`vilox-bilibili-protocol`、`vilox-bilibili-buildsource`，不能用旧 `build.py` 的一个聚合输出替代三包。
- protocol 包必须随包携带 `flow.schema.json` 与 `context.schema.json`；新 manifest 的相对路径已验证。
- buildsource 的 `prepare-descriptor`、protocol 的 `descriptor` 是两个包的不同命令，前者是 cwd 内 source 声明所需的缓存准备入口，后者是用户侧描述符操作。
- 新 manifest 的资源字段已对齐当前生成契约的 `resourceInputs[] / name / accepts / required`。

### T16 集成

- 旧 `plugin.call` action 需要按 action id 映射到新 `plugin.invoke` operation。
- 旧 command 的 `environment.*`、`hassan.*`、`legacy import`、`mock error`、`goblin` 保留 `vilox-bilibili`；其余命令按归属使用三新包。
- 旧 `flow stream`/`moss stream` 属于 protocol 新包，新二进制已有对应入口；旧包仍可运行，避免替换旧入口。
- `resolve.app` 的输入输出使用当前 `ResolveAppInput`/`Resolution`，`fawkes.download` 使用当前 `FawkesDownloadInput`。T16 需要把它们纳入旧 action 的迁移映射。

## 已知边界

- 本线程没有修改 `internal/bilibili` 现有文件、旧 `cmd/vilox-bilibili`、旧 `vilox-plugin.json`、`build.py`，因此旧聚合包仍以单包运行。
- 新包只在本次新增目录落盘；未 commit、未启停 Engine、未碰设备、未写测试文件。
- 由于三个新包使用独立 CLI 根名，直接用新二进制验证命令集不受旧聚合包注册影响；统一 `vilox` namespace 的装配和旧命令别名由 T16 负责。
