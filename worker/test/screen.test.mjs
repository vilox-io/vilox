import test from 'node:test';
import assert from 'node:assert/strict';
import { Screen } from '../dist/screen.js';

const config = { languages: ['en-US'], revision: 3, recognitionLevel: 'accurate', languageCorrection: false, minimumTextHeight: 0 };
function capture(texts, sequence = 1) {
  return { resultId: `result-${sequence}`, observationId: `obs-${sequence}`, captureSeq: String(sequence), deviceId: 'd', appContext: 'demo',
    screenshotRef: `screenshot-${sequence}`, evidenceId: `ocr-${sequence}`, source: 'apple-vision', imageHash: 'a'.repeat(64), width: 700, height: 400, config,
    lines: texts.map((text, index) => ({ text, confidence: 0.9, bounds: [10, 10 + index * 40, 200, 40 + index * 40] })) };
}
const run = (operation) => operation();

test('same-frame conditions cannot combine facts from separate captures', async () => {
  let reads = 0;
  const frames = [capture(['Search'], 1), capture(['Complete'], 2), capture(['Search', 'Complete'], 3)];
  const screen = new Screen(async (operation, params) => {
    assert.equal(operation, 'screen.read'); assert.deepEqual(params.config, config);
    return frames[reads++];
  }, async () => { throw Error('unexpected input'); }, run, new AbortController().signal);
  const result = await screen.waitFor([{ text: 'Search' }, { text: 'Complete' }, { text: 'Error', present: false }], { config, intervalMs: 25, timeoutMs: 1000 });
  assert.equal(reads, 3);
  assert.equal(result.observationId, 'obs-3');
});

test('OCR click uses only the selected capture and never retries uncertain input', async () => {
  const inputs = [];
  const screen = new Screen(async () => capture(['Search']), async (...input) => {
    inputs.push(input); throw Object.assign(Error('NATIVE_EXECUTION_INTERRUPTED'), { code: 'NATIVE_EXECUTION_INTERRUPTED' });
  }, run, new AbortController().signal);
  await assert.rejects(screen.text('Search').click(), /NATIVE_EXECUTION_INTERRUPTED/);
  assert.deepEqual(inputs, [['tap', { x: 105, y: 25, observationId: 'obs-1' }]]);
});

test('confidence and region are explicit and ambiguous OCR cannot click', async () => {
  let inputs = 0;
  const frame = capture(['Search', 'Search']);
  frame.lines[1].confidence = 0.5;
  const screen = new Screen(async () => frame, async () => { inputs++; }, run, new AbortController().signal);
  assert.equal(await screen.text('Search').count(), 1);
  assert.equal(await screen.text('Search', { minConfidence: 0.3, region: [0, 45, 700, 400] }).count(), 1);
  await assert.rejects(screen.text('Search', { minConfidence: 0.3 }).click(), /SCREEN_TEXT_AMBIGUOUS/);
  assert.equal(inputs, 0);
  assert.throws(() => screen.text('Search', { minConfidence: 2 }), /CONFIDENCE_INVALID/);
  assert.throws(() => screen.text('Search', { region: [5, 0, 3, 10] }), /REGION_INVALID/);
});

test('stateful regex and low-confidence lines do not invent presence', async () => {
  const re = /Search/g;
  re.lastIndex = 3;
  const screen = new Screen(async () => capture(['Search', 'Search']), async () => {}, run, new AbortController().signal);
  assert.equal(await screen.text(re).count(), 2);
  assert.equal(re.lastIndex, 3);
});

test('cancelled and invalid capture results cannot reach input', async () => {
  const controller = new AbortController();
  let inputs = 0;
  const screen = new Screen(async () => { controller.abort(); return capture(['Search']); }, async () => { inputs++; }, run, controller.signal);
  await assert.rejects(screen.text('Search').click(), /SCREEN_TEXT_CANCELLED/);
  assert.equal(inputs, 0);
  const invalid = capture(['Search']);
  invalid.lines[0].bounds = [0, 0, 999, 5];
  const corrupt = new Screen(async () => invalid, async () => { inputs++; }, run, new AbortController().signal);
  await assert.rejects(corrupt.texts(), /SCREEN_TEXT_RESULT_INVALID/);
  assert.equal(inputs, 0);
});
