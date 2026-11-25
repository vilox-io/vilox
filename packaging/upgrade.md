# Runtime 更新与入口卸载

构建只生成本地候选包，不启动 Engine、不接管端口、不调用账号或公证服务。Mac、CLI 和 MCP 共用真实 OS 用户的 `~/Library/Application Support/dev.vilox.runtime` 登记；不安装 LaunchAgent。

## 安装与更新

- Mac 首次启动调用随包 CLI 的 `engine start --runtime DIR`，安装匹配载荷后启动或复用共同 Engine。
- 下载的插件使用 `vilox mcp --runtime DIR`。首次实际 Engine 工具调用时，如果本机已有受管载荷，MCP 核对登记后直接连接共同 Engine。只有尚未安装时才使用插件里的载荷。协议不匹配时需重新接入对应版本的插件。本地插件安装器调用 `engine install` 后把 MCP 指向受管副本。
- Terminal 可直接调用载荷中的 `bin/vilox engine install --runtime DIR`；这只安装，不启动。可通过 `packaging/plugin.py install-cli` 配置 PATH 入口，无需全局 Node/npm。

Go 是唯一安装 writer：读取 manifest 并检查必需组件路径；首次安装按清单流式复制并核对实际类型和字节数，复制到 `versions/<version>-<installationId>/`，同步后原子发布 `active.json`。不会覆盖既有版本。复用时核对版本、buildId、installationId 和必需组件，不重新扫描、读取或计算整包文件 hash；组件缺失或登记冲突明确失败。

不同载荷的激活要求 Engine 已正常关闭：先 `vilox engine status` 核对实际工作，必要时明确 `vilox engine stop --drain --wait`。忙时默认拒绝；原生中断先结束旧任务并重建执行会话，独立安装仍依据原平台事务关闭。不能仅凭宿主进程消失升级，也不要求日常断线重启手机。安装器既不强杀，也不删除旧资源或改写未知记录。入口与当前实例不匹配时报告冲突，不启动第二实例。

插件与 CLI 安装分别保留前一入口的备份。安装失败不替换现有入口；已安装的共同载荷不会因后续入口发布失败而被删除。正常安装、重启和版本保留不等于旧原生操作已经终止。

## 卸载边界

移除某个 Mac App、插件或 CLI wrapper 只移除该入口，共同 Runtime、工作区、报告与 CA 材料保留。当前没有自动回收 Runtime 版本或全量卸载命令；不要删除可能仍被其他入口或活动工作引用的版本。用户数据删除须单独明确决定。

不读取或迁移重构前 Vilox 的数据库、CA、锁、报告、配置或 8899。系统调试信任由平台管理；设备执行通过原生控制连接。HTTPS 抓包 CA 在网络功能需要时生成；模型配置与证据直接保存在本机 Engine 数据中，不使用 Keychain 或本地加密，也不阻塞只做协议初始化。
