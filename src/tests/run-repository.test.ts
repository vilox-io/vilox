import test from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { writeFileSync } from 'node:fs';
import path from 'node:path';
import { temporaryWorkspace, installedSuite } from './support/workspace-fixture.js';

function createInProcess(root: string, input: string) {
  return new Promise<string>((resolve, reject) => {
    const child = spawn(process.execPath, [path.resolve('dist/tests/support/run-create-worker.js'), root, input], { stdio: ['ignore', 'pipe', 'pipe'] });
    let out = '', errors = ''; child.stdout.on('data', chunk => { out += chunk; }); child.stderr.on('data', chunk => { errors += chunk; });
    child.once('error', reject); child.once('close', code => { if (code === 0) resolve(out.trim()); else reject(Error(errors)); });
  });
}

test('concurrent run creation deduplicates the request and preserves the frozen expected case set', async t => {
  const w = temporaryWorkspace(); t.after(() => w.dispose()); const { request } = installedSuite(w, 2), input = path.join(w.root, 'request.json');
  writeFileSync(input, JSON.stringify(request));
  const ids = await Promise.all([createInProcess(w.root, input), createInProcess(w.root, input)]);
  assert.equal(ids[0], ids[1]); const run = w.runs.getRun(ids[0]!);
  assert.equal(run.expectedCases.length, 2); assert.equal(run.attempts.length, 2); assert.deepEqual(run.missingCaseIds, []);
  assert.equal(w.runs.create(request).runId, run.runId);
  assert.throws(() => w.runs.create({ ...request, mode: 'replay' }), /conflict|different/i);
});

test('device serials retain TCP and IPv6 identity while attempt activation is fenced', t => {
  const w = temporaryWorkspace(); t.after(() => w.dispose()); const { request } = installedSuite(w, 1);
  for (const [index, serial] of ['127.0.0.1:5555', '[::1]:5555'].entries()) {
    const run = w.runs.create({ ...request, requestId: 'serial-' + index, device: { ...request.device, id: serial } });
    assert.equal(run.request.device.id, serial);
    const activation = { schemaVersion: 2 as const, attemptId: run.attempts[0]!.attemptId, expectedGeneration: 0, activationId: 'activate-' + index, ownerId: 'owner' };
    const active = w.runs.activate(activation); assert.deepEqual(w.runs.activate(activation), active);
    assert.throws(() => w.runs.activate({ ...activation, activationId: 'another' }), /admitted once|active|generation|conflict/i);
    w.runs.stop(active.attemptId, active.generation);
    assert.throws(() => w.runs.activate({ ...activation, expectedGeneration: active.generation, activationId: 'restart' }), /admitted once|closed|phase|conflict/i);
  }
});
