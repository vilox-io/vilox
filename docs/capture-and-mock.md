# 抓包与 Mock

Vilox 的抓包只用系统代理加一张 Vilox CA。没有设备端 VPN，没有 Mac 系统扩展，也不依赖被测 App 内置的调试工具。

## 原理

- Engine 在本机为每台设备开一个固定代理端口（Mac 系统代理用 9100，其余设备从 9101 起按设备分配）。端口就是流量来源。
- iOS 模拟器（走 Mac 系统代理）只解密 `captureHosts` 和 hostsOverrides 里的域名，其余流量原样转发给原来的代理（例如 Clash）；其他设备的固定端口按 `captureHosts` 过滤，白名单为空时全量解密。`captureHosts` 可以写 `host:port` 精确匹配一个本机或远端服务；只写主机时匹配该主机的所有端口。
- Vilox 不操作 Clash 等其他代理软件，也不要求 Mac 信任 Vilox CA。
- 端口映射、系统代理等在抓包结束或批次结束时由建立它的那一层撤销；Engine 退出后不留东西。CA 例外：装一次永久有效，Vilox 永远不删设备上的 CA。

## 各端代理怎么设置

| 设备 | 谁设置代理 | 设备上填什么 |
| --- | --- | --- |
| Android 模拟器 | Engine 自动写入系统代理（`settings put global http_proxy`），并做 `adb reverse` 让设备回连 Mac | 无需手工填 |
| Android 真机 | Engine 自动写入系统代理，代理地址是 Mac 局域网 IP | 无需手工填 |
| iOS 模拟器 | Engine 运行期间临时把 Mac 系统代理指向自己，结束恢复原值 | 无需手工填 |
| iOS 真机 | 手工 | Wi-Fi 代理填 Mac 局域网 IP + 设备端口 |
| HarmonyOS 模拟器 | Engine 建立固定端口反向映射（`hdc rport`），结束撤销 | WLAN 代理填 `127.0.0.1:<端口>` |
| HarmonyOS 真机 | 手工 | WLAN 代理填 Mac 局域网 IP + 设备端口 |

`vilox device list` 输出里每台设备的 `proxy.address` 和 `proxy.hint` 会给出当前应填的地址和提示。运行中 Mac 系统代理被别的程序改走，Engine 报 `MAC_PROXY_TAKEN_OVER` 并停止抓包，不抢回。

## CA

一张 Vilox CA 在所有设备间共用。跑用例时 Engine 只检测不自动安装，`device list` 的 `ca` 字段给出状态：`ready` 已信任、`needs_setup` 缺失、`unknown` 该平台无特权路径读不到。安装是显式操作：

```sh
vilox capture ca --device DEVICE_ID
```

各端的实际行为（`engine/internal/netplane/ca.go`）：

- Android 模拟器：Engine 直接写入用户 CA  store（需 root 的 adb）。
- Android 真机：证书推到 `/sdcard/Download/vilox-ca.crt`，用户在系统设置里手动安装。
- iOS 模拟器：`simctl keychain add-root-cert` 直接写入信任库。
- iOS 真机：只交付文件，用户在系统里手动安装并信任。
- HarmonyOS：证书发送到 Download 目录并打开系统证书管理器，用户确认安装。

## 开始抓包

```sh
vilox capture start --device DEVICE_ID
```

返回设备应使用的代理地址。之后正常操作 App，流量就进了 Engine。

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

## Mock

### 从一条真实流量生成规则

```sh
vilox mock from-flow --flow-id FLOW_ID
```

`--patch '{"fieldPath":"$.items[0].title","value":"x"}'` 生成 patch 响应而不是整体替换。

### 规则与场景

Mock 规则是磁盘文件，位于工作区 `mocks/<host>/<规则名>.mock.json`；场景位于 `mocks/scenes.json`。规则描述匹配条件（method/host/path，可加 queryContains/headerContains）和一组候选响应；场景记录"哪条规则用哪个响应"。当前场景立即作用于所有已抓包设备。

```sh
vilox mock list                                              # 规则、场景、当前场景
vilox mock select --json '{"ruleId":"R","responseId":"P"}'   # 当前场景下切换响应；responseId 为 null 停用该规则
vilox mock scene --action save --name regression             # 把当前选择存为场景
vilox mock scene --action activate --name regression         # 激活场景
vilox mock delete --json '{"ruleId":"R"}'
```

`mock save` 保存完整规则对象；文件在磁盘上被改过时保存失败（`MOCK_FILE_CHANGED`），避免覆盖别人的编辑。

### 用例内的临时 Mock

`ctx.net.mock()` 声明的规则优先于当前场景，该格结束即撤销（见 [writing-cases.md](writing-cases.md)）。内联规则的 action 除了 `mock`（返回声明的响应）还有 `pass`（放行）、`error`、`patch`/`jsonPatch`（改真实响应）、`disconnect`、`requestHeaders`（改写请求头），并可声明 `state` 序列让同一接口按次数推进不同响应。

## 环境：`captureHosts` 与 hostsOverrides

默认只解密抓包主机白名单里的域名。读写：

```sh
vilox env hosts                                  # 读当前白名单
vilox env hosts --hosts '["api.example.com","*.example.com"]'
vilox env hosts --hosts '["127.0.0.1:9443"]'        # 只抓本机这一个服务，不误抓 Mac 自己的其他 loopback 服务
```

`env set` 还可以登记上游 CA（`--upstream-cas`，TLS 拦截后回连真实服务时信任）。选择插件声明的环境用 `vilox env set --environment <名字>`，Engine 会调用插件的环境命令生成 NetworkEnvironment 并应用——其中可含 hostsOverrides（精确主机名到 IP 的映射：只改拨号 IP，端口、URL authority、Host 和 TLS 校验名保持不变）和请求头覆盖。当前环境读取用 `vilox env get`。
