# Contributing to Vilox

Vilox has one product runtime and clear package boundaries. User tests import
`@vilox/wright`; Wright owns test semantics and calls `@vilox/device`; Device owns
only devices, native observations, atomic actions, and leases. Network owns
general capture and mocking. Product-specific behavior belongs in optional
Profile packages.

Before changing code, describe the affected contract and trace its producers and
consumers across Desktop, CLI, MCP, Wright, Device, Network, and Profiles. Do not
add old-schema readers, migration paths, command aliases, silent fallbacks, a
second runner, or automatic action replay.

Run the checks that match the change:

```sh
npm ci
npm run check
npm test
npm run test:network
npm run check:licenses
npm run sbom
git diff --check
```

Native changes also require the applicable staging/build check and a real-device
run. Report static checks, build, package, installation, device execution,
network evidence, and business verdicts separately.

Keep tests focused on public contracts, cross-layer failure semantics, and real
regressions. Avoid tests that duplicate implementation branches. New vendored or
adapted source must include an SPDX-compatible license, immutable upstream
reference, source hashes, and an adaptation note.
