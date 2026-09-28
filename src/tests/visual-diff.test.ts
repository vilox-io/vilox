import test from 'node:test';
import assert from 'node:assert/strict';
import { deflateSync, crc32 } from 'node:zlib';
import { mkdtemp } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { comparePixels, saveVisualDifference } from '../visual-diff.js';
import { Store } from '../store.js';
import type { Observation } from '../contracts.js';

function png(width: number, height: number, altered = false): Buffer {
  function chunk(name: string, bytes: Buffer) {
    const type = Buffer.from(name), length = Buffer.alloc(4), sum = Buffer.alloc(4);
    length.writeUInt32BE(bytes.length); sum.writeUInt32BE(crc32(Buffer.concat([type, bytes])));
    return Buffer.concat([length, type, bytes, sum]);
  }
  const header = Buffer.alloc(13); header.writeUInt32BE(width); header.writeUInt32BE(height, 4); header[8] = 8; header[9] = 6;
  const raw = Buffer.alloc((width * 4 + 1) * height, 255);
  for (let y = 0; y < height; y++) {
    raw[y * (width * 4 + 1)] = 0;
    if (altered && y >= 10 && y < 20) for (let x = 12; x < 18; x++) { const offset = y * (width * 4 + 1) + 1 + x * 4; raw[offset] = 0; raw[offset + 1] = 0; raw[offset + 2] = 0; }
  }
  return Buffer.concat([Buffer.from([137,80,78,71,13,10,26,10]), chunk('IHDR', header), chunk('IDAT', deflateSync(raw)), chunk('IEND', Buffer.alloc(0))]);
}

test('small but real UI change is localized rather than hidden by whole-screen threshold', async () => {
  const obs: Observation = { id: 'obs', deviceId: 'test', at: 'now', width: 80, height: 100, appId: 'tv.danmaku.bili', tree: '', elements: [{ id: 'button', text: '下载', description: '', className: 'Button', resourceId: 'download', clickable: true, bounds: [10, 8, 25, 24] }] };
  const { result, diff } = await comparePixels(png(80, 100), png(80, 100, true), obs);
  assert.equal(result.status, 'changed'); assert.ok(diff); assert.equal(result.differentPixels, 60);
  assert.ok(result.regions.some(r => r.left <= 12 && r.right >= 17 && r.candidates.some(c => c.id === 'button')));
  assert.equal('verdict' in result, false);
});
test('dimension mismatch is not silently resized and identical images do not imply business success', async () => {
  assert.equal((await comparePixels(png(10, 10), png(11, 10))).result.status, 'not_comparable');
  const result = (await comparePixels(png(10, 10), png(10, 10))).result;
  assert.equal(result.status, 'identical'); assert.match(result.reason, /不代表/);
  await assert.rejects(comparePixels(Buffer.from('bad'), png(10, 10)), /PNG/);
});
test('same evidence pair reuses immutable local diff artifacts without rejudging a requirement', async () => {
  const store = new Store(await mkdtemp(path.join(os.tmpdir(), 'mtest-image-'))); await store.init();
  const a = await saveVisualDifference(store, 'run', png(50, 50), png(50, 50, true));
  const b = await saveVisualDifference(store, 'run', png(50, 50), png(50, 50, true));
  assert.deepEqual(a, b); assert.equal((await store.events('run')).filter(e => e.type === 'visual_difference').length, 1);
});
