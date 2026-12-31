# 扩展源（插件、用例包与资源）

[English](catalog-sources.en.md)

Vilox 用统一的 **扩展源** 在当前工作区发现和同步插件、用例包与资源。每个工作区独立保存扩展源配置、检出缓存和同步状态。一个工作区可包含多个逻辑应用，用 `appId` 区分。`repository` 源可用一个 Git 仓库和 ref（或本机路径）同时提供多个类别，在当前工作区添加一次后，其中的插件、用例包和资源即可在 Studio 中浏览。接入不会自动安装条目，也不会自动绑定逻辑应用或修改当前工作区的默认发布目标。`plugin`、`case` 或 `resource` 源只提供对应的单一类别。开源版默认没有配置扩展源，各类列表为空属于初始状态，添加可用源后即可浏览。

来源管理位于 **扩展 → 来源**。工作区及其逻辑应用在 **设置 → 工作区与应用** 维护。切换工作区后，扩展源、可见条目和安装状态会切换到该工作区自己的数据。扩展源、安装选择和资源挂载均属于当前工作区。本机共享插件账号库需显式绑定到工作区后生效。

## 源类型与字段

每个扩展源指向一个 Git 仓库并跟踪一个 ref。添加后立即同步并生效，无需重启 Engine。

| 字段 | 说明 |
| --- | --- |
| `sourceId` | 稳定标识，只在当前工作区内唯一。省略时由仓库名派生。显示名可以修改，依赖引用、安装计划和默认发布目标使用这个标识。 |
| `kind` | 源类型，默认 `repository`。 |
| `repository` | 必填，Git 仓库 URL 或本机路径。 |
| `ref` | 跟踪的分支或 ref，默认 `main`。 |
| `directory` | `repository` 源发现条目的根目录，默认 `.`。单类别源放置条目的目录，默认分别为 `plugins`、`cases`、`assets`。 |
| `name` | 显示名称，省略时使用 `sourceId`。 |
| `publish` | 发布方式。省略为只读，`gitlab` 在允许时直推，`gitlab-mr` 始终创建合并请求。启用发布需要 HTTPS 仓库地址。 |

`kind` 决定扫描范围。

需要同时发现多类条目的目录源使用 `kind=repository`。只提供单一类别的源使用 `plugin`、`case` 或 `resource`。

| `kind` | 扫描目录 | 可发现条目 |
| --- | --- | --- |
| `repository` | `<directory>/plugins/`、`<directory>/cases/`、`<directory>/assets/` | 插件、用例包、资源 |
| `plugin` | `<directory>/`，默认 `plugins/` | 插件 |
| `case` | `<directory>/`，默认 `cases/` | 用例包 |
| `resource` | `<directory>/`，默认 `assets/` | 资源 |

`repository` 源允许某个类别目录不存在，缺少的类别视为空。在当前工作区内，同一个仓库与 ref 只能配置为一个源。显式传入已有 `sourceId` 会替换该源配置。省略 `sourceId` 且派生 ID 已存在时，操作返回 `CATALOG_SOURCE_DUPLICATE`。

## 目录布局与同步

扫描目录下的每个非隐藏直接子目录对应一个条目，目录名必须与清单中的 ID 一致。`repository` 源在类别子目录中查找条目，单类别源在其 `directory` 下直接查找条目，省略 `directory` 时使用对应的默认目录。

| 条目类别 | 清单文件 | `repository` 源中的默认路径 |
| --- | --- | --- |
| 插件 | `plugin.json` | `plugins/<id>/plugin.json` |
| 用例包 | `case.json` | `cases/<id>/case.json` |
| 资源 | `asset.json` | `assets/<id>/asset.json` |

某个条目的清单缺失或格式错误时，它会被记入源的 `problems`，其他有效条目仍可浏览和安装。每次同步将 ref 解析为一个 Git 提交并读取该提交的快照。条目由 `sourceId`、`kind` 和 `entryId` 标识，`revision` 固定具体内容。已安装到当前工作区的条目保留原基线，直到重新规划并应用变更。

`vilox catalog sources --workspace WORKSPACE_ID` 返回当前工作区已配置源的当前状态，包括当前 `revision`、不可达原因 `error` 和条目问题 `problems`。允许发布的源还会在 `publishes` 中列出可发布的条目类别。包含 `error` 的源显示为「不可达」。

删除源会停止同步。已安装到当前工作区的包、文件和工作区选用状态仍然保留。删除默认发布源会清除该默认值。要将默认源改为只读或改为其他单一类别，请先清除默认值或选择另一个可发布用例的源。

## Studio 入口

主导航的 **扩展** 包含四个标签，均显示当前工作区的数据。

| 标签 | 用途 |
| --- | --- |
| 插件 | 浏览当前工作区已配置源中的插件，在「已安装」查看、配置或更新当前工作区的已安装插件。 |
| 用例包 | 浏览当前工作区已配置源中匹配当前工作区逻辑应用的用例包，按 `case.json` 的 `app.id` 匹配目标逻辑应用，查看依赖和安装预览后安装到当前工作区。 |
| 资源 | 浏览当前工作区的资源及挂载状态，挂载到当前工作区、调整版本或发布资源。工作区内的应用和运行共用挂载选择。被用例依赖的资源会随安装计划自动挂载。 |
| 来源 | 接入 Vilox 社区、添加或编辑 Git 仓库或本机路径、查看同步状态，以及设置当前工作区的默认发布目标。 |

点击「添加仓库」可填写仓库地址和可选显示名。展开「高级选项」可设置分支或 ref、目录和发布权限。编辑已有源时沿用它的 `sourceId`。

### 预览来源

在来源表单选择「预览来源」可查看仓库提交、有效插件、用例包和资源数量，以及扫描问题。命令行使用 `vilox catalog source preview`，参数与 `catalog source add` 一致。预览会更新本地 Git 缓存，工作区配置在保存时才写入。跟踪分支在预览后可能移动，保存时请核对返回的 `revision`。

## 接入共享仓库

接入团队或社区共享仓库的流程相同：添加一个指向该仓库的源，然后在当前工作区浏览、安装其中的条目。

- Studio：在 **扩展 → 来源** 点击「添加仓库」，填写仓库地址和可选显示名；分支或 ref、目录、发布权限在「高级选项」中。CLI 对应 `vilox catalog source add`，保存前可用相同参数执行 `vilox catalog source preview` 核对提交、条目数和扫描问题。MCP 使用同一个 `vilox_catalog` 工具的 `source.add` 动作。
- 私有仓库的拉取使用本机 Git 凭据（SSH key、credential helper），Vilox 不额外保存读凭据，见[私有仓库与发布权限](#私有仓库与发布权限)。成员只需保证本机能 `git clone` 该仓库。
- 用例包按 `case.json` 的 `app.id` 匹配当前工作区的逻辑应用。加入已有团队的用例仓库前，先在 **设置 → 工作区与应用** 为当前工作区配置该用例包声明的 `appId` 和平台包名；不匹配时条目不出现在用例包列表，查看详情或安装返回 `CATALOG_CASE_APP_MISMATCH`。

Vilox 官方的[社区仓库](https://github.com/vilox-io/vilox-community)提供 `json-tools` 插件、`lab-login-unicode`、`lab-overlay-dialog`、`lab-dataset-login` 三个用例包，以及 `sample-users` 资源。在当前工作区的 **扩展 → 来源** 点击「接入 Vilox 社区」，Studio 只在该工作区添加或复用一个只读 `repository` 源：

| 配置 | 值 |
| --- | --- |
| `sourceId` | `vilox-community` |
| `repository` | `https://github.com/vilox-io/vilox-community.git` |
| `ref` | `main` |
| `directory` | `.` |
| `name` | `Vilox Community` |

同一 `sourceId` 在当前工作区内已被指向其他配置时，接入操作会停止并报告冲突。接入只添加或复用当前工作区的源，不会自动安装条目，也不会自动绑定逻辑应用或改动当前工作区的默认发布目标。

- 在当前工作区的 **扩展 → 用例包** 可以浏览这个源和其他已配置源中匹配当前工作区逻辑应用的用例包。例如社区用例包声明逻辑标识 `lab`（各平台包名 `dev.vilox.lab`），Lab 示例工作区的应用配置与该逻辑标识匹配。安装预览会展开所有相对依赖。
- `lab-dataset-login` 声明对 `sample-users` 的资源依赖。安装该用例时，计划自动包含 `sample-users` 的挂载和 `sample-users` 输入绑定，无需在资源页手工挂载或绑定。
- `json-tools` 在当前工作区的 **扩展 → 插件 → 插件市场** 中单独安装。
- `sample-users` 也会显示在当前工作区的 **扩展 → 资源** 中，可直接挂载到当前工作区，供该工作区的用例或手工场景使用。

## 相对依赖与安装计划

用例清单 `case.json` 的 `dependencies` 中省略 `sourceId` 时，Engine 从提供该用例的同一个源快照解析依赖。显式提供 `sourceId` 时使用对应的已配置源。例如 `lab-dataset-login` 声明了以下依赖。

```json
{
  "kind": "resource",
  "id": "sample-users",
  "policy": "fixed"
}
```

省略 `as` 时，输入名默认为资源 ID。显式别名可用 `sampleUsers`，并在用例中按同一名称读取。

Engine 会递归展开依赖，支持版本约束、必需动作、资源别名和资源版本策略。存在依赖循环、缺失动作、版本冲突或资源绑定冲突时，规划会拒绝该计划。

调用方只需把目标用例交给 `catalog.plan`。返回的计划会列出需要安装、挂载、升级或移除的每个条目，以及资源绑定、冲突和缺少的权限。对 `lab-dataset-login` 发起安装计划时，计划会自动加入 `sample-users` 及其绑定。

所有 `catalog.*` 动作都在工作区中执行。`catalog.plan` 在当前工作区展开依赖并生成计划。`catalog.apply` 校验计划后，把安装、挂载和选用状态写入当前工作区；发布，或安装、升级 `kind=plugin` 的可执行插件时，`catalog.apply` 只接受本机操作员，MCP 和其他非操作员调用返回 `HUMAN_REQUIRED`。不匹配的用例包不会出现在 `catalog.list` 的结果中。对不匹配条目调用 `catalog.get`、`catalog.plan` 或发布时，Engine 返回 `CATALOG_CASE_APP_MISMATCH`。CLI 用 `--workspace WORKSPACE_ID`（或 `VILOX_WORKSPACE`）选择工作区。MCP 在单次调用顶层传 `workspaceId`，也可用 `application` 解析所属工作区。只有一个可访问工作区时，Engine 会自动选中它。

`catalog.apply` 接受刚才返回的完整计划，并在写入前按当前工作区的选用状态重新校验。工作区选用状态或源发生变化导致计划过期或不完整时，Engine 会拒绝应用，需要重新生成计划。Studio、CLI 和 MCP 使用同一个规划和应用流程；发布与可执行插件的安装、升级须由 Studio 或本机 CLI 的操作员提交。

## 默认发布目标

`repository` 与 `case` 源中的用例包都直接可见和可安装。是否设置默认发布目标不影响发现、依赖解析或安装。

`catalog.caseSource.get` 与 `catalog.caseSource.set` 只读写当前工作区的**默认用例发布目标**，该目标按工作区保存。当前工作区配置了允许发布用例的源后，可在 **扩展 → 来源 → 用例发布** 设置或清除「默认发布目标」，选择「发布时选择」会清除默认值。发布用例包时，可以显式选择当前工作区中的任意其他允许发布用例的源，显式选择的源优先于默认目标。

未设置显式目标且当前工作区没有默认值时，发布会返回 `PUBLISH_TARGET_SOURCE_REQUIRED`。选择只读源作为默认目标、将默认目标替换为只读源或向只读源发布时，返回 `PUBLISH_TARGET_SOURCE_READ_ONLY`。设置默认目标时，源不存在返回 `CATALOG_CASE_SOURCE_NOT_FOUND`，选择不支持用例的源返回 `CATALOG_CASE_SOURCE_KIND_INVALID`。传入空 `sourceId` 会清除默认值。

CLI 的对应命令如下。`WORKSPACE_ID` 是当前工作区的 `workspaceId`，把 `team-cases` 换成当前工作区中已配置且允许发布用例的源。

```sh
vilox catalog case-source get --workspace WORKSPACE_ID
vilox catalog case-source set --workspace WORKSPACE_ID --source-id team-cases
vilox catalog case-source set --workspace WORKSPACE_ID --source-id ""
```

## 发现新条目与检查更新

浏览和安装始终基于最近一次同步的源快照。Studio 在打开扩展页或刷新源时同步一次；CLI 中 `vilox catalog check --workspace WORKSPACE_ID` 会 fetch 跟踪的 ref，其他成员发布的**新条目**在同步后直接出现在对应标签和 `catalog list` 中。

`catalog check` 同时把当前工作区已安装条目的基线与同步后的目录比较。每个已安装条目返回 `current`、`update`、`unreadable` 或 `removed`，并在 `reason` 中说明原因。Studio 的扩展页显示当前工作区的可用条目和安装状态。

本地安装的插件成品缺少目录源码修订，检查结果为 `unreadable`，原因中提示来源待确认。选择同版目录插件时，计划核对两份成品，内容一致才可复用并绑定目录修订。

检查更新不会自动改变当前工作区的选用内容。需要升级时，按最新 `revision` 生成新的 `catalog.plan`，再调用 `catalog.apply` 应用。依赖变化影响同一工作区里其他已选用例且该用例的目录修订未变时，计划会把它纳入供确认。受影响用例需要新的目录修订时，会返回 `CATALOG_DEPENDENT_CASE_REQUIRES_UPDATE`，需要在计划中一并更新该用例。

## CLI 与 MCP

CLI 命令输出 JSON。MCP 通过同一个 `vilox_catalog` 工具提供对应动作，动作参数放在 `params` 中；工具和动作只来自契约的 MCP 公开映射。`catalog.*` 都需要工作区上下文。CLI 用 `--workspace WORKSPACE_ID` 或 `VILOX_WORKSPACE` 选择工作区，MCP 在每次调用的顶层传 `workspaceId`。`--application`（MCP 顶层 `application`）可按唯一匹配的逻辑 `appId`、名称或包名解析所属工作区，来源配置和安装状态仍属于该工作区。MCP 的选择只作用于当前调用，不会沿用到下一次请求。只有一个可访问工作区时，Engine 会自动选中它。

| 操作 | CLI | `vilox_catalog` action |
| --- | --- | --- |
| 查看已配置源 | `vilox catalog sources` | `sources` |
| 预览源 | `vilox catalog source preview` | `source.preview` |
| 添加或替换源 | `vilox catalog source add` | `source.add` |
| 删除源 | `vilox catalog source remove` | `source.remove` |
| 读取默认用例发布目标 | `vilox catalog case-source get` | `caseSource.get` |
| 设置或清除默认用例发布目标 | `vilox catalog case-source set` | `caseSource.set` |
| 浏览条目 | `vilox catalog list` | `list` |
| 查看条目详情 | `vilox catalog get` | `get` |
| 检查已安装条目更新 | `vilox catalog check` | `check` |
| 生成安装、升级或独立发布计划 | `vilox catalog plan` | `plan` |
| 应用计划 | `vilox catalog apply` | `apply` |

添加并查看社区源。

```sh
vilox catalog source add --workspace WORKSPACE_ID \
  --source-id vilox-community \
  --kind repository \
  --repository https://github.com/vilox-io/vilox-community.git \
  --ref main \
  --directory . \
  --name "Vilox Community"

vilox catalog sources --workspace WORKSPACE_ID
```

浏览条目并查看详情。把 `REVISION` 换成 `catalog list --workspace WORKSPACE_ID` 返回的实际值。`catalog get` 可用它校验当前修订，下面的计划也使用该值。

```sh
vilox catalog list --workspace WORKSPACE_ID --source-id vilox-community
vilox catalog list --workspace WORKSPACE_ID --source-id vilox-community --kind case
vilox catalog get --workspace WORKSPACE_ID \
  --source-id vilox-community \
  --kind case \
  --entry-id lab-dataset-login \
  --revision REVISION
```

生成安装计划时只需给出目标用例，Engine 会在当前工作区中自动补齐依赖。用例包的 `app.id` 必须匹配当前工作区已配置的逻辑应用。

```sh
vilox catalog plan --workspace WORKSPACE_ID \
  --items '[{"entry":{"sourceId":"vilox-community","kind":"case","entryId":"lab-dataset-login","revision":"REVISION"},"action":"install"}]' \
  --bindings '[]'
```

把返回的 `CatalogPlan` 对象作为 `plan` 字段的值保存到 `apply.json`，再应用该计划。

```sh
vilox catalog apply --workspace WORKSPACE_ID --json @apply.json
```

需要停止同步并从配置中移除社区源时执行：

```sh
vilox catalog source remove --workspace WORKSPACE_ID --source-id vilox-community
```

MCP 的 `source.add` 调用参数如下。

```json
{
  "action": "source.add",
  "workspaceId": "WORKSPACE_ID",
  "params": {
    "sourceId": "vilox-community",
    "kind": "repository",
    "repository": "https://github.com/vilox-io/vilox-community.git",
    "ref": "main",
    "directory": ".",
    "name": "Vilox Community"
  }
}
```

`vilox_catalog` 的每个动作都需要工作区上下文，包括 `sources`、`source.add`、`list`、`get` 和 `check`。存在多个可访问工作区时，每次调用都在顶层传 `workspaceId`，也可以用顶层 `application` 解析所属工作区。只有一个可访问工作区时，Engine 会自动选中它。该选择不会沿用到下一次请求。`caseSource.get` 与 `caseSource.set` 只读写当前工作区的默认发布目标。下面的 `team-cases` 换成当前工作区中允许发布用例的源。

```json
{
  "action": "caseSource.set",
  "workspaceId": "WORKSPACE_ID",
  "params": {
    "sourceId": "team-cases"
  }
}
```

`list`、`get`、`check`、`plan`、`apply` 的 `params` 与对应 CLI 的 JSON 参数一致。例如 `plan` 传 `items` 和 `bindings`，然后把返回计划中的完整对象作为 `params.plan` 传给 `apply`。所有调用仍作用于本次选择的工作区。

计划包含发布动作，或包含可执行插件的安装、升级时，`apply` 只接受本机操作员；MCP 调用返回 `HUMAN_REQUIRED`，须在 Studio 或本机 CLI 提交。

## 发布用例、插件和资源

发布需要三步准备：源的 `publish` 设为 `gitlab` 或 `gitlab-mr` 且仓库使用 HTTPS；按[私有仓库与发布权限](#私有仓库与发布权限)配置 `GITLAB_TOKEN`；生成只含一个 `publish` 动作的计划。首发和更新使用同一个流程，Engine 按 `entryId` 和文件路径判断每个文件是新增、更新还是删除。

- 用例包：发布当前工作区 `cases/<entryId>` 目录，`entry.sourceId` 传空。目标默认为当前工作区的默认发布目标，可用 `publishTargetSourceId` 显式选择。更新已有用例包与首发相同，传同一个 `entryId` 即可，无需指定修订。
- 插件与资源：`entry` 携带源中的 `sourceId`、`kind`、`entryId` 和当前 `revision` 时，发布的是该源快照中的成品，目标默认为条目所在源，也可用 `publishTargetSourceId` 改投其他源。首发或更新本地文件时，`entry.sourceId` 传空并用 `publishLocalPath` 给出绝对路径——插件传插件源目录，资源传含 `asset.json` 的目录或该文件本身；清单中的 `entryId` 必须与 `entry.entryId` 一致，目标由 `publishTargetSourceId` 指定。
- 依赖不会随发布一起提交。用例包在目标仓库中的相对依赖按源内快照解析；发布后新修订对其他工作区可见，各自按最新 `revision` 生成安装计划。

### 审阅和提交

发布计划只含一个 `publish` 动作，`bindings` 为空。安装、挂载、移除和升级另行规划。以下参数可用于 CLI 的 `vilox catalog plan --workspace WORKSPACE_ID --json @publish.json` 或 MCP 的 `vilox_catalog` 动作 `plan` 的 `params`。

```json
{
  "items": [
    {"action": "publish", "entry": {"kind": "case", "sourceId": "", "entryId": "sample", "revision": ""}}
  ],
  "bindings": [],
  "publishTargetSourceId": "team-cases"
}
```

Go 插件在本地构建、首发和市场安装时都离线编译根目录的主程序。使用 Git 时，先将插件源码、清单和依赖加入索引，Vilox 读取已跟踪文件的工作区内容。无 Git 时按当前平台的 Go 构建输入（含嵌入文件）、插件清单、解码器 schema、模块文件和 `vendor/` 选取。含模块依赖时须提供 `vendor/modules.txt`。使用 Vilox SDK 时，它与 `go.mod` 须固定相同的 SDK 发行标签，且禁止替换 SDK。

省略 `publishTargetSourceId` 时，用例取默认发布目标，目录插件和资源取条目所在源。本机插件或资源首发需指定目标及 `publishLocalPath` 绝对路径。预览列出实际项目、写入者、目标分支、提交分支、直推或 MR、分支基线、文件原提交及待发字节的 SHA-256。若有 `authorConfirmations`，请按文件和行号处理代码与清单后重新预览。

把完整返回值放入 `catalog.apply` 的 `plan` 字段，首发路径已在预览内。发布由本机操作员发起，MCP 提交带发布的计划会返回 `HUMAN_REQUIRED`。Engine 复核后提交同一批内容。更新或删除文件时将原 `lastCommitId` 交给 GitLab 校验，新增文件要求路径仍为空。预览后目标分支被他人提交更新，或同一 `entryId` 由多人并发发布时，后续计划会因分支基线变化返回 `PUBLISH_PLAN_STALE` 或 `PUBLISH_COMMIT_CONFLICT`，重新生成计划即可。返回的 `plan.publishPreview` 标识实际目标，`publishResult` 记录已写分支、提交和已创建的 MR 编号。

在「用例」的「视觉检查」中核对实际引用的共享图或平台图。进入发布向导，选好目标源后点击「检查所有用例包的参考图变更」。目录刷新一次，按本地包列出新增、修改、本地缺失和需要核对的问题。切换目标源后重新检查。选中有差异的包再生成发布预览，最终以预览中的文件动作为准。

CLI 使用 `vilox --workspace WORKSPACE_ID catalog reference-changes --source-id SOURCE_ID`，可加 `--entry-id PACKAGE_ID`。MCP 的 `vilox_catalog` 使用 `referenceChanges`，传 `sourceId` 和可选的 `entryId`。`missingLocal` 表示目标清单包含此图，需由作者核实本地文件。源目录中的同名包须与本地包属于同一个逻辑应用。

发布预览按目标仓库文件摘要标记 `unchanged`。这些文件只供核对，实际提交只包含有变化的文件。全部相同时，Studio 禁用提交，CLI 调用返回 `PUBLISH_NO_CHANGES`。已声明的依赖包独立交付，各自维护自己的参考图。

在 Studio 发布向导的目标源下展开「查询发布状态」。可输入合并请求编号或完整提交 SHA，当前标签页会记住上次提交的编号。CLI 使用 `vilox --workspace WORKSPACE_ID catalog publish-status --source-id SOURCE_ID --merge-request 123`，也可以将最后一个选项替换为 `--commit FULL_SHA`。MCP 使用 `vilox_catalog` 的 `publishStatus` 动作。结果中的 `draft` 表示尚未合入目标分支，`merged` 表示已合入，`closed` 表示合并请求已关闭。

收到 `publishResult.status = partial` 时，按 `branch` 与已有的 `commit` 到仓库核对。`failedAction` 表示未确认完成的步骤，`error` 说明原因。若提交已成功、创建 MR 失败，请从现有分支继续处理。状态为 `unknown` 表示写入已到达传输但未取得可信回执，`branch` 是接收提交的分支，提交已确认成功时带 `commit`；先到仓库核查实际状态再决定下一步。`partial` 与 `unknown` 都保留回执事实，Studio 只显示回执，Engine 不会自动重发。

## 私有仓库与发布权限

- 克隆和拉取使用本机 Git 已配置的凭据，例如 SSH key 和 credential helper。Vilox 不额外保存拉取凭据。
- 未设置 `publish` 的源为只读。`gitlab` 在权限允许时直接推送，`gitlab-mr` 始终创建合并请求。
- 在 Studio 的环境变量中编辑 `GITLAB_TOKEN`，同时填写值和「允许发布到」，例如 `https://git.example.org:8443`。CLI 和 MCP 的 `env.vars.set` 把 `publishOrigin` 与 `value`、`secret` 一起放在 `values.GITLAB_TOKEN` 下。旧值保留，首次发布前需重新保存这对设置。覆盖值时省略地址会清除发布授权。
- 工作区没有非空值时，Engine 使用进程环境中的 `GITLAB_TOKEN` 和 `GITLAB_PUBLISH_ORIGIN`。两项必须来自同一处。地址只包含 HTTPS 主机和可选端口，省略端口等效于 443。同一地址可发布多个项目。变更目录源不会改变允许的地址。
- 允许发布的源通过 `publishes` 列出可发布的条目类别。只读源不提供发布权限。

## 排错

| 现象 | 原因与处理 |
| --- | --- |
| 插件市场、用例包或资源页为空 | 当前工作区没有支持该类别的源。用例包还可能因为没有匹配当前工作区逻辑应用的条目。在 **扩展 → 来源** 接入社区仓或添加仓库并刷新。用例包还需在 **设置 → 工作区与应用** 中配置匹配 `appId` 和平台包名的逻辑应用。 |
| 源显示「不可达」 | 检查仓库地址、ref、目录和本机 Git 凭据。`catalog sources` 的 `error` 字段包含具体原因。 |
| 源显示「N 个条目异常」 | 源本身可读，个别条目的清单或目录不合法。展开 `problems` 查看路径和原因，修复后重新同步，其余条目仍可使用。 |
| `CATALOG_SOURCE_DUPLICATE` | 当前工作区内 `sourceId` 重复，或同一仓库与 ref 已配置为其他源。同一个仓库使用一个 `repository` 源即可。 |
| `CATALOG_CASE_SOURCE_KIND_INVALID` | 默认发布目标选到了不支持用例的源。改用 `repository` 或 `case` 源。 |
| `CATALOG_CASE_SOURCE_NOT_FOUND` | 默认发布目标指向当前工作区中不存在的源。先确认源 ID，或传入空 `sourceId` 清除默认值。 |
| `PUBLISH_TARGET_SOURCE_REQUIRED` | 发布时没有显式目标，当前工作区也未设置默认发布目标。先选择允许发布用例的源。 |
| `PUBLISH_TARGET_SOURCE_NOT_FOUND` | 当前工作区没有该发布源。 |
| `PUBLISH_TARGET_KIND_INVALID` | 目标源不支持待发布的条目类别。 |
| `PUBLISH_TARGET_SOURCE_READ_ONLY` | 该源只供浏览和安装。请另选发布目标。 |
| `PUBLISH_CREDENTIAL_ORIGIN_REQUIRED`、`PUBLISH_CREDENTIAL_ORIGIN_INVALID` 或 `PUBLISH_CREDENTIAL_ORIGIN_MISMATCH` | 检查凭据绑定的 HTTPS 主机和端口。 |
| `PUBLISH_SEPARATE_PLAN_REQUIRED` | 将发布动作单独提交，移除本次计划中的其他动作和绑定。 |
| `PUBLISH_PLAN_STALE` 或 `PUBLISH_COMMIT_CONFLICT` | 核对来源、作者、分支与文件，重新生成并审阅计划。 |
| `CATALOG_CASE_APP_MISMATCH` | 用例包的 `app` 声明不匹配当前工作区的逻辑应用。在 **设置 → 工作区与应用** 配置对应的 `appId` 和平台包名，或改用匹配当前工作区的用例包。 |
| `CATALOG_PLAN_STALE` 或 `CATALOG_PLAN_INCOMPLETE` | 预览后源或当前工作区的选用状态发生变化，或提交的计划缺少已解析依赖。重新生成计划后再应用。 |
| `CATALOG_DEPENDENT_CASE_REQUIRES_UPDATE` | 依赖变更影响同一工作区里的其他已选用例，且该用例需要新的目录修订。在计划中一并更新该用例。 |
| 依赖安装失败 | 检查 `CATALOG_ENTRY_MISSING`、`CATALOG_DEPENDENCY_VERSION_CONFLICT`、`CATALOG_ACTION_MISSING`、`CATALOG_DEPENDENCY_CYCLE` 等错误，并重新查看安装预览。 |

## 相关文档

- [扩展模型](extension-model.md)说明扩展条目、依赖解析、资源策略和发布规则。
- [快速入门](quickstart.md)演示如何在社区仓库中安装并运行用例。
- [CLI 与 MCP](cli-and-mcp.md)说明命令通用参数、工作区选择与 MCP 接入方式。
