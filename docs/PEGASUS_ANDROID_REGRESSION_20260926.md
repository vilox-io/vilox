# 天马 Android 回归：执行条件与本轮修复

只处理 Android。盘点 163 条：主天马文件 123 条，其余为 Android UI、HD 和跨场景用例。当前转换与事件隔离可准备 49 条；64 条转换未覆盖、10 条缺少显式广告身份绑定、26 条缺认可视觉基线、7 条缺 HD 条件、7 条跨场景契约未核对。可准备不等于通过。

## 修复

- 全量准备不再凭用例同名复用旧十条计划；从本次转换结果重新创建独立套件与数据。
- 精确保留旧 JSON 中的 int64；每次运行重新生成测试广告身份并同步绑定请求断言。
- 计费和 UI 事件回执仅匹配本次测试身份。混合批次、未知格式及无关广告不能统一返回成功。
- 等待控件在原超时预算内允许重新读取暂时失败的树，仍检查前台 App，不重放任何动作；最终失败保留诊断。
- 批量执行收到停止信号后结束当前步骤并清理；连续两次设备基础故障自动停跑。
- Android 助手 revision 4：受限并发连接、连接硬截止时间；取树/动作仍由单一执行器和 readBusy 所有权保护，不因连接超时重放操作。

## 真机证据

Vivo V2183A：revision 3 下三个单例通过（冷启曝光、129 卡曝光、1 卡硬广推荐理由展示），但之后连续运行出现助手连接失去响应。保留原失败，不以单例通过掩盖连续运行故障。

revision 4 已安装且无障碍开启，哈希 e54aaccf38045e9f12ef6e154519101c17937ec3285a422cb93baab9cf415336。一个连接发送不完整请求时，另一个健康检查 9 ms 返回成功，证明健康入口不再被该连接阻塞；这不是全量性能结论。

执行资料：
- `/tmp/mtest-product-completion/pegasus-android-plan.json`
- `/tmp/mtest-product-completion/pegasus-android-results.json`：旧版连续失败，中断并确认代理恢复。
- `/tmp/mtest-product-completion/pegasus-android-v4-results.json`：新版执行结果，以实际文件为准。
- `/tmp/mtest-product-completion/helper-v4-concurrent-health.json`

TypeScript/Web 检查通过；Node 214 通过、1 跳过；独立隔离测试 2 通过；Go 测试通过；Python 3.12 构建 APK 成功。未提交或推送。尚不能声称完成所有 Android 用例、所有广告位或 AndroidWorld 对标。

## 后续定位与修复

- Vivo `dumpsys activity service dev.mtest.helper/.TreeService` 明确返回 `this package: dev.mtest.helper has been frozen`。用户允许后台运行后，同一 revision-4 进程恢复健康响应。新增 `helper.status.systemFrozen` 和针对性说明；不再将冻结仅显示成笼统超时。
- 明确由旧 fixture helper 生成的身份现在可以支持纯 UI 检查。可准备数提升至 53，仍有 110 条未具备执行条件（64 转换、6 身份、7 HD、26 视觉基线、7 跨场景）。源断言没有增删。
- revision 5 暴露 Android 绘制顺序。同父节点下、顺序已确认在目标后方的背景不再当作遮挡；顺序未知、上层浮控、不同父级仍保守处理。真机 Banner 标题 drawingOrder=2，背景 ImageView=1，已验证可点击区域正确恢复。
- 冷启工具准备与原用例动作等待分开记录：最多三次只读取树，总预算 20 秒（真机记录两次失败后第三次于约 16 秒获得有效树）；失败仍阻塞。原 7 秒控件等待没有修改。`executor_readiness` 事件保留实际耗时、次数与观察 ID。
- APK 内 classes.dex 使用固定 ZIP 时间戳；同源码连续两次构建 SHA 相同，避免无意义要求重新安装。
- revision 5 已经由用户确认安装，健康检查、无障碍和未冻结状态核验通过。Mac 候选位于 `releases/android-regression-20260926/mac-arm64/MTest.app`。

更新验证：Node 215 通过、1 跳过；导航用例覆盖背景顺序、上层/未知遮挡；隔离用例 3 通过；旧数据编译器 5 个单测通过。Python 3.12 APK 构建、类型检查、Mac 包构建通过。实际连续回归以各冻结 manifest 和最终汇总为准，不把上述静态验证算为业务场景通过。
