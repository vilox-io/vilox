// Original AI-generated case: case_1d156403763bc83105120878d3080300 revision 3.
// Source SHA-256: 39cc1544405793a142c6d58b373a10c38fa813a5d3f98a76e82aae2324ed4a19
// Current environment adaptation; original required checks and business expectations are preserved.
import { test, expect, op, runtime, type TestContext } from '@vilox/test';
import { deviceBackendURL, open, type LabPreparation } from '../lab';
import { createAccount, removeAccount } from '../accounts';

let runId: string;
let accountCreated = false;
let productsMock: Awaited<ReturnType<TestContext['net']['mock']>> | undefined;
// open() validates this frozen preparation and the live server instance first.
const controlOrigin = () => (runtime().projectConfig!.labPreparation as LabPreparation).hostOrigin;
const requestHost = (context: TestContext) => new URL(deviceBackendURL(context, '/')).hostname;

test.beforeEach(async context => {
  await context.testInfo.attach('generated-case-origin', {
    contentType: 'application/json', body: JSON.stringify({"originalCaseId":"case_1d156403763bc83105120878d3080300","originalRevision":3,"originalSourceSha256":"39cc1544405793a142c6d58b373a10c38fa813a5d3f98a76e82aae2324ed4a19","catalogSha256":"90d1e9fb20dd3025313e511c2eb7f25d3f71f64eff0d5a9e85c26608bb88d786"}) });
  accountCreated = false;
  runId = await open(context, 'home', { renderDelay: 'off', network: true });
  await createAccount(context, runId, { username: 'r38-user', password: 'vilox123', displayName: '探索用户', tier: 'basic' });
  accountCreated = true;
  productsMock = await context.net.mock([{"action":"mock","body":"{\"products\":[{\"id\":\"p03\",\"name\":\"R38 Product 3\",\"priceCents\":1190}]}","headers":{"Content-Type":["application/json"]},"id":"r38-products","method":"GET","path":"/api/products","status":200,"host":requestHost(context)}]);
});

test.afterEach(async context => {
  await context.app.terminate({});
  if (accountCreated) await removeAccount(context, runId, 'r38-user');
});

test.afterEach(async () => {
  if (productsMock) await productsMock.stop();
});

test("AI探索 · case_1d156403 · 登录后完成商城流程：从首页进入 Login & Forms，使用 username/password 输入登录并确认 Welcome, r38-user；返回首页进入 Shop，选择 p03，加入购物车两件、下单，然后打开我的订单，确认 O-0001 · ¥23.80。只做该目标导航，前置和清理由执行上下文负责。", {"network":{"environment":{}},"platforms":["android","ios","harmony"],"requires":{"welcome":"ui","backendOrders":"backend","goal-check-1":"ui","loginTraffic":{"source":"network","sourceStrength":"route-only"},"productsMock":{"source":"network","sourceStrength":"route-only"}},"retry":0,"runtimeKinds":["simulator","physical"],"timeoutMs":240000}, async context => {
  await context.ui.locator({"id":"lab-nav-login"}).click({});
  await context.ui.locator({"id":"lab-login-username"}).type("r38-user", {"replace":true});
  await context.ui.locator({"id":"lab-login-password"}).type("vilox123", {"replace":true});
  const loginForm = context.ui.locator({ id: "lab-login-scroll" });
  await context.ui.locator({"id":"lab-login-submit"}).scrollIntoViewIfNeeded({ container: loginForm });
  await context.ui.locator({"id":"lab-login-submit"}).click({});
  const welcome = context.ui.locator({ id: "lab-login-result" });
  await welcome.scrollIntoViewIfNeeded({ container: loginForm });
  await expect(welcome, "welcome").toHaveText("Welcome, r38-user");
  await context.ui.locator({"id":"lab-back"}).click({});
  await context.ui.locator({"id":"lab-nav-shop"}).click({});
  await context.ui.locator({"id":"lab-product-p03"}).click({});
  await context.ui.locator({"id":"lab-detail-add"}).click({});
  await context.ui.locator({"id":"lab-detail-add"}).click({});
  await context.ui.locator({"id":"lab-cart-open"}).click({});
  await context.ui.locator({"id":"lab-cart-checkout"}).click({});
  await context.ui.locator({"id":"lab-back"}).click({});
  await context.ui.locator({"id":"lab-orders-open"}).click({});
  await op("check.ui", {"expected":"O-0001 · ¥23.80","matcher":"text","obligationId":"goal-check-1","selector":{"id":"lab-order-O-0001"},"timeoutMs":10000});
  await expect(context.net.request({"headers":{"X-Lab-Run":runId},"host":requestHost(context),"method":"POST","path":"/api/login"}), "loginTraffic").toHaveBeenCalled({"timeoutMs":10000});
  await op("check.network", {"obligationId":"productsMock","rule":"r38-products","sourceStrength":"route-only","timeoutMs":10000});
  await op("check.backend", {"expected":{"orders":[{"id":"O-0001","items":[{"productId":"p03","qty":2}],"totalCents":2380}]},"obligationId":"backendOrders","origin":controlOrigin(),"path":"/qa/orders?run="+encodeURIComponent(runId)});
});
