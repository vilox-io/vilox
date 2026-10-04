# Changelog

All notable changes to Vela are documented here.

## 1.0.0 - 2026-10-04

- Established VelaWright as the single public intelligent testing API with
  `test`, fixtures, hooks, Locator composition, auto-wait, expectations, Agent
  steps, retries, sharding, and JSON/JUnit/HTML/Markdown reports.
- Kept Vela Device as the Android, iOS, and HarmonyOS discovery, lease, Driver,
  observation, atomic action, logs, recording, and cleanup layer.
- Added live Inspector and code generation through the shared Desktop, CLI, MCP,
  Service, Device, and evidence path.
- Added semantic Agent trace replay with strict/fallback/off policies, stale
  observation detection, bounded decisions, model telemetry, and zero-model
  replay for matching observations.
- Made business Profiles optional. VelaWright runs general tests directly;
  Bilibili advertising fixtures and verdicts remain in `@vela/profile-bilibili`.
- Added versioned report schema, examples, CI, license checks, SBOM generation,
  release documentation, and focused contract/conformance tests.
- Kept one current contract with no old-schema compatibility layer, v2/v7
  runtime, migration path, or duplicate executor.
