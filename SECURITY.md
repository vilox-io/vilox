# Security policy

Untagged development builds are not supported production releases. Report
vulnerabilities through the repository's private vulnerability reporting, with
version, platform, minimal reproduction and the affected contract. Never attach
credentials, raw private traffic or a full user workspace to a public issue.

The Engine listens on the current user's local socket. CLI, MCP and Studio are
local clients of that same Engine; there is no remote team service in the open
source base. Device-side components are executors only.

Capture uses a local CA and proxy ports. CA material, captured traffic and
workspace run evidence are sensitive local data. Do not publish them, reuse CA
material across unrelated installations, or treat deletion of the derived index
as deletion of the underlying run files.

Author TypeScript and plugin commands execute as trusted local code. They are
not a file, network or process sandbox. Model configuration and plugin
credentials must remain in local private configuration; model prompts must not
include secrets or unnecessary private traffic.
