# Security policy

Untagged development builds are not supported production releases. Report
vulnerabilities through the repository's private vulnerability reporting, with
version, platform, minimal reproduction and the affected contract. Never attach
credentials, raw private traffic or a full user workspace to a public issue.

Device input requires current ownership, a matching runtime and verified
capabilities. Unknown input keeps its durable journal and blocks later input;
operator attestation, process exit and timeouts do not establish termination.

The local host authenticates separate clients on the current user's socket.
MCP uses explicit workspace delegation and host-enforced policy. Secrets and
raw evidence keys reside in Keychain, and raw evidence access is audited.

Author modules execute as trusted local code, not in a file or network sandbox.
Models receive only policy-approved redacted material. Redaction cannot promise
to discover unknown personal data. Network CA and traffic are sensitive data;
normal builds and cleanup must never erase or reuse existing live CA state.
