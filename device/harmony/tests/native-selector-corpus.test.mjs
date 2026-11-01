import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { source } from './native-harness.mjs';

const corpus = JSON.parse(readFileSync(new URL('../../../contracts/testdata/native-selector-cases.json', import.meta.url), 'utf8'));

for (const fixture of corpus.cases) {
  test(`shared portable selector corpus: ${fixture.name}`, () => {
    const resolve = () => source.resolveNativeSelector(corpus.tree, fixture.selector, () => {});
    if (fixture.unavailable) {
      assert.throws(resolve, source.NativeSelectorUnavailable);
    } else {
      assert.deepEqual(resolve().map(node => node.nodeId), fixture.matches);
    }
  });
}

const regexCorpus = JSON.parse(readFileSync(new URL('../../../contracts/testdata/native-regex-cases.json', import.meta.url), 'utf8'));
for (const fixture of regexCorpus.cases) {
  test(`shared re2-linear regex corpus: ${fixture.name}`, () => {
    const node = { nodeId: 'text', text: fixture.text ?? '', bounds: [0, 0, 10, 10], enabled: true };
    const selector = { text: { mode: 'regex', pattern: fixture.pattern, flags: fixture.flags } };
    const resolve = () => source.resolveNativeSelector([node], selector, () => {});
    if (fixture.supported) assert.deepEqual(resolve().map(value => value.nodeId), fixture.matches ? ['text'] : []);
    else assert.throws(resolve, source.NativeSelectorUnavailable);
  });
}
