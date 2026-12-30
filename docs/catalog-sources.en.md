# Extension sources (plugins, case packages, and resources)

[简体中文](catalog-sources.md)

Vilox uses unified **extension sources** to discover and synchronize plugins, case packages, and resources in the current workspace. Each workspace independently stores its source configuration, checkout cache, and synchronization state. One workspace can contain multiple logical applications distinguished by `appId`. A `repository` source can provide several kinds at once from one Git repository and ref or local path. After you add it to the current workspace, its plugins, case packages, and resources are available in Studio. Adding a source does not install entries automatically, bind logical applications automatically, or change the current workspace's default publishing target. A `plugin`, `case`, or `resource` source provides only that single kind. The open-source edition starts with no extension sources configured, so empty lists are expected until you add a usable source.

Source management lives under **扩展 → 来源** (Extensions → Sources). Manage workspaces and their logical applications under **设置 → 工作区与应用** (Settings → Workspaces & apps). Switching workspaces switches to that workspace's own sources, visible entries, and installation state. Extension sources, installed selections, and resource mounts belong to the current workspace. The machine-level shared plugin account library takes effect only after an account is explicitly bound to a workspace.

## Source kinds and fields

Each extension source points to a Git repository and tracks one ref. Adding a source synchronizes it immediately without restarting the Engine.

| Field | Meaning |
| --- | --- |
| `sourceId` | Stable identifier, unique within the current workspace. When omitted, it is derived from the repository name. The display name can change, while dependency references, plan entries, and default publishing targets use this ID. |
| `kind` | Source kind. Defaults to `repository`. |
| `repository` | Required. Git repository URL or local path. |
| `ref` | Branch or ref to track. Defaults to `main`. |
| `directory` | For a `repository` source, the root under which to discover entries. Defaults to `.`. For a single-kind source, the directory containing entries. Defaults to `plugins`, `cases`, or `assets` for the matching kind. |
| `name` | Display name. Defaults to `sourceId`. |
| `publish` | Publishing mode. Omitted means read-only. `gitlab` pushes directly when allowed and `gitlab-mr` always opens a merge request. Publishing requires an HTTPS repository URL. |

The `kind` determines which directories are scanned.

A catalog source that discovers several kinds uses `kind=repository`. Use `plugin`, `case`, or `resource` only for a source that provides a single kind.

| `kind` | Directories scanned | Entry kinds |
| --- | --- | --- |
| `repository` | `<directory>/plugins/`, `<directory>/cases/`, and `<directory>/assets/` | Plugins, case packages, and resources |
| `plugin` | `<directory>/`, defaulting to `plugins/` | Plugins |
| `case` | `<directory>/`, defaulting to `cases/` | Case packages |
| `resource` | `<directory>/`, defaulting to `assets/` | Resources |

A `repository` source allows any kind directory to be absent, treating that kind as empty. Within one workspace, the same repository and ref can only be configured as one source. Passing an existing `sourceId` explicitly replaces that source's configuration. Omitting `sourceId` when the derived ID already exists returns `CATALOG_SOURCE_DUPLICATE`.

## Directory layout and synchronization

Each non-hidden direct child directory under a scanned directory represents one entry. Its directory name must match the ID in its manifest. A `repository` source looks for entries in kind subdirectories, while a single-kind source looks for entries directly under its `directory`, which defaults to the matching directory.

| Entry kind | Manifest file | Default path in a `repository` source |
| --- | --- | --- |
| Plugin | `plugin.json` | `plugins/<id>/plugin.json` |
| Case package | `case.json` | `cases/<id>/case.json` |
| Resource | `asset.json` | `assets/<id>/asset.json` |

If an entry has a missing or malformed manifest, it is recorded in the source's `problems` while other valid entries remain browsable and installable. Each synchronization resolves the ref to a Git commit and reads the snapshot for that commit. An entry is identified by `sourceId`, `kind`, and `entryId`, and its `revision` pins the exact content. Entries installed into the current workspace keep their recorded baseline until you plan and apply a change.

`vilox catalog sources --workspace WORKSPACE_ID` returns the current state of sources configured in the current workspace, including the current `revision`, an unreachable-source `error`, and entry `problems`. Sources that allow publishing also list their publishable entry kinds in `publishes`. A source with an `error` is shown as **不可达** (Unreachable).

Removing a source stops synchronization. Packages, files, and workspace selections already installed in the current workspace remain. Removing the default source clears the default. Before changing it to a read-only source or a kind that excludes cases, clear the default or select another source that allows case publishing.

## Studio entry points

The **扩展** (Extensions) page in the main navigation has four tabs, all showing data for the current workspace.

| Tab | Purpose |
| --- | --- |
| 插件 (Plugins) | Browse plugins from sources configured in the current workspace, and inspect, configure, or update that workspace's installed plugins under **已安装** (Installed). |
| 用例包 (Case packages) | Browse case packages from sources configured in the current workspace that match its logical applications. The package's `app.id` matches the target logical application. Inspect dependencies and the install preview, then install into the current workspace. |
| 资源 (Resources) | Browse resources and their mount state for the current workspace, mount them into the workspace, adjust versions, or publish them. Applications and runs in the workspace share the mount selection. Resources required by a case are mounted automatically by its install plan. |
| 来源 (Sources) | Connect Vilox Community, add or edit Git repositories or local paths, inspect synchronization status, and set the current workspace's default publishing target. |

Click **添加仓库** (Add repository) to enter a repository address and optional display name. Expand **高级选项** (Advanced options) to set the branch or ref, directory, and publish permission. Editing an existing source keeps its `sourceId`.

### Preview a source

Choose **预览来源** in the source form or run `vilox catalog source preview`
with the same arguments as `catalog source add`. Review the resolved commit,
valid entry counts and scan problems. Preview refreshes the local Git cache.
Saving writes the workspace configuration. Check the returned `revision`
when saving because a tracked branch can move between the two operations.

## Connect a shared repository

Joining a team's shared repository follows the same flow as the community repository: add a source that points to the repository, then browse and install its entries in the current workspace.

- Studio: click **添加仓库** (Add repository) under **扩展 → 来源**, enter the repository address and an optional display name; **高级选项** (Advanced options) sets the branch or ref, directory, and publish permission. The equivalent CLI command is `vilox catalog source add`. Before saving, run `vilox catalog source preview` with the same arguments to check the resolved commit, entry counts, and scan problems. MCP uses `source.add` on the same `vilox_catalog` tool.
- Pulling from a private repository uses the credentials already configured for local Git (SSH keys, credential helpers); Vilox stores no separate read credentials. See [Private repositories and publishing](#private-repositories-and-publishing). A team member only needs `git clone` access to the repository on the machine.
- Case packages match logical applications in the current workspace by `case.json` `app.id`. Before joining a team's case repository, configure the `appId` and platform package IDs the packages declare under **设置 → 工作区与应用** (Settings → Workspaces & apps). A mismatched package is omitted from the Case packages tab, and reading details or installing it returns `CATALOG_CASE_APP_MISMATCH`.

The official Vilox [community repository](https://github.com/vilox-io/vilox-community) provides the `json-tools` plugin, the `lab-login-unicode`, `lab-overlay-dialog`, and `lab-dataset-login` case packages, and the `sample-users` resource. Under **扩展 → 来源** in the current workspace, click **接入 Vilox 社区** (Connect Vilox Community). Studio adds or reuses one read-only `repository` source in that workspace only.

| Configuration | Value |
| --- | --- |
| `sourceId` | `vilox-community` |
| `repository` | `https://github.com/vilox-io/vilox-community.git` |
| `ref` | `main` |
| `directory` | `.` |
| `name` | `Vilox Community` |

If the same `sourceId` already points to a different configuration in the current workspace, the connect operation stops and reports the conflict. Connecting adds or reuses the current workspace's source, does not install entries, and does not automatically bind a logical application or change the current workspace's default publishing target.

- Under **扩展 → 用例包** in the current workspace, browse case packages from this and other configured sources that match the workspace's logical applications. For example, the community packages declare the logical ID `lab` (their platform package IDs are `dev.vilox.lab`), which matches the Lab example workspace's application configuration. The install preview expands all relative dependencies.
- `lab-dataset-login` declares a resource dependency on `sample-users`. Installing it produces a plan that includes both the `sample-users` mount and its `sample-users` input binding. You do not need to mount or bind it manually from the Resources tab.
- Install `json-tools` separately under **扩展 → 插件 → 插件市场** (Extensions → Plugins → Plugin marketplace) in the current workspace.
- `sample-users` also appears in the current workspace's **扩展 → 资源** (Extensions → Resources) view, where you can mount it into the workspace for that workspace's cases or manual use.

## Relative dependencies and install plans

When a dependency in a case's `case.json` omits `sourceId`, the Engine resolves it from the same source snapshot that provides the case. When `sourceId` is present, the Engine uses that configured source. For example, `lab-dataset-login` declares the following dependency.

```json
{
  "kind": "resource",
  "id": "sample-users",
  "policy": "fixed"
}
```

The Engine expands dependencies recursively and supports version constraints, required plugin actions, resource aliases, and resource version policies. Planning rejects cycles, missing actions, version conflicts, or resource binding conflicts.

Omit `as` to use the resource ID as the input name. For an explicit alias, use an identifier such as `sampleUsers` and read that name in the case.

Callers only need to submit the target case to `catalog.plan`. The returned plan lists every entry to install, mount, upgrade, or remove, along with resource bindings, conflicts, and missing permissions. For an install plan targeting `lab-dataset-login`, the plan automatically includes `sample-users` and its binding.

All `catalog.*` actions run in a workspace. `catalog.plan` expands dependencies and produces a plan for the current workspace. `catalog.apply` validates the plan and then writes the resulting installation, mount, and selection state to the current workspace. Case packages that do not match a logical application configured in the workspace are omitted from `catalog.list`. Calling `catalog.get`, `catalog.plan`, or publishing a mismatched case package returns `CATALOG_CASE_APP_MISMATCH`. CLI selects the workspace with `--workspace WORKSPACE_ID` or `VILOX_WORKSPACE`. MCP takes `workspaceId` at the top level of a call, or `application` to resolve the owning workspace. With a sole accessible workspace, the Engine selects it automatically.

`catalog.apply` accepts the complete plan returned by `catalog.plan` and revalidates it against the current workspace's selection before writing. If the workspace selection or source changed and the plan is stale or incomplete, the Engine rejects it and you need to generate a new plan. Studio, CLI, and MCP all use the same planning and application flow.

## Default publishing target

Case packages from both `repository` and `case` sources are directly browsable and installable. The default publishing target does not control discovery, dependency resolution, or installation.

`catalog.caseSource.get` and `catalog.caseSource.set` only read and write the current workspace's **default case publishing target**, which is stored per workspace. Once the current workspace has a source that allows case publishing, Studio shows **扩展 → 来源 → 用例发布** (Extensions → Sources → Case publishing), where you can set or clear **默认发布目标** (Default publishing target). Choosing **发布时选择** (Choose when publishing) clears the default. When publishing a case package, you can explicitly choose any other source in the current workspace that allows case publishing. The explicit choice takes precedence over the default.

If no explicit target is selected and the current workspace has no default, publishing returns `PUBLISH_TARGET_SOURCE_REQUIRED`. Selecting a read-only default, replacing the default with a read-only source or publishing to a read-only source returns `PUBLISH_TARGET_SOURCE_READ_ONLY`. When setting the default, a source ID that is not configured in the workspace returns `CATALOG_CASE_SOURCE_NOT_FOUND`, and a source that does not support cases returns `CATALOG_CASE_SOURCE_KIND_INVALID`. An empty `sourceId` clears the default.

The corresponding CLI commands follow. `WORKSPACE_ID` is the current workspace's `workspaceId`, and `team-cases` is a source configured in the current workspace that allows case publishing.

```sh
vilox catalog case-source get --workspace WORKSPACE_ID
vilox catalog case-source set --workspace WORKSPACE_ID --source-id team-cases
vilox catalog case-source set --workspace WORKSPACE_ID --source-id ""
```

## Discover new entries and check for updates

Browsing and installation always use the most recently synchronized source snapshot. Studio synchronizes when the Extensions page opens or a source is refreshed. `vilox catalog check --workspace WORKSPACE_ID` fetches the tracked ref, and **new entries** published by other members appear directly in the matching tab and in `catalog list` after synchronization.

`catalog check` also compares installed entry baselines in the workspace with the synchronized catalog. Each installed entry returns `current`, `update`, `unreadable`, or `removed`, with an explanation in `reason`. The Studio Extensions page shows available entries and installation state for the current workspace.

A locally installed package lacks a catalog source revision. The update check reports `unreadable` and explains the missing provenance. When you select the same version from a catalog, the plan compares the built packages. A match allows reuse and records the catalog revision on apply.

Checking for updates does not change the current workspace's selection automatically. To upgrade, generate a new `catalog.plan` from the current `revision` and apply it with `catalog.apply`. When a dependency change affects other selected cases in the same workspace whose own catalog revisions are unchanged, the plan includes those cases for review. When an affected case needs a new catalog revision, planning returns `CATALOG_DEPENDENT_CASE_REQUIRES_UPDATE` and you need to include that case update in the plan.

## CLI and MCP

CLI commands output JSON. MCP provides the corresponding operations through the `vilox_catalog` tool, with action-specific parameters in `params`. Every `catalog.*` action requires a workspace context. CLI selects it with `--workspace WORKSPACE_ID` or `VILOX_WORKSPACE`, and MCP takes `workspaceId` at the top level of each call. `--application` on the CLI or top-level `application` in MCP resolves the owning workspace when a logical `appId`, name, or package ID matches exactly one application. Source configuration and installation state still belong to that workspace. MCP's selector applies only to the current call and is never reused by later requests. When only one workspace is accessible, the Engine selects it automatically.

| Operation | CLI | `vilox_catalog` action |
| --- | --- | --- |
| List configured sources | `vilox catalog sources` | `sources` |
| Preview a source | `vilox catalog source preview` | `source.preview` |
| Add or replace a source | `vilox catalog source add` | `source.add` |
| Remove a source | `vilox catalog source remove` | `source.remove` |
| Read the default case publishing target | `vilox catalog case-source get` | `caseSource.get` |
| Set or clear the default case publishing target | `vilox catalog case-source set` | `caseSource.set` |
| List entries | `vilox catalog list` | `list` |
| Read entry details | `vilox catalog get` | `get` |
| Check installed entries for updates | `vilox catalog check` | `check` |
| Generate an install, upgrade or standalone publication plan | `vilox catalog plan` | `plan` |
| Apply a plan | `vilox catalog apply` | `apply` |

Add and inspect the community source.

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

List entries and inspect one entry. Replace `REVISION` with the actual value returned by `catalog list --workspace WORKSPACE_ID`. `catalog get` can verify the current revision with it, and the plan below also uses it.

```sh
vilox catalog list --workspace WORKSPACE_ID --source-id vilox-community
vilox catalog list --workspace WORKSPACE_ID --source-id vilox-community --kind case
vilox catalog get --workspace WORKSPACE_ID \
  --source-id vilox-community \
  --kind case \
  --entry-id lab-dataset-login \
  --revision REVISION
```

To generate the install plan, submit only the target case and the Engine adds dependencies automatically in the current workspace. The package's `app.id` must match a logical application configured in that workspace.

```sh
vilox catalog plan --workspace WORKSPACE_ID \
  --items '[{"entry":{"sourceId":"vilox-community","kind":"case","entryId":"lab-dataset-login","revision":"REVISION"},"action":"install"}]' \
  --bindings '[]'
```

Save the returned `CatalogPlan` object as the value of the `plan` field in `apply.json`, then apply it.

```sh
vilox catalog apply --workspace WORKSPACE_ID --json @apply.json
```

To stop synchronizing and remove the community source from the configuration, run:

```sh
vilox catalog source remove --workspace WORKSPACE_ID --source-id vilox-community
```

The MCP `source.add` arguments are shown below.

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

Every `vilox_catalog` action requires a workspace context, including `sources`, `source.add`, `list`, `get`, and `check`. When multiple workspaces are accessible, pass `workspaceId` at the top level of each call, or top-level `application` to resolve the owning workspace. With a sole accessible workspace, the Engine selects it automatically. The selector is not reused by the next request. `caseSource.get` and `caseSource.set` only read and write the current workspace's default publishing target. Replace `team-cases` with a source in that workspace that allows case publishing.

```json
{
  "action": "caseSource.set",
  "workspaceId": "WORKSPACE_ID",
  "params": {
    "sourceId": "team-cases"
  }
}
```

For `list`, `get`, `check`, `plan`, and `apply`, `params` uses the same JSON parameter names and shapes as the corresponding CLI call. For example, `plan` takes `items` and `bindings`, and `apply` takes the complete returned plan object as `params.plan`. Every call still runs in the workspace selected for that call.

## Publish cases, plugins, and resources

Publishing needs three things: the source's `publish` set to `gitlab` or `gitlab-mr` with an HTTPS repository URL, `GITLAB_TOKEN` configured as described in [Private repositories and publishing](#private-repositories-and-publishing), and a plan containing a single `publish` action. First publication and updates use the same flow; the Engine decides whether each file is created, updated, or deleted by `entryId` and file path.

- Case packages: publish the workspace's `cases/<entryId>` directory with an empty `entry.sourceId`. The destination defaults to the workspace's default case publishing target; `publishTargetSourceId` selects another source explicitly. Updating an existing package is the same call with the same `entryId` and no revision.
- Plugins and resources: passing a catalog `sourceId`, `kind`, `entryId`, and current `revision` in `entry` publishes the package snapshot in that source; the destination defaults to the entry's own source, or `publishTargetSourceId` redirects it to another source. To publish local files for the first time or as an update, leave `entry.sourceId` empty, name the destination with `publishTargetSourceId`, and pass an absolute `publishLocalPath` — the plugin source directory for a plugin, or a directory containing `asset.json` (or the file itself) for a resource. The manifest's ID must equal `entry.entryId`.
- Dependencies do not publish with the entry. Relative dependencies of a case package resolve against the snapshot in the destination repository. After publishing, the new revision is visible to every workspace, and each plans installation from the latest `revision`.

### Review and submit

Use a single `publish` item with empty `bindings`. Plan local installation, mounting, removal and upgrades separately. Use this object with `vilox catalog plan --workspace WORKSPACE_ID --json @publish.json` or as the `params` of the MCP `vilox_catalog` action `plan`.

```json
{
  "items": [
    {"action": "publish", "entry": {"kind": "case", "sourceId": "", "entryId": "sample", "revision": ""}}
  ],
  "bindings": [],
  "publishTargetSourceId": "team-cases"
}
```

For a Go plugin, the local build, first publication and catalog installation compile the root command offline. In Git, stage the plugin files including `vendor/`. Vilox reads the working copies of tracked files. Outside Git, Vilox uses the current platform's Go build inputs including embedded files, the plugin manifest, decoder schemas, module files and the vendor tree. Modules with dependencies require `vendor/modules.txt`. A Vilox SDK dependency must use the same release tag in both module manifests, with no SDK replacement.

Omitting `publishTargetSourceId` selects the default case destination or the catalog plugin or resource's own source. For a first publication from local files, specify the destination and absolute `publishLocalPath`. Review the project, writer, target and commit branches, direct or MR mode, base commit, per-file last commits and SHA-256 digests of outgoing bytes. Resolve any `authorConfirmations` in the indicated files and manifest before planning again.

Pass the complete returned object as `catalog.apply`'s `plan`, including any local path already recorded in the preview. Engine rechecks the plan and submits those checked bytes. Updates and deletes carry the original `lastCommitId` for GitLab to verify. Creates require an absent path. If someone else pushed to the target branch after the preview, or the same `entryId` is being published concurrently, a later plan reports `PUBLISH_PLAN_STALE` or `PUBLISH_COMMIT_CONFLICT`; generate a fresh plan. The returned `plan.publishPreview` identifies the destination. Check `publishResult` for the actual branch, commit and any MR number.

When `publishResult.status` is `partial`, inspect the recorded `branch` and any `commit` in the repository. Review `failedAction` and `error` to identify the unconfirmed step. If the commit succeeded and MR creation failed, continue from that branch. Studio displays the receipt and Engine skips automatic replay.

Publication previews mark matching file digests as `unchanged`. Only changed files enter the commit. Studio disables submission when all files match. The API returns `PUBLISH_NO_CHANGES` for an empty submission. A declared case dependency ships separately and owns its own references.

In **用例 → 视觉检查**, open the reference selected for each platform. In the publish wizard, select a destination and choose **检查所有用例包的参考图变更**. Review added, modified and missing local PNGs for each local package. The comparison checks the logical application and the destination manifest. Select a package to preview the exact file actions.

Run `vilox --workspace WORKSPACE_ID catalog reference-changes --source-id SOURCE_ID` with optional `--entry-id PACKAGE_ID`. The `vilox_catalog` MCP tool supports `referenceChanges` with `sourceId` and optional `entryId`. Inspect `problem` entries and check files listed under `missingLocal` before submitting.

Check the receipt in Studio under the target source, or use `vilox --workspace WORKSPACE_ID catalog publish-status --source-id SOURCE_ID --merge-request 123`. For a commit, replace the last option with `--commit FULL_SHA`. The `vilox_catalog` MCP tool exposes the `publishStatus` action. Results distinguish `draft`, `merged` into the target branch and `closed`.

## Private repositories and publishing

- Cloning and fetching use the credentials already configured for local Git, such as SSH keys and credential helpers. Vilox does not store a separate set of read credentials.
- A source without `publish` is read-only. `gitlab` pushes directly when allowed and `gitlab-mr` always opens a merge request.
- In Studio's environment variables, edit `GITLAB_TOKEN` and save its value with **允许发布到** (allowed publishing origin), for example `https://git.example.org:8443`. CLI and MCP callers of `env.vars.set` supply `publishOrigin` alongside `value` and `secret` under `values.GITLAB_TOKEN`. Existing values remain stored. Save the pair before using an older credential for publication. Replacing the value without an origin clears its publishing permission.
- When the workspace has no nonempty value, Engine uses the process environment pair `GITLAB_TOKEN` and `GITLAB_PUBLISH_ORIGIN`. Each credential takes its origin from the same scope. Specify an HTTPS host and optional port, defaulting to 443. Multiple projects can share this origin. Source edits cannot grant a new origin.
- Sources that allow publishing list their publishable entry kinds in `publishes`. Read-only sources do not expose publishing permissions.

## Troubleshooting

| Symptom | Cause and fix |
| --- | --- |
| The plugin marketplace, Case packages, or Resources tab is empty | The current workspace has no source for that kind. For case packages, none of the entries may match the workspace's logical applications. Connect the community repository or add a repository under **扩展 → 来源** and refresh. For case packages, also configure a logical application with a matching `appId` and platform package IDs under **设置 → 工作区与应用**. |
| A source is labeled **不可达** (Unreachable) | Check the repository URL, ref, directory, and local Git credentials. The `error` field from `catalog sources` contains the specific reason. |
| A source reports **N 个条目异常** (N invalid entries) | The source is readable, but individual entry manifests or directories are invalid. Inspect `problems` for paths and reasons, fix them, and synchronize again. Other entries remain usable. |
| `CATALOG_SOURCE_DUPLICATE` | The `sourceId` is duplicated in the current workspace, or the same repository and ref is already configured as another source. Use one `repository` source for that repository. |
| `CATALOG_CASE_SOURCE_KIND_INVALID` | The default publishing target does not support cases. Choose a `repository` or `case` source. |
| `CATALOG_CASE_SOURCE_NOT_FOUND` | The default publishing target refers to a source that is not configured in the current workspace. Check the source ID, or pass an empty `sourceId` to clear the default. |
| `PUBLISH_TARGET_SOURCE_REQUIRED` | No explicit target was selected and the current workspace has no default publishing target. Choose a source that allows case publishing. |
| `PUBLISH_TARGET_SOURCE_NOT_FOUND` | The workspace has no source with this ID. |
| `PUBLISH_TARGET_KIND_INVALID` | The source does not support this entry kind. |
| `PUBLISH_TARGET_SOURCE_READ_ONLY` | This source allows browsing and installation. Choose a source that allows publishing. |
| `PUBLISH_CREDENTIAL_ORIGIN_REQUIRED`, `PUBLISH_CREDENTIAL_ORIGIN_INVALID` or `PUBLISH_CREDENTIAL_ORIGIN_MISMATCH` | Check the HTTPS host and effective port bound to the credential. |
| `PUBLISH_SEPARATE_PLAN_REQUIRED` | Plan a single publication with no other actions or bindings. |
| `PUBLISH_PLAN_STALE` or `PUBLISH_COMMIT_CONFLICT` | Verify source, author, branches and files, then review a fresh plan. |
| `CATALOG_CASE_APP_MISMATCH` | The case package's `app` declaration does not match the current workspace's logical applications. Configure the matching `appId` and platform package IDs under **设置 → 工作区与应用**, or use a case package that matches the workspace. |
| `CATALOG_PLAN_STALE` or `CATALOG_PLAN_INCOMPLETE` | The source or the current workspace's selection changed after preview, or the submitted plan is missing resolved dependencies. Generate a new plan and apply it again. |
| `CATALOG_DEPENDENT_CASE_REQUIRES_UPDATE` | A dependency change affects another selected case in the workspace that needs a new catalog revision. Include that case update in the plan. |
| Dependency installation fails | Check `CATALOG_ENTRY_MISSING`, `CATALOG_DEPENDENCY_VERSION_CONFLICT`, `CATALOG_ACTION_MISSING`, `CATALOG_DEPENDENCY_CYCLE`, and the install preview for the specific failure. |

## Related documentation

- [Extension model](extension-model.md) describes extension entries, dependency resolution, resource policies, and publishing rules.
- [Quickstart](quickstart.en.md) walks through installing and running a case from the community repository.
- [CLI and MCP](cli-and-mcp.md) documents shared command parameters, workspace selection, and MCP setup.
