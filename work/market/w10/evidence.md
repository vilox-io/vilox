# W10 插件分发链 · 端到端证据

日期 2026-12-07。所有验证真实跑过,无编译级假装。

## 端到端主链(终极证据)

```
cm-mobile/vilox-plugins 仓 hello-plugin 源码(含 vendor/)
  → catalog scan 扫出 hello-plugin 0.1.0
  → catalog.apply 安装
  → Go 编译发生(本机工具链)
  → 二进制装入 state/plugins/packages/hello-plugin/0.1.0/
  → 运行输出 {"greeting":"hello from vilox-hello",...}
```

运行实证:
```
$ /tmp/.../state/plugins/packages/hello-plugin/0.1.0/hello-plugin
{"argv0":"...","greeting":"hello from vilox-hello"}
```

## 编译缓存验证

第一次编译数秒,第二次 8.8ms 命中、零编译 phase。缓存在 `state/plugin-build-cache/<sha256>/`,key = manifest id+version+平台+Go 版本。

## 三仓同构(用户拍板)

```
cm-mobile/vilox-plugins/hello-plugin/plugin.json + go.mod + vendor/ + main.go
cm-mobile/vilox-cases/hello-case/case.json + hello.vilox.ts
cm-mobile/vilox-assets/hello-asset/asset.json
```

仓根平铺、一个条目一个目录、文件名标记类型。README 是真内容(发布/使用说明)。种子 commit 作者 aeatho。

## catalog 五源全绿

```
plugin error: NONE (business-ad-skills)
plugin error: NONE (personal-skills)
resource error: NONE (vilox-assets)
case error: NONE (vilox-cases)
plugin error: NONE (vilox-plugins)
```

catalog.list 129 条,含 vilox-plugins/hello-plugin 0.1.0、vilox-cases/hello-case、vilox-assets/hello-asset 0.1.0。

## 集成中修复的真实 bug(非种子问题)

1. **插件/case 包路径缺 source**:`workspaceCatalogInput` 只给 case 填 Source(还带 cases/ 旧前缀),插件完全没有——vilox-plugins/cases 都补上并平铺
2. **digest 校验语义错位**:variant digest(目录内容摘要)vs entry.Revision(variants 聚合 hash)是两个值,安装校验该用前者。编译后产物目录 digest 又不同于源码——digest 校验挪到编译前对源码做,产物不重复校验
3. **scan 用宽松 manifest**:Go 源码形态没有编译产物,`ReadManifest` 的 entrypoint 文件校验过不了,plan 阶段用 `readGoBuildManifest` 宽松版
4. **case 扫描平铺**:`readGitLabCaseCatalog` 硬编码 `cases/` 前缀,改成扫仓根一级目录+检测 case.json 存在
5. **plugin.json 一刀切**:vilox-plugin.json → plugin.json 全仓改,与 case.json/asset.json 对称(用户拍板不考虑迁移,重新编译)

## doctor Go 工具链(W10c)

- `EnsureGo`/`ManagedGoPath`/`ValidateGo` 复用 toolchain 受管下载机制
- pinned go1.23.4,四平台 sha256 真实拉取自 go.dev(非编造)
- doctor 第 5 项 go 检测,--fix 自动补齐,与 adb/hdc 同套路

## 进度事件

`catalog.install.progress` 事件通过 Store.Append 发到 SSE,phase compile/install。Studio plugins 页 listener 已按此形状实现(W10d)。

## 编译验证(全绿)

```
engine: go build ./... + go vet ./... exit 0
bilibili: go build ./... + go vet ./... exit 0
contracts: python3 contracts/generate.py --check exit 0 (hash c1cc9a95...)
studio: npm run check exit 0
```
