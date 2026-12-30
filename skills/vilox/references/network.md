# Mock 与抓包

- `capture.start/stop/clear/flows/flow/ca` 管理抓包。
- `mock.list/save/delete/select/scene/fromFlow` 管理 `mocks/` 文件规则。
- `env.get/set/hosts` 管理环境和工作区抓包目标。

`capture.start --device DEVICE_ID` 返回 `{proxy}`,即该设备抓包端口的代理地址。
`capture.flows` 列出流量摘要(可用 `deviceId`、`query` 过滤,`sinceSeq` 增量轮询);
`capture.flow --flow-id` 读单条流量的解码报文;`capture.ca` 不带 `deviceId` 时
返回 CA 文件路径,带 `deviceId` 时按平台安装或交付 CA 并返回 `{file}`,
Android/iOS 另含 `installed`。抓包中的流量由 Engine 推送 `capture.flow` 事件
(CLI `vilox engine events` 或 SSE 读取),事件数据只是摘要,不含报文 body。

抓包使用系统代理和 Vilox CA。CA 只有一张,装一次永久有效,Engine 不会删除设备
上的 CA;证书和私钥以 `vilox-ca.pem`、`vilox-ca-key.pem` 保存在 Engine 状态
目录。安装是一次性的显式操作。`capture.ca --device` 在 Android 和 iOS 模拟器上
直接安装，Android 会先比对设备上已有的证书。Android 真机的证书放在
`/sdcard/Download`，由用户手动信任。HarmonyOS 通过系统证书管理器导入，失败时查看 `HARMONY_CERT_*` 错误。
iPhone 真机由用户安装证书，并在「设置 → 通用 → 关于本机 → 证书信任设置」
开启 `Vilox CA` 的完全信任。`capture.start` 和运行用例期间沿用已有证书信任状态。

- **Android 模拟器和真机**。Engine 自动设置系统代理。
- **iOS 模拟器**。抓包期间共用 Mac 系统代理。结束时 Engine 恢复原代理设置。
  HTTPS 先按目标域名解密，再按 URL 筛选。只有匹配的 URL 会记录流量，同域的
  其他路径也会收到 Vilox CA 签发的证书。其他域名沿用原代理，原先直连时继续直连。
- **HarmonyOS 模拟器**。Engine 建立 `hdc rport` 反向映射，并自动在 WLAN 设置中
  填写 `127.0.0.1:<端口>`。抓包结束时恢复原 WLAN 代理设置并撤销映射。
- **HarmonyOS 真机**。Engine 通过已准备好的执行器打开当前 WLAN 的代理设置，
  自动填写、保存并读回 Mac 当前局域网地址和端口。停止时仅在保存值仍是本轮
  写入值时恢复原设置。
- **iPhone 真机**。Engine 通过已准备好的执行器打开当前 Wi-Fi 的代理设置，
  自动填写并保存。保存后验证代理模式，并由设备端探测经代理到 capture 的连通性。
  停止时仅在代理仍是本轮写入值时恢复原设置。

`device.list` 的 `ca` 就是这台设备的证书状态:`status=ready` 已安装、
`needs_setup` 未安装、`unknown` 无法检测,`basis` 给出检测依据。检测只读、不
root、不安装:

- Android:仅当 adb 已经是 root 时读 `/data/misc/user/0/cacerts-added/<hash>.0`
  并与 `vilox-ca.pem` 比对;AndroidCAStore 对用户证书的可见性未文档化且随版本
  不一致,执行器没有可靠依据,未 root 时为 `unknown`。
- iOS 模拟器:只读宿主机上的模拟器信任库
  `~/Library/Developer/CoreSimulator/Devices/<UDID>/data/private/var/protected/trustd/private/TrustStore.sqlite3`,
  用证书 SHA-256 查 `tsettings`;文件不存在或查询失败为 `unknown`(`simctl keychain`
  本身只能添加或重置)。
- iOS 真机、鸿蒙:没有只读的信任库查询(`SecTrustCopyAnchorCertificates`/鸿蒙
  证书管理查询不向普通执行器开放),为 `unknown`。

设备按批次准备代理。用例通过 `requires` 声明 `network`、设置 Mock 范围或网络覆盖时，整个批次都会准备代理。需要抓启动请求时提前声明。
全为显式 HTTP URL 的目标无需设备信任抓包 CA。HTTPS、裸域名、通配域名和主机端口规则可能解密 TLS，运行前检查证书，执行时开启的 Mock 和回放也遵循这一规则。`needs_setup` 时相关格报告 `CA_NOT_INSTALLED`。安装由操作员在 Studio 设备页或通过 `capture.ca` 显式完成。
设备证书信任状态 `unknown` 时允许普通运行。仅执行就绪项时默认排除这些格。操作员可在当前预检选择一并运行仅证书信任状态未知的格。

`device.list` 中每台的 `proxy.address`、`proxy.hint`、`proxy.mode`
(`automatic/mac_system/manual`)给出应填地址和提示。

Mock 规则文件在 `mocks/<host>/<规则名>.mock.json`,场景在 `mocks/scenes.json`。
当前场景只有一份,修改后立即作用于所有已抓包设备。`mock.fromFlow` 从一条
真实流量生成规则;`mock.select` 在当前场景里为规则选响应(`responseId` 为
null 停用该规则)。`mock.scene` 支持 save、activate、delete。pause、resume 要同时传入
`mock.list` 当前场景的 name 和 sceneId，场景暂停期间保留每条规则的响应选择。
运行中的用例用 `context.net.mock(规则名, 响应名)` 声明的规则只在本次尝试内优先，
结束即撤销。

`env.hosts` 不带参数读取抓包目标，带 `hosts` 整体替换。可以填写完整 HTTP(S)
URL，路径精确匹配，末尾 `*` 匹配路径前缀；没有查询参数时匹配所有查询参数。
留空只抓启用的 Mock。插件环境的建议域名不会自动加入目标。
