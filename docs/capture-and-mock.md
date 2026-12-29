# 抓包与 Mock

Vilox 的抓包只用系统代理加一张 Vilox CA。没有设备端 VPN，没有 Mac 系统扩展，也不依赖被测 App 内置的调试工具。

## 原理

- Engine 在本机为每台设备开一个固定代理端口（Mac 系统代理用 9100，其余设备从 9101 起按设备分配）。端口就是流量来源。除 iOS 模拟器共用 9100 外，端口分配按设备身份持久化在 Engine 状态目录的 `ports.json`。物理设备换工作区或重启 Engine 后仍沿用同一端口。每次为真机开始抓包时，Engine 都会读取 Mac 当前的局域网地址。
- 工作区按 URL 配置抓包范围，启用的 Mock 规则也会捕获其匹配的请求。其他域名的 HTTPS 连接原样转发给原来的代理（例如 Clash）。同一 HTTPS 域名下的不同路径必须先解密才能区分，未选中的路径不会被记录，但同域连接仍会收到 Vilox CA 签发的证书。
- 每台设备按批次共享代理。任一格声明网络断言、Mock 范围或有效网络覆盖时，整批在启动前准备代理，结束时释放。仅因其他格共用代理时，`proxyOptional` 的本地 UI 用例透传流量。已有手动抓包、工作区场景规则和当前用例明确声明的网络需求仍会启用抓包。运行中首次调用动态 Mock 或开始采集时才启用相应路由。
- CONNECT 建立时先按主机与端口匹配，读到首字节后再按实际协议决定是否解密。只声明 `http://` 的目标即使与 HTTPS 共用端口也会透传 TLS。裸主机匹配全部端口，`host:port` 限定端口，URL 按显式端口或该协议默认端口匹配。解密后再按路径和查询参数筛选。
- Vilox 不操作 Clash 等其他代理软件，也不要求 Mac 信任 Vilox CA。
- 端口映射和系统代理由创建它们的抓包会话释放。Engine 异常退出时可能留下代理或映射，按[异常退出后的恢复](#engine-异常退出后的恢复)处理。设备已信任的 Vilox CA 可供后续抓包使用。

## 边界与代价

- iOS 模拟器抓包把 Mac 系统代理指向 Vilox，**Mac 本机的流量也会经过 Vilox**。域名在抓包范围内的 Mac 进程（浏览器、curl、其他工具的 SDK）会被 Vilox CA 解密；客户端不信任 Vilox CA 时这些连接直接失败，与 Charles、Proxyman 的系统代理模式一致。域名不在范围内的流量原样转发。
- 结束 iOS 模拟器抓包时，Vilox 先恢复 Mac 代理，再停止接受新连接。已建立且位于抓包范围外的 HTTP CONNECT 和 SOCKS 隧道继续转发，直至通信方断开或 Engine 退出。
- 明文 `http://` 与 `https://` 是两条边界。配置了 `https://api.example.com` 的 URL 后，同主机走 `http://` 的明文流量不会被记录；要记录明文流量需要单独的 `http://` 条目，或使用不带 scheme 的裸主机名/`host:port` 条目（匹配所有 scheme）。
- 工作区的抓包范围留空时**默认什么都不抓**，只有启用的 Mock 规则匹配的主机才会被拦截。这是 2026-12-04 之后的行为；更早的版本留空时 Mac 系统代理入口会解密全部域名。

## 各端代理怎么设置

| 设备 | 谁设置代理 | 设备上填什么 |
| --- | --- | --- |
| Android 模拟器 | Engine 自动写入系统代理（`settings put global http_proxy`），并做 `adb reverse` 让设备回连 Mac | 无需手工填 |
| Android 真机 | Engine 当前自动写入全局系统代理（`settings put global http_proxy`） | 通常无需手工填；但普通 App 可能不读取全局代理（Android 10+ 更常见的是读取 Wi-Fi 接入点级代理），抓不到流量时在 Wi-Fi 设置里手填 `proxy.address` |
| iOS 模拟器 | 仅在抓包期间临时把 Mac 系统代理指向自己，结束恢复原值 | 无需手工填 |
| iOS 真机 | Engine 通过已准备的 runner 驱动 设置 → 无线局域网 → 当前网络 → 配置代理，自动填写并保存一次，再由设备端探测经代理到 capture 的连通性。记录原状态，停止时仅在代理仍是本轮写入值时恢复 | 无需手工填 |
| HarmonyOS 模拟器 | Engine 建立固定端口反向映射（`hdc rport`），并驱动系统 WLAN 设置填写代理、保存一次。抓包结束时仅在仍匹配时恢复原代理并撤销映射 | 无需手工填 |
| HarmonyOS 真机 | Engine 驱动当前 WLAN 的代理设置，自动填写并保存一次。抓包结束时仅在仍匹配时恢复原代理 | 无需手工填 |

`vilox device list` 输出里每台设备的 `proxy.address` 和 `proxy.hint` 给出抓包地址和模式提示。除 Android 普通 App 不读取全局代理时需按地址在 Wi-Fi 设置里手填外，无需手工填写。运行中 Mac 系统代理被别的程序改走，Engine 报 `MAC_PROXY_TAKEN_OVER` 并停止抓包，不抢回。iOS 模拟器共用同一个 Mac 系统代理入口，同一时间只能抓一台；第二台会报 `CAPTURE_IOS_SIMULATOR_EXCLUSIVE`，需停止前一台或等其结束。

### Engine 异常退出后的恢复

重启 Engine，连接并准备设备。Android 设备、iPhone 和鸿蒙真机可在原工作区执行以下命令。iPhone 和鸿蒙真机只会恢复当前 Wi-Fi。换到其他网络后可以独立抓包，回到旧网络再处理它的待恢复记录。

```sh
vilox capture stop --workspace WORKSPACE_ID --device-id DEVICE_ID
```

- **Android**：Engine 根据保存的 `device_proxy.json` 核对全局代理，只恢复仍与写入值匹配的设置。用 `adb -s SERIAL shell settings get global http_proxy` 确认结果。模拟器可用 `adb -s SERIAL reverse --list` 核对反向端口映射。
- **iOS**：模拟器重启 Engine 时会先恢复保存的 Mac 系统代理，否则在 系统设置 → 网络 → 代理 中手动还原。真机按设备、Wi-Fi 保存 `ios_device_proxy.json`，重新连接原 Wi-Fi 后可执行上面的 `capture stop`。只在当前 SSID 和代理仍匹配时恢复，用户中途修改的值保留。
- **HarmonyOS**：真机按设备和 WLAN 保存待恢复状态。切换过网络时先连回原 WLAN，再执行上面的 `capture stop`。模拟器记录只在 Engine 进程内有效，异常退出后在 WLAN 设置中把代理改为无或恢复原手动值；用 `hdc -t TARGET fport ls` 检查残留映射。

Android 写入后还会从设备侧探测 capture 的 CA 端点。设备无法连接 Mac 的抓包端口时会报 `ANDROID_PROXY_UNREACHABLE`。设备没有 `nc` 时跳过探测并记录警告。这个探测不证明被测 App 会使用系统代理。

## CA

一张 Vilox CA 在所有设备间共用。跑用例时 Engine 只检测不自动安装，`device list` 的 `ca` 字段给出状态：`ready` 已信任、`needs_setup` 缺失、`unknown` 该平台无特权路径读不到。Android 模拟器和 iOS 模拟器可以读出 `ready`/`needs_setup`；iOS 真机、HarmonyOS、未 root 的 Android 真机读不到信任库，`unknown` 是正常状态。只有 `needs_setup` 会阻止声明了网络行为的用例；`unknown` 不会替代用户确认，但不会直接拒绝运行。安装是显式操作：

设备信任影响需要解密 TLS 的目标。抓包范围和规则都显式声明 `http://` 时可以直接使用 HTTP 抓包。裸主机、主机加端口、通配域名、HTTPS 目标以及动态启用的 HTTPS Mock 或回放都要核对信任。若测试在运行时才注册 HTTPS Mock 或回放，在用例选项中声明 `network.requiresTls` 可让预检提前核对信任。Studio 默认仅选已就绪格。用户勾选包含仅证书信任未知的格时，使用预检给出的完整选择 `includingUnconfirmedCa.ready`。

```sh
vilox capture ca --device-id DEVICE_ID
```

各端的实际行为（`engine/internal/netplane/ca.go`）：

- Android 模拟器：Engine 直接写入用户 CA store（通过 `adb root`）。
- Android 真机：证书推到 `/sdcard/Download/vilox-ca.crt`，`installed=false`，用户在系统设置里手动安装。
- iOS 模拟器：`simctl keychain add-root-cert` 直接写入信任库。
- iOS 真机：vilox 不推文件到设备，`installed=false`；命令返回的 `file` 是 Mac 上的 CA 路径。用 AirDrop 传给设备，或在抓包自动写好代理后用设备浏览器打开 `vilox.ca` 下载。安装描述文件后，还要到 设置 → 通用 → 关于本机 → 证书信任设置 开启对 Vilox CA 的完全信任。
- HarmonyOS：证书发送到 Download 目录，并由 Engine 通过 UiTest 自动驱动系统证书管理器导入；设备语言/布局差异或选择器缺失导致流程失败时返回 `HARMONY_CERT_*` 错误。

多台设备同时请求同一域名时，按 Engine 日志中的 `proxyPort` 对照 `vilox device list` 的 `proxy.address`。出现 `Capture TLS handshake failed` 且原因为 `remote error: tls: unknown certificate` 时，客户端拒绝了代理提供的证书。检查设备是否信任当前 Mac 的 Vilox CA，以及被测应用是否接受用户 CA。iOS 模拟器与 Mac 共用代理端口，需结合请求时间和应用日志判断来源。

## 开始抓包

```sh
vilox capture start --device DEVICE_ID
```

所有 `vilox capture` 命令都需要工作区：传 `--workspace WORKSPACE_ID` 或设置 `VILOX_WORKSPACE`。

返回设备应使用的代理地址。之后正常操作 App，流量就进了 Engine。

打开 Studio 抓包页只会建立页面会话，不会自动接管任何设备。设备范围里的「开始」、底部的「全部开始抓包」或运行用例才会启动抓包；iOS 模拟器同样需要显式点击。离开页面或关闭浏览器时，页面启动的抓包会结束；如果用例正在使用该代理，则由用例运行结束后释放。

运行用例时，工作区的抓包目标、启用的 Mock 和用例声明的网络行为决定是否需要启动抓包。纯 UI 用例在空白抓包工作区沿用设备和 Mac 当时的代理设置。用例内显式启动的网络录制使用同一设备批次的抓包会话，运行结束后统一释放。

## 查看流量

```sh
vilox capture flows --query api.example.com        # 按 URL/Body 子串过滤
vilox capture flows --device DEVICE_ID             # 只看一台设备
vilox capture flow --flow-id FLOW_ID               # 单条完整流量，含解码后的 Body
```

`--since-seq N` 可做增量轮询。停止抓包：

```sh
vilox capture stop --device DEVICE_ID
```

Studio 里选中单台设备时显示「清空本设备」，全部设备时显示「清空全部」。清空只删除实时缓冲；清空前已经发出、清空后才结束的请求会被丢弃，不会重新出现。运行归档永远保留，正在被运行使用的设备会明确拒绝清空，需等运行结束后再操作。

## Mock

### 从一条真实流量生成规则

```sh
vilox mock from-flow --flow-id FLOW_ID
```

`--patch '{"fieldPath":"$.items[0].title","value":"x"}'` 生成 patch 响应而不是整体替换。

### 规则与场景

Mock 规则是磁盘文件，位于工作区 `mocks/<host>/<规则名>.mock.json`；场景位于 `mocks/scenes.json`。规则描述匹配条件（method/host/path，可加 queryContains/headerContains）和一组候选响应；场景记录"哪条规则用哪个响应"。当前场景立即作用于所有已抓包设备。

`run start --scene <场景名或 ID>` 仅为本次运行指定场景，省略时使用活动场景。本机 `run rerun --mode current` 沿用原来的显式选择并加载该场景的当前内容，原运行未指定时取当前活动场景。`--mode reproduce` 使用冻结场景。

```sh
vilox mock list                                              # 规则、场景、当前场景
vilox mock select --json '{"ruleId":"R","responseId":"P"}'   # 当前场景下切换响应；responseId 为 null 停用该规则
vilox mock scene --action save --name regression             # 把当前选择存为场景
vilox mock scene --action activate --name regression         # 激活场景
vilox mock scene --action pause --name regression --scene-id SCENE_ID
vilox mock scene --action resume --name regression --scene-id SCENE_ID
vilox mock delete --json '{"ruleId":"R"}'
```

暂停和恢复时，从 `mock list` 取当前场景的名称和 `sceneId`。暂停只设置场景的 `paused`，保留每条规则的开关和响应选择。旧场景省略此字段时按原选择运行。操作前若已切换场景，Engine 返回 `MOCK_SCENE_CHANGED`。

`mock save` 保存完整规则对象；文件在磁盘上被改过时保存失败（`MOCK_FILE_CHANGED`），避免覆盖别人的编辑。

### 用例内的临时 Mock

`ctx.net.mock()` 声明的规则优先于当前场景，本次尝试结束即撤销（见 [writing-cases.md](writing-cases.md)）。内联规则的 action 除了 `mock`（返回声明的响应）还有 `pass`（放行）、`error`、`patch`/`jsonPatch`（改真实响应）、`disconnect`、`requestHeaders`（改写请求头），并可声明 `state` 序列让同一接口按次数推进不同响应。

## 配置抓包范围

在 Studio 的「设置 → 工作区 → 抓包范围」里填写 URL，每行一个。路径默认精确匹配，末尾的 `*` 表示路径前缀；不写查询参数时匹配所有查询参数。留空时只抓启用的 Mock 规则。

```sh
vilox env hosts
vilox env hosts --hosts '["https://api.example.com/search","https://api.example.com/items/*"]'
```

原有的域名或 `host:port` 条目会匹配该目标的全部路径，应改成具体 URL 以缩小范围。切换插件环境不会自动扩展抓包范围。

`env set` 还可以登记上游 CA（`--upstream-cas`，TLS 拦截后回连真实服务时信任）。选择插件声明的环境用 `vilox env set --environment <名字>`，Engine 会调用插件的环境命令生成 NetworkEnvironment 并应用——其中可含 hostsOverrides（精确主机名到 IP 的映射：只改拨号 IP，端口、URL authority、Host 和 TLS 校验名保持不变）和请求头覆盖。当前环境读取用 `vilox env get`。环境设置作用于捕获的请求。
