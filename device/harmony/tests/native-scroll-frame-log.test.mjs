import assert from 'node:assert/strict';
import { test } from 'node:test';
import { app, harness, nativeLayout } from './native-harness.mjs';

const prefix = 'VILOX_SCROLL_FRAME ';
async function logged(run) {
  const original = console.info, frames = [];
  console.info = (...values) => {
    if (typeof values[0] === 'string' && values[0].startsWith(prefix)) frames.push(JSON.parse(values[0].slice(prefix.length)));
    else original(...values);
  };
  try { return { result: await run(), frames }; } finally { console.info = original; }
}
function request(h, maxSwipes = 1) {
  return { protocolVersion: '2.0.0', sessionId: h.id(), actionId: 'frame-log-action', sequence: '1', app,
    target: { selector: { id: h.state.id } }, timeoutMs: 1000,
    action: { kind: 'scrollUntil', direction: 'up', until: { id: 'private-until' }, maxSwipes } };
}
function layout(h, revealed, duplicate = false) {
  const region = nativeLayout(h.state).children[0];
  Object.assign(region.attributes, { type: 'Column', bounds: '[20,100][380,500]' });
  const arrived = structuredClone(region);
  Object.assign(arrived.attributes, { id: 'private-until', text: 'private-text', accessibilityId: '43', hashcode: '7:43',
    bounds: revealed ? '[40,180][100,220]' : '[40,350][100,400]' });
  region.children = [arrived];
  if (duplicate) {
    const other = structuredClone(arrived); Object.assign(other.attributes, {accessibilityId:'44',hashcode:'7:44'});
    region.children.push(other);
  }
  const window = structuredClone(region);
  Object.assign(window.attributes, {id:'private-window',type:'WindowScene',accessibilityId:'77',hashcode:'7:77',bounds:'[0,0][400,300]'});
  window.children = [region]; return {attributes:{},children:[window]};
}

test('scroll logs consume the predicate frame, ancestor clip and completed SDK count without new reads', async () => {
  const h = harness(); let revealed = false;
  h.fixture.layout = () => layout(h, revealed);
  h.fixture.after = async name => { if (name === 'swipe') revealed = true; };
  const action = request(h), {result, frames} = await logged(() => h.runtime.act(action));
  assert.equal(result.failure, undefined); assert.equal(result.effect, 'applied');
  assert.equal(h.calls.filter(call => call.name === 'swipe').length, 1);
  assert.equal(h.calls.filter(call => call.name === 'layout').length, 3);
  const predicates = frames.filter(frame => frame.phase === 'predicate'), terminal = frames.at(-1);
  assert.equal(predicates.length, 2);
  assert.equal(predicates[0].decision, 'continue'); assert.equal(predicates[0].nativeVisible, true);
  assert.equal(predicates[0].clipEvaluated, true); assert.equal(predicates[0].effectiveRect, undefined);
  const satisfied = predicates.at(-1);
  assert.equal(satisfied.decision, 'satisfied'); assert.equal(satisfied.untilMatchCount, 1); assert.equal(satisfied.regionMatchCount, 1);
  assert.deepEqual(satisfied.ancestorClip, [40,180,100,220]); assert.deepEqual(satisfied.effectiveRect, satisfied.ancestorClip);
  assert.equal(satisfied.inputCount, 1); assert.equal(satisfied.inputCountBasis, 'completed_sdk_steps');
  assert.equal(satisfied.keyboardKnown, false); assert.equal(satisfied.keyboardRects, undefined);
  assert.equal(terminal.phase, 'terminal'); assert.equal(terminal.captureSeq, satisfied.captureSeq);
  assert.equal(terminal.sessionId, action.sessionId); assert.equal(terminal.sequence, action.sequence);
  assert.equal(terminal.effect, result.effect);
  const encoded = JSON.stringify(frames);
  for (const sensitive of ['private-', app, 'selector', 'nodeRef']) assert.ok(!encoded.includes(sensitive));
});

test('ambiguous and clipped-out until facts retain their failures and cannot dispatch input', async () => {
  for (const duplicate of [true, false]) {
    const h = harness(); h.fixture.layout = () => layout(h, false, duplicate);
    const {result, frames} = await logged(() => h.runtime.act(request(h, 0)));
    assert.equal(result.failure, duplicate ? 'AMBIGUOUS' : 'SCROLL_EXHAUSTED'); assert.equal(result.effect, 'not_applied');
    assert.equal(h.calls.filter(call => call.name === 'layout').length, 1); assert.deepEqual(h.mutations, []);
    assert.equal(frames[0].untilMatchCount, duplicate ? 2 : 1);
    assert.equal(frames[0].decision, duplicate ? 'error' : 'continue');
    assert.equal(frames.at(-1).failure, result.failure); assert.equal(frames.at(-1).inputCount, 0);
  }
});

test('unknown injection terminal reuses the last predicate and original-ID queries cannot log or dispatch again', async () => {
  const h = harness(); let inputs = 0;
  h.fixture.layout = () => layout(h, false);
  h.fixture.hook = async name => { if (name === 'swipe') { inputs++; throw new Error('private SDK reply lost'); } };
  const action = request(h, 2);
  const {result, frames} = await logged(async () => {
    const value = await h.runtime.act(action);
    assert.deepEqual((await h.runtime.queryAct({sessionId:h.id(),actionId:action.actionId})).result, value);
    assert.deepEqual(await h.runtime.act(action), value); return value;
  });
  assert.equal(result.effect, 'unknown'); assert.equal(result.failure, 'INJECTION_UNCONFIRMED'); assert.equal(inputs, 1);
  const terminal = frames.at(-1), predicate = frames.find(frame => frame.phase === 'predicate');
  assert.equal(frames.length, 2); assert.equal(terminal.captureSeq, predicate.captureSeq);
  assert.equal(terminal.decision, 'continue'); assert.equal(terminal.inputCount, 0); assert.equal(terminal.inputInFlight, true);
  assert.equal(terminal.effect, 'unknown'); assert.equal(terminal.failure, result.failure);
  assert.ok(!JSON.stringify(frames).includes('private'));
});
