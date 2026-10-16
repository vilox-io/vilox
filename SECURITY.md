# Security policy

## Supported releases

Security fixes are made against the current `1.x` release line. Older snapshots
and untagged development builds are not supported releases.

## Reporting a vulnerability

Use GitHub private vulnerability reporting for the repository. Include the
affected version, platform, device kind, minimal reproduction, expected impact,
and whether credentials, device data, network interception, or generated
artifacts are involved. Do not open a public issue for an unpatched vulnerability.

Vilox stores screenshots, UI trees, logs, traffic, and model traces locally.
Reports must remove credentials, tokens, private traffic, and user data. Vilox
will not ask for production credentials or a full user workspace.

## Security boundaries

- Device actions require a current observation and exclusive device lease.
- An unknown action outcome stops execution and is never replayed automatically.
- Secrets are resolved from named environment variables and are not written to
  plans, generated tests, or action events.
- The network CA and captured traffic are workspace-scoped sensitive artifacts.
- MCP, CLI, and Desktop share one authenticated local Service owner per workspace.
