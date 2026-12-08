# 目录源(插件 / 用例 / 资源市场)

Vilox 的插件、用例、资源市场不是内置仓库,而是背后挂着的一个或多个 **Git 目录源**。
开源版默认**没有配置任何源**——市场页空不是故障,而是还没有告诉 Vilox 去哪里取目录。
把团队的 Git 仓配进来,对应的市场页就有内容;机制对开源(GitHub 等任意 git 仓)和内部(私有 GitLab)一致,不区分内外。

## 什么是目录源

一个目录源指向一个 Git 仓库里的某个目录,目录下每个子目录是一条条目(插件 / 用例 / 资源)。
源有三个属性决定它的行为:

| 属性 | 含义 |
| --- | --- |
| `kind` | 条目类型:`plugin` / `case` / `resource`。一个源只装一类。 |
| `repository` + `ref` | Git 仓库地址(https/ssh URL 或本地路径)与跟踪的分支。 |
| `directory` | 仓内条目所在目录。留空按类型用默认 `plugins` / `cases` / `assets`。 |
| `publish` | 发布方式。留空是只读源;`gitlab` 允许直推,`gitlab-mr` 始终走合并请求。 |

源配置存在 Engine 状态目录的 `catalog-sources.json`,添加后立即生效,不用重启 Engine。

## 配置目录源

CLI(输出 JSON):

```sh
# 添加一个用例源
vilox catalog source add \
  --source-id example-cases \
  --kind case \
  --repository https://git.example.com/team/example-cases.git \
  --ref main \
  --name 团队用例库 \
  --publish gitlab-mr

# 查看所有源(含可达性、修订、发布能力)
vilox catalog sources

# 编辑就是再用同一个 source-id add 一次
# 删除
vilox catalog source remove --source-id example-cases
```

Studio:**设置 → 目录源**。可以增删改查每个源,并看到它是否同步成功。

MCP 宿主用 `vilox_catalog` 工具的 `source.add` / `source.remove` / `sources` 动作,参数相同。

## 用例中心绑定

用例的浏览、安装、发布还需要把**当前工作区**绑定到一个 `kind=case` 的源。
开源默认没有绑定,所以「用例 → 发现」为空也是预期。

```sh
# 绑定(需要 --workspace 或 VILOX_WORKSPACE)
vilox catalog case-source set --source-id example-cases

# 查看当前绑定
vilox catalog case-source get

# 解绑
vilox catalog case-source set --source-id ""
```

Studio 在 **设置 → 目录源** 顶部为当前工作区选择用例源。绑定后:

- `catalog list --kind case` 只列出来自绑定源的用例;
- 发布用例(`catalog plan/apply` 的 publish 动作)推到绑定源;
- 解绑或未绑定时,用例发布报 `CATALOG_WORKSPACE_CASE_SOURCE_REQUIRED`。

## 私有仓库与凭据

`repository` 是 https URL 且源允许发布时,推送到 GitLab 的 token 来自工作区环境变量,不写进源配置。
clone/fetch 走本机 git 已配置的凭据(ssh key、credential helper),Vilox 不额外管理拉取凭据。

## 排错

| 现象 | 原因 |
| --- | --- |
| 市场页空 | 没有配置对应 kind 的源;用例还要先绑定工作区用例源。 |
| 源显示「不可达」 | 仓库地址、分支或本机 git 凭据问题;`catalog sources` 的 `error` 字段给出 git 的原始报错。 |
| 源显示「N 个条目异常」 | 源本身可读,但个别目录没有合法 manifest。`catalog sources` 的 `problems` 列出条目路径和扫描错误;修好该条目后刷新即可,其余条目照常显示。 |
| `CATALOG_SOURCE_REPOSITORY_INVALID` | 仓库地址含空白、以 `-` 开头,或不是合法的 http(s)/路径。 |
| `CATALOG_CASE_SOURCE_KIND_INVALID` | 绑定用例中心时选了 `plugin`/`resource` 源;只有 `case` 源能绑。 |
