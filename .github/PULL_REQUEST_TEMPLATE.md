## What changed

<!-- Describe the behavior and the layer that owns it. Link the issue or run ID. -->

## Why

<!-- The concrete problem or requirement this change addresses. -->

## Verification

- [ ] `python3 contracts/generate.py --check` exits 0 when contracts or the pinned Device module changed.
- [ ] `make check` passes, or the scoped checks are listed below.
- [ ] A package or Runtime build was verified when packaging, Engine, or executor files changed.
- [ ] A device run was verified when behavior depends on a device; platform and run ID are listed below.

Commands and results:

```text
```

Device evidence:

- Platform and device:
- Run ID:

## Data and licensing

- [ ] The change adds no retries, fallbacks, or silent degradation.
- [ ] Logs, screenshots, and fixtures contain no credentials, private traffic, or user workspace data.
- [ ] Third-party code, source references, and license notes are included when applicable.
