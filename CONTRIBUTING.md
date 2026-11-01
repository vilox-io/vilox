# Contributing to Vilox

Use [the product plan](docs/PRODUCT-PLAN.md) for product behavior and
[the implementation ledger](docs/IMPLEMENTATION-MATRIX.md) for work ownership,
dependencies, current evidence and acceptance. Research records preserve their
original date and limitations; they are not parallel product specifications.

Continue the existing repository and generated contract pipeline. Read the
affected producers and consumers before changing a contract. Keep platform
adaptation, business extensions and author code at their owning layers.
Do not introduce a second runner, internal compatibility protocol, silent
fallback or automatic replay of unknown side effects.

Implementation tasks need review of the final production chain and evidence at
the agreed acceptance level. Source checks, builds, installation and actual
device/business results are separate. Follow the current user's build/test and
device scope; a test count is not a completion criterion.

Update docs/requirements.json and regenerate the sole implementation ledger.
Do not append another final plan or progress document.

~~~sh
python3 scripts/coverage-matrix.py
python3 scripts/coverage-matrix.py --check --check-links
git diff --check
~~~

Keep third-party source references, licenses and adaptation notes. Preserve
active or referenced evidence and user assets during cleanup; obsolete generated
build copies are not product source.
