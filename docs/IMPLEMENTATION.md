# Implementation and acceptance

Build an independent local product. The first device acceptance target is the user's installed `tv.danmaku.bili` on Android. Existing Bmitm/Hassan data and proxy configuration are not modified by development checks.

## Contracts

- Original requirements, case expectations and fixture baselines remain immutable within a run.
- Each scenario is materialized separately and identified by a content digest.
- Action success, execution completion and assertion verdict are distinct.
- Missing captures, unsupported capabilities and unhit required mocks cannot pass.
- UI actions have a per-device owner and bind to a fresh observation.
- The model cannot execute shell commands or edit assertions during execution.
- External publishing and Git delivery are outside run authorization.

## Build order

1. Typed contracts, atomic artifact store, XMind ingestion and immutable mock variants.
2. Independent Go proxy with standard dynamic PB codec and observable scenario activation.
3. Android device discovery, screenshots, UI tree, guarded actions and capture.
4. Natural-language planning, autonomous action loop, deterministic and independent semantic verification.
5. CLI, local web workbench and MCP share the same services.
6. Meaningful unit/protocol tests and real Android smoke acceptance; review final code and evidence.
7. Other platform adapters and a reproducible AndroidWorld benchmark interface, with unverified capabilities explicitly recorded.

AndroidWorld >= 99.1% and at least the comparable Artemis baseline remain release targets, not claims for an initial implementation.
