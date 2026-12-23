import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createRequire } from 'node:module';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { after, test } from 'node:test';

const here = path.dirname(fileURLToPath(import.meta.url));
const require = createRequire(path.resolve(here, '../../../worker/package.json'));
const { build } = require('esbuild');
const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'vilox-scroll-gesture-'));
after(() => fs.rmSync(directory, { recursive: true, force: true }));

const built = await build({
  stdin: {
    contents: `export { planScrollGesture, scrollGestureCrossesEditable } from './ScrollGesture';`,
    resolveDir: path.resolve(here, '../entry/src/main/ets/native'),
    loader: 'ts'
  },
  bundle: true,
  platform: 'node',
  format: 'esm',
  write: false,
  loader: { '.ets': 'ts' },
  resolveExtensions: ['.ets', '.ts', '.js']
});
const modulePath = path.join(directory, 'scroll-gesture.mjs');
fs.writeFileSync(modulePath, built.outputFiles[0].text);
const gesture = await import(pathToFileURL(modulePath).href);

function node(id, bounds, editable = false, children = []) {
  return { nodeId: id, id, text: '', bounds, enabled: true, visible: true, editable, children };
}

// tree-014: lab-login-scroll with nickname, punct, and bio still at the top.
const loginBox = [0, 332, 1256, 1472];
const login = node('lab-login-scroll', loginBox, false, [
  node('lab-login-nickname', [56, 332, 1200, 384], true),
  node('lab-login-punct', [56, 726, 1200, 866], true),
  node('lab-login-bio', [56, 988, 1200, 1408], true)
]);

test('the login form uses a column no editor occupies, not the gap between them', () => {
  assert.equal(gesture.scrollGestureCrossesEditable(login, [628, 1244], [628, 560]), true);
  const planned = gesture.planScrollGesture(login, loginBox, 'up');
  assert.deepEqual(planned, { from: [28, 1244], to: [28, 560], failure: '' });
  assert.equal(gesture.scrollGestureCrossesEditable(login, planned.from, planned.to), false);
});

test('a gap between full-width editors is not a scroll path', () => {
  const stacked = node('scroll', [0, 0, 400, 800], false, [
    node('upper', [0, 0, 400, 300], true),
    node('lower', [0, 500, 400, 800], true)
  ]);
  assert.deepEqual(gesture.planScrollGesture(stacked, [0, 0, 400, 800], 'up'), {
    from: [], to: [], failure: 'INPUT_GEOMETRY_UNAVAILABLE'
  });
});

test('a vertical scroll with no clear column fails instead of returning a gesture', () => {
  const covered = node('scroll', [0, 0, 400, 800], false, [
    node('field', [0, 0, 400, 800], true)
  ]);
  assert.deepEqual(gesture.planScrollGesture(covered, [0, 0, 400, 800], 'up'), {
    from: [], to: [], failure: 'INPUT_GEOMETRY_UNAVAILABLE'
  });
});

test('an unobstructed vertical scroll keeps the center span', () => {
  const clear = node('scroll', loginBox);
  assert.deepEqual(gesture.planScrollGesture(clear, loginBox, 'down'), {
    from: [628, 560], to: [628, 1244], failure: ''
  });
});

test('open space beside a full-height editor is a stable column', () => {
  const covered = node('scroll', [0, 0, 400, 800], false, [
    node('field', [100, 0, 300, 800], true)
  ]);
  assert.deepEqual(gesture.planScrollGesture(covered, [0, 0, 400, 800], 'up'), {
    from: [50, 640], to: [50, 160], failure: ''
  });
});
