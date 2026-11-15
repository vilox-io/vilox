// Original AI-generated case: case_adc6826486cdbbb05b1a554ed5fb9081 revision 1.
// Source SHA-256: bc8a7f85e050a3d452ccdef2766baf5e5caf67c9eb81c4c6e52292cb10a98083
// Current environment adaptation; original business body and required checks are preserved.
import { test, expect, op } from '@vilox/test';
import { open } from '../lab';

test.beforeEach(async context => {
  await context.testInfo.attach('generated-case-origin', {
    contentType: 'application/json', body: JSON.stringify({"originalCaseId":"case_adc6826486cdbbb05b1a554ed5fb9081","originalRevision":1,"originalSourceSha256":"bc8a7f85e050a3d452ccdef2766baf5e5caf67c9eb81c4c6e52292cb10a98083","catalogSha256":"90d1e9fb20dd3025313e511c2eb7f25d3f71f64eff0d5a9e85c26608bb88d786"}) });
  await open(context, 'home', { renderDelay: 'off' });
});

test.afterEach(async context => {
  await context.app.terminate({});
});

test("AI规划 · case_adc68264 · 跨平台模拟器：业务确认对话框处理后继续", {"platforms":["android","ios","harmony"],"requires":{"continued":{"required":true,"source":"ui"}},"runtimeKinds":["simulator","physical"],"retry":0}, async context => {
  await context.ui.locator({"id":"lab-nav-overlay"}).click({"app":"dev.vilox.lab"});
  await context.ui.locator({"id":"lab-overlay-open-dialog"}).click({"app":"dev.vilox.lab"});
  await context.ui.handleInterruption({"blocker":{"id":"lab-dialog"},"blocking":true,"id":"confirm-business-dialog","policy":{"kind":"tap-once","target":{"id":"lab-dialog-confirm"}},"source":{"app":"dev.vilox.lab","kind":"app"}});
  await op("check.ui", {"expected":"Dialog: confirmed","matcher":"text","obligationId":"continued","selector":{"id":"lab-overlay-dialog-result"}});
});
