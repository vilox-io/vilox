// Original AI-generated case: case_a60d7831bdae7233baeabdaa012186c5 revision 1.
// Source SHA-256: 43fbd4333f563632c98c833fb58566f3cc405f4fffc60323db990c2454077254
// Current environment adaptation; original required checks and business expectations are preserved.
import { test, expect, op } from '@vilox/test';
import { open } from '../lab';

test.beforeEach(async context => {
  await context.testInfo.attach('generated-case-origin', {
    contentType: 'application/json', body: JSON.stringify({"originalCaseId":"case_a60d7831bdae7233baeabdaa012186c5","originalRevision":1,"originalSourceSha256":"43fbd4333f563632c98c833fb58566f3cc405f4fffc60323db990c2454077254","catalogSha256":"90d1e9fb20dd3025313e511c2eb7f25d3f71f64eff0d5a9e85c26608bb88d786"}) });
  await open(context, 'home', { renderDelay: 'off' });
});

test.afterEach(async context => {
  await context.app.terminate({});
});

test("AI探索 · case_a60d7831 · Open Overlays, open its dialog, and confirm the dialog. Stop once Dialog: confirmed is visible.", {"requires":{"goal-check-1":"ui"},"platforms":["android","ios","harmony"],"runtimeKinds":["simulator","physical"],"retry":0}, async context => {
  await context.ui.locator({"id":"lab-nav-overlay"}).click({});
  await context.ui.locator({"id":"lab-overlay-open-dialog"}).click({});
  await context.ui.locator({"id":"lab-dialog-confirm"}).click({});
  await op("check.ui", {"expected":"Dialog: confirmed","matcher":"text","obligationId":"goal-check-1","selector":{"id":"lab-overlay-dialog-result"},"timeoutMs":10000});
});
