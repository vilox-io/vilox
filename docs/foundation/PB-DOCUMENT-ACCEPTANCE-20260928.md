# PB 编辑与代理联调验收

当前 Codex GPT 直接编码并复核最终实现，没有使用 Pi。仅操作 Android 模拟器 emulator-5560，未操作物理设备、未提交 Git、未安装桌面更新。

## 修复

- 从抓包建立 PB 规则使用实际编译后的描述符 hash；不把 .proto 源文件 hash 当协议身份。
- PB 整包替换支持固定描述符身份。描述符不匹配时激活失败，原规则继续生效。现有 gRPC 规则未停用前禁止换用另一套描述符，避免旧规则被新协议解释。
- 在编辑器修改已有 PB/JSON 字段补丁的响应 JSON 后，保存同时追加带前值校验的执行补丁。旧版本不可变，编辑器显示值与代理实际执行值一致。
- 编辑器标明“整包替换 / 字段补丁 / 字段覆盖”。整包替换只返回 JSON 中声明的已知字段，不宣称保留未知 PB 字段。

## 验证证据

- `work/vela-enterprise-goal/lab-pb/run-1790649511960-45874/report.json`：生产 Go worker + Lab + API33 Android 模拟器独立客户端，五组检查通过。TLS/H2 整包替换启用证书验证，保留 grpc-status trailers 和 int64；HTTP 上的 PB 字段补丁保留独立构造的未知字段19000、网关字段和 int64，请求 aid 不同则逐字节保持上游响应，停用后恢复原文。没有修改模拟器全局证书/代理，临时程序、CA 和自有 reverse 均清理，原有 reverse 恢复。
- `work/vela-enterprise-goal/desktop-documents/run-2026-09-29T02-39-24.968Z-46853/report.json`：真实前端、Monaco 和 Service 进行 PB JSON 编辑保存，读回执行补丁与界面一致，之前的文档/草稿/撤销回归也通过。`pb-patch-save.png` 已检查。之后只将动态列表身份保护简化为等效的直接拒绝，最终18项相关测试重新通过；普通字段保存链路不变。
- `work/vela-enterprise-goal/pb-document-tests.log`：最终18项测试全部通过。
- `work/vela-enterprise-goal/pb-network-go-tests.log`：Go网络套件重新运行通过，包括 TLS/H2、unknown/Any、身份匹配和新描述符切换保护；依赖外部描述符的可选测试不计作内部 BAPI 验收。
- TypeScript/网页检查及构建、Go程序构建、脚本语法和 git diff --check 通过。最终源码散列见 `work/vela-enterprise-goal/pb-document-final-hashes.json`。

## 开源核对及设计依据

本轮实际阅读工作区归档的 grpc-proxy `proxy/codec.go`：透传 frame payload，避免无必要解码重建；以及 protobuf-go `proto/encode.go`，序列化追加 GetUnknown。归档路径在 `work/network-core-20260923/sources/`，没有 .git，不冒称新拉取的远端最新版本。Vela 继续在原 protobuf message 上应用局部补丁，未将 PB 全量 JSON 往返误标为未知字段保留。

## 尚未完成

- 动态列表：当前 JSON diff 将数组作为整体值。带卡片身份选择器的列表编辑会被明确拒绝，避免退化为按位置/整列替换；下一步需基于固定卡片身份生成可编辑字段补丁并验证重排。
- 完整 PB 保存界面仍缺从抓包选择请求身份、选择字段补丁模式的一体化流程；已有字段补丁可导入编辑，不能宣称全部替代 bmitmproxy/Hassan。
- 本次没有完整的“真实桌面 UI 到 Android App 的 HTTPS PB”单条端到端证明：编辑器和模拟器代理链分别验收。模拟器客户端单独信任测试 CA，不代表哔哩哔哩 App 的系统 CA、pinning、QUIC 场景已通过。
- Bilibili 真实广告业务、iOS/Harmony、全自动任务、完整桌面交付及其他总清单事项仍待验收。整体目标保持未完成。
