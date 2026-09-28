# Persistent queue and campaign delivery

The workspace queue persists one execution job per frozen test case. Each submission records immutable queue inputs and checks the source, project execution identity, suite, scenarios, and execution package again immediately before dispatch. A changed snapshot is blocked rather than silently adapted.

The scheduler may run jobs on distinct available devices, but reserves a device for the full dispatch/cleanup lifetime and enforces declared shared resource keys across submissions (`*` is exclusive). An unavailable assigned device remains queued; assignment is explicit and does not migrate account authorization. Cancellation waits for dispatcher cleanup. On restart, completed jobs remain unchanged, queued jobs can resume, and an interrupted running job becomes `needs_review`; retry requires an explicit safety confirmation or the item can be skipped.

Campaign status follows queue lifecycle separately from coverage: pending jobs remain queued/running even after earlier cases completed. Known failures stay visible while work remains. Cancelled or blocked scope is not counted as completed; partial execution remains partial. Legacy terminal campaign records without queue links are preserved as archived records. Only a legacy lane recorded as running is marked blocked on recovery, with known failures retained.

## Current scope and limitations

- Execution requires already prepared, frozen suites and compatible prepared scenes; the queue does not plan new suites or generate missing scene variants.
- Each job is an atomic case. Completion requires its frozen case and every scene variant bound to that case to have matching owned run evidence for the expected project, suite, and device.
- Android queue execution is supported through the existing host workflow. iOS remains UI-only on a ready simulator; network capture and Mock scenarios are blocked. Unsupported platform/driver combinations, including Harmony execution, remain blocked rather than being reported as passed.
- Queue concurrency, restart, cancellation, integrity, and ownership behavior have deterministic fake-dispatcher regression coverage. No real queue device execution test has been performed; device/package acceptance remains outstanding.
