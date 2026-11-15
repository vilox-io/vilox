// Original AI-generated case: case_d5264039f08639f720ed80c84463bc82 revision 2.
// Source SHA-256: ecae34f56db9291d69ad1fb78e11e025219a576bc016ad90a502db747f43d7c0
// Current environment adaptation; original business body and required checks are preserved.
import { test, expect, op } from '@vilox/test';
import { open } from '../lab';

test.beforeEach(async context => {
  await context.testInfo.attach('generated-case-origin', {
    contentType: 'application/json', body: JSON.stringify({"originalCaseId":"case_d5264039f08639f720ed80c84463bc82","originalRevision":2,"originalSourceSha256":"ecae34f56db9291d69ad1fb78e11e025219a576bc016ad90a502db747f43d7c0","catalogSha256":"90d1e9fb20dd3025313e511c2eb7f25d3f71f64eff0d5a9e85c26608bb88d786"}) });
  await open(context, 'home', { renderDelay: 'off' });
});

test.afterEach(async context => {
  await context.app.terminate({});
});

test("AI规划 · case_d5264039 · Login & Forms：Unicode Nickname 替换、回显与长度", {"requires":{"home-login-visible":"ui","nickname-echo":"ui","nickname-length":"ui","nickname-visible":"ui"},"platforms":["android","ios","harmony"],"runtimeKinds":["simulator","physical"],"retry":0}, async context => {
  await op("check.ui", {"expected":true,"matcher":"visible","obligationId":"home-login-visible","selector":{"id":"lab-nav-login"}});
  await context.ui.locator({"id":"lab-nav-login"}).click({"app":"dev.vilox.lab"});
  await op("check.ui", {"expected":true,"matcher":"visible","obligationId":"nickname-visible","selector":{"id":"lab-login-nickname"}});
  await context.ui.locator({"id":"lab-login-nickname"}).type("小明 👩‍💻 café", {"app":"dev.vilox.lab","replace":true});
  await op("check.ui", {"expected":"Nickname: 小明 👩‍💻 café","matcher":"text","obligationId":"nickname-echo","selector":{"id":"lab-login-nickname-echo"}});
  await op("check.ui", {"expected":"Length: 14","matcher":"text","obligationId":"nickname-length","selector":{"id":"lab-login-nickname-length"}});
});
