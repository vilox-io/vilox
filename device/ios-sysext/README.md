# iOS 模拟器抓包系统扩展（极简）

一个 `NETransparentProxyProvider` 系统扩展。看到 host 进程路径在
`~/Library/Developer/CoreSimulator/Devices/<UDID>/` 下、且 UDID 属于抓包中模拟器的
TCP flow，就把原始字节流原样转发进 Engine 的 capture 监听端口，连接最前面加一行
JSON 头说明归属。其余什么都不做。

设计文档：`work/audit/ios_sysext_redesign.md`

## 组成

```
provider/Provider.swift   系统扩展本体（187 行），透明代理 + audit token 归属 + 转发
provider/main.swift       入口（NEProvider.startSystemExtensionMode + dispatchMain）
provider/Info.plist       SYSX bundle 描述，声明 app-proxy provider class
provider/provider.entitlements  networkextension = [app-proxy-provider]
host/main.swift           激活器（54 行）：提交 activate/deactivate 请求
host/Info.plist           host .app 描述
host/host.entitlements    system-extension.install = true
build.py                  编译 + 自动签名 + 组装两个 bundle
```

## 为什么不需要手动去 Apple Developer 后台

两张 provisioning profile（host 的 `system-extension.install`、provider 的
`networkextension`）都由 **Xcode 自动签名在线生成**：`build.py` 内部用一个一次性
probe 项目跑 `xcodebuild -allowProvisioningUpdates`，Xcode 用本机已登录的付费个人
团队（`3J5HG8H4G8`，yang weng）自动创建并下载对应 bundleID 的 macOS development
profile 到 `~/Library/Developer/Xcode/UserData/Provisioning Profiles/`。已实测两个
capability 都能自动签出，无需手动注册 App ID 或勾选能力。

唯一前提是 Xcode 已登录该 Apple ID（本机已满足）。

## 构建

```
python3 device/ios-sysext/build.py --output <输出目录>
```

产物：

```
<输出>/dev.vilox.simulatorcapture.provider.systemextension   扩展本体（已签名+内嵌 profile）
<输出>/ViloxIOSSimCaptureHost.app                            激活器（已签名+内嵌 profile，扩展嵌于 Contents/Library/SystemExtensions/）
```

签名身份默认 `Apple Development: yang weng (4ATYX43L6N)`，可用 `--identity` 覆盖。
也可显式传 `--host-profile` / `--provider-profile` 跳过自动签发。

## 激活（首次需用户批准一次）

```
cp -R <输出>/ViloxIOSSimCaptureHost.app /Applications/
/Applications/ViloxIOSSimCaptureHost.app/Contents/MacOS/vilox-ios-sysext-host activate
```

输出：

- `ACTIVATED`：激活成功。
- `NEEDS_APPROVAL`：需要用户到「系统设置 → 隐私与安全性 / 网络扩展」批准一次，然后重跑。
- `FAILED <原因>`：失败。

停用：

```
/Applications/ViloxIOSSimCaptureHost.app/Contents/MacOS/vilox-ios-sysext-host deactivate
```

同 team 同 bundleID 升级替换不需要重新批准。

## Engine 集成（本目录不含，属 Engine 侧工作）

- `EnsureDevice` 对 `ios + simulator`：按 `DevicePort` 分配独立端口（不再共用 Mac
  系统代理 9100），把 `{simulators: {<udid>: {deviceID, port}}}` 写进
  providerConfiguration 并 `isEnabled = true`。
- capture accept 循环加一个分支：peek 首字节是 `{` 时按 sysext JSON 头协议解析，
  取出 udid/target 后送入现有 `tunnelCapture`（TLS MITM/HTTP/mock/gRPC/WS 全复用）。
- 每台模拟器一个端口，两台 iOS 模拟器、模拟器+真机同时抓包互不串台。
- Mac 系统代理路径对 iOS 模拟器退役。真机仍走 LAN IP 手填代理，与本扩展无交集。

## JSON 头协议

每条被接管的连接，扩展先写一行 `\n` 结尾的 JSON：

```json
{"v":1,"device":"ios-simulator","udid":"<UDID>","deviceID":"<engine deviceID>","pid":123,"signingID":"com.example.app","path":"/path/to/app","target":"host:port"}
```

随后双向原样转发字节。

## 归属模型

iOS 模拟器里被测 App 的 TCP 连接来自 App 自己的独立 macOS host 进程，路径含
`CoreSimulator/Devices/<UDID>/data/Containers/Bundle/Application/<uuid>/X.app`。
扩展用 audit token → pid → `proc_pidpath` 取进程路径，匹配 UDID 在抓包表里的才接管；
不匹配的 flow 返回 false 留在 OS 原路径零代价放行。系统服务进程（backboardd 等在
cryptex 路径，不含 UDID）天然不命中。

## 不做的事（对照旧实现 4300 行的砍单）

无准入表、无 epoch、无检查点、无 journal、无 receipt、无 retirement/drain/fence、
无 source 身份核验、无独立 build preflight、无 UDP/DNS 拦截。flow 终止即连接关闭。

## 验收清单（实现后）

- 两台 iOS 模拟器同时抓包，flow 归属互不串台。
- iOS 模拟器 + iPhone 真机同时抓包。
- Mac 系统代理全程不被 vilox 触碰。
- Clash 运行中非抓包流量正常走出站代理。
- 首次激活用户批准流程、升级不重批确认。
- Lab iOS 模拟器全量回归不退化。
