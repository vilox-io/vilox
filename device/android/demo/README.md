# Android Demo identifiers

The original cross-platform author identifiers retain hyphens such as
`vilox-input`. The Demo declares corresponding Android resource entries using
underscores (`vilox_input`), as required by the Gradle resource merger. Direct
AAPT2 compile/link accepts hyphen entries, but the complete AGP build rejects
them before linking; the standalone AAPT probe is not build acceptance.

All named Main, Business and recycled list views use `DemoIdentity.bind`:

- The identifier's corresponding declared resource is assigned with `View.setId`.
- A standard accessibility delegate explicitly publishes the original identifier
  as `viewIdResourceName`. It uses the binding argument, never the label.
- Existing content descriptions, visible text, actions and network behavior stay
  the same. View-state saving remains disabled for these previously unnamed
  programmatic views.

New controls declare their corresponding resource in
`res/values/fixture_ids.xml` (or use an existing entry in `ids.xml`) and bind the
original identifier once. Recycled rows bind their current row identity on every
`getView` call. The declared row names cover the fixture's 12 main rows, 80 rows
in each nested column and four horizontal pages. Resource names must be unique
after replacing hyphens with underscores.

The bare identifier is an accessibility fact explicitly published by this App.
The executor still matches an ordinary third-party App's native resource ID
exactly as published, including its package-qualified form; it never derives an
ID from a content description, normalizes the ID or adds a Demo-specific alias.
