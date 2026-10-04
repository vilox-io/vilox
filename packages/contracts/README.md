# Vela contracts

This directory contains generated JSON Schema views of the current Device, execution, run, trace, evidence, and application contracts. The sources of truth are `packages/device/src`, `packages/wright/src/contract.ts`, and `src/application/contracts.ts`.

Generate them with:

```sh
node scripts/export-device-contracts.mjs
```

Schema files describe transport. Runtime code validates ownership, immutable bytes, current evidence, model admission, cleanup, and publication.
