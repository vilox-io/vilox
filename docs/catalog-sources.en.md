# Extension sources (plugins, case packages, and resources)

[简体中文](catalog-sources.md)

Vilox uses unified **extension sources** to discover and synchronize plugins, case packages, and resources. One Git repository and ref can provide several kinds at once. The open-source edition starts with no extension sources configured. An empty plugin marketplace, case package list, or resource list is expected until you add a usable repository.

Source management lives under **扩展 → 来源** (Extensions → Sources) in Studio. The Settings page no longer contains a catalog sources entry.

## Source kinds and fields

Each extension source points to a Git repository and tracks one ref. Adding a source synchronizes it immediately without restarting the Engine.

| Field | Meaning |
| --- | --- |
| `sourceId` | Stable identifier. When omitted, it is derived from the repository name. The display name can change, while dependency references and workspace bindings use this ID. |
| `kind` | Source kind. Defaults to `repository`. |
| `repository` | Required. Git repository URL or local path. |
| `ref` | Branch or ref to track. Defaults to `main`. |
| `directory` | For a `repository` source, the root under which to discover entries. Defaults to `.`. For a single-kind source, the directory containing entries. Defaults to `plugins`, `cases`, or `assets` for the matching kind. |
| `name` | Display name. Defaults to `sourceId`. |
| `publish` | Publishing mode. Omitted means read-only. `gitlab` pushes directly when allowed and `gitlab-mr` always opens a merge request. Publishing requires an HTTPS repository URL. |

The `kind` determines which directories are scanned.

| `kind` | Directories scanned | Entry kinds |
| --- | --- | --- |
| `repository` | `<directory>/plugins/`, `<directory>/cases/`, and `<directory>/assets/` | Plugins, case packages, and resources |
| `plugin` | `<directory>/`, defaulting to `plugins/` | Plugins |
| `case` | `<directory>/`, defaulting to `cases/` | Case packages |
| `resource` | `<directory>/`, defaulting to `assets/` | Resources |

A `repository` source allows any kind directory to be absent, treating that kind as empty. The same repository and ref can only be configured as one source. Passing an existing `sourceId` explicitly replaces that source's configuration. Omitting `sourceId` when the derived ID already exists returns `CATALOG_SOURCE_DUPLICATE`.

## Directory layout and synchronization

Each non-hidden direct child directory under a scanned directory represents one entry. Its directory name must match the ID in its manifest. A `repository` source looks for entries in kind subdirectories, while a single-kind source looks for entries directly under its `directory`, which defaults to the matching directory.

| Entry kind | Manifest file | Default path in a `repository` source |
| --- | --- | --- |
| Plugin | `plugin.json` | `plugins/<id>/plugin.json` |
| Case package | `case.json` | `cases/<id>/case.json` |
| Resource | `asset.json` | `assets/<id>/asset.json` |

If an entry has a missing or malformed manifest, it is recorded in the source's `problems` while other valid entries remain browsable and installable. Each synchronization resolves the ref to a Git commit and reads the snapshot for that commit. An entry is identified by `sourceId`, `kind`, and `entryId`, and its `revision` pins the exact content. Installed workspace entries keep their recorded baseline until you plan and apply a change.

`vilox catalog sources` returns the current state of configured sources, including the current `revision`, an unreachable-source `error`, and entry `problems`. Sources that allow publishing also list their publishable entry kinds in `publishes`. A source with an `error` is shown as **不可达** (Unreachable).

Removing a source stops synchronization. Already installed packages and workspace selections remain. Removing a source, or replacing it with one that no longer supports cases, clears the case center binding for affected workspaces.

## Studio entry points

The **扩展** (Extensions) page in the main navigation has four tabs.

| Tab | Purpose |
| --- | --- |
| 插件 (Plugins) | Browse available plugins in **插件市场** (Plugin marketplace), and inspect, configure, or update installed plugins in **已安装** (Installed). |
| 用例包 (Case packages) | Browse cases from the current workspace's bound case source, inspect dependencies and the install preview, then click **安装到工作区** (Install into workspace). |
| 资源 (Resources) | Browse, mount, adjust versions of, or publish resources. Resources required by a case are mounted automatically by its install plan. |
| 来源 (Sources) | Connect Vilox Community, add or edit Git repositories, inspect synchronization status, and set the current workspace's **用例中心绑定** (Case center binding). |

Click **添加仓库** (Add repository) to enter a repository address and optional display name. Expand **高级选项** (Advanced options) to set the branch or ref, directory, and publish permission. Editing an existing source keeps its `sourceId`.

## Connect the community repository once

Under **扩展 → 来源**, click **接入 Vilox 社区** (Connect Vilox Community). Studio adds or reuses one read-only `repository` source.

| Configuration | Value |
| --- | --- |
| `sourceId` | `vilox-community` |
| `repository` | `https://github.com/vilox-io/vilox-community.git` |
| `ref` | `main` |
| `directory` | `.` |
| `name` | `Vilox Community` |

If the same `sourceId` already points to a different configuration, the connect operation stops and reports the conflict. If the current workspace has no case source binding, the operation binds it to `vilox-community`. An existing binding remains unchanged. With no workspace selected, Studio only adds the extension source.

The community repository provides the `json-tools` plugin, the `lab-login-unicode`, `lab-overlay-dialog`, and `lab-dataset-login` case packages, and the `sample-users` resource.

- Under **扩展 → 用例包**, select a case and click **安装到工作区** (Install into workspace). The install preview expands all relative dependencies.
- `lab-dataset-login` declares a resource dependency on `sample-users`. Installing it produces a plan that includes both the `sample-users` mount and its `sample-users` input binding. You do not need to mount or bind it manually from the Resources tab.
- Install `json-tools` separately under **扩展 → 插件 → 插件市场** (Extensions → Plugins → Plugin marketplace).
- `sample-users` also appears under **扩展 → 资源** (Extensions → Resources), where you can mount it directly for other cases or manual use.

## Relative dependencies and install plans

When a dependency in a case's `case.json` omits `sourceId`, the Engine resolves it from the same source snapshot that provides the case. When `sourceId` is present, the Engine uses that configured source. For example, `lab-dataset-login` declares the following dependency.

```json
{
  "kind": "resource",
  "id": "sample-users",
  "as": "sample-users",
  "policy": "fixed"
}
```

The Engine expands dependencies recursively and supports version constraints, required plugin actions, resource aliases, and resource version policies. Planning rejects cycles, missing actions, version conflicts, or resource binding conflicts.

Callers only need to submit the target case to `catalog.plan`. The returned plan lists every entry to install, mount, upgrade, or remove, along with resource bindings, conflicts, and missing permissions. For an install plan targeting `lab-dataset-login`, the plan automatically includes `sample-users` and its binding.

`catalog.apply` accepts the complete plan returned by `catalog.plan` and revalidates it against the current workspace before writing. If the workspace or source changed and the plan is stale or incomplete, the Engine rejects it and you need to generate a new plan. Studio, CLI, and MCP all use the same planning and application flow.

## Case center binding

Browsing and installing case packages requires the current workspace to bind a source that supports cases. Both `repository` and `case` sources support cases.

In Studio, use **扩展 → 来源 → 用例中心绑定** (Extensions → Sources → Case center binding) to select a source or **未绑定** (Unbound). The corresponding CLI commands follow.

```sh
vilox catalog case-source get --workspace WORKSPACE_ID
vilox catalog case-source set --workspace WORKSPACE_ID --source-id vilox-community
vilox catalog case-source set --workspace WORKSPACE_ID --source-id ""
```

When a workspace is specified, case entries returned by `catalog.list` and `catalog.get` come only from the workspace's bound case source. Case source binding does not affect the visibility of plugins or resources. Binding a `plugin` or `resource` source returns `CATALOG_CASE_SOURCE_KIND_INVALID`.

When publishing a case package, the target must be the workspace's bound source and must accept case publishing. An unbound workspace returns `CATALOG_WORKSPACE_CASE_SOURCE_REQUIRED`. A target other than the bound source returns `CATALOG_WORKSPACE_CASE_SOURCE_MISMATCH`.

## Check for updates and upgrades

`vilox catalog check --workspace WORKSPACE_ID` refreshes the catalog and compares installed entry baselines in the workspace with the current catalog. Each entry returns `current`, `update`, `unreadable`, or `removed`, with an explanation in `reason`.

Checking for updates does not change the workspace automatically. To upgrade, generate a new `catalog.plan` from the current `revision` and apply it with `catalog.apply`. When a dependency change affects other selected cases whose own catalog revisions are unchanged, the plan includes those cases for review. When an affected case needs a new catalog revision, planning returns `CATALOG_DEPENDENT_CASE_REQUIRES_UPDATE` and you need to include that case update in the plan.

## CLI and MCP

CLI commands output JSON. MCP provides the corresponding operations through the `vilox_catalog` tool. Action-specific parameters go in `params`. For actions that need a workspace, pass `workspaceId` at the top level. Later calls reuse the most recent `workspaceId` until you pass a new one.

| Operation | CLI | `vilox_catalog` action |
| --- | --- | --- |
| List configured sources | `vilox catalog sources` | `sources` |
| Add or replace a source | `vilox catalog source add` | `source.add` |
| Remove a source | `vilox catalog source remove` | `source.remove` |
| Read the case source binding | `vilox catalog case-source get` | `caseSource.get` |
| Set or clear the case source binding | `vilox catalog case-source set` | `caseSource.set` |
| List entries | `vilox catalog list` | `list` |
| Read entry details | `vilox catalog get` | `get` |
| Check installed entries for updates | `vilox catalog check` | `check` |
| Generate an install or upgrade plan | `vilox catalog plan` | `plan` |
| Apply a plan | `vilox catalog apply` | `apply` |

Add, inspect, and remove the community source.

```sh
vilox catalog source add \
  --source-id vilox-community \
  --kind repository \
  --repository https://github.com/vilox-io/vilox-community.git \
  --ref main \
  --directory . \
  --name "Vilox Community"

vilox catalog sources
vilox catalog source remove --source-id vilox-community
```

List entries and inspect one entry. Replace `REVISION` with the actual value returned by `catalog list`.

```sh
vilox catalog list --source-id vilox-community
vilox catalog list --workspace WORKSPACE_ID --source-id vilox-community --kind case
vilox catalog get --workspace WORKSPACE_ID \
  --source-id vilox-community \
  --kind case \
  --entry-id lab-dataset-login \
  --revision REVISION
```

Generate a plan for only the target case. The Engine adds dependencies automatically.

```sh
vilox catalog plan --workspace WORKSPACE_ID \
  --items '[{"entry":{"sourceId":"vilox-community","kind":"case","entryId":"lab-dataset-login","revision":"REVISION"},"action":"install"}]' \
  --bindings '[]'
```

Save the returned `CatalogPlan` object as the value of the `plan` field in `apply.json`, then apply it.

```sh
vilox catalog apply --workspace WORKSPACE_ID --json @apply.json
```

The MCP `source.add` arguments are shown below.

```json
{
  "action": "source.add",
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

The MCP `caseSource.set` action takes `workspaceId` at the top level.

```json
{
  "action": "caseSource.set",
  "workspaceId": "WORKSPACE_ID",
  "params": {
    "sourceId": "vilox-community"
  }
}
```

For `list`, `get`, `check`, `plan`, and `apply`, `params` uses the same JSON parameter names and shapes as the corresponding CLI call. For example, `plan` takes `items` and `bindings`, and `apply` takes the complete returned plan object as `params.plan`.

## Private repositories and publishing

- Cloning and fetching use the credentials already configured for local Git, such as SSH keys and credential helpers. Vilox does not store a separate set of read credentials.
- A source without `publish` is read-only. `gitlab` pushes directly when allowed and `gitlab-mr` always opens a merge request.
- GitLab publishing credentials come from the workspace environment variable `GITLAB_TOKEN` or the Engine process environment. They are not written to the source configuration.
- Sources that allow publishing list their publishable entry kinds in `publishes`. Read-only sources do not expose publishing permissions.

## Troubleshooting

| Symptom | Cause and fix |
| --- | --- |
| The plugin marketplace or Resources tab is empty | No source supports that kind. Connect the community repository or add a repository under **扩展 → 来源**, then refresh. |
| The Case packages tab is empty or reports an unbound workspace | No source supports cases, or the current workspace has no bound case source. Choose a `repository` or `case` source under **用例中心绑定**. |
| A source is labeled **不可达** (Unreachable) | Check the repository URL, ref, directory, and local Git credentials. The `error` field from `catalog sources` contains the specific reason. |
| A source reports **N 个条目异常** (N invalid entries) | The source is readable, but individual entry manifests or directories are invalid. Inspect `problems` for paths and reasons, fix them, and synchronize again. Other entries remain usable. |
| `CATALOG_SOURCE_DUPLICATE` | The `sourceId` is duplicated, or the same repository and ref is already configured as another source. Use one `repository` source for that repository. |
| `CATALOG_CASE_SOURCE_KIND_INVALID` | The selected source only supports plugins or resources. Choose a `repository` or `case` source. |
| `CATALOG_PLAN_STALE` or `CATALOG_PLAN_INCOMPLETE` | The source or workspace changed after preview, or the submitted plan is missing resolved dependencies. Generate a new plan and apply it again. |
| Dependency installation fails | Check `CATALOG_ENTRY_MISSING`, `CATALOG_DEPENDENCY_VERSION_CONFLICT`, `CATALOG_ACTION_MISSING`, `CATALOG_DEPENDENCY_CYCLE`, and the install preview for the specific failure. |

## Related documentation

- [Extension model](extension-model.md) describes extension entries, dependency resolution, resource policies, and publishing rules.
- [Quickstart](quickstart.en.md) walks through installing and running a case from the community repository.
- [CLI and MCP](cli-and-mcp.md) documents shared command parameters, workspaces, and MCP setup.
