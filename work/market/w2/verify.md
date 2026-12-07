# W2 Publish Wiring Verification

## Static checks

The API package was checked without starting the Engine:

```text
cd engine
go build ./internal/api/...
go vet ./internal/api/...
gofmt -l ./internal/api
```

All commands exited 0. `gofmt -l` produced no output.

## Real GitLab preview

The verifier at `work/market/w2/verify/main.go` creates a temporary store,
workspace and plugin directory, then calls the same `PreviewPublishInput`
function used by `catalog.apply`. It targets
`xiqiang/vilox-market` and does not write to GitLab.

```text
cd work/market/w2/verify
go run . -repo 'https://git.bilibili.co/xiqiang/vilox-market.git'
```

The run exited 0. The saved response is `work/market/w2/verify-output.json`.
It resolved `main`, found that `plugins/w2-publish-preview/README.md` would be
added, and reported the branch as protected with direct push allowed.

## Wiring

`catalog.plan` preserves the caller's `publishPreview` on a publish plan.
`catalog.apply` resolves one publish item into `publish.Input`, calls
`PreviewPublish`, then calls `Publish`, and maps `Result.Contract` to the
apply response's `publishResult`.

Case input uses the package source's `case.json`, `casepkg.ContentDigest` and
`publish.CasePackageInput`. Plugin input uses the package source plus
`publish.PluginDirectoryInput`. Resource input reads
`resources/<entryId>.json` and uses `publish.ResourceInput`.

The target chain is `plan.publishPreview.targetSource` to
`publish.Input.TargetSource`, then T05 replaces repository, branch,
manifest path and enabled state with values read from the actual GitLab
project. If repository or branch remains empty, T05 calls
`ResolveWorkspaceConfig`, which reads `workspace.Policy["publish"]`.
Credentials come from the workspace `GITLAB_TOKEN` environment document and
then the Engine process environment.

## Unverified

No commit, merge request or branch was created, so Publish success and remote
write failures were not exercised. Protected-branch behavior was verified
only through Preview's branch rules. A protected branch that requires an MR
is represented by `direct-push: merge-request-required`; T05 does not define
a separate protected-branch error code.

Case publishing uses an already-built catalog package. Local uncommitted Case
edits that require `casepkg.Collect` from a workspace are not included in the
input.
