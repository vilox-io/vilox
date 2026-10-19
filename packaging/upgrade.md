# 新系统升级与卸载

构建只生成本地候选包，不安装服务、不接管端口、不调用账号或公证服务。

升级时先在新系统中停止运行、核对未确认输入和关键资源，再退出新 App。由用户替换 App 并重新加载 `dev.vilox.studio`。重启事实不等于原生操作已终止；宿主会从新数据目录恢复未决意图，设备保持隔离，直至可信核对。

`python3 packaging/install-service.py install --app '/绝对路径/Vilox Studio.app'` 是显式部署命令。`uninstall` 只移除该 LaunchAgent，保留 App、Keychain 与 `~/Library/Application Support/dev.vilox.studio` 数据。数据删除由用户单独决定，此工具不提供自动递归删除。

不读取或迁移旧 Vilox 的数据库、CA、锁、报告、配置或 8899。系统调试信任由平台管理；设备执行通过本次原生控制连接。代理与 CA 仅在启用抓包/Mock 时配置，不阻塞纯 UI 自动化。
