// Original AI-generated case: case_6403e8e3d5639ad17536b6cae64c8004 revision 2.
// Source SHA-256: d7723bd4505a57b3dbd2767bf70c45aebb428d8b0e47e14b2f4584ce53c94f0b
// Current environment adaptation; original required checks and business expectations are preserved.
import { test, expect, op } from '@vilox/test';
import { open } from '../lab';

test.beforeEach(async context => {
  await context.testInfo.attach('generated-case-origin', {
    contentType: 'application/json', body: JSON.stringify({"originalCaseId":"case_6403e8e3d5639ad17536b6cae64c8004","originalRevision":2,"originalSourceSha256":"d7723bd4505a57b3dbd2767bf70c45aebb428d8b0e47e14b2f4584ce53c94f0b","catalogSha256":"90d1e9fb20dd3025313e511c2eb7f25d3f71f64eff0d5a9e85c26608bb88d786"}) });
  await open(context, 'home', { renderDelay: 'off' });
});

test.afterEach(async context => {
  await context.app.terminate({});
});

test("AI探索 · case_6403e8e3 · 在 Vilox Lab 完成以下业务操作，顺序不能省略：从首页进入 Login & Forms，把 Nickname 填为提供的 nickname 输入，确认界面回显 Nickname: Goal 小明🙂；必要时关闭键盘，再用页面 Back 返回首页，进入 Overlays；打开对话框并按确定，然后打开底部弹层并选择 Option 2。最终页面必须同时显示 Dialog: confirmed 和 Sheet: Option 2。只能操作本 Lab，不申请系统权限，不重复无进展动作。", {"platforms":["android","ios","harmony"],"requires":{"goal-check-1":"ui","goal-check-2":"ui","nickname":"ui"},"retry":0,"runtimeKinds":["simulator","physical"],"timeoutMs":180000}, async context => {
  await context.ui.locator({"id":"lab-nav-login"}).click({});
  await context.ui.locator({"id":"lab-login-nickname"}).type("Goal 小明🙂", {"replace":true});
  await expect(context.ui.locator({ id: "lab-login-nickname-echo" }), "nickname").toHaveText("Nickname: Goal 小明🙂");
  await context.ui.locator({"id":"lab-back"}).click({});
  await context.ui.locator({"id":"lab-nav-overlay"}).click({});
  await context.ui.locator({"id":"lab-overlay-open-dialog"}).click({});
  await context.ui.locator({"id":"lab-dialog-confirm"}).click({});
  await context.ui.locator({"id":"lab-overlay-open-sheet"}).click({});
  await context.ui.locator({"id":"lab-sheet-option-2"}).click({});
  await op("check.ui", {"expected":"Dialog: confirmed","matcher":"text","obligationId":"goal-check-1","selector":{"id":"lab-overlay-dialog-result"},"timeoutMs":10000});
  await op("check.ui", {"expected":"Sheet: Option 2","matcher":"text","obligationId":"goal-check-2","selector":{"id":"lab-overlay-sheet-result"},"timeoutMs":10000});
});
