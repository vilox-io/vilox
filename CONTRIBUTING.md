# Contributing to Vilox

Continue the existing repository and generated contract pipeline. Read the
affected producers and consumers before changing a contract. Keep platform
adaptation, business extensions and author code at their owning layers.
Do not introduce a second runner, internal compatibility protocol, silent
fallback or automatic replay of unknown side effects.

Implementation tasks need review of the final production chain and evidence at
the agreed acceptance level. Source checks, builds, installation and actual
device/business results are separate. Follow the current user's build/test and
device scope; a test count is not a completion criterion.

~~~sh
git diff --check
~~~

## Verify device behavior

Build and install the candidate Runtime from the change under review using
the [packaging instructions](packaging/upgrade.md). Follow the
[Lab guide](lab/README.md) to run the affected cases on a simulator or emulator.
For example, run `tests/network-variants.vilox.ts` for changes to Mock behavior.
Record the Vilox revision, the Lab revision and the resulting run ID.

Use the target branch's reviewed Lab as the baseline. If you add a regression
case, show that it reproduces the bug on the previous Runtime and passes on the
candidate. Explain changes to existing expectations or fixture data and ask a
Lab maintainer to review them.

Keep third-party source references, licenses and adaptation notes. Preserve
active or referenced evidence and user assets during cleanup; obsolete generated
build copies are not product source.
