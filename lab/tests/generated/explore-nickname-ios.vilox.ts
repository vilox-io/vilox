// Original AI-generated case: case_d73842422fd1fbdc0e425486b74ac594 revision 1.
// Source SHA-256: 9d40a985476f1a68e55a43b32b768749c3d1729c21510d4c2951ab87e669ecdd
// Current environment adaptation; original required checks and business expectations are preserved.
import { test, expect, op } from '@vilox/test';
import { open } from '../lab';

test.beforeEach(async context => {
  await context.testInfo.attach('generated-case-origin', {
    contentType: 'application/json', body: JSON.stringify({"originalCaseId":"case_d73842422fd1fbdc0e425486b74ac594","originalRevision":1,"originalSourceSha256":"9d40a985476f1a68e55a43b32b768749c3d1729c21510d4c2951ab87e669ecdd","catalogSha256":"90d1e9fb20dd3025313e511c2eb7f25d3f71f64eff0d5a9e85c26608bb88d786"}) });
  await open(context, 'home', { renderDelay: 'off' });
});

test.afterEach(async context => {
  await context.app.terminate({});
});

test("AI探索 · case_d7384242 · 在 Vilox Lab 完成以下业务操作，顺序不能省略：从首页进入 Login & Forms，把 Nickname 填为提供的 nickname 输入，确认界面回显 Nickname: Goal 小明🙂；必要时关闭键盘，再用页面 Back 返回首页，进入 Overlays；打开对话框并按确定，然后打开底部弹层并选择 Option 2。最终页面必须同时显示 Dialog: confirmed 和 Sheet: Option 2。只能操作本 Lab，不申请系统权限，不重复无进展动作。", {"requires":{"goal-check-1":"ui","goal-check-2":"ui"},"platforms":["android","ios","harmony"],"runtimeKinds":["simulator","physical"],"retry":0}, async context => {
  await context.ui.locator({"id":"lab-nav-login"}).click({});
  await context.ui.locator({"id":"lab-login-nickname"}).type("Goal 小明🙂", {"replace":true});
  await context.ui.locator({"id":"lab-back"}).click({});
  await context.ui.locator({"id":"lab-nav-overlay"}).click({});
  await context.ui.locator({"id":"lab-overlay-open-dialog"}).click({});
  await context.ui.locator({"id":"lab-dialog-confirm"}).click({});
  await context.ui.locator({"id":"lab-overlay-open-sheet"}).click({});
  await context.ui.locator({"id":"lab-sheet-option-2"}).click({});
  await op("check.ui", {"expected":"Dialog: confirmed","matcher":"text","obligationId":"goal-check-1","selector":{"id":"lab-overlay-dialog-result"},"timeoutMs":10000});
  await op("check.ui", {"expected":"Sheet: Option 2","matcher":"text","obligationId":"goal-check-2","selector":{"id":"lab-overlay-sheet-result"},"timeoutMs":10000});
});
