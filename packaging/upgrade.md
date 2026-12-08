# Runtime 更新与入口卸载

构建只生成本地候选包，不启动 Engine、不接管端口、不调用账号或公证服务。
CLI、MCP 和浏览器 UI 共用当前 OS 用户的本地 Runtime 登记。

## 构建与验证

在仓库根目录准备好锁定的工具链、平台 SDK 和 scrcpy-server 后，运行以下命令。`--output` 只指定构建产物目录，同一路径再次构建时会替换原候选包。

macOS Runtime 包需要两份本地签名的鸿蒙执行器 HAP。用 DevEco Studio 为执行器生成开发签名，将该项目的 DevEco `build-profile.json5` 放在 `~/.vilox/build/harmony-signing.json`，或用 `VILOX_HARMONY_SIGNING_PROFILE` 指向仓库外的配置。默认产品 `default` 需选中本地签名。打包过程在临时构建目录注入此配置。

```sh
python3 packaging/plugin.py build --output .checks/plugin-candidate --unsigned --without-ios-physical
python3 packaging/plugin.py verify --plugin .checks/plugin-candidate/plugin
```

候选插件的 `runtime/bin/` 提供 CLI 和 Engine，`runtime/web/` 保存 Vite 构建的浏览器资源，
同一载荷还包含 Node、Worker、设备执行器和组件清单。上述命令构建含 iOS 模拟器执行器的 macOS 开发包。
需要 iOS 真机执行器时，构建参数改用 `--sign-identity` 指定开发证书，可用 `--runner-profile` 指定描述文件。
`verify` 检查载荷文件、签名选择和 CLI 版本，再通过 stdio 核对 MCP 工具目录。

## 安装与更新

- 首次安装时，运行候选载荷中的 `bin/vilox engine install --runtime DIR`，其中 `DIR` 是包含 `manifest.json` 的 Runtime 目录。安装后 Engine 按需启动。
- 更新到本地候选载荷时，运行 `vilox update --runtime DIR`。CLI 发布载荷后通知正在运行的 Engine 重新读取 `active.json`。Engine 已停止时，下次启动会使用新载荷。
- 通过发布源更新时，运行 `vilox update`。CLI 检查版本并下载、验证和暂存新版，再执行相同的发布流程。
- `packaging/plugin.py install` 先调用 Go 安装器发布受管 Runtime，再把插件入口的 MCP 命令指向该受管副本。
- `packaging/plugin.py install-cli` 安装受管 Runtime，并生成一个调用其 `bin/vilox` 的 wrapper。

Go 是唯一安装 writer：读取 runtime manifest，校验必需组件和实际文件清单，
复制到 `versions/<version>-<installationId>/` 后发布 `active.json`。安装不会
覆盖既有版本；组件缺失、入口冲突或协议不匹配时明确失败。

## GitHub Releases 发布链

发布源是 GitHub 最新正式 Release 的 `update.json`：
`https://github.com/vilox-io/vilox/releases/latest/download/update.json`。
这个文件保持现有的单发布清单格式，`asset` 指向同一 Release 的完整
`vilox-<version>-darwin-arm64.tar.gz`；`signed.sums` 是该归档的 SHA256SUMS，
`signed.sig` 是发布密钥对 `vilox release <version>\n<sums>` 的 ed25519
签名。Engine 只信任签名，不信任 GitHub 页面或清单里的哈希。

发布密钥的私钥只存在发布机和 GitHub Actions secret
`VILOX_RELEASE_SIGNING_KEY`，仓库只保存公钥。轮换密钥需要先发布一个内置新
公钥的 Engine 版本；旧版本没有新公钥，不会接受新密钥的签名，不要直接替换
私钥。

本地生成 release 资产（需要构建好的 runtime payload 和私钥，私钥权限必须是 600）：

```sh
go run packaging/release_sign.go keygen --output ~/vilox-release-signing-key.pem
python3 packaging/release.py public-key --key ~/vilox-release-signing-key.pem
python3 packaging/release.py sign \
  --runtime .checks/plugin-candidate/plugin/runtime \
  --version 0.1.0 --tag v0.1.0 \
  --output dist/release \
  --signing-key ~/vilox-release-signing-key.pem
```

`.github/workflows/release.yml` 在 `v*` tag 上运行。它使用带
`vilox-release` 标签的 arm64 macOS 自托管 runner，因为完整 payload 需要
DevEco/OpenHarmony SDK、Android SDK、Xcode 和本地 Harmony 签名配置；GitHub
托管的通用 macOS runner 不包含这些工具。Runner 需要预先准备
`packaging/upgrade.md` 所列工具链，并在仓库 secret 中提供
`VILOX_HARMONY_SIGNING_PROFILE`（DevEco `build-profile.json5` 内容）。
工作流用 `--unsigned --without-ios-physical` 构建 macOS 模拟器、
Android 和 HarmonyOS 载荷；iOS 真机 Runner 需要 Apple 签名证书，未纳入
开源自动发布。构建并验证 payload 后，工作流签名并调用 `gh release create`
上传归档、`SHA256SUMS`、`SHA256SUMS.sig` 和 `update.json`。

升级或切换承载 Engine 的载荷前，用 `vilox engine status` 核对当前实例；需要
正常结束其工作时使用 `vilox engine stop --drain --wait`。安装器不把宿主进程
消失等同于设备操作已经结束。

## 卸载边界

移除插件或 CLI wrapper 只移除对应入口；受管 Runtime、工作区、
`runs/`、Mock、CA 和其他用户资产仍在磁盘上。当前没有自动回收 Runtime 版本
或全量删除用户数据的命令；删除共享目录前先确认没有活动实例或其他入口引用。

抓包 CA、工作区与运行证据属于本机敏感数据。设备系统调试信任和证书安装由平台
管理；不要手工迁移旧版本的数据库或设备记录。
