# 插件分发与 Go 源码编译设计定稿

日期：2026-12-07。决策人：用户。本稿是 w10 线程组唯一施工依据。

## 一、定案(用户逐条拍板，不得翻案)

1. **vilox 原生插件以 Go 源码形态分发**。仓里只有源码 + vilox-plugin.json + vendor/,没有二进制。
2. **编译发生在安装时**,由引擎在用户本机现场做。产物按 (插件 revision + 宿主平台 + Go 版本) 缓存,命中缓存秒装。
3. **用户机器必须有 Go 工具链**(路线二)。vilox payload 不内嵌 Go。理由:早期用户全是开发者、包体 +230M 是硬成本而"没装 Go"是条件性成本、doctor/--fix 已有同构范式、将来中心部署时服务器装 Go 是一次性运维。
4. **doctor(vilox status)新增 go 检测**;`--fix` 用 vilox 受管下载机制自动补齐(与 adb/hdc 同款,用户零手动)。没装 Go 的用户安装 Go 源码插件时,报错指向 `vilox status --fix`。
5. **发布者必须 vendor**。发布向导检查源码目录存在 `vendor/modules.txt`,缺失则拒绝并提示 `go mod vendor`。vendor 使编译不碰网络、不依赖 GOPROXY、不受公司代理影响。
6. **安装过程有进度**。用户能看到「编译中」状态,不是干等。install 需要进度事件(这是要新做的一块,现有 RPC 是同步一把梭)。
7. **源码更新有提示**。现有机制已经是:commit 钉住 + `catalog.check` 刷源比对 + 12h 缓存。插件额外有版本号把关(上游 version 不涨,Update 拒绝,`PLUGIN_UPDATE_VERSION_UNCHANGED`)。
8. **资源补版本号语义**。目前资源更新走 commit 粒度,要补「版本号递增才算有效更新」与插件对齐。case 保持 commit 粒度(内容变更即提示)。

## 二、仓库布局(已建)

| 仓 | GitLab id | 用途 | 发布类型 |
|---|---|---|---|
| cm-mobile/vilox | 55468 | 主仓(别人建的,不碰) | — |
| cm-mobile/vilox-cases | 55493 | 用例市场 | case |
| cm-mobile/vilox-plugins | 55516 | Go 原生插件源码市场 | plugin |
| cm-mobile/vilox-assets | 55517 | 资源市场(描述符/mock 规则/资源包) | resource |

cm-mobile/vilox-market(55494,空仓,别人建的)不删不碰,由用户自己与 owner 处理。xiqiang 下两个仓转为个人实验,不再是 preset。

**catalog preset 切换**:vilox-cases/vilox-market 的 Repository 从 xiqiang/* 改为 cm-mobile/*;新增 vilox-plugins/vilox-assets 两条 source。xiqiang 源从 preset 移除(用户是当前唯一用户,无迁移包袱,用户已确认)。

## 三、目录约定

### 三仓同构(用户拍板 A:平铺 + 目录化)

仓根平铺,一个条目一个目录,文件名标记类型:

```
vilox-plugins/<plugin-id>/vilox-plugin.json + go.mod + vendor/ + 源码
vilox-cases/<case-id>/case.json + 用例文件
vilox-assets/<asset-id>/asset.json + 资源内容
```

仓名本身已经是类型,仓内不再有 plugins/ resources/ cases/ 类型前缀目录。version 在 manifest 里,不在目录名里——目录可变,version 不可变。

## 四、安装链路(Go 插件)

1. `catalog.apply` 选中 vilox 原生插件条目 → 拉 `plugins/<id>/` 源码到 staging
2. 检查 `vendor/modules.txt` 存在,不存在报 `PLUGIN_VENDOR_MISSING`(不是试试编译再失败)
3. 检查 Go 工具链可用(`exec.LookPath("go")` + `go version` 满足最低版本),不可用报 `PLUGIN_GO_TOOLCHAIN_MISSING`,hint 指向 `vilox status --fix`
4. 计算缓存 key:sha256(plugin revision + GOOS/GOARCH + go version)。命中 `stateRoot/plugin-build-cache/<key>/` 且含 entrypoint 二进制 → 直接进 Install 流程
5. 未命中:发进度事件 `compile`,`go build -o <cache>/<entrypoint> .`(在源码目录,GOFLAGS=-mod=vendor)。编译失败报 `PLUGIN_COMPILE_FAILED` 带 stderr 尾巴。成功后同上进 Install
6. Install 把编译产物目录当作普通插件包处理——现有 immutable per-version、command collision 检查全部复用,不发明第二套安装机制

**关键:编译产物目录构造出的"包"里,vilox-plugin.json 的 entrypoint 指向编译出的二进制名**。manifest 原样从源码拷,不改写 version。

## 五、doctor 集成

`vilox status` 增加 `go` 检查项(现有 xcrun/simctl/adb/hdc 并列第五项):

- `tool.go`:`exec.LookPath` + `go version` 解析,要求 >= 1.21(vendor 机制要求)
- `--fix`:`toolchain.EnsureGo(ctx)`,复用 vilox 现有受管工具链下载机制(与 adb/hdc 同款):从 go.dev 下载 pinned 官方 tarball + sha256 校验,unpack 到 runtime/tools/go/。用户机器自装的 Go 只是 detect 阶段的候选(优先用用户的),没有则用受管副本。用户全程零手动。
- 检测不过不阻塞 vilox 主流程,只在装 Go 插件时才是硬错误

## 六、更新语义统一

| 类型 | 更新检测 | 有效更新条件 |
|---|---|---|
| plugin(upstream skill 包) | commit SHA 比对 | manifest version 递增(已有) |
| plugin(vilox 原生 Go) | commit SHA 比对 | manifest version 递增(复用同一把关) |
| case | commit SHA 比对 | 无版本概念,commit 变即更新 |
| resource/asset | commit SHA 比对 | **新增:版本号递增才提示**(对齐插件) |

资源的版本号字段:`resources/<id>.json` 里加 `version` 字段(semver 字符串)。catalog.check 对 resource 类条目比对 version 而非 commit。这是契约变更,T01 管。

## 七、进度事件

`catalog.apply` 安装 Go 插件期间,向 workspace 发事件:

```
{"type":"catalog.install.progress","workspaceId":"...","entryId":"...","phase":"compile"|"install","detail":"go build ..."}
```

Studio 插件页监听该事件显示「编译中」。事件通道复用现有 events.go 机制,不新发明。

## 八、明确不做(防线)

- 不做 vilox payload 内嵌 Go(路线一,已否决)
- 不做 GitLab CI 编译(runner 全是死的,已查证)
- 不做服务器端预编译中心缓存(本地部署形态无意义,中心部署时再用同一套引擎编译机制自然获得)
- 不做非 vendor 插件支持(自包含是唯一可靠形态)
- 不动 cm-mobile/vilox-market 仓(用户与 owner 自行处理)
- 不碰设备、不启停 Engine(施工纪律)

## 九、验收标准

1. `go build ./...` / `go vet ./...` engine+bilibili 全绿
2. `python3 contracts/generate.py --check` exit 0
3. Studio `npm run check` / `npm run build` 绿
4. doctor 输出含 go 检查项
5. 端到端(人工 dry-run):向 cm-mobile/vilox-plugins 推一个 hello 插件源码 → catalog.apply 安装 → 编译发生 → 插件可执行 → 二次安装命中缓存秒装 → 改 version 后 catalog.check 报更新
