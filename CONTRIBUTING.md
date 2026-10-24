# Contributing to Vilox

Use the repository root as the sole build root. `contracts/` owns schemas and
method scopes; `engine/` owns durable state and effects; `device/` owns native
execution; `worker/` supplies the private built-in `@vilox/test` author runtime; `desktop/` consumes the same API.
The complete responsibility and dependency map is in `docs/FINAL-VILOX-ARCHITECTURE.md`.

Trace producers, consumers, state transitions and terminal evidence before a
change. Do not add legacy readers, compatibility shims, a parallel runner,
silent transport fallback or automatic native input replay. Change generators
and authoritative schemas, then regenerate their outputs.

```sh
make generate
python3 scripts/verify-local.py
python3 scripts/verify-local.py --native-builds
git diff --check
```

Report source checks, builds, packages, signatures, installation, actual device
execution and business acceptance separately. The local verifier never drives a
physical device. Test state and evidence under `.checks/` must survive cleanup.
Review the final source and affected contracts before independent review.

Keep fixed upstream references, licenses and adaptation notes with incorporated
third-party code. Research notes are evidence of investigated call chains, not
proof that a dependency or runtime capability is shipped or accepted.
