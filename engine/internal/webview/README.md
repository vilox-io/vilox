# WebView DOM 传输

本包负责把 Engine 的 Web 定位、读取和输入请求转成目标 App 自带调试协议调用。它不做设备调度、抓包、证书准备或业务断言；这些能力分别由设备准备、网络和用例执行层提供。

浏览器、页面和 frame 链路实现（CDP、WebKit Inspector、Linux 进程/socket 盘点）在 `github.com/vilox-io/vilox-device/webview`，本包经类型别名与之共享同一套接口。

## 绑定模型

- 每次 DOM 操作都以原生执行会话给出的 App 身份和 `NativeAnchor` 为前提。两者不匹配时请求直接失败。
- `Bind` 按 URL、可选 target 身份和根路径选择一个页面。根路径可以为空，也可以进入 iframe / shadow root；父 context 和根路径不一致时拒绝建立子 context。
- 绑定保存的是本次连接中的 document object、根节点 object、目标 URL、frame 链路和最终页面调试会话。它不是跨文档导航的永久身份，也不允许把另一个 App、另一个设备或另一段执行会话的 context 混用。
- iframe 通过父页面中的 host 元素进入，不使用 URL 猜测 frame 身份；shadow root 留在当前 document 内解析。坐标可见性沿 frame 链逐层投影，被遮挡或超出可视区域的点击与填写会被拒绝。

## 检查与操作

`Inspect` 在所选 document/root 中执行固定脚本，按选择器读取元素几何、文本、属性和可用状态，并返回一份 DOM 快照。快照最多保留少量最近结果；元素 id 只对同一次 capture 有效。文档替换、元素更换、选择器变化、原生会话状态变化或结果不再唯一／可操作时，后续输入会被拒绝，调用方必须重新检查。

`Execute` 支持 `web.click`、`web.fill` 和 `web.scroll`。输入前会比较 capture、选择器、document/root/node、可见性和原生会话状态；最终 DOM 脚本在同一次调用内再次做前置检查后才执行动作。DOM 协议完成只证明该同步调用结束，不证明导航、网络或业务结果。

## 协议边界

- CDP 只连接平台适配器创建的本机 loopback forward；WebKit Inspector 只连接平台适配器给出的 App debugger transport。
- 页面连接串行发送协议命令。每个命令最多发送一次，没有自动重试；写入失败或响应丢失会按是否已经越过发送边界返回不确定结果，调用方不能用同一个输入静默重放。
- 只接受 loopback CDP endpoint 和明确的 App target。目标列表中混入其他 App 的 target 时拒绝绑定。

## 平台前置条件

平台适配器负责建立和关闭调试通道，并在每次读取前确认目标 App 仍在前台：

- Android 使用应用 WebView 的 CDP 调试端口，经平台调试工具建立本机转发。
- iOS 使用 WebKit Inspector / remote automation 可达的应用调试通道。
- Harmony 使用平台调试能力提供的 App Web debugger 通道。

App 必须允许调试对应 Web 内容，目标页面必须已经存在。`WEBVIEW_NO_TARGETS` 表示完整枚举后没有发现可调试页面；它与传输失败、权限不足或身份不匹配不是同一种错误。
