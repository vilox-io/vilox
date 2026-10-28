# Android 系统通道与重新接入复核

本次补查两份同类项目实现和两份 Android 官方源码，固定提交、官方文件标识及实际选读范围见[来源记录](2026-10-27-android-sdk-readiness.sources.json)。没有运行上游，不宣称性能或稳定性已经优于它们。Appium driver 的宿主文件定位未成功，不算读过该驱动。

## 真实故障与边界

R4 第一轮完整矩阵中，原 Android 模拟器和 vivo 在重新接回旧执行器后，首条关闭 App 返回 SDK_COMPLETION_UNAVAILABLE。模拟器系统日志明确记录 UiAutomation.executeShellCommand 的 DeadObjectException；原 HTTP hello 和会话身份仍正常。vivo 没取得同等系统日志，不能推断它的异常类型相同。旧 Binder 为何失效尚无完整进程证据；这与稍后模拟器 HardwareRenderer 阻塞、system_server Watchdog 循环重启分别记录。

HTTP 在线、执行会话匹配、系统 SDK 可读取是三个事实。连接握手不应要求被测 App 已经在前台、整树和截图成功，但重新接回空闲 Android 会话也不能只验证 HTTP 后就发布可执行绑定。

## 上游做法与取舍

- [uiautomator2 core.py](https://github.com/openatx/uiautomator2/blob/3adba4a59382bf64cf0eee515f9d9102b5acff99/uiautomator2/core.py#L169)：分别识别 UiAutomationNotConnected、DeadObjectException、DeadSystemRuntimeException；按设备和端口串行启停；ping 只检查 HTTP 存活。jsonrpc_call 遇 HTTP 或 UiAutomation 连接错误时停止、启动，然后重发同一个方法一次。吸收错误分类和区分存活／系统能力，**不复制可能重复已发生输入的隐式重发**。
- [Appium ServerInstrumentation](https://github.com/appium/appium-uiautomator2-server/blob/56bf27a222b9aa242e6a40cf87825b78b443b7be/app/src/main/java/io/appium/uiautomator2/server/ServerInstrumentation.java)：HTTP、MJPEG、唤醒锁与关闭 latch 有自己的生命周期。这里的24小时常量是唤醒锁时间，不能当作 Vilox 或它的24小时稳定运行验收。这份文件不足以证明它的宿主重连策略；没有盲目增加第二套服务或复制默认端口回退。

## R5 在原有责任层的实现

Android 官方 [UiAutomation.executeShellCommand](https://android.googlesource.com/platform/frameworks/base/+/master/core/java/android/app/UiAutomation.java) 创建管道，捕获并记录 IOException／RemoteException，然后仍返回读端。因此失效 Binder 可能表现为空 EOF。官方 [am instrument](https://android.googlesource.com/platform/frameworks/base/+/master/cmds/am/src/com/android/commands/am/Instrument.java) 创建 UiAutomationConnection，将它传给系统，随后等待测试结束并检查 ActivityManager Binder。系统执行通道的生命周期涉及设备上的 am 进程，不能只凭 App 内 HTTP 服务存活来认定它正常。官方源码解释了机制，尚不能证明历史上具体哪个进程先退出；来源中的文件 blob 标识也没有冒充提交号。

空闲 Android 会话重新接入时，复用既有 AppContext 通道读取 WindowManager，验证设备、会话及原生响应后再替换连接。该读取不截图、不生成可操作观察、不派发输入，也不要求目标 App 在前台；有效的无前台事实仍可返回 unknown。忙碌、停止中和待恢复会话仍允许接回查询／停止，不插入与活动输入竞争的 SDK 读取。普通心跳与每次操作不增加这项额外查询。

UiAutomation 遇失效 Binder 可以记录错误而只返回 EOF 管道，WindowManager 读取现在将空输出作为失败，不能把它当成系统明确报告无焦点。原生执行异常日志保留原 Throwable 和请求／会话／操作标识，完成状态不变；没有新重试、兼容分支、Demo 判断或延长期限。AppContext 共用一个类型化读取出口，复用传输层已有的契约解码，删除重复的 map→JSON→结构体转换。

真实 HTTP 测试覆盖正常读取、有效无前台、SDK失败、设备／会话不匹配、响应缺字段，以及运行中／停止中／待恢复会话；失败不会替换旧绑定，不发送 execute/open/stop 命令。Android 最低API24与API35的空 EOF 测试区分读取失败和无前台。R5 的144项 Android 单测、lint、APK及17项全仓本地检查已通过；全仓检查后仅修正调研登记与补充官方来源，代码文件未再变化。源码检查不替代换包与设备验收；当前 R4 已安装，R5 尚待打包和同实例回归。
