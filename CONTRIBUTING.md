# Contributing to Vilox

By participating in this project, you agree to follow the
[Code of Conduct](CODE_OF_CONDUCT.md).

Report a bug with the Vilox version, device platform, expected behavior, and
minimal steps to reproduce it. For a proposed feature, describe the mobile
workflow it would support. See the [security policy](SECURITY.md) for vulnerability reporting.

## Local checks

With Go 1.26, Node 24, and Python 3.12 or newer, run these commands from the
repository root.

```sh
make engine worker studio
make check
git diff --check
```

After changing the contract schema or device executor source, run
`python3 contracts/generate.py`, then `python3 contracts/generate.py --check`.
Check the affected contract producers and consumers in the same change.

## Verify device behavior

Build and install the candidate Runtime from the change under review using
the [packaging instructions](packaging/upgrade.md). Follow the
[Lab guide](lab/README.md) to run the affected cases on a simulator or emulator.
For example, run `tests/network-variants.vilox.ts` for changes to Mock behavior.
Record the Vilox revision, device platform, and resulting run ID. Report
source checks, package builds, installation, and device runs individually.

Use the target branch's reviewed Lab as the baseline. If you add a regression
case, show that it reproduces the bug on the previous Runtime and passes on the
candidate. Explain changes to existing expectations or fixture data and ask a
Lab maintainer to review them.

Keep third-party source references, licenses, and adaptation notes with the
affected code. Use sanitized reproductions when sharing logs or run evidence.

## Releasing

Releases are tag driven: pushing a `vX.Y.Z` tag builds, signs, and publishes a
GitHub release from CI, with no manual upload. Maintainers should follow
[Releasing Vilox](docs/releasing.md) for the version bump, the matching
`engine/vX.Y.Z` module tag, and the release runner prerequisites.
