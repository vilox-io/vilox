# Optional Jev policy

Derived from droidrun/mobile-jev at `395fc222beac4f059f9a0beb337d114a2b066e99` (MIT). Exact originals, license and hashes are retained in `third_party/mobile-jev` and `third_party/source-lock.json`.

The policy preserves the upstream batched operation/target choice, distribution validation, bounded HTTP transport and candidate generation. The three changes are explicit: imports route to the pinned files, unsupported HOME/ENTER are removed, and input values come only from the case rather than goal substring guessing. The Mobilerun cloud device adapter is not used.

`src/strategies/jev.ts` maps fresh runtime snapshots and opaque references. Passwords are excluded. Full observation and explicit configuration are required. The strategy selects actions; the shared runtime owns execution and independent case checks own the verdict. Jev is never enabled by default.
