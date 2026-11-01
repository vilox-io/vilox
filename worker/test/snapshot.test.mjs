import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { canonicalJSON, snapshotHash } from '../dist/snapshot.js';
const golden = JSON.parse(readFileSync(new URL('./snapshot-hash.golden.json', import.meta.url), 'utf8'));
test('snapshot hash uses the shared Go/TS canonical golden fixture', () => {
  const { hash, ...contents } = golden.value;
  assert.equal(canonicalJSON(contents), golden.canonical);
  assert.equal(snapshotHash(golden.value), golden.hash);
  const reordered = Object.fromEntries(Object.entries(golden.value).reverse());
  assert.equal(snapshotHash({ ...reordered, hash: 'different claim' }), golden.hash);
});
test('canonical snapshot hashes reject unsafe numbers and invalid Unicode', () => {
  for (const value of [NaN, Infinity, 9007199254740992, '\ud800', '\udfff'])
    assert.throws(() => canonicalJSON(value));
});
