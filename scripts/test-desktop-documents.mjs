import assert from 'node:assert/strict';
import { access, mkdir, readFile, writeFile } from 'node:fs/promises';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { chromium, expect, _electron as electron } from '@playwright/test';
import { parseExactJSON, stringifyExactJSON } from '../dist/exact-json.js';
import { startServer } from '../dist/server.js';
import { patchValue } from '../dist/scenarios.js';

const repo = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const artifactRoot = path.resolve(repo, '../work/vela-enterprise-goal/desktop-documents');
const runDirectory = path.join(artifactRoot, `run-${new Date().toISOString().replaceAll(':', '-')}-${process.pid}`);
const home = path.join(runDirectory, 'home');
const reportPath = path.join(runDirectory, 'report.json');
const phases = [];
const consoleDiagnostics = [];
const pageErrors = [];
const externalRequests = [];
const variantSaveRequests = [];
const fixtureDocuments = {};
let backend, browser, page, browserExecutable, desktop;
const packagedExecutable=process.env.VELA_PACKAGED_EXECUTABLE;
let outcome = 'failed', failure;

const targetJson = '{"detail_img_layout":1,"images":["sample-a","sample-b"],"advertiser_id":9223372036854775807}';
const initialJson = '{"detail_img_layout":0,"images":["sample-a","sample-b"],"advertiser_id":9223372036854775807}';
const targetText = stringifyExactJSON(parseExactJSON(targetJson, false), 2);
const replacementJson = '{"detail_img_layout":2,"images":["replacement-a","replacement-b"],"advertiser_id":9223372036854775807}';
const replacementText = stringifyExactJSON(parseExactJSON(replacementJson, false), 2);
const initialText = stringifyExactJSON(parseExactJSON(initialJson, false), 2);
const bodyB = { document_marker: 'synthetic-document-B', images: ['only-b'] };
const bodyBText = stringifyExactJSON(bodyB, 2);
const editedBText = stringifyExactJSON({ document_marker: 'synthetic-document-B-edited', images: ['only-b'] }, 2);
const secondRuleBody = Object.fromEntries(Array.from({ length: 56 }, (_, i) => [`synthetic-long-field-${String(i).padStart(2, '0')}`, `line-${i}`]));
const secondRuleText = stringifyExactJSON(secondRuleBody, 2);
const secondRuleEditedText = stringifyExactJSON({ rule_marker: 'second-rule-edited' }, 2);
const chromiumCandidates = [
  process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE,
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  chromium.executablePath(),
  '/Applications/Chromium.app/Contents/MacOS/Chromium',
  '/opt/homebrew/bin/chromium',
  '/usr/bin/chromium',
  '/usr/bin/google-chrome',
].filter(Boolean);

async function executable() {
  for (const candidate of chromiumCandidates) {
    try { await access(candidate); return candidate; } catch { /* use the next locally installed browser */ }
  }
  throw new Error('No local Chromium/Chrome executable is available. Install nothing; set PLAYWRIGHT_CHROMIUM_EXECUTABLE to an existing local binary.');
}

async function editorText() {
  return page.locator('.lab-editor .monaco-editor .view-lines').evaluate(viewport => {
    const bounds = viewport.getBoundingClientRect();
    return [...viewport.querySelectorAll('.view-line')]
      .map(line => {
        const rect = line.getBoundingClientRect();
        return { top: rect.top, left: rect.left, bottom: rect.bottom, text: (line.textContent ?? '').replaceAll('\u00a0', ' ') };
      })
      .filter(line => line.bottom > bounds.top && line.top < bounds.bottom)
      .sort((a, b) => a.top - b.top || a.left - b.left)
      .map(line => line.text)
      .join('\n');
  });
}

async function waitForEditorText(text) {
  await expect.poll(editorText, { timeout: 15_000 }).toBe(text);
}

async function focusEditor() {
  const host = await page.locator('.lab-editor .monaco-editor').boundingBox();
  assert.ok(host, 'the Monaco editor should have a visible viewport');
  await page.mouse.click(host.x + host.width / 2, host.y + host.height / 2);
}

async function pasteEditorText(text) {
  const input = page.getByRole('textbox', { name: '响应 JSON' });
  await focusEditor();
  await page.keyboard.press(process.platform === 'darwin' ? 'Meta+A' : 'Control+A');
  await input.evaluate((element, pastedText) => {
    const clipboard = new DataTransfer();
    clipboard.setData('text/plain', pastedText);
    element.dispatchEvent(new ClipboardEvent('paste', { clipboardData: clipboard, bubbles: true, cancelable: true }));
  }, text);
  const host = await page.locator('.lab-editor .monaco-editor').boundingBox();
  assert.ok(host, 'the Monaco editor should have a visible viewport after paste');
  await page.mouse.move(host.x + host.width / 2, host.y + host.height / 2);
  await page.mouse.wheel(0, -5000);
  await waitForEditorText(text);
}

async function pasteEditorTextThenSwitchRule(text, ruleSelect) {
  const input = page.getByRole('textbox', { name: '响应 JSON' });
  await focusEditor();
  await page.keyboard.press(process.platform === 'darwin' ? 'Meta+A' : 'Control+A');
  await input.evaluate((element, pastedText) => {
    const clipboard = new DataTransfer();
    clipboard.setData('text/plain', pastedText);
    element.dispatchEvent(new ClipboardEvent('paste', { clipboardData: clipboard, bubbles: true, cancelable: true }));
  }, text);
  await waitForEditorText(text);
  await ruleSelect.selectOption('1');
  await expect(page.locator('.lab-editor .monaco-editor .view-lines')).toContainText('synthetic-long-field-00');
}

async function undoEditor() {
  await focusEditor();
  await page.keyboard.press(process.platform === 'darwin' ? 'Meta+Z' : 'Control+Z');
}

function tab(title) {
  return page.locator('.lab-tabs > button').filter({ has: page.getByLabel(`关闭 ${title}`) }).first();
}

function documentRow(title) {
  return page.locator('.lab-rule').filter({ has: page.getByText(title, { exact: true }) }).first();
}

async function noDirtyMarker(title) {
  await expect(tab(title)).not.toContainText('●');
}

async function hasDirtyMarker(title) {
  await expect(tab(title)).toContainText('●');
}

async function expectActionSettled(label) {
  await expect.poll(async () => !(await page.locator('.lab-banner').allTextContents()).some(text => text.includes(label)), { timeout: 15_000 }).toBe(true);
}

async function cursorState() {
  const cursor = page.locator('.lab-editor .monaco-editor .cursors-layer .cursor').first();
  await expect(cursor).toHaveCount(1);
  return cursor.evaluate(element => ({ top: element.style.top, left: element.style.left }));
}

async function expectDraftPayload(id, expected) {
  await expect.poll(async () => (await backend.service.call('lab.draft', { id })).payload, { timeout: 15_000 }).toEqual(expected);
}

async function waitForApiResponse(method, predicate = () => true) {
  return page.waitForResponse(response => {
    if (new URL(response.url()).pathname !== '/api/call' || response.request().method() !== 'POST') return false;
    const request = response.request().postDataJSON();
    return request.method === method && predicate(request.input ?? {});
  }, { timeout: 15_000 });
}

function deferred() {
  let resolve;
  const promise = new Promise(r => { resolve = r; });
  return { promise, resolve };
}

let delayedCall;
async function installDelayRoute() {
  await page.route('**/api/call', async route => {
    const request = route.request().postDataJSON();
    const gate = delayedCall;
    if (gate && request.method === gate.method && request.input?.id === gate.id && (!gate.match || gate.match(request.input))) {
      delayedCall = undefined;
      const response = await route.fetch();
      gate.seen.resolve();
      await gate.release.promise;
      await route.fulfill({ response });
      return;
    }
    await route.continue();
  });
}

function delayNext(method, id, match) {
  const seen = deferred(), release = deferred();
  delayedCall = { method, id, match, seen, release };
  return { seen: seen.promise, release: () => release.resolve() };
}

async function openA() {
  await documentRow('Synthetic Document A').click();
  await waitForEditorText(initialText);
}

async function openB() {
  await documentRow('Synthetic Document B').click();
  await waitForEditorText(bodyBText);
}

try {
  await mkdir(home, { recursive: true });
  if(packagedExecutable){
    const env={...process.env,VELA_HOME:home};delete env.ELECTRON_RUN_AS_NODE;
    desktop=await electron.launch({executablePath:path.resolve(packagedExecutable),env,timeout:60000});
    page=await desktop.firstWindow();
    assert.equal(await desktop.evaluate(({app})=>app.isPackaged),true);
    const connection=JSON.parse(await readFile(path.join(home,'runtime/service.json'),'utf8'));
    assert.match(connection.url,/^http:\/\/127\.0\.0\.1:\d+$/);
    backend={launchUrl:connection.url+'/#token='+connection.token,service:{call:async(method,input={})=>{
      const response=await fetch(connection.url+'/api/call',{method:'POST',headers:{Authorization:'Bearer '+connection.token,'Content-Type':'application/json'},body:JSON.stringify({method,input}),signal:AbortSignal.timeout(30000)});
      const result=await response.json();if(!response.ok)throw Error(result.error??'Packaged API failure');return result;
    }}};
    browserExecutable=path.resolve(packagedExecutable);
    await page.setViewportSize({width:1440,height:1050});
  }else backend = await startServer(home);
  const workspace = await backend.service.call('bilibili.workspace');
  const projectId = workspace.projects[0].id;
  const rule = (id, route, body) => ({ id, host: 'synthetic.local', path: route, method: 'GET', protocol: 'json', mode: 'replace', body });
  const a = await backend.service.call('lab.create', { projectId, content: {
    title: 'Synthetic Document A', folder: 'Desktop document integrity (synthetic)', tags: ['synthetic', 'ui-regression'], starred: false,
    rules: [rule('synthetic-response-a', '/synthetic/a', parseExactJSON(initialJson, false)), rule('synthetic-response-a-second', '/synthetic/a-second', secondRuleBody)], source: { kind: 'manual' },
  } });
  const b = await backend.service.call('lab.create', { projectId, content: {
    title: 'Synthetic Document B', folder: 'Desktop document integrity (synthetic)', tags: ['synthetic', 'ui-regression'], starred: false,
    rules: [rule('synthetic-response-b', '/synthetic/b', bodyB)], source: { kind: 'manual' },
  } });
  fixtureDocuments.A = { id: a.id, expectedRevision: 2, exactJson: targetJson, rules: 2 };
  fixtureDocuments.B = { id: b.id, expectedRevision: 1 };
  fixtureDocuments.syntheticVariantBasis = 'synthetic regression basis; no Bilibili business meaning asserted';

  if(!desktop){
  browserExecutable = await executable();
  browser = await chromium.launch({ headless: true, executablePath: browserExecutable, args: ['--no-first-run', '--disable-background-networking'] });
  page = await browser.newPage({ viewport: { width: 1440, height: 1050 } });
  }
  page.setDefaultTimeout(7000);
  const localOrigin = new URL(backend.launchUrl).origin;
  page.on('request', request => {
    if (new URL(request.url()).origin !== localOrigin) externalRequests.push(request.url());
    else if (request.method() === 'POST' && new URL(request.url()).pathname === '/api/call') {
      const call = request.postDataJSON();
      if (call.method === 'lab.variants' && call.input?.save === true) variantSaveRequests.push(call.input);
    }
  });
  page.on('console', message => { if (message.type() === 'error') consoleDiagnostics.push(message.text()); });
  page.on('pageerror', error => pageErrors.push(error.message));
  await installDelayRoute();
  await page.goto(backend.launchUrl, { waitUntil: 'domcontentloaded' });
  await documentRow('Synthetic Document A').waitFor({ state: 'visible', timeout: 20_000 });
  await documentRow('Synthetic Document B').waitFor({ state: 'visible' });

  await openA();
  await noDirtyMarker('Synthetic Document A');
  await openB();
  await noDirtyMarker('Synthetic Document B');
  await tab('Synthetic Document A').click();
  await waitForEditorText(initialText);
  await noDirtyMarker('Synthetic Document A');
  phases.push('unchanged A → B → A switching creates no dirty marker');

  const ruleSelect = page.locator('.lab-document-meta select[aria-label="当前规则接口"]');
  await pasteEditorTextThenSwitchRule(targetText, ruleSelect);
  await expect.poll(async () => (await backend.service.call('lab.draft', { id: a.id })).payload?.texts?.[0] ?? null, { timeout: 15_000 }).toBe(targetText);
  await ruleSelect.selectOption('0');
  await waitForEditorText(targetText);
  await pasteEditorTextThenSwitchRule(replacementText, ruleSelect);
  await expect.poll(async () => (await backend.service.call('lab.draft', { id: a.id })).payload?.texts?.[0] ?? null, { timeout: 15_000 }).toBe(replacementText);
  await page.reload({ waitUntil: 'domcontentloaded' });
  await documentRow('Synthetic Document A').waitFor({ state: 'visible', timeout: 20_000 });
  await documentRow('Synthetic Document A').click();
  await waitForEditorText(replacementText);
  await hasDirtyMarker('Synthetic Document A');
  await pasteEditorText(initialText);
  await ruleSelect.selectOption('1');
  await expectDraftPayload(a.id, null);
  await expect(page.locator('.lab-editor .monaco-editor .view-lines')).toContainText('synthetic-long-field-00');
  await ruleSelect.selectOption('0');
  await waitForEditorText(initialText);
  await noDirtyMarker('Synthetic Document A');
  assert.equal((await backend.service.call('lab.document', { id: a.id })).revision, 1, 'rapid rule switches and draft clearing must not save a new document revision');
  phases.push('rapid rule switches persist the latest exact draft, reload restores it, and UI clearing removes it');

  await pasteEditorText(targetText);
  await expect.poll(async () => (await backend.service.call('lab.draft', { id: a.id })).payload?.texts?.[0] ?? null, { timeout: 15_000 }).toBe(targetText);
  await undoEditor();
  await ruleSelect.selectOption('1');
  await expect(page.locator('.lab-editor .monaco-editor .view-lines')).toContainText('synthetic-long-field-00');
  await noDirtyMarker('Synthetic Document A');
  await expectDraftPayload(a.id, null);
  await ruleSelect.selectOption('0');
  await waitForEditorText(initialText);
  await page.locator('[aria-label="关闭 Synthetic Document A"]').click();
  await documentRow('Synthetic Document A').click();
  await waitForEditorText(initialText);
  await noDirtyMarker('Synthetic Document A');
  await page.reload({ waitUntil: 'domcontentloaded' });
  await documentRow('Synthetic Document A').waitFor({ state: 'visible', timeout: 20_000 });
  await documentRow('Synthetic Document A').click();
  await waitForEditorText(initialText);
  await noDirtyMarker('Synthetic Document A');
  assert.equal((await backend.service.call('lab.document', { id: a.id })).revision, 1, 'undo and draft clearing must not save a new revision');
  await documentRow('Synthetic Document B').click();
  await waitForEditorText(bodyBText);
  await tab('Synthetic Document A').click();
  await waitForEditorText(initialText);
  phases.push('persisted A draft is undone, rule switch cannot cancel its clear, close/reopen and reload retain saved original');

  await pasteEditorText(targetText);
  const cursorBeforeSwitch = await cursorState();
  await hasDirtyMarker('Synthetic Document A');
  await tab('Synthetic Document B').click();
  await waitForEditorText(bodyBText);
  await pasteEditorText(editedBText);
  const cursorB = await cursorState();
  await tab('Synthetic Document A').click();
  await waitForEditorText(targetText);
  await expect.poll(cursorState, { timeout: 10_000 }).toEqual(cursorBeforeSwitch);
  await undoEditor();
  await waitForEditorText(initialText);
  await noDirtyMarker('Synthetic Document A');
  await tab('Synthetic Document B').click();
  await waitForEditorText(editedBText);
  await expect.poll(cursorState, { timeout: 10_000 }).toEqual(cursorB);
  await undoEditor();
  await waitForEditorText(bodyBText);
  await noDirtyMarker('Synthetic Document B');
  await expectDraftPayload(a.id, null);
  await expectDraftPayload(b.id, null);
  phases.push('per-document Monaco undo, cursor restoration, and clean-draft state survive A → B → A');

  await tab('Synthetic Document A').click();
  await waitForEditorText(initialText);
  await ruleSelect.selectOption('1');
  await expect(page.locator('.lab-editor .monaco-editor .view-lines')).toContainText('synthetic-long-field-00');
  const editorHost = await page.locator('.lab-editor .monaco-editor').boundingBox();
  assert.ok(editorHost, 'the second-rule Monaco editor should have a visible viewport');
  await page.mouse.move(editorHost.x + editorHost.width / 2, editorHost.y + editorHost.height / 2);
  const beforeScroll = await editorText();
  await page.mouse.wheel(0, 720);
  await expect.poll(editorText, { timeout: 10_000 }).not.toBe(beforeScroll);
  const scrolledRuleText = await editorText();
  await ruleSelect.selectOption('0');
  await waitForEditorText(initialText);
  await ruleSelect.selectOption('1');
  // This long document is virtualized; compare only the actual visible viewport, not the full JSON.
  await expect.poll(editorText, { timeout: 10_000 }).toBe(scrolledRuleText);
  await pasteEditorText(secondRuleEditedText);
  const ruleDraft = await expect.poll(async () => {
    const draft = await backend.service.call('lab.draft', { id: a.id });
    return draft.payload?.texts?.[1] ?? null;
  }, { timeout: 15_000 }).toBe(secondRuleEditedText).then(async () => backend.service.call('lab.draft', { id: a.id }));
  assert.equal(ruleDraft.baseRevision, 1, 'per-rule edits remain attached to the saved base revision');
  assert.deepEqual(ruleDraft.payload.texts, [initialText, secondRuleEditedText], 'the real editor paste updates only the selected rule in the exact draft text array');
  await ruleSelect.selectOption('0');
  await waitForEditorText(initialText);
  await pasteEditorText(targetText);
  await undoEditor();
  await waitForEditorText(initialText);
  await ruleSelect.selectOption('1');
  await waitForEditorText(secondRuleEditedText);
  await undoEditor();
  const fullLongLines = secondRuleText.split('\n');
  await expect.poll(async () => {
    const lines = (await editorText()).split('\n');
    const indexes = lines.map(line => fullLongLines.indexOf(line));
    return lines.length < fullLongLines.length && indexes.every(index => index >= 0)
      && indexes.every((index, i) => i === 0 || indexes[i - 1] <= index);
  }, { timeout: 10_000 }).toBe(true);
  const restoredLongViewport = await editorText();
  const renderedLongLines = restoredLongViewport.split('\n');
  const sourceLineIndexes = renderedLongLines.map(line => fullLongLines.indexOf(line));
  assert.ok(renderedLongLines.length < fullLongLines.length, 'the scrolled editor view is only a viewport, not the complete long JSON');
  assert.deepEqual(sourceLineIndexes, [...sourceLineIndexes].sort((a, b) => a - b), 'rendered long-document lines follow source order');
  await expectDraftPayload(a.id, null);
  phases.push('per-rule undo histories and cursor/scroll view state stay isolated across rule switches');

  await ruleSelect.selectOption('0');
  await waitForEditorText(initialText);
  await pasteEditorText(targetText);
  await hasDirtyMarker('Synthetic Document A');
  const draftA = await expect.poll(async () => {
    const draft = await backend.service.call('lab.draft', { id: a.id });
    return draft.payload?.texts?.[0] ?? null;
  }, { timeout: 15_000 }).toBe(targetText).then(async () => backend.service.call('lab.draft', { id: a.id }));
  assert.equal(draftA.baseRevision, 1, 'the edited draft stays attached to A revision 1');
  assert.equal(draftA.payload.texts[0], targetText, 'the user paste must be stored byte-for-byte, including the 64-bit integer token');
  assert.equal(stringifyExactJSON(parseExactJSON(draftA.payload.texts[0], false)), targetJson, 'the exact 64-bit token survives JSON parsing and canonical serialization');
  assert.equal((await backend.service.call('lab.draft', { id: b.id })).payload, null, 'editing A must not create a draft for B');
  phases.push('native paste event produces exact user text and the 64-bit JSON draft without rounding');

  await page.locator('.lab-document-toolbar').getByRole('button', { name: '保存 ⌘S' }).click();
  await expect(page.locator('.lab-document-meta')).toContainText('v2', { timeout: 15_000 });
  await expectActionSettled('保存版本');
  const saveAlerts = await page.locator('.lab-banner.error').allTextContents();
  assert.deepEqual(saveAlerts, [], `save should succeed; UI alerts: ${saveAlerts.join(' | ')}`);
  const savedA = await backend.service.call('lab.document', { id: a.id });
  assert.equal(savedA.revision, 2, 'A edit is saved as version 2');
  assert.equal(stringifyExactJSON(savedA.rules[0].body), targetJson, 'service readback preserves the exact 64-bit JSON integer');
  assert.equal((await backend.service.call('lab.document', { id: b.id })).revision, 1, 'B remains at its original revision');
  await expectDraftPayload(a.id, null);
  phases.push('save/readback confirms A v2 exact JSON and B v1; save clears A draft payload');

  await page.getByRole('button', { name: '字段与变体' }).click();
  await page.getByRole('textbox', { name: '查找变体字段' }).fill('detail_img_layout');
  let gate = delayNext('lab.fields', a.id);
  let responseDone = waitForApiResponse('lab.fields', input => input.id === a.id);
  await page.getByRole('button', { name: '查找字段' }).click();
  await gate.seen;
  await tab('Synthetic Document B').click();
  await waitForEditorText(bodyBText);
  await expect(page.getByRole('textbox', { name: '查找变体字段' })).toHaveValue('');
  gate.release();
  await responseDone;
  await expectActionSettled('检索字段');
  await expect(page.locator('.lab-field-results button')).toHaveCount(0);
  phases.push('delayed field-search response completes after release and cannot populate B');

  await tab('Synthetic Document A').click();
  await waitForEditorText(targetText);
  await page.getByRole('textbox', { name: '查找变体字段' }).fill('detail_img_layout');
  responseDone = waitForApiResponse('lab.fields', input => input.id === a.id);
  await page.getByRole('button', { name: '查找字段' }).click();
  await responseDone;
  const fieldA = page.locator('.lab-field-results button').filter({ hasText: 'detail_img_layout' });
  await fieldA.first().waitFor({ state: 'visible' });
  await fieldA.first().click();
  await page.getByRole('textbox', { name: '字段依据' }).fill('synthetic regression basis; no Bilibili business meaning asserted');
  gate = delayNext('lab.variants', a.id, input => input.save === false);
  responseDone = waitForApiResponse('lab.variants', input => input.id === a.id && input.save === false);
  await page.getByRole('button', { name: '预览' }).click();
  await gate.seen;
  await tab('Synthetic Document B').click();
  await waitForEditorText(bodyBText);
  await expect(page.getByRole('textbox', { name: '查找变体字段' })).toHaveValue('');
  gate.release();
  await responseDone;
  await expectActionSettled('预览变体');
  await expect(page.locator('.lab-variants p')).toHaveCount(0);
  phases.push('delayed preview response completes after release and stale output remains absent on B');

  await tab('Synthetic Document A').click();
  await waitForEditorText(targetText);
  await page.getByRole('textbox', { name: '查找变体字段' }).fill('detail_img_layout');
  responseDone = waitForApiResponse('lab.fields', input => input.id === a.id);
  await page.getByRole('button', { name: '查找字段' }).click();
  await responseDone;
  const fieldForSave = page.locator('.lab-field-results button').filter({ hasText: 'detail_img_layout' }).first();
  await fieldForSave.waitFor({ state: 'visible' });
  await fieldForSave.click();
  await page.getByRole('textbox', { name: '字段依据' }).fill('synthetic regression basis; independent candidates only');
  gate = delayNext('lab.variants', a.id, input => input.save === true);
  responseDone = waitForApiResponse('lab.variants', input => input.id === a.id && input.save === true);
  await page.getByRole('button', { name: '保存独立变体' }).click();
  await gate.seen;
  const committedLibrary = await backend.service.call('lab.documents', { projectId: a.projectId });
  const committedVariants = committedLibrary.filter(document => document.title.startsWith('Synthetic Document A · '));
  assert.equal(committedVariants.length, 3, 'one committed save creates exactly the three requested variants');
  const libraryRefresh = waitForApiResponse('lab.documents', input => input.projectId === a.projectId);
  await tab('Synthetic Document B').click();
  await waitForEditorText(bodyBText);
  await expect(page.getByRole('textbox', { name: '查找变体字段' })).toHaveValue('');
  await expect(page.locator('.lab-variants p')).toHaveCount(0);
  gate.release();
  await Promise.all([responseDone, libraryRefresh]);
  await expectActionSettled('保存独立变体');
  for (const title of ['Synthetic Document A · 字段缺省', 'Synthetic Document A · 0', 'Synthetic Document A · 1']) {
    await documentRow(title).waitFor({ state: 'visible', timeout: 15_000 });
  }
  await noDirtyMarker('Synthetic Document B');
  await expect(page.locator('.lab-variants p')).toHaveCount(0);
  assert.equal(variantSaveRequests.length, 1, 'the delayed variant save is submitted once and is never replayed');
  phases.push('delayed committed variant save refreshes the same-project document library after switching to B without stale panel state');

  await documentRow('Synthetic Document A · 字段缺省').click();
  await expect(page.locator('.lab-editor .monaco-editor .view-lines')).toContainText('images');
  await noDirtyMarker('Synthetic Document A · 字段缺省');
  await expect(page.getByRole('textbox', { name: '查找变体字段' })).toHaveValue('');
  await expect(page.locator('.lab-field-results button')).toHaveCount(0);
  phases.push('opening a generated absent-field document leaves it clean and clears prior field selection/results');

  await tab('Synthetic Document A').click();
  await waitForEditorText(targetText);
  gate = delayNext('lab.history', a.id);
  responseDone = waitForApiResponse('lab.history', input => input.id === a.id);
  await page.getByRole('button', { name: '历史' }).click();
  await gate.seen;
  await tab('Synthetic Document B').click();
  await waitForEditorText(bodyBText);
  await expect(page.locator('.lab-history')).toHaveCount(0);
  gate.release();
  await responseDone;
  await expectActionSettled('读取版本');
  await expect(page.locator('.lab-history')).toHaveCount(0);
  await tab('Synthetic Document A').click();
  await waitForEditorText(targetText);
  await expect(page.locator('.lab-history')).toHaveCount(0);
  await page.getByRole('button', { name: '历史' }).click();
  await expect(page.locator('.lab-history')).toContainText('v2', { timeout: 15_000 });
  phases.push('delayed history response completes after release and remains bound to A, never B');

  const savedB = await backend.service.call('lab.document', { id: b.id });
  assert.equal(savedB.revision, 1, 'B remains at its original revision');
  await expectDraftPayload(a.id, null);
  await expectDraftPayload(b.id, null);

  await page.reload({ waitUntil: 'domcontentloaded' });
  await documentRow('Synthetic Document A').waitFor({ state: 'visible', timeout: 20_000 });
  await documentRow('Synthetic Document A').click();
  await waitForEditorText(targetText);
  await expect(page.locator('.lab-document-meta')).toContainText('v2');
  await noDirtyMarker('Synthetic Document A');
  await documentRow('Synthetic Document B').click();
  await waitForEditorText(bodyBText);
  await noDirtyMarker('Synthetic Document B');
  phases.push('reload reopens exact saved A v2 and untouched B without dirty state or stale drafts');

  assert.deepEqual(pageErrors, [], 'the browser must have zero page errors');
  assert.deepEqual(consoleDiagnostics, [], 'the browser must have zero console errors');
  assert.deepEqual(externalRequests, [], 'the isolated UI test must not contact external services');
  const pbOriginal={title:'original',count:'9223372036854775807',gateway:'keep'};
  const pbBody={...pbOriginal,title:'first'},pbEdited={...pbOriginal,title:'second'};
  const pb=await backend.service.call('lab.create',{projectId,content:{title:'Synthetic PB patch',rules:[{id:'pb',host:'fixture.invalid',path:'/fixture.View/Get',method:'POST',protocol:'grpc',mode:'pb_patch',schemaHash:'fixture-schema',requestFields:{'/aid':'42'},body:pbBody,patches:[{op:'test',path:'/title',value:'original'},{op:'replace',path:'/title',value:'first'}]}]}});
  await page.reload({waitUntil:'domcontentloaded'});
  await documentRow('Synthetic PB patch').click();
  await expect(page.locator('.lab-document-meta')).toContainText('字段补丁');
  await pasteEditorText(stringifyExactJSON(pbEdited,2));
  await page.locator('.lab-document-toolbar').getByRole('button',{name:'保存 ⌘S'}).click();
  await expect(page.locator('.lab-document-meta')).toContainText('v2');
  await expectActionSettled('保存版本');
  const pbSaved=await backend.service.call('lab.document',{id:pb.id});
  assert.deepEqual(pbSaved.rules[0].body,pbEdited);
  assert.deepEqual(patchValue(pbOriginal,pbSaved.rules[0].patches),pbEdited);
  assert.equal(pbSaved.rules[0].patches.length,4);
  await page.screenshot({path:path.join(runDirectory,'pb-patch-save.png'),fullPage:true});
  phases.push('Actual Monaco PB-body edit saved executable guarded patches matching displayed JSON; fixed request identity and exact int64 retained');
  assert.deepEqual(pageErrors,[]);assert.deepEqual(externalRequests,[]);
  outcome = 'passed';
} catch (error) {
  failure = error?.stack ?? String(error);
  try { if (page && !page.isClosed()) await page.screenshot({ path: path.join(runDirectory, 'failure.png'), fullPage: true }); } catch { /* preserve the original failure */ }
  throw error;
} finally {
  let desktopClosed;
  if(desktop){
    try{await desktop.close();desktopClosed=true;}
    catch(error){desktopClosed=false;outcome='failed';failure=[failure,'Desktop close failed: '+String(error)].filter(Boolean).join('\n');process.exitCode=1;}
  }
  const report = {
    status: outcome,
    failure,
    runDirectory,
    isolatedHome: home,
    fixture: { project: 'isolated local Bilibili workspace', syntheticOnly: true, physicalDevicesUsed: 0, externalRequests },
    documents: fixtureDocuments,
    phases,
    consoleDiagnostics,
    pageErrors,
    variantSaveRequests: variantSaveRequests.length,
    browser: browserExecutable ?? 'not started',
    packaged:!!packagedExecutable,
    desktopClosed,
  };
  await mkdir(runDirectory, { recursive: true });
  await writeFile(reportPath, JSON.stringify(report, null, 2) + '\n');
  try { if(!desktop)await page?.close(); } catch { /* no-op */ }
  try { await browser?.close(); } catch { /* no-op */ }
  try { await backend?.close(); } catch { /* no-op */ }
  console.log(`${outcome}: ${reportPath}`);
}
