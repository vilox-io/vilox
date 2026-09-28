# Exported device contract

`device-protocol.schema.json` is generated from the authoritative Zod definitions in `packages/device/src/operations.ts` and `runtime-contract.ts`. CLI, MCP and SDK all consume those definitions; this file is for external clients and documentation.

Regenerate after `npm run build:ts` using `node scripts/export-device-contracts.mjs`. Do not edit generated JSON by hand. The existing module is being migrated incrementally; this directory does not start another runtime.

The same generator exports `regression-suite.schema.json` and `proxy-rule.schema.json`. Runtime Zod validation additionally enforces uniqueness and cross-field constraints that JSON Schema cannot encode.
