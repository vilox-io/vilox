# Native SDK benchmark

This benchmark runs the same Lab UI, SDK actions and correctness checks on Android,
iOS and Harmony. Each invocation selects **one exact device**. It does not install,
prepare, reboot, choose another device, change a proxy/trust store or replace an
Engine. Use an already authorized, ready Engine and an already installed Lab and
native executor. An unresolved input/preparation is a blocker, not a retry signal.

The workspace root must be the exact `lab` directory, with `dev.vilox.lab` as all
three platform Apps and the current backend origins authorized. `lab/tests` cannot
contain the benchmark entry. The driver reuses `lab/prepare.py` for formal route
ownership, collect/freeze/run and cleanup; `tests/lab.ts` supplies the same frozen
route/server identity checks and launch path used by the business suite.

## Workload and timing

Select metrics explicitly using repeated `--metric`; counts, warmup and per-case
timeout are also required. These values become literal TypeScript in a unique
`bench/.checks/<id>/native.vilox.ts` and `nativeBenchmark` in the frozen definition.
The Engine freezes the complete source graph. No attempt reads ambient variables
or a mutable plan file. Every test has retry zero.

| Metric | Ready state and measured SDK call | Correctness check outside the timed call |
|---|---|---|
| `tap` | Rendering screen, render delay off, custom drawing surface already visible; `Locator.click({capture:'none'})` | Exact `Custom taps: N` text after every tap, including warmup |
| `type20` | Nickname field already visible, focused and initialized with 20 characters; `Locator.fill` | A different 20-character ASCII value each time (`v` + 19 decimal digits), complete exact `inputValue()` readback |
| `visible` | The same static rendering surface already visible; `expect(locator).toBeVisible()` | The returned authoritative check must have `status=pass` |
| `tree` | Rendering screen ready; `ui.observe({projection:'tree'})` | Complete tree, exact device/App/session/capture/tree evidence identity and exactly one real rendering surface |

`operationMs` uses Node's monotonic `performance.now()` immediately before the SDK
call and immediately after its returned result. It includes Worker/Engine/native
transport and any synchronous persistence in that path. The later correctness
check, evidence attachment and Lab setup are outside that interval.
`validationMs` is recorded separately. Warmup samples are exported but excluded
from measured quantiles. Quantiles use nearest rank.

This is **SDK end-to-end timing**. There is currently no public benchmark inlet
for exact Engine ingress-to-egress timing, so `engineIngressLatencyMeasured=false`.
The public `tree` projection is a full structured observation;
`compactTreeEndpointMeasured=false` explicitly records the missing compact-tree
measurement. Neither value is relabeled to claim PRODUCT-PLAN §5.9 completion.
Native Act `resolve/wait/act/verify` timings are exported separately from sealed
native input records, with their exact input/session/sequence and setup actions.

Each returned sample is attached as official `application/json` evidence. A
failure stops that attempt and is retained. Already attached prefixes survive a
later failure. Cancellation/unknown delivery may prevent the final attachment;
the analyzer reports the missing sample rather than imputing a success. It never
replays a failed/unknown input. Unknown run/route settlement retains the original
ownership receipt according to `prepare.py`.

## Reproduce an original/new package comparison

The benchmark workspace created for 2026-10-31 is
`workspace_71731c274323e99112c37654fafd8f3c`. Its creation request, response and copied
workspace policy inputs are in
`.checks/ios-m0-m8-20261031/bench-workspace-create.json`.

The following **command recipe has not been run on the device**. The old iOS
business-suite baseline exists, but its mixed action timings are not benchmark
samples. The current old-session unknown must settle through its original ledger
before any new input. Do not rerun an old preparation or input to obtain a sample.
Check the active Engine/package and exact device readiness before an authorized
benchmark invocation.

From the repository root, the original iOS simulator package recipe is:

```sh
python3 lab/bench/run.py \
  --engine-socket /tmp/dev.vilox.runtime-503/60b058016dcaffec.sock.operator \
  --workspace workspace_71731c274323e99112c37654fafd8f3c \
  --host-origin http://127.0.0.1:60125 \
  --device device_726f1fb9097cca3697630aeccba2137f \
  --label ios-original-f558d1d \
  --metric tap --metric type20 --metric visible --metric tree \
  --iterations 20 --warmup 3 --case-timeout-ms 180000 \
  --cli .checks/v2-device-acceptance-20261031-candidate-r2/plugin/runtime/bin/vilox \
  --native-proof .checks/ios-v2-act-goal-20261031-scope-proof.json \
  --app-package .checks/ios-m0-m8-20261031/ViloxLab-simulator.ipa \
  --attribution-receipt .checks/ios-m0-m8-20261031/simulator-prepare.json \
  --attribution-receipt .checks/ios-m0-m8-20261031/simulator-lab-install.json \
  --output .checks/ios-m0-m8-20261031/bench-original
```

After the coordinator has generated/frozen the new native identity, built and
inspected that actual package, activated the matching candidate and completed
formal preparation, use the same command with a new label/output, the actual new
CLI/native proof and the actual new preparation receipt. Keep the **same Lab App
package**, device/OS, benchmark source, helper source, counts and assertions for a
native/Engine performance comparison. Use the real current socket/backend origin;
the addresses above are historical live inputs, not a discovery fallback.

The native build proof must contain `identity.sourceHash` and
`identity.schemaHash` as actual lowercase SHA256 strings. CLI, Lab package, native
proof, installation/preparation receipts and source files are all hashed in
`metadata.json`. Supplied file identity alone does not establish which bytes are
installed: review the linked official installation/preparation receipts. The
Engine's runtime ID, payload ID, schema, device identity, OS, architecture, session
and capabilities are read before/after the run. The driver never changes them.

Analyze or compare the exact exported results:

```sh
python3 lab/bench/analyze.py .checks/ios-m0-m8-20261031/bench-original
python3 lab/bench/analyze.py .checks/ios-m0-m8-20261031/bench-original \
  --compare .checks/ios-m0-m8-20261031/bench-new
```

Every output directory must be new. It contains the original lifecycle receipt,
sealed report, verified sample evidence, metadata and summary. Analysis checks the
sealed payload hash and its report projection, sample hash/size/attribution and
duplicate indices. Summaries list observed success/failure and missing counts;
both successful and all-observed latency distributions are shown. Comparison
refuses a speed ratio for failures, missing samples, incomplete cleanup, changed
device/OS/App/source/workload or an Engine change during a run.

Android and Harmony use the identical TS workload and metric flags with their
explicit device, package/native proof and official preparation receipts. Physical
iOS additionally needs `--lan-origin DEVICE_ID=ACTUAL_LAN_ORIGIN` for the same
authorized Lab server process. No other device is auto-selected.

For an explicitly authorized **action pressure run**, select only the intended
metric/device, e.g. `--metric tap --iterations 1000 --warmup 3` with an appropriate
explicit case timeout. There is no default 1000-run job. Repeated actions in one
attempt do not establish the separate requirement of 1000 complete independent
suite executions or a statistical flakiness bound. Full suite pressure and
Appium/Maestro comparisons remain separate acceptance work.

## Local integration checks

The repository Worker must already be built. These commands do not contact a
native device or the shared Engine:

```sh
node --test lab/bench/check.mjs
python3 lab/bench/check.py
git diff --check -- lab/bench
```

The JavaScript checks use the actual public SDK over a real Unix HTTP fixture and
the actual collector, including strict TypeScript, changing 20-character values,
unknown input with no replay, failed validation and incomplete/ambiguous trees.
Python checks run the production prepare/collect/freeze/run/export driver against
a controlled Engine boundary and a real loopback Lab-preparation HTTP endpoint;
they verify failed/missing samples, hash/attribution rejection and owned cleanup.
These are integration checks, not platform/runtime performance results.
