# Desktop mock-document integrity — final focused repair

**Scope:** retain the existing desktop mock-document repairs and fix the confirmed autosave loss when a dirty document rerender cancels its debounce timer. This is local browser acceptance against a temporary backend, not Electron or live-service acceptance.

## Repair

Draft scheduling now compares each dirty document's revision and payload with the last successfully acknowledged draft, rather than treating a previous React render as evidence that a write persisted. The serialized per-document queue checks that same acknowledged fingerprint immediately before issuing the API call, avoiding duplicate writes when equal payloads were queued. Acknowledgements are recorded only after API success. The existing pending-clear ordering, clear acknowledgement, and protection against reopening before a clear is confirmed remain in place.

The regression exercises the actual Monaco paste pipeline: it pastes draft A and immediately switches rules without waiting for autosave, checks the service's actual `texts[0]`, edits again and rapidly switches to verify the newer payload replaces the old one, reloads and verifies restoration, then clears through the UI. The previous 12 phases remain in the suite; the focused regression adds a 13th phase.

## Final validation

All requested checks passed, sequentially:

- `npm run check`
- `npm run build:web` (Vite completed successfully and emitted its non-failing large-chunk advisory for Monaco bundles.)
- `node scripts/test-desktop-documents.mjs`
- `node --check scripts/test-desktop-documents.mjs`
- `git diff --check`

The browser regression passed all 13 phases using locally installed Chrome and a fresh temporary backend home. Its report records:

- zero browser console errors and zero page errors (no Monaco diagnostic allowlist);
- zero external requests and zero physical-device use;
- one variant-save request, confirming the delayed save was not replayed;
- exact preservation of `9223372036854775807` through draft and saved-document readback;
- all 12 prior switching, draft, undo, rule-isolation, delayed-request, variant, history, and reload phases, plus the new rapid-switch draft regression.

Run report and isolated data:

- `../work/vela-enterprise-goal/desktop-documents/run-2026-09-28T20-32-23.723Z-6504/report.json`
- `../work/vela-enterprise-goal/desktop-documents/run-2026-09-28T20-32-23.723Z-6504/home/`

`npm run build:web` regenerated `web-dist/` for the browser run.

## Acceptance limits

No Electron window, physical/native device, live service, or external request was used. The fixtures are synthetic and establish editor/backend state integrity only; the synthetic variant basis makes no claim about Bilibili business semantics. Manual Electron acceptance and real product/device behavior remain unverified.
