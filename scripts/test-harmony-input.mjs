#!/usr/bin/env node
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { mkdir, writeFile } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import path from 'node:path';
import assert from 'node:assert/strict';

const exec = promisify(execFile);
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const device = process.argv[2];
if (!device || process.argv[3]) throw Error('Usage: node scripts/test-harmony-input.mjs HDC_SIMULATOR_ID');
const output = path.resolve(root, '../work/vela-enterprise-goal/harmony-input', `run-${Date.now()}`);
await mkdir(output, { recursive: true });
const home = path.join(output, 'home');
const session = 'input-acceptance';
const report = { device, control: 'uitest', checks: [], calls: [], closed: false, stopped: false };
async function cli(name, args) {
  const start = performance.now();
  let stdout;
  try {
    ({ stdout } = await exec(process.execPath, [path.join(root, 'dist/cli.js'), 'device', ...args, '--home', home], { cwd: root, timeout: 45000, maxBuffer: 4 * 1024 * 1024 }));
  } catch (error) {
    await writeFile(path.join(output, name + '.error.json'), JSON.stringify({ stdout: error.stdout, stderr: error.stderr, message: error.message }, null, 2));
    throw error;
  }
  const value = JSON.parse(stdout);
  await writeFile(path.join(output, name + '.json'), stdout);
  report.calls.push({ name, wallMs: performance.now() - start, status: value.status });
  assert.equal(value.status, 'completed', name);
  return value;
}
async function snapshot(name, expected) {
  const value = await cli(name, ['snapshot', '--session', session]);
  const tree = value.result.result;
  assert.equal(tree.appId, 'dev.vela.demo');
  for (const [id, text] of Object.entries(expected)) {
    const matches = tree.elements.filter(e => e.resourceId === id);
    assert.equal(matches.length, 1, id + ' unique');
    assert.equal(matches[0].textAvailable,true,id+' native text must be available');
    assert.equal(matches[0].text, text, id);
  }
  report.checks.push(name);
}
let failure;
try {
  const devices = await cli('devices', ['list']);
  const target = devices.result.find(d => d.id === device);
  assert.equal(target?.platform, 'harmony');
  assert.equal(target?.kind, 'simulator', 'Physical devices prohibited');
  assert.equal(target?.status, 'device');
  await cli('open', ['open', 'dev.vela.demo', '--device', device, '--session', session, '--launch', 'restart']);
  await snapshot('initial', { 'vela-input': '', 'vela-echo': 'Value: ', 'vela-submitted': 'Submitted: ' });
  for (const [name, text] of [['unicode', 'Vela 中文 🎯 42'], ['replace', '替换 B & 123'], ['clear', '']]) {
    await cli(name + '-fill', ['fill', '--id', 'vela-input', '--value', text, '--session', session]);
    await snapshot(name + '-readback', { 'vela-input': text, 'vela-echo': 'Value: ' + text });
    await cli(name + '-submit', ['click', '--text', 'Submit', '--session', session]);
    await snapshot(name + '-submitted', { 'vela-submitted': 'Submitted: ' + text });
  }
} catch (error) {
  failure = error;
  report.error = String(error.stack ?? error);
} finally {
  for (const [name, args, key] of [
    ['close', ['close', '--session', session], 'closed'],
    ['stop', ['daemon', 'stop'], 'stopped'],
  ]) {
    try { await cli(name, args); report[key] = true; }
    catch (error) { report[key + 'Error'] = String(error); failure ??= error; }
  }
  report.passed = !failure;
  await writeFile(path.join(output, 'report.json'), JSON.stringify(report, null, 2) + '\n');
}
console.log(JSON.stringify({ output, ...report }, null, 2));
if (failure) process.exitCode = 1;
