# MTest product hardening — 2026-09-26

## Delivered source changes

- Android helper collector revision 2: clear accessibility cache once per observation on API 33+, traverse only the active window, retain window metadata without fetching every window root. Older APIs retain node refresh. Fresh root/display checks and fresh action target validation remain.
- One in-flight helper operation, a bounded reader queue, independent health command, explicit busy/phase diagnostics. Client cleanup errors no longer terminate the listener. Worker errors retain timeout/window-change classification.
- Host collection avoids stacking stream and file UIAutomator timeouts. A completed transient read may be observed once again after verified idle health; no action is replayed. Partial scope cannot prove screen-wide absence. Installation reports APK verification separately from service readiness.
- XLSX and CSV intake retains physical row/cell provenance, rich text, original status values, links, formula source/cached value, and supported anchored images. Files remain unchanged. Formula execution and network fetches are not performed. Unsupported formats (including DOCX and legacy XLS) and disguised binary text fail explicitly.
- Unsafe-magnitude JSON numbers use a validated internal transport representation across Mock intake, API/CLI ingestion, storage, traffic reads, fixture reads and model-generated fields. Normal coordinates/fractions retain numeric types. The network worker restores tagged values before JSON or protobuf encoding; tags never replace numeric wire values. Exposure identity links recognize preserved numeric IDs. Previously rounded historical artifacts cannot be reconstructed by this change.

## Actual original-input checks

These are source items, not defect counts or executed cases:

- Search CMP workbook: 127 source items including images, 2 sheets, 66 hyperlinks, 41 embedded image assets.
- Comment phase II workbook: 58 source items including images, 53 hyperlinks, 17 embedded image assets.
- Search CMP CSV: 128 nonempty rows.
- Video NA XMind: original 474 topics and 11 images retained.

The earlier exploratory note claiming these workbooks contained no embedded images was incorrect. Current parsing follows worksheet drawing relationships and anchors. Embedded requirements images are not approved visual gold baselines.

## Validation

- Type checks, independent device-kit compilation, web production build, Go network tests and diff whitespace checks passed.
- Node suite: 189 passed, 1 skipped (190 total).
- Network tests exercise real local HTTP proxy responses and protobuf int64 round-trip for 9223372036854775807, with malformed marker rejection.
- Parent inspected final collector/host, intake/source contract, numeric storage and network encoding changes. No separate independent reviewer is claimed.

## Physical Vivo evidence

Device 10AC5710QH0014Q, Bilibili tv.danmaku.bili. The user performed Vivo install confirmation and accessibility re-enabling. Device locks were acquired for installation and driver acceptance. Proxy remained :0; no account-changing actions were performed.

- Initial revision-2 semantic reads: 252 / 20 / 45 / 24 / 33 ms, 31 nodes, no screenshots. This was a lightly populated screen and is not representative of the full feed.
- Later static home feed: 847 / 585 / 576 ms, 217 nodes, no screenshots; helper idle and connected afterward.
- Moving pages: valid samples 662 / 733 / 1040 ms; consecutive swipes also produced 1508 ms single-read timeout and 3143 ms two-read timeout. Thus continuous-navigation reliability is NOT accepted yet. No business verification pass was declared.
- Final installed helper SHA256: 6c9d56bbd448c354a188cb093fa83e76a488e268857d692031a915be061c607a, verified against the local build.
- Evidence: /tmp/mtest-product-completion/helper-vivo-after.json, helper-vivo-navigation-v2.json, helper-vivo-navigation-final.json, helper-vivo-settled.json.

## Remaining product acceptance

Continuous-motion collection, full-source planning beyond a single bounded batch, complete advertising-scene recipe contracts, product-wide interaction redesign and end-to-end Bilibili Mock/exposure regressions remain open. AndroidWorld parity, iOS business acceptance, Harmony execution and 95% workflow coverage have not been established. This is a candidate build, not whole-product acceptance.

## Candidate desktop smoke check

Built `releases/product-hardening-20260926/mac-arm64/MTest.app` (arm64, development distribution without release signing). Opened that exact package with `MTEST_HOME=/tmp/mtest-product-candidate-20260926`, observed its actual native window and imported the Search CMP workbook through the file picker. The attachment appeared in the new-test form; persisted source readback confirmed 127 topics, 66 links and 41 images. Closed the isolated candidate window afterward. This smoke check did not switch the user's existing workspace to the candidate or execute a generated business plan.
