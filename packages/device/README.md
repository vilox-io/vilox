# `@vela/device`

`@vela/device` 是 Vela 的三端设备层，提供一个 `Driver` 合同和每个平台唯一实现：

- Android：adb、Vela Helper、ARTEMIS 语义树；
- iOS：本地构建和签名的 WDA / XCTest；
- HarmonyOS：DevEco SDK HDC 与官方 UiTest。

Driver 负责设备发现、App 身份、启动、观察、受保护动作、可选日志/视频/WebView 和资源关闭。它不包含测试规划、业务 Fixture、verdict、Store 或模型逻辑。

`elementId` 是一次 `Observation` 内部的原生节点引用，仅供 Driver 在当前观察上
执行原子动作；它不是测试作者可保存的 Locator。VelaWright 负责把 role、文本、
resource ID、层级和状态组合成稳定 Locator，并在执行前解析成新的 `elementId`。
普通测试作者不直接导入本包。

动作绑定当前 observation。Driver 在派发前重新观察，拒绝过期、歧义、不可见、禁用或跨 App 的目标。传输错误保留 unknown outcome，由 Wright 停止后续动作。

```sh
npm run build -w @vela/device
npm run check -w @vela/device
```

本地原生资源由 `VELA_DEVICE_ASSETS` 指定；iOS 真机 WDA 产物由 `VELA_IOS_WDA_ROOT` 指定，不进入通用 Mac 包。

原生子进程由创建它的资源所有者登记和关闭；关闭等待实际 close 事件，持久归属记录不能作为直接 kill 某个 PID 的授权。iOS WDA 可通过本次运行的认证 endpoint 请求冷恢复，确认资源退出后才释放设备。Android 录像采用原生 MP4，单段最长 180 秒；iOS 模拟器使用 simctl 录像；HarmonyOS 录像仍未支持。
