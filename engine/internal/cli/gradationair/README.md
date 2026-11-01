This package implements `vilox migrate gradation-air`, an explicit one-time import. The Go binary embeds the Python converter; only this command needs Python 3.8 or newer. It uses the standard `ast` module and never imports or executes a legacy module, fixture, response rewriter, or extraction script. Ordinary Vilox execution remains TypeScript only.

```sh
vilox migrate gradation-air \
  tests/ad/Android/test_popular_Android.py \
  tests/ad/iOS/test_popular_iOS.py \
  --output ./imported
```

The output directory must be new. `--platform android|ios|harmony` supplies an explicit platform; otherwise a complete path or filename component supplies it. `--data FINAL_JSON_DIRECTORY` copies already extracted final JSON byte for byte into `data/`, with SHA-256 and candidate test names in `migration.json`. It does not run `extract_test_data.py` or turn an unbound JSON payload into a valid HTTP/gRPC Mock rule. The output must be outside that data directory.

The converter emits real SDK operations for proven mappings: Android exact text/resource-ID lookup, click, append/replace text, workspace App launch/termination, displayed/text assertions, and exactly representable JSON values. Assertions declare their required obligation IDs. A value assertion still needs a deterministic business check before the Engine can pass a run. An immediately following visibility assertion can replace a sleep with its own auto-wait; other sleeps retain an explicit diagnostic.

Identical converted operations and obligation contracts can share a registration across platforms. Other variants retain separate names. Legacy iOS accessibility names may represent an identifier or a label, so their selector candidates require review. Coordinates, XPath/UiSelector strings, OCR/templates, dynamic Python, pytest fixtures/setup, response rewriting, capture filters and business assertions also retain source, line, column and a diagnostic instead of guessed behavior.

Exit 0 means the supported conversion produced no blocking diagnostics. Exit 65 preserves the import and diagnostics while marking every affected test with `MIGRATION_REVIEW_REQUIRED` before any operation can run. Review the original semantics and implement the missing TypeScript operations/assertions before removing that gate. Missing Python is an environment error (69). Existing output is never overwritten.
