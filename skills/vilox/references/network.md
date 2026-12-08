# Mock 与抓包

- `capture.start/stop/flows/flow/ca` 管理抓包。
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
目录。安装是一次性的显式操作:`capture.ca --device-id` 在 Android/iOS 模拟器上
直接安装(Android 先比对设备上同位置的证书,一致就不再推送),在 Android 真机上
把证书推到 `/sdcard/Download` 供手动信任,在鸿蒙上传到 Download 并打开证书管理;
iOS 真机需用户在设备上自行安装。`capture.start` 和运行用例不会安装证书。代理
路径按平台:

- Android(模拟器和真机):Engine 自动设置系统代理。
- iOS 模拟器:抓包期间临时切 Mac 系统代理,结束或关闭时恢复。只解密抓包 URL
  和启用 Mock 的目标域名。HTTPS 先按域名解密再按 URL 筛选，同域其他路径不记录，
  但仍会收到 Vilox CA 签发的证书。其他域名经原系统代理直通,原代理为空时直连。
- HarmonyOS 模拟器:Engine 在抓包期间用 `hdc rport` 建立固定端口反向映射,
  结束或关闭时撤销;在 WLAN 代理中填 `127.0.0.1:<端口>`。
- HarmonyOS 真机和 iPhone 真机:在 WLAN/Wi-Fi 代理中手动填 Mac 局域网
  IP 加端口。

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

用到抓包的格(mock 规则、`captureHosts`、环境 `hostsOverrides`、`requires`
声明 `network`,或运行中调用 `net.*`)在开始前若目标是 `needs_setup`,该格直接
失败为 `CA_NOT_INSTALLED`,并在原因里给出 `vilox capture ca --device-id <id>`;
`unknown` 不拦。Studio 设备页显示同一状态,未安装时提供"安装证书"按钮,效果
等同 `capture.ca`。

`device.list` 中每台的 `proxy.address`、`proxy.hint`、`proxy.mode`
(`automatic/mac_system/manual`)给出应填地址和提示。

Mock 规则文件在 `mocks/<host>/<规则名>.mock.json`,场景在 `mocks/scenes.json`。
当前场景只有一份,修改后立即作用于所有已抓包设备。`mock.fromFlow` 从一条
真实流量生成规则;`mock.select` 在当前场景里为规则选响应(`responseId` 为
null 停用该规则);`mock.scene --action save|activate|delete` 管理场景。
运行中的用例用 `context.net.mock(规则名, 响应名)` 声明的规则只在本格优先,
结束即撤销。

`env.hosts` 不带参数读取抓包目标，带 `hosts` 整体替换。可以填写完整 HTTP(S)
URL，路径精确匹配，末尾 `*` 匹配路径前缀；没有查询参数时匹配所有查询参数。
留空只抓启用的 Mock。插件环境的建议域名不会自动加入目标。
