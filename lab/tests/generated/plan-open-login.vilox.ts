// Original AI-generated case: case_241e0bb7e3c518f1a984e7e3cbc9ac58 revision 1.
// Source SHA-256: b0b3efdc53067cd9d8d43e3de12d973aac345d96900753080a570f741948b9f9
// Current environment adaptation; original business body and required checks are preserved.
import { test, expect, op } from '@vilox/test';
import { open } from '../lab';

test.beforeEach(async context => {
  await context.testInfo.attach('generated-case-origin', {
    contentType: 'application/json', body: JSON.stringify({"originalCaseId":"case_241e0bb7e3c518f1a984e7e3cbc9ac58","originalRevision":1,"originalSourceSha256":"b0b3efdc53067cd9d8d43e3de12d973aac345d96900753080a570f741948b9f9","catalogSha256":"90d1e9fb20dd3025313e511c2eb7f25d3f71f64eff0d5a9e85c26608bb88d786"}) });
  await open(context, 'home', { renderDelay: 'off' });
});

test.afterEach(async context => {
  await context.app.terminate({});
});

test("AI规划 · case_241e0bb7 · Vilox Lab: Open Login & Forms", {"requires":{"login":"ui"},"platforms":["android","ios","harmony"],"runtimeKinds":["simulator","physical"],"retry":0}, async context => {
  await op("wait", {"condition":"visible","selector":{"id":"lab-nav-login"}});
  await context.ui.locator({"id":"lab-nav-login"}).click({});
  await op("check.ui", {"expected":"Login \u0026 Forms","matcher":"text","obligationId":"login","selector":{"id":"lab-screen-title"}});
});
