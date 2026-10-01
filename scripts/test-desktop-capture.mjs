import assert from 'node:assert/strict';
import http from 'node:http';
import {execFile, spawn} from 'node:child_process';
import {promisify} from 'node:util';
import {mkdir, writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {chromium, expect} from '@playwright/test';
import {startServer} from '../dist/server.js';
import {parseExactJSON, stringifyExactJSON} from '../dist/exact-json.js';
import {adbPath} from '../packages/device/dist/index.js';

const args = process.argv.slice(2);
assert.equal(args.length, 2, 'Usage: node scripts/test-desktop-capture.mjs --device emulator-N');
assert.equal(args[0], '--device');
const serial = args[1];
assert.match(serial, /^emulator-\d+$/, 'Physical devices are prohibited in this harness');
const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const output = path.resolve(repo, '../work/vela-enterprise-goal/desktop-capture', `run-${Date.now()}-${process.pid}`);
await mkdir(output, {recursive: true, mode: 0o700});
const adb = await adbPath(), exec = promisify(execFile);
const shell = async (...args) => (await exec(adb, ['-s', serial, 'shell', ...args], {timeout: 15000})).stdout.trim();
const reverse = async () => (await exec(adb, ['-s', serial, 'reverse', '--list'], {timeout: 15000})).stdout.trim().split('\n').filter(Boolean).sort();
const environmentKeys = ['HTTP_PROXY', 'HTTPS_PROXY', 'http_proxy', 'https_proxy', 'NO_PROXY', 'no_proxy'];
const previousEnvironment = Object.fromEntries(environmentKeys.map(key => [key, process.env[key]]));
const originalBody = '{"label":"original","id":9223372036854775807}';
const editedBody = '{"label":"mocked","id":9223372036854775807}';
const report = {device: serial, scope: 'Actual web frontend, service, Go proxy and emulator synthetic HTTP; synthetic HTTP and PB; not Bilibili business, TLS or Electron visual acceptance', phases: [], responses: [], apiMethods: [], pageErrors: [], consoleErrors: [], externalRequests: [], cleanupErrors: []};
let backend, browser, page, upstream, originalProxy, originalReverse, runId, workId, failure, heldResponse, heldRequest;
let slowStarted;
const slowArrival = new Promise(resolve => {slowStarted = resolve;});
const cleanError = error => String(error?.stack ?? error).replaceAll(backend?.token ?? 'NO_TOKEN_TO_REDACT', '[redacted]');
const phase = label => report.phases.push(label);
const call = (method, input) => backend.service.call(method, input);

function responseBody(raw, binary=false) {
  const split = raw.indexOf('\r\n\r\n');
  assert.ok(split > 0, 'complete HTTP headers required');
  const headers = raw.slice(0, split).toString('ascii'), body = raw.subarray(split + 4);
  assert.match(headers, /^HTTP\/1\.[01] 200\b/);
  if (!/transfer-encoding:\s*chunked/i.test(headers)) {
    const length = /content-length:\s*(\d+)/i.exec(headers);
    if (length) assert.equal(body.length, Number(length[1]));
    return binary?body:body.toString('utf8');
  }
  let offset = 0; const parts = [];
  while (true) {
    const end = body.indexOf('\r\n', offset); assert.ok(end >= offset);
    const lengthText = body.subarray(offset, end).toString('ascii').split(';')[0];
    assert.match(lengthText, /^[\da-f]+$/i); const length = parseInt(lengthText, 16);
    offset = end + 2;
    if (length === 0) break;
    assert.ok(offset + length + 2 <= body.length, 'truncated chunk');
    parts.push(body.subarray(offset, offset + length));
    assert.equal(body.subarray(offset + length, offset + length + 2).toString(), '\r\n');
    offset += length + 2;
  }
  return binary?Buffer.concat(parts):Buffer.concat(parts).toString('utf8');
}

async function send(pathname, expected, pb=false, aid=42) {
  const proxy = await shell('settings', 'get', 'global', 'http_proxy');
  const match = /^127\.0\.0\.1:([1-9]\d{0,4})$/.exec(proxy);
  assert.ok(match && Number(match[1]) <= 65535, 'product must install its own loopback route');
  const start = performance.now();
  const raw = await new Promise((resolve, reject) => {
    const child = spawn(adb, ['-s', serial, 'shell', 'toybox', 'nc', '-w', '5', '-W', '5', '-q', '1', '127.0.0.1', match[1]], {stdio: ['pipe', 'pipe', 'pipe']});
    const chunks = []; let bytes = 0, stderr = '', error;
    const timer = setTimeout(() => {error = Error('emulator request exceeded 10 seconds'); child.kill();}, 10000);
    child.stdout.on('data', chunk => {bytes += chunk.length; if (bytes > 2 * 1024 * 1024) {error = Error('response exceeded fixture budget'); child.kill();} else chunks.push(chunk);});
    child.stderr.on('data', chunk => {stderr = (stderr + chunk).slice(-2000);});
    child.on('error', cause => {error = cause;});
    child.stdin.on('error', cause => {error ??= cause;});
    child.on('close', code => {clearTimeout(timer); error || code !== 0 ? reject(error ?? Error(`nc exited ${code}: ${stderr}`)) : resolve(Buffer.concat(chunks));});
    // Keep adb's stdin open until the peer closes its Connection: close response.
    // Closing stdin during shell setup can discard the request on this adb build.
    if(pb){const body=Buffer.from([0,0,0,0,2,8,aid]);child.stdin.write(Buffer.concat([Buffer.from(`POST http://vela-fixture.invalid${pathname} HTTP/1.1\r\nHost: vela-fixture.invalid\r\nContent-Type: application/grpc\r\nContent-Length: ${body.length}\r\nConnection: close\r\n\r\n`),body]));}
    else child.stdin.write(`GET http://vela-fixture.invalid${pathname} HTTP/1.1\r\nHost: vela-fixture.invalid\r\nConnection: close\r\n\r\n`);
  });
  const body = responseBody(raw,pb);
  if(pb){const decoded=decodePB(body);report.responses.push({pathname,decoded,requestProcessMs:performance.now()-start});assert.deepEqual(decoded,expected);return body;}
  report.responses.push({pathname, body, requestProcessMs: performance.now() - start});
  assert.deepEqual(parseExactJSON(body, false), parseExactJSON(expected, false));
  assert.ok(body.includes('9223372036854775807'), 'wire response must retain exact integer');
  return body;
}

const pbMethod='/fixture.View/Get';
function vint(value){let n=BigInt(value);const b=[];do{let v=Number(n&127n);n>>=7n;if(n)v|=128;b.push(v);}while(n);return Buffer.from(b);}
function pbField(n,text){const b=Buffer.from(text);return Buffer.concat([vint(n*8+2),vint(b.length),b]);}
function pbMakeWire(ids){const card=id=>Buffer.concat([vint(8),vint(id),pbField(2,id===42?'target':'other'),vint(19001*8),vint(id)]);const payload=Buffer.concat([pbField(1,'original'),vint(16),vint('9223372036854775807'),pbField(3,'keep'),...ids.map(id=>pbField(4,card(id))),vint(19000*8),vint(73)]);const head=Buffer.alloc(5);head.writeUInt32BE(payload.length,1);return Buffer.concat([head,payload]);}
let pbWire=pbMakeWire([42,11]);
const pbCards=ids=>ids.map(id=>({'1':String(id),'2':id===42?'target':'other','19001':String(id)}));
const pbExpected={'1':'original','2':'9223372036854775807','3':'keep','19000':'73',cards:pbCards([42,11])};
function decodePB(wire){assert.equal(wire[0],0);assert.equal(wire.readUInt32BE(1),wire.length-5);let at=5;const result={};const read=()=>{let n=0n;for(let i=0;i<10;i++){assert.ok(at<wire.length);const b=wire[at++];n|=BigInt(b&127)<<BigInt(i*7);if(!(b&128))return n;}throw Error('invalid varint');};while(at<wire.length){const tag=read(),key=String(tag>>3n);if((tag&7n)===0n)result[key]=read().toString();else{assert.equal(tag&7n,2n);const n=Number(read());assert.ok(at+n<=wire.length);if(key==='4'){const header=Buffer.alloc(5);header.writeUInt32BE(n,1);(result.cards??=[]).push(decodePB(Buffer.concat([header,wire.subarray(at,at+n)])));}else result[key]=wire.subarray(at,at+n).toString();at+=n;}}return result;}

async function uiCall(method, action, expectedStatus = 200) {
  const pending = page.waitForResponse(response => {
    if (new URL(response.url()).pathname !== '/api/call' || response.request().method() !== 'POST') return false;
    return response.request().postDataJSON().method === method;
  }, {timeout: 30000});
  pending.catch(() => {});
  await action(); const response = await pending; const body = await response.json();
  assert.equal(response.status(), expectedStatus, `${method}: ${body.error ?? response.status()}`);
  return body;
}

try {
  assert.equal(await shell('getprop', 'ro.kernel.qemu'), '1');
  report.apiLevel = await shell('getprop', 'ro.build.version.sdk');
  originalProxy = await shell('settings', 'get', 'global', 'http_proxy');
  assert.ok(['null', ':0', ''].includes(originalProxy), 'do not interrupt an existing proxy owner');
  originalReverse = await reverse();
  upstream = http.createServer((req, res) => {
    if(req.method==='POST'&&req.url==='http://vela-fixture.invalid'+pbMethod){req.resume();res.writeHead(200,{'Content-Type':'application/grpc','Trailer':'grpc-status','Connection':'close'});res.write(pbWire);res.addTrailers({'grpc-status':'0'});res.end();return;}
    if (req.method === 'GET' && req.url === 'http://vela-fixture.invalid/slow') {heldResponse = res; slowStarted(); return;}
    if (req.method !== 'GET' || !['http://vela-fixture.invalid/capture', 'http://vela-fixture.invalid/unmatched'].includes(req.url)) {
      res.writeHead(403, {'Connection': 'close'}); res.end('isolated fixture: denied'); return;
    }
    res.writeHead(200, {'Content-Type': 'application/json', 'Content-Length': Buffer.byteLength(originalBody), 'Connection': 'close'}); res.end(originalBody);
  });
  upstream.on('connect', (_req, socket) => socket.destroy());
  await new Promise((resolve, reject) => {upstream.once('error', reject); upstream.listen(0, '127.0.0.1', resolve);});
  const upstreamUrl = `http://127.0.0.1:${upstream.address().port}`;
  for (const key of environmentKeys) process.env[key] = key.toLowerCase() === 'no_proxy' ? '127.0.0.1,localhost,::1' : upstreamUrl;
  backend = await startServer(path.join(output, 'home'));
  const workspace=await call('bilibili.workspace',{}),pbProject=workspace.projects.find(p=>p.platform==='android');assert.ok(pbProject);
  const schemaPath=path.join(output,'fixture.proto');await writeFile(schemaPath,'syntax="proto3";package fixture;message Request{int64 aid=1;}message Card{int64 id=1;string title=2;}message Response{string title=1;int64 count=2;string gateway=3;repeated Card cards=4;}service View{rpc Get(Request)returns(Response);}',{mode:0o600});
  await backend.service.store.put('projects',pbProject.id,{...pbProject,schemaPath});
  browser = await chromium.launch({headless: true, executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE ?? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', args: ['--no-proxy-server']});
  const context = await browser.newContext({viewport: {width: 1500, height: 1000}});
  await context.route('**/*', route => {
    const url = new URL(route.request().url());
    if (url.origin === backend.url || ['data:', 'blob:'].includes(url.protocol)) return route.continue();
    report.externalRequests.push(url.origin + url.pathname); return route.abort();
  });
  page = await context.newPage(); page.setDefaultTimeout(15000);
  page.on('pageerror', error => report.pageErrors.push(cleanError(error)));
  page.on('console', message => {if (message.type() === 'error') report.consoleErrors.push(message.text());});
  page.on('request', request => {if (new URL(request.url()).pathname === '/api/call') report.apiMethods.push(request.postDataJSON().method);});
  await page.goto(backend.launchUrl, {waitUntil: 'domcontentloaded'});
  await expect(page.getByLabel('测试设备').locator(`option[value="${serial}"]`)).toHaveCount(1, {timeout: 30000});
  await page.getByLabel('测试设备').selectOption(serial);
  const work = await uiCall('work.create', () => page.getByRole('button', {name: '开始现场', exact: true}).click());
  workId = work.id; runId = work.entries.find(entry => entry.kind === 'debug')?.id;
  assert.ok(workId && runId); report.workId = workId; report.runId = runId;
  await expect(page.getByRole('button', {name: '结束抓包', exact: true})).toBeVisible();
  const preview = await call('run.preview', {runId});
  assert.equal(preview.available, true); assert.equal(preview.mime, 'image/png'); assert.equal(preview.mode, 'on-demand'); assert.equal(preview.source, 'android-screencap');
  const {image: _image, ...previewMetadata} = preview; report.preview = previewMetadata;
  await expect.poll(() => page.getByAltText('当前测试设备预览').evaluateAll(images => images.some(image => image.complete && image.naturalWidth > 0)), {timeout: 15000}).toBe(true);
  phase('UI opened a real debug session, configured simulator proxy and decoded the live device PNG');
  await send('/capture', originalBody);
  const flowButton = page.locator('.lab-flows > button').filter({hasText: '/capture'}).first();
  await expect(flowButton).toBeVisible({timeout: 20000}); await flowButton.click();
  const document = await uiCall('lab.from_flow', () => page.getByRole('button', {name: '保存为规则', exact: true}).click());
  report.documentId = document.id;
  await expect(page.getByRole('textbox', {name: '响应 JSON', exact: true})).toBeVisible();
  const box = await page.locator('.lab-editor .monaco-editor').boundingBox(); assert.ok(box);
  await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
  await page.keyboard.press(process.platform === 'darwin' ? 'Meta+A' : 'Control+A');
  await page.getByRole('textbox', {name: '响应 JSON', exact: true}).evaluate((element, text) => {
    const clipboard = new DataTransfer(); clipboard.setData('text/plain', text);
    element.dispatchEvent(new ClipboardEvent('paste', {clipboardData: clipboard, bubbles: true, cancelable: true}));
  }, stringifyExactJSON(parseExactJSON(editedBody, false), 2));
  const activated = await uiCall('lab.activate', () => page.locator('.lab-document-toolbar').getByRole('button', {name: '保存并激活', exact: true}).click());
  assert.equal(activated.status, 'active'); assert.equal(activated.selections.length, 1);
  const frozen = await call('lab.document', {id: document.id, revision: activated.selections[0].revision});
  assert.deepEqual(frozen.rules[0].body, parseExactJSON(editedBody, false));
  report.activated = activated;
  phase('Captured response became a versioned document; real Monaco edit saved and activated');
  await send('/capture', editedBody); await send('/unmatched', originalBody);
  await expect.poll(async () => (await call('lab.activation', {runId})).hits, {timeout: 15000}).toBeGreaterThan(0);
  await expect(page.locator('.lab-input-state')).toContainText('已命中 · 页面待检查', {timeout: 15000});
  report.hit = await call('lab.activation', {runId});
  await page.screenshot({path: path.join(output, 'mock-hit.png'), fullPage: true});
  phase('Emulator received edited exact JSON; unrelated path stayed original; UI reported a hit without business pass');
  // Hold one real request to exercise the proxy's in-flight activation rejection.
  // This failure trigger originates on the host; response checks above/below use the emulator.
  const [hostname, port] = backend.service.sessions.get(runId).network.info.proxy.split(':');
  const held = new Promise((resolve, reject) => {
    heldRequest = http.request({hostname, port, path: 'http://vela-fixture.invalid/slow', headers: {Host: 'vela-fixture.invalid', Connection: 'close'}}, response => {response.resume(); response.on('end', resolve);});
    heldRequest.setTimeout(30000, () => heldRequest.destroy(Error('failure fixture deadline')));
    heldRequest.on('error', reject); heldRequest.end();
  });
  held.catch(() => {});
  await Promise.race([slowArrival, held.then(() => {throw Error('slow request ended before the rejection check');})]);
  const rejected = await uiCall('lab.activate', () => page.getByRole('button', {name: '停用全部 Mock', exact: true}).click(), 400);
  assert.match(rejected.error, /仍有请求未结束/);
  heldResponse.end('finished'); await held;
  await expect(page.locator('.lab-input-state')).toContainText('最近切换失败', {timeout: 15000});
  report.rejectedDisable = await call('lab.activation', {runId});
  assert.equal(report.rejectedDisable.status, 'active');
  assert.equal(report.rejectedDisable.scenarioId, activated.scenarioId);
  assert.deepEqual(report.rejectedDisable.selections, activated.selections);
  await page.reload({waitUntil: 'domcontentloaded'});
  await page.locator('.lab-recent > button').filter({hasText: work.title}).click();
  await expect(page.getByLabel('测试设备')).toHaveValue(serial, {timeout: 30000});
  await expect(page.locator('.lab-banner')).toHaveCount(0, {timeout: 30000});
  await expect.poll(() => page.getByAltText('当前测试设备预览').evaluateAll(images => images.some(image => image.complete && image.naturalWidth > 0)), {timeout: 15000}).toBe(true);
  await expect(page.locator('.lab-input-state')).toContainText('最近切换失败');
  await expect(page.locator('.lab-input-state')).toContainText('已命中 · 页面待检查');
  await expect(page.getByRole('button', {name: '停用全部 Mock', exact: true})).toBeVisible();
  await send('/capture', editedBody);
  await page.screenshot({path: path.join(output, 'rejected-disable-restored.png'), fullPage: true});
  phase('Rejected disable kept old Mock; reload recovered its exact version and separate failure message; emulator still received edited data');
  const disabled = await uiCall('lab.activate', () => page.getByRole('button', {name: '停用全部 Mock', exact: true}).click());
  assert.equal(disabled.status, 'active'); assert.deepEqual(disabled.selections, []);
  await send('/capture', originalBody);
  phase('UI disabled all rules; simulator received original response again');
  await uiCall('work.finish', () => page.getByRole('button', {name: '结束抓包', exact: true}).click());
  await expect(page.getByRole('button', {name: '开始现场', exact: true})).toBeVisible();
  assert.equal((await call('run.preview', {runId})).available, false);
  await expect(page.getByAltText('当前测试设备预览')).toHaveCount(0);
  const run = await call('run.get', {runId});
  assert.notEqual(run.run.status, 'running');
  assert.ok(run.events.some(event => event.type === 'debug_capture_started' && event.data.launchPerformed === false));
  assert.ok(!run.events.some(event => event.type === 'app_launch_requested'));
  report.finalRun = run.run;
  const traffic = await call('debug.traffic', {runId}); report.traffic = traffic.requests;
  assert.equal(traffic.requests.filter(flow => flow.url.startsWith('http://vela-fixture.invalid/')).length, 6);
  assert.equal(traffic.requests.filter(flow => flow.ruleId).length, 2);
  assert.equal(await shell('settings', 'get', 'global', 'http_proxy'), originalProxy);
  assert.deepEqual(await reverse(), originalReverse);
  assert.deepEqual(report.pageErrors, []); assert.deepEqual(report.externalRequests, []);
  assert.equal(report.consoleErrors.length, 1, 'only the deliberately rejected activation may produce an HTTP console error');
  assert.match(report.consoleErrors[0], /400/);
  report.expectedHttpRejection = {method: 'lab.activate', status: 400, error: rejected.error};
  phase('UI ended capture, retained traffic, restored proxy and removed only its reverse tunnel');
  const pbWork=await uiCall('work.create',()=>page.getByRole('button',{name:'开始现场',exact:true}).click());
  runId=pbWork.entries.find(e=>e.kind==='debug').id;report.pbRunId=runId;
  await send(pbMethod,pbExpected,true);
  await page.locator('.lab-tabs > button').filter({hasText:'实时流量'}).click();
  const pbRow=page.locator('.lab-flows > button').filter({hasText:pbMethod}).first();await expect(pbRow).toBeVisible({timeout:20000});await pbRow.click();
  await page.getByRole('button',{name:'保存为规则',exact:true}).click();
  const dialog=page.getByRole('dialog',{name:'从 PB 抓包创建规则'});await expect(dialog).toBeVisible();
  await expect(dialog.getByRole('button',{name:'保存规则',exact:true})).toBeDisabled();
  await dialog.getByLabel('匹配 /aid',{exact:true}).check();
  await dialog.getByLabel('卡片身份 /cards',{exact:true}).selectOption('/id');
  const pbEditor=dialog.getByRole('textbox',{name:'PB 响应 JSON',exact:true});await expect(pbEditor).toBeVisible();
  const pbBox=await dialog.locator('.monaco-editor').boundingBox();await page.mouse.click(pbBox.x+pbBox.width/2,pbBox.y+pbBox.height/2);await page.keyboard.press(process.platform==='darwin'?'Meta+A':'Control+A');
  await pbEditor.evaluate((el,text)=>{const clipboard=new DataTransfer();clipboard.setData('text/plain',text);el.dispatchEvent(new ClipboardEvent('paste',{clipboardData:clipboard,bubbles:true,cancelable:true}));},JSON.stringify({title:'edited',count:'9223372036854775807',gateway:'keep',cards:[{id:'42',title:'card edited'},{id:'11',title:'other'}]},null,2));
  await page.screenshot({path:path.join(output,'pb-capture-form.png'),fullPage:true});
  const pbDocument=await uiCall('lab.from_flow',()=>dialog.getByRole('button',{name:'保存规则',exact:true}).click());
  assert.equal(pbDocument.rules[0].mode,'pb_patch');assert.deepEqual(pbDocument.rules[0].requestFields,{'/aid':'42'});assert.equal(pbDocument.rules[0].patches.length,4);assert.equal(pbDocument.rules[0].patches.filter(p=>p.selector?.equals==='42').length,2);
  pbWire=pbMakeWire([11,42]);pbExpected.cards=pbCards([11,42]);
  await expect(dialog).toHaveCount(0);await expect(page.locator('.lab-document-meta')).toContainText('字段补丁');
  await uiCall('lab.activate',()=>page.locator('.lab-document-toolbar').getByRole('button',{name:'保存并激活',exact:true}).click());
  await send(pbMethod,{...pbExpected,'1':'edited',cards:pbCards([11,42]).map(card=>card['1']==='42'?{...card,'2':'card edited'}:card)},true);assert.deepEqual(await send(pbMethod,pbExpected,true,43),pbWire);
  await expect(page.locator('.lab-input-state')).toContainText('已命中',{timeout:15000});
  await page.screenshot({path:path.join(output,'pb-capture-hit.png'),fullPage:true});
  phase('Actual PB capture form selected request aid and card id; after upstream reorder, emulator wire changed only the selected card while preserving unknown/int64/gateway; different aid stayed byte-identical');
  await uiCall('work.finish',()=>page.getByRole('button',{name:'结束抓包',exact:true}).click());
  assert.equal(await shell('settings','get','global','http_proxy'),originalProxy);assert.deepEqual(await reverse(),originalReverse);assert.deepEqual(report.pageErrors,[]);assert.deepEqual(report.externalRequests,[]);assert.equal(report.consoleErrors.length,1);
  report.passed = true;
} catch (error) {
  failure = cleanError(error); report.passed = false;
  try {await page?.screenshot({path: path.join(output, 'failure.png'), fullPage: true});} catch {}
} finally {
  heldResponse?.end(); heldRequest?.destroy();
  for (const [name, close] of [['browser', () => browser?.close()], ['backend', () => backend?.close()], ['upstream', async () => {if (upstream?.listening) {upstream.closeAllConnections(); await new Promise((resolve, reject) => upstream.close(error => error ? reject(error) : resolve()));}}]]) {
    try {await close();} catch (error) {report.cleanupErrors.push(`${name}: ${cleanError(error)}`);}
  }
  for (const key of environmentKeys) if (previousEnvironment[key] === undefined) delete process.env[key]; else process.env[key] = previousEnvironment[key];
  if (originalReverse !== undefined) {
    try {report.finalProxy = await shell('settings', 'get', 'global', 'http_proxy'); report.finalReverse = await reverse(); assert.equal(report.finalProxy, originalProxy); assert.deepEqual(report.finalReverse, originalReverse);} catch (error) {report.cleanupErrors.push(cleanError(error));}
  }
  report.failure = failure; report.cleanupPassed = report.cleanupErrors.length === 0;
  if (!report.cleanupPassed) report.passed = false;
  await writeFile(path.join(output, 'report.json'), JSON.stringify(report, null, 2) + '\n', {mode: 0o600});
  console.log(JSON.stringify({passed: report.passed, phases: report.phases, failure, cleanupErrors: report.cleanupErrors, report: path.join(output, 'report.json')}));
  if (!report.passed) process.exitCode = 1;
}
