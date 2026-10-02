# Current-host OOPS repair and Vela regression

Vela requires OOPS. OOPS remains independently installable. Use the current
coding conversation and the exact installed `ad-cyborg-fix-bug` Skill for its
diagnose → repair → verify workflow; Vela does not launch another coding model.
The product's MCP entry is `vela_repair`; its backend method is `work.repair`.
Both take `{ "request": { "operation": "prepare|get|record|verify", ... } }`.
The configured CLI can call `vela call work.repair --file request.json` against
the same home. This interface is available only outside verification task scope.

## Prepare and invoke the owner

Only when the user requests source repair, call `prepare` with `workId`, an
owned `referenceMissionId`, and `authorizeSourceEdits: true`. The reference must
contain an established failed checkpoint, a frozen execution package and
confirmed run cleanup. Missing or inconclusive evidence is not a repair trigger.
The project must identify the exact standalone Git worktree root. Source identity
includes HEAD, branch, index, staged/unstaged diff and nonignored untracked files;
ignored build products are excluded, submodules require their owning checkout.

The result contains `id`, a private `repairClaimToken`, a digest-bound `input`,
`before`, and a `dispatch` addressed to the current host's installed OOPS Skill.
Load that owner and its required workflow, rather than rewriting its instructions.
Honor the user's platform, no-build, file scope and executor constraints.
Do not run Pi or spawn a coding worker merely because a repair was prepared.
The source-edit authorization does not authorize installation, Git delivery,
account changes or publication. Test-task claims never grant source-edit rights.

Retain the original failures. Diagnose first. A non-product defect, insufficient
causal evidence or unavailable prerequisite may finish with a blocked or
not-applicable report; never force a code change to satisfy this interface.

## Record reviewed source evidence

After the OOPS repair and final diff review, call `get` with `repairId` to read
`currentSource.fingerprint` and `currentSource.diffSha256`. Keep report/build
files outside the source checkout, preferably under the returned
`artifactDirectory`, so writing evidence does not change its own source hash.
Do not modify the source between that snapshot and `record`.

Write a JSON report with these fields (values below are descriptions):

```json
{
  "schema": "vela-repair-report-v1",
  "repairId": "returned repair id",
  "ownerSkill": "ad-cyborg-fix-bug",
  "oopsVersion": "version returned by prepare",
  "beforeFingerprint": "before.fingerprint",
  "afterFingerprint": "currentSource.fingerprint",
  "outcome": "repaired",
  "evidenceState": "evidence-established",
  "repairClassification": "root-cause-fix",
  "summary": "Causal diagnosis and change",
  "checks": ["Checks actually performed and their results"],
  "limitations": ["Unverified runtime or platform scope"],
  "review": {
    "reviewer": "Actual responsible reviewer",
    "diffSha256": "currentSource.diffSha256",
    "result": "passed"
  }
}
```

Fingerprints/hashes are full SHA256 values. `outcome` also accepts `blocked` or
`not-applicable`. Evidence states also include `runtime-reproduced` and
`not-reproduced`; repair classifications also include `race-mitigation`,
`observability-only` and `cause-not-established`. A repaired outcome requires
changed source, established evidence, performed checks and a passed final review;
blocked outcomes do not require a fake edit or review.

Wrap this report in the installed OOPS **Artifact Handoff v1** contract. Use
`producer.stage: "fix-bug"`, `decision.semantic_scope: "fix-bug/repair"`, the
actual platform in `platform_scope`, and a decision of `approved` or
`not-required` as that owner requires. Approved decisions require real decision
provenance; do not manufacture approval. `input_refs` must include
`{ "artifact_id": "prepare.id", "content_sha256": "prepare.input.content.sha256" }`.
Bind `content.ref` to the absolute report path, `content.sha256` to its actual
bytes, and `decision.content_sha256` to the same hash. Supply all other required
OOPS fields, including artifact identity, revision, producer, and timestamps.

Call `record` with `repairId`, the separate `repairClaimToken`, and
`handoff: { "path": "absolute handoff JSON path", "sha256": "actual file hash" }`.
Validation checks the wire contract, scope, input digest, actual current source
and review binding. A valid digest is not proof that a human or model actually
performed the workflow; the host is responsible for truthful execution evidence.

## Bind the candidate and regress

Build or obtain the candidate through the repository's authorized build workflow,
then import it through `vela_import_app_build`. No build/install permission is
inferred from `record`. Capture the actual build job/log/readback and source
identity. An old package or matching version string is not source provenance.

Write a build receipt with `schema: "vela-repair-build-v1"`, `repairId`,
`sourceFingerprint` (the recorded after fingerprint), `candidateBuildId`,
`candidateHash` (the imported artifact hash), `producer`, `buildReference`, and
`sourceEvidence: { "path": "absolute build evidence path", "sha256": "file hash" }`.
Evidence may be text or JSON; individual supplied artifacts are limited to 1 MiB.
All supplied build provenance is explicitly **host-attested**. Vela verifies
artifact bytes/identity and references; it does not prove a package was compiled
from source merely because a caller supplied a matching receipt.

With authorization for the selected package/device installation and execution,
call `verify` with `repairId`, `repairClaimToken`, `candidateBuildId`,
`buildEvidence: { "path": "absolute receipt path", "sha256": "file hash" }`,
`devices`, `authorizeInstallAndRun: true`, and the separately authorized
`allowAccountActions` choice. Vela starts the existing version regression with
`executionMode: "external"`, the original frozen package/checks and the exact
candidate. Claim each new verification stage separately in this conversation.
Read `vela_tasks`, use `vela_claim_task`, execute the advertised scoped tools,
and complete each stage with actual artifact IDs. Never reuse a repair token as
a task token or modify expectations to match the repair.

The regression work ID and version-run ID are saved before dispatch. A repeated `verify` returns
that original work instead of installing/running again. After lost replies or
an unknown dispatch outcome, inspect `get` and the original work; do not create
a replacement to conceal uncertainty. Existing work recovery rules still apply.
After an established failed candidate, a new explicitly requested repair can
reference its failed mission; there is no automatic unbounded repair loop.

`get.verification` derives only from that pinned version-run, with matching original reference and candidate build binding. A later unrelated mission added to the work cannot supply a passing repair verdict. Source drift blocks
a passing repair claim. `runtime-passed-with-host-attested-build` retains its
build-provenance limitation. Source repair, static checks, installed-package
identity, real device results and complete product acceptance remain distinct.
