# Runtime 更新与入口卸载

构建只生成本地候选包，不启动 Engine、不接管端口、不调用账号或公证服务。
CLI、MCP 和 Studio 共用当前 OS 用户的本地 Runtime 登记。

## 安装与更新

- 打包产物中的 `bin/vilox engine install --runtime DIR` 只安装已验证载荷，不启动 Engine。
- `engine start --runtime DIR` 安装或复用匹配载荷后启动 Engine；`--if-needed` 不会覆盖显式停止。
- `packaging/plugin.py install` 先调用 Go 安装器发布受管 Runtime，再把插件入口的 MCP 命令指向该受管副本。
- `packaging/plugin.py install-cli` 安装受管 Runtime，并生成一个调用其 `bin/vilox` 的 wrapper。

Go 是唯一安装 writer：读取 runtime manifest，校验必需组件和实际文件清单，
复制到 `versions/<version>-<installationId>/` 后发布 `active.json`。安装不会
覆盖既有版本；组件缺失、入口冲突或协议不匹配时明确失败。

升级或切换承载 Engine 的载荷前，用 `vilox engine status` 核对当前实例；需要
正常结束其工作时使用 `vilox engine stop --drain --wait`。安装器不把宿主进程
消失等同于设备操作已经结束。

## 卸载边界

移除 Studio、插件或 CLI wrapper 只移除对应入口；受管 Runtime、工作区、
`runs/`、Mock、CA 和其他用户资产仍在磁盘上。当前没有自动回收 Runtime 版本
或全量删除用户数据的命令；删除共享目录前先确认没有活动实例或其他入口引用。

抓包 CA、工作区与运行证据属于本机敏感数据。设备系统调试信任和证书安装由平台
管理；不要手工迁移旧版本的数据库或设备记录。
