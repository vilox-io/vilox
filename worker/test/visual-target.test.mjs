import test from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import { mkdtemp, rm } from 'node:fs/promises';
import { join } from 'node:path';
import { tmpdir } from 'node:os';
import { Agent, installRuntime, runtime } from '../dist/index.js';

function target() {
  return { targetId: 'visual-original', description: 'the search field', precision: 'direct', observationId: 'obs-old', captureSeq: '1', deviceId: 'device', appContext: 'demo',
    screenshotRef: 'source', imageHash: 'a'.repeat(64), width: 360, height: 640, bounds: [20, 100, 300, 150],
    frames: [{ evidenceId: 'frame', sourceScreenshotRef: 'source', role: 'precise', sourceBounds: [0, 0, 360, 640], sourceWidth: 360, sourceHeight: 640, width: 360, height: 640 }],
    evidenceId: 'artifact', evidenceRefs: ['source', 'frame'], publicExplanation: 'field visible' };
}

async function fixture(handler) {
  const root = await mkdtemp(join(tmpdir(), 'vilox-visual-')), socket = join(root, 'engine.sock'), calls = [];
  const controller = new AbortController();
  const server = http.createServer((request, response) => {
    let body = '';
    request.on('data', chunk => body += chunk);
    request.on('end', async () => {
      const call = JSON.parse(body); calls.push(call.params);
      const value = await handler(call.params, calls);
      response.setHeader('content-type', 'application/json'); response.end(JSON.stringify(value));
    });
  });
  await new Promise(resolve => server.listen(socket, resolve));
  installRuntime({ mode: 'attempt', deviceId: "fixture-device", root, tests: [], assets: {}, currentFile: 'visual.vilox.ts', projectConfig: {},
    signal: controller.signal, fenced: false, frozen: true, token: 'test', socket, workspaceId: 'workspace', attemptId: 'attempt',
    execution: { phase: 'body', index: 0, operation: 0, pending: new Set(), rejectedOperations: [], failures: [] } });
  const pending = new Set();
  const run = action => { const job = action(); pending.add(job); void job.then(() => pending.delete(job), () => pending.delete(job)); return job; };
  const agent = new Agent({ signal: controller.signal }, run);
  return { agent, controller, calls, pending, close: async () => {
    await new Promise(resolve => server.close(resolve)); await rm(root, { recursive: true, force: true });
  } };
}

const settled = params => ({ inputId: params.inputId, operation: params.operation, settlement: 'settled_ok' });

test('perception calls declare their projection and text reading exposes facts without input', async () => {
  const reading = { readingId: 'reading', observationId: 'obs', lines: [{ text: '9007199254740993', polygon: [[0,0],[10,0],[10,10],[0,10]], confidence: 0 }] };
  const f = await fixture(call => ({ result: call.operation === 'agent.readText' ? reading : 'answer' }));
  try {
    await f.agent.query('Read the hierarchy', { type: 'string' });
    await f.agent.query('Read the picture', { type: 'string' }, { projection: 'pixels', observationId: 'original-frame' });
    const value = await f.agent.readText({ observationId: 'original-frame', bounds: [10,20,100,80] });
    assert.deepEqual(f.calls.map(call => call.operation), ['agent.query','agent.query','agent.readText']);
    assert.equal(f.calls[0].params.projection, 'tree');
    assert.equal(f.calls[1].params.projection, 'pixels');
    assert.equal(f.calls[1].params.observationId, 'original-frame');
    assert.deepEqual(f.calls[2].params, { observationId: 'original-frame', bounds: [10,20,100,80] });
    assert.equal(value.lines[0].text, '9007199254740993');
    assert.equal(value.lines[0].confidence, 0);
    assert.equal('click' in value, false); assert.equal('type' in value, false);
    assert.equal(f.calls.some(call => call.params.inputId), false);
    assert.equal(f.pending.size, 0);
  } finally { await f.close(); }
});

test('visual target read is historical and deeply immutable; delayed actions send no cached coordinates', async () => {
  const f = await fixture(call => ({ result: call.operation === 'agent.locate' ? target() : settled(call.params) }));
  try {
    const visual = await f.agent.locate('the search field', { precision: 'direct' });
    const snapshot = await visual.read();
    assert.equal(snapshot.observationId, 'obs-old');
    assert.ok(Object.isFrozen(snapshot)); assert.ok(Object.isFrozen(snapshot.frames[0].sourceBounds));
    assert.throws(() => snapshot.bounds[0] = 999, TypeError);
    assert.throws(() => snapshot.targetId = 'forged', TypeError);
    const before = f.calls.length;
    assert.equal((await visual.read()).targetId, 'visual-original'); assert.equal(f.calls.length, before);
    await visual.click(); await visual.type('hello', { replace: true });
    const actions = f.calls.filter(call => call.operation === 'agent.targetInput');
    assert.equal(actions.length, 2); assert.notEqual(actions[0].params.inputId, actions[1].params.inputId);
    for (const action of actions) {
      assert.match(action.params.inputId, /^[0-9a-f-]{36}$/);
      assert.equal(action.params.targetId, 'visual-original');
      assert.equal(action.params.bounds, undefined); assert.equal(action.params.observationId, undefined);
      assert.equal(action.params.x, undefined); assert.equal(action.params.y, undefined);
    }
    assert.equal(actions[1].params.text, 'hello'); assert.equal(actions[1].params.replace, true);
    assert.equal(f.pending.size, 0);
  } finally { await f.close(); }
});

test('author input remains original and type is one Engine composite input', async () => {
  const f = await fixture(call => ({ result: call.operation === 'agent.locate' ? target() : settled(call.params) }));
  try {
    const visual = await f.agent.locate('the search field', { precision: 'direct' });
    await visual.type('original-password');
    const action = f.calls[1];
    assert.equal(action.operation, 'agent.targetInput'); assert.equal(action.params.operation, 'type');
    assert.equal(action.params.text, 'original-password');
    assert.equal(action.params.replace, false); assert.equal(f.calls.length, 2);
  } finally { await f.close(); }
});

test('unknown visual input fences subsequent actions and is never replayed', async () => {
  const f = await fixture(call => call.operation === 'agent.locate' ? { result: target() } :
    { error: { code: 'NATIVE_EXECUTION_INTERRUPTED', data: { inputId: call.params.inputId } } });
  try {
    const visual = await f.agent.locate('the search field', { precision: 'direct' });
    await assert.rejects(visual.click(), /NATIVE_EXECUTION_INTERRUPTED/);
    await assert.rejects(visual.type('must not send'), /INPUT_FENCED/);
    assert.equal(runtime().fenced, true); assert.equal(f.calls.length, 2);
  } finally { await f.close(); }
});

test('malformed or unsettled visual facts cannot be reported as success', async () => {
  for (const state of ['settled_error', 'interrupted', 'wrong-id']) {
    const f = await fixture(call => ({ result: call.operation === 'agent.locate' ? target() :
      { ...settled(call.params), ...(state === 'wrong-id' ? { inputId: 'different' } : { settlement: state }) } }));
    try {
      const visual = await f.agent.locate('the search field', { precision: 'direct' });
      await assert.rejects(visual.click(), state === 'settled_error' ? /NATIVE_INPUT_FAILED/ : /NATIVE_EXECUTION_INTERRUPTED/);
      assert.equal(runtime().fenced, state !== 'settled_error'); assert.equal(f.calls.length, 2);
    } finally { await f.close(); }
  }
});

test('cancelled and invalid visual requests never dispatch', async () => {
  const f = await fixture(() => ({ result: target() }));
  try {
    await assert.rejects(f.agent.locate(' '), /VISUAL_DESCRIPTION_REQUIRED/);
    await assert.rejects(f.agent.locate('target', { precision: 'guess' }), /VISUAL_PRECISION_INVALID/);
    assert.equal(f.calls.length, 0);
    const visual = await f.agent.locate('the search field', { precision: 'direct' });
    await assert.rejects(visual.type(42), /VISUAL_TARGET_TEXT_INVALID/);
    f.controller.abort();
    await assert.rejects(visual.click(), /VISUAL_TARGET_CANCELLED/);
    await assert.rejects(f.agent.locate('target'), /VISUAL_TARGET_CANCELLED/);
    assert.equal(f.calls.length, 1);
  } finally { await f.close(); }
});

test('Agent.act owns one goal identity and verifies every actual child input', async () => {
  const f = await fixture(call => ({ result: { operationId: call.params.operationId, status: 'completed', stage: 'finished', code: '',
    inputs: [settled({ inputId: 'actual-child', operation: 'type' })],
    steps: [{ operationId: 'step', operation: 'type', inputRefs: ['actual-child'], evidenceRefs: [], portable: true, modelRequired: false }], evidenceRefs: [] } }));
  try {
    const result = await f.agent.act('fill the field', { inputs: { name: { text: '', replace: true } }, until: [{ selector: { id: 'name' }, condition: 'text', expected: '' }] });
    assert.equal(f.calls.length, 1); assert.equal(f.calls[0].operation, 'agent.act');
    assert.match(f.calls[0].params.operationId, /^[0-9a-f-]{36}$/);
    assert.equal(f.calls[0].params.inputId, undefined); assert.equal(f.calls[0].params.hints, undefined);
    assert.deepEqual(f.calls[0].params.inputs, { name: { text: '', replace: true } });
    assert.equal(result.inputs[0].inputId, 'actual-child');
  } finally { await f.close(); }
});
