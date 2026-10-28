# App 安装的操作期限与回执

这是通用安装链路的缺陷整改，未操作用户当前保留的 iPhone 和 Android 真机，未重放或释放其他会话的安装。原始诊断位于 `.checks/execution-reliability-20261027/app-install-lifetime-r8/diagnosis.json`。

## 原始事实

- Android 的 399245908 字节 APK 在 `install-create` 成功并记录 session 后，`install-write` 从 03:01:15.890835Z 运行到 03:02:15.893614Z，原命令为 `killed`，没有 stdout/stderr。操作原期限是 03:04:12.847912Z。代码另设的 60 秒写入期限与这次终止吻合，早于整个操作期限；旧记录没有独立保存 context 终止原因，不能补写成已证明的唯一原因，也不能保证取消这一层计时就能在剩余期限内完成上传。
- iOS 的同轮安装从 03:01:24.036178Z 到 03:04:01.430547Z 完成，原 `devicectl` 已给出匹配设备和 bundle 的终态成功回执，Engine 也保存为 `settled_ok`。CLI 的通用两分钟 RPC 截止先返回 `STUDIO_UNREACHABLE`，这不能作为安装失败，也不能因此再次安装。
- 原会话随后由用户关闭旧事务，再以官方 ADB 安装同一 APK，实际输出为 399245908 bytes in 348.791s、1.1 MB/s，并得到 Success；原会话验证已安装的 `base.apk` 与交付包字节一致。仅移除 60 秒上传期限仍不足以覆盖这个正常安装。此补充来自原会话已有产物，本会话没有再次连接或操作手机。

## 单一期限归属

Engine 接受安装任务时确定独立的十五分钟绝对截止时间，包括包准备、传输和平台安装；它与界面生命周期操作的三分钟默认期限分开，不续期。Android 的上传与 commit 使用它的剩余时间，保留上传前记录原 session、一次派发及真实回执判断。没有操作期限时，在创建安装 session 前拒绝。十五分钟仍是安装任务的有限上限，不能承诺任意慢链路或任意包都在该时间内完成。

CLI、MCP 和浏览器桥接使用方法合同中已有的 `caller` RPC 生命周期等待 App 变更与事务关闭的原回执，不再另加两分钟的传输截止。调用者主动取消仍立即结束等待；后台原操作依旧受 Engine 的固定期限约束。普通读取保留原 RPC 期限。这不引入第二条安装路径、自动重试或合成成功。

App source 在进程完成时一次性确定命令诊断并写入原 journal；超时和取消保存具体 `PLATFORM_COMMAND_DEADLINE_EXCEEDED`／`PLATFORM_COMMAND_CANCELLED`，避免今后只有笼统失败而无法区分截止与断线。旧未知记录保持原样。

## 验证边界

本地测试覆盖真实适配器的子进程和文件流、原 session 先记录、长短调用期限、上传不确认后不 commit／重放、无期限不创建 session、命令原始终止原因，以及 CLI 和浏览器桥接保留调用者生命周期。它们不证明真机的 399 MB 包安装吞吐或完成时间。用户重新允许使用真机后，才可另行验证新安装；现有 iOS 成功回执已经成立，无须重装。

候选尚未替换共享 Engine、CLI、MCP 或 Studio。R8 冻结源码 `5c3155dfa22ad1889013ca4110a6243c34190861b9c77b57d06440c19f0c1eb0` 的完整本地检查及原生构建已结束：`verification/run-glrwjase/results.json` 保留原失败结果，Harmony Mobile／runner 两项因缺少 SDK 路径在编译前失败；其余任务通过。随后明确使用本机已有隔离 SDK，在源码不变的条件下补跑这两项并通过。汇总收据为 `app-install-lifetime-r8/combined-local-acceptance.json`，原生编译日志分别保留，没有把原失败报告改成成功。后续 R9 产物复用整改仍需自己的检查，R8 检查和编译均不能替代新源码或设备验收。
