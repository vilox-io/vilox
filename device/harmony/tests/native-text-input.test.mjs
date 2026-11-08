import assert from 'node:assert/strict';
import { test } from 'node:test';
import { harness, deferred } from './native-harness.mjs';

const isPaste = call => call.name === 'triggerCombineKeys' && call.args[1] === 2038;

test('already focused editor is revalidated and edited without a second focus click', async () => {
 const h = harness(); h.state.focused = true; h.state.text = 'before';
 const result = await h.type('after');
 assert.equal(result.status, 'completed'); assert.equal(h.state.text, 'after');
 assert.deepEqual(h.mutations, ['clipboard.setData', 'triggerCombineKeys', 'triggerKey', 'triggerCombineKeys']);
});
test('a focused editor that loses focus after admission receives no input', async () => {
 const h = harness(); h.state.focused = true;
 const observed = await h.observe(); let changed = false;
 h.fixture.after = async name => { if (name === 'layout' && !changed) { changed = true; h.state.focused = false; } };
 const result = await h.runtime.execute(h.command('type', {selector: {nodeId: observed.tree[0].nodeId}, text: 'new', replace: true}, observed));
 assert.equal(result.status, 'rejected'); assert.deepEqual(h.mutations, []); assert.equal(h.state.text, '');
});
test('a replaced focused editor is rejected before any action', async () => {
 const h = harness(); h.state.focused = true;
 const observed = await h.observe(); h.state.hash = '7:replacement';
 const result = await h.runtime.execute(h.command('type', {selector: {nodeId: observed.tree[0].nodeId}, text: 'new', replace: true}, observed));
 assert.equal(result.status, 'rejected'); assert.deepEqual(h.mutations, []);
});
test('a focused editor with changed guarded facts reports that check before any input', async () => {
 const h = harness(); h.state.focused = true; h.state.text = 'before';
 const observed = await h.observe(); h.state.text = 'changed';
 const result = await h.runtime.execute(h.command('type', {selector: {nodeId: observed.tree[0].nodeId}, text: 'new', replace: true}, observed));
 assert.equal(result.status, 'rejected'); assert.deepEqual(h.mutations, []);
 assert.match(result.code, /failedCheck=target_facts/);
});
test('a selector that permits focus changes refocuses when the current editor lost focus', async () => {
 const h = harness(); h.state.focused = true;
 const observed = await h.observe(); h.state.focused = false;
 const command = h.command('type', {selector: {nodeId: observed.tree[0].nodeId}, text: 'new', replace: true}, observed);
 command.targetGuard = {kind: 'selector', fields: ['id']};
 const result = await h.runtime.execute(command);
 assert.equal(result.status, 'completed'); assert.equal(h.state.text, 'new');
 assert.deepEqual(h.mutations, ['component.click', 'clipboard.setData', 'triggerCombineKeys']);
});

test('long Unicode replacement, clear and append use bounded actions and real readback',async()=>{
 const h=harness();h.state.text='旧内容🙂'.repeat(300);
 const text='替换后👩🏽‍💻\n第二行 e\u0301';assert.equal((await h.type(text)).status,'completed');assert.equal(h.state.text,text);
 assert.deepEqual(h.mutations,['component.click','clipboard.setData','triggerCombineKeys','triggerKey','triggerCombineKeys']);
 assert.equal(h.calls.find(call=>call.name==='clipboard.setData').args[0],text);
 assert.deepEqual(h.calls.find(isPaste).args,[2072,2038]);
 assert.equal((await h.type('')).status,'completed');assert.equal(h.state.text,'');
 assert.equal((await h.type('追加',false)).status,'completed');assert.equal(h.state.text,'追加');
 assert.deepEqual(h.calls.filter(call=>call.name==='triggerCombineKeys').slice(-2).map(call=>call.args),[[2072,2082],[2072,2038]]);
 assert.equal(h.calls.some(call=>/clearText|Component.inputText/.test(call.name)),false);
});
test('system-masked text uses the same explicit type operation without claiming plaintext equality',async()=>{
 const h=harness();h.state.masked=true;
 const result=await h.type('secret value 🙂');assert.equal(result.status,'completed');assert.equal(h.state.text,'secret value 🙂');
 assert.equal(h.calls.filter(isPaste).length,1);assert.equal(Object.hasOwn(result,'text'),false);
});
test('a freshly empty editor needs no select-all or deletion and retains actual readback', async () => {
 for (const text of ['', 'new content']) {
  const h = harness();
  const result = await h.type(text);
  assert.equal(result.status, 'completed'); assert.equal(h.state.text, text);
  assert.deepEqual(h.mutations, text ? ['component.click', 'clipboard.setData', 'triggerCombineKeys'] : ['component.click']);
  assert.equal(h.calls.some(call => call.name === 'triggerKey' || (call.name === 'triggerCombineKeys' && call.args[1] === 2017)), false);
 }
});
test('an edit after the empty clear read suppresses insertion without deleting the concurrent value', async () => {
 const h = harness();
 let changed = false;
 h.fixture.after = async name => {
  if (name === 'layout' && h.mutations.includes('clipboard.setData') && !changed) {
   changed = true; h.state.text = 'concurrent value';
  }
 };
 const result = await h.type('new');
 assert.equal(result.status, 'failed'); assert.equal(result.partial, true);
 assert.equal(h.state.text, 'concurrent value');
 assert.deepEqual(h.mutations, ['component.click', 'clipboard.setData']);
 assert.match(result.code, /required_value/); assert.equal(h.status().state, 'idle');
});
test('empty clear still requires a final read of the original native editor', async () => {
 const h = harness();
 h.fixture.after = async name => {
  if (name === 'layout' && h.mutations.includes('component.click')) {
   h.fixture.hook = async next => { if (next === 'layout') h.state.hash = '7:replacement'; };
  }
 };
 const result = await h.type('');
 assert.equal(result.status, 'failed'); assert.equal(result.partial, true);
 assert.deepEqual(h.mutations, ['component.click']); assert.equal(h.status().state, 'idle');
});
for (const [at, match] of [
 ['component.click', call => call.name === 'component.click'],
 ['clipboard.setData', call => call.name === 'clipboard.setData'],
 ['select-all', call => call.name === 'triggerCombineKeys' && call.args[1] === 2017],
 ['delete', call => call.name === 'triggerKey'],
 ['paste', isPaste],
]) {
 test('stop during '+at+' awaits its actual completion and suppresses every subsequent effect',async()=>{
  const h=harness(),entered=deferred(),release=deferred();h.state.text='before';
  h.fixture.hook=async (name,args)=>{if(match({name,args})){entered.resolve();await release.promise;}};
  const pending=h.type('after');await entered.promise;assert.equal(h.stop().state,'stopping');
  release.resolve();const result=await pending;assert.equal(result.status,'interrupted');assert.equal(h.status().state,'stopped');
  assert.equal(match(h.calls.filter(call=>call.name!=='cleanup').at(-1)),true);
 });
 test('unconfirmed '+at+' completes no retry or next input and requires executor restart',async()=>{
  const h=harness();h.state.text='before';h.fixture.hook=async (name,args)=>{if(match({name,args}))throw new Error('SDK reply lost');};
  const result=await h.type('after');assert.equal(result.status,'interrupted');assert.equal(h.status().state,'restart_required');
  assert.equal(h.calls.filter(match).length,1);assert.equal(match(h.calls.at(-1)),true);
 });
}
test('capture identity replacement before the first effect rejects without reselecting another field',async()=>{
 const h=harness(),observed=await h.observe();h.state.hash='7:replacement';
 const result=await h.runtime.execute(h.command('type',{selector:{nodeId:observed.tree[0].nodeId},text:'x',replace:true},observed));
 assert.equal(result.status,'rejected');assert.equal(h.mutations.length,0);
});
test('a failed pure read after completed focus is a failed operation rather than unconfirmed mutation',async()=>{
 const h=harness();h.fixture.after=async name=>{if(name==='component.click')h.fixture.hook=async later=>{if(later==='layout')throw new Error('read unavailable');};};
 const result=await h.type('x');assert.equal(result.status,'failed');assert.equal(result.partial,true);assert.equal(h.status().state,'idle');
 assert.deepEqual(h.mutations,['component.click']);
});
test('failed clear or concurrent edit suppresses insertion after actual empty readback',async()=>{
 const h=harness();h.state.text='before';h.fixture.after=async name=>{if(name==='triggerKey')h.state.text='concurrent';};
 const result=await h.type('after');assert.equal(result.status,'failed');assert.equal(h.state.text,'concurrent');assert.equal(h.calls.some(isPaste),false);
});
test('clear-only input requires actual empty final readback and keeps confirmed deletion on read failure',async()=>{
 for(const fault of ['concurrent-edit','read-unavailable']){
  const h=harness();h.state.text='before';
  h.fixture.after=async name=>{if(name==='triggerKey'){
   if(fault==='concurrent-edit')h.state.text='concurrent';
   else h.fixture.hook=async next=>{if(next==='layout')throw new Error('read unavailable');};
  }};
  const result=await h.type('');assert.equal(result.status,'failed');assert.equal(result.partial,true);assert.equal(h.status().state,'idle');
  assert.deepEqual(h.mutations,['component.click','triggerCombineKeys','triggerKey']);
 }
});
test('replacement has one native binding and one layout per subsequent edit or result read', async () => {
 const h = harness(); h.state.text = 'before';
 const observed = await h.observe();
 const start = h.calls.length;
 const result = await h.runtime.execute(h.command('type', {selector: {nodeId: observed.tree[0].nodeId}, text: 'new', replace: true}, observed));
 assert.equal(result.status, 'completed');
 const reads = h.calls.slice(start);
 assert.equal(reads.filter(call => call.name === 'findComponents').length, 1);
 assert.equal(reads.filter(call => call.name === 'layout').length, 7);
 assert.equal(reads.some(call => ['component.getText', 'component.isFocused', 'window.getBundleName'].includes(call.name)), false);
});
for (const change of ['identity', 'focus', 'enabled', 'visible', 'rotation', 'foreground']) {
 test('completed focus does not authorize another edit after ' + change + ' changes', async () => {
  const h = harness();
  h.fixture.after = async name => {
   if (name !== 'component.click') return;
   if (change === 'identity') h.state.hash = '7:replacement';
   if (change === 'focus') h.state.focused = false;
   if (change === 'enabled') h.state.enabled = false;
   if (change === 'visible') h.state.visible = false;
   if (change === 'rotation') h.state.rotation = 1;
   if (change === 'foreground') h.state.app = 'org.example.other';
  };
  const result = await h.type('new');
  assert.equal(result.status, 'failed'); assert.equal(result.partial, true);
  assert.deepEqual(h.mutations, ['component.click']);
  assert.equal(h.status().state, 'idle');
 });
}
for (const focused of [true, false]) {
 test('an unrelated AX alias does not reselect the editor ' + (focused ? 'already focused' : 'after binding'), async () => {
  const h = harness(), original = h.driver.layout;
  h.state.focused = focused; h.state.text = 'before';
  let alias = focused;
  h.fixture.after = async name => { if (name === 'component.click') alias = true; };
  h.driver.layout = async purpose => {
   const read = await original(purpose);
   const layout = JSON.parse(read.text);
   if (alias) {
    const other = structuredClone(layout.children[0]);
    Object.assign(other.attributes, {bundleName: 'org.example.other', hostWindowId: '91', hashcode: 'other:42', text: 'unrelated'});
    layout.children.push(other);
   }
   return {text:JSON.stringify(layout),basis:read.basis};
  };
  const result = await h.type('new');
  assert.equal(result.status, 'completed'); assert.equal(h.state.text, 'new');
  assert.deepEqual(h.mutations, [...(focused ? [] : ['component.click']), 'clipboard.setData', 'triggerCombineKeys', 'triggerKey', 'triggerCombineKeys']);
  assert.equal(h.calls.filter(call => call.name === 'findComponents').length, focused ? 0 : 1);
 });
}
test('an AX alias still rejects an unfocused editor that requires numeric lookup', async () => {
 const h = harness(), original = h.driver.layout;
 h.driver.layout = async purpose => {
  const read = await original(purpose);
  const layout = JSON.parse(read.text);
  const other = structuredClone(layout.children[0]);
  Object.assign(other.attributes, {bundleName: 'org.example.other', hostWindowId: '91', hashcode: 'other:42'});
  layout.children.push(other);
  return {text:JSON.stringify(layout),basis:read.basis};
 };
 const result = await h.type('new');
 assert.equal(result.status, 'rejected'); assert.deepEqual(h.mutations, []);
 assert.equal(h.calls.some(call => call.name === 'findComponents'), false);
});
test('a focused edit rejects duplicate full window and hash identities', async () => {
 const h = harness(), original = h.driver.layout;
 h.state.focused = true;
 const observed = await h.observe();
 h.driver.layout = async purpose => {
  const read = await original(purpose);
  const layout = JSON.parse(read.text);
  layout.children.push(structuredClone(layout.children[0]));
  return {text:JSON.stringify(layout),basis:read.basis};
 };
 const result = await h.runtime.execute(h.command('type', {selector: {nodeId: observed.tree[0].nodeId}, text: 'new', replace: true}, observed));
 assert.equal(result.status, 'rejected'); assert.deepEqual(h.mutations, []);
 assert.match(result.code, /failedCheck=identity/);
});
for (const operation of ['insert', 'clear']) {
 test('final ' + operation + ' read uses the original window/hash when another window reuses its AX ID', async () => {
  const h = harness(), original = h.driver.layout;
  let alias = false;
  if (operation === 'clear') h.state.text = 'before';
  h.fixture.after = async (name,args) => {
   if (operation === 'insert' ? isPaste({name,args}) : name === 'triggerKey') alias = true;
  };
  h.driver.layout = async purpose => {
   const read = await original(purpose);
   const layout = JSON.parse(read.text);
   if (alias) {
    const other = structuredClone(layout.children[0]);
    Object.assign(other.attributes, { bundleName: 'org.example.other', hostWindowId: '91', hashcode: 'other:42' });
    other.attributes.text = 'unrelated value'; layout.children.push(other);
   }
   return {text:JSON.stringify(layout),basis:read.basis};
  };
  const result = await h.type(operation === 'insert' ? 'new' : '');
  assert.equal(result.status, 'completed'); assert.equal(h.state.text, operation === 'insert' ? 'new' : '');
  assert.equal(h.calls.filter(call => call.name === 'findComponents').length, 1);
  assert.equal(h.calls.filter(isPaste).length, operation === 'insert' ? 1 : 0);
 });
}
test('an AX alias after clear cannot hide a nonempty value on the original editor', async () => {
 const h = harness(), original = h.driver.layout;
 h.state.text = 'before';
 let alias = false;
 h.fixture.after = async name => { if (name === 'triggerKey') { alias = true; h.state.text = 'concurrent'; } };
 h.driver.layout = async purpose => {
  const read = await original(purpose);
  const layout = JSON.parse(read.text);
  if (alias) {
   const other = structuredClone(layout.children[0]);
   Object.assign(other.attributes, { bundleName: 'org.example.other', hostWindowId: '91', hashcode: 'other:42', text: '' });
   layout.children.push(other);
  }
  return {text:JSON.stringify(layout),basis:read.basis};
 };
 const result = await h.type('');
 assert.equal(result.status, 'failed'); assert.equal(result.partial, true);
 assert.match(result.code, /failedCheck=readback_value/);
 assert.equal(h.mutations.filter(name => name === 'triggerKey').length, 1);
 assert.equal(h.calls.some(isPaste), false);
});
test('literal paste keeps the original editor after keyboard geometry moves without clicking again', async () => {
 const h = harness();
 h.fixture.after = async name => { if (name === 'component.click') h.state.bounds = '[30,200][390,260]'; };
 assert.equal((await h.type('new')).status, 'completed');
 assert.equal(h.calls.filter(call => call.name === 'component.click').length,1);
 assert.deepEqual(h.calls.find(isPaste).args,[2072,2038]);
});
for (const change of ['focus', 'enabled', 'visible', 'bounds']) {
 test('final value read permits a completed edit to change ' + change, async () => {
  const h = harness();
  h.fixture.after = async (name,args) => {
   if (!isPaste({name,args})) return;
   if (change === 'focus') h.state.focused = false;
   if (change === 'enabled') h.state.enabled = false;
   if (change === 'visible') h.state.visible = false;
   if (change === 'bounds') h.state.bounds = '[0,0][0,0]';
  };
  assert.equal((await h.type('new')).status, 'completed'); assert.equal(h.state.text, 'new');
 });
}
test('final read rejects a replaced native target without replaying its completed edit', async () => {
 const h = harness();
 h.fixture.after = async (name,args) => { if (isPaste({name,args})) h.state.hash = '7:replacement'; };
 const result = await h.type('new');
 assert.equal(result.status, 'failed'); assert.equal(result.partial, true);
 assert.equal(h.calls.filter(isPaste).length, 1);
 assert.equal(h.state.text, 'new'); assert.equal(h.status().state, 'idle');
});
test('fractional coordinates are converted to the containing pixel and invalid gestures dispatch nothing',async()=>{
 const h=harness(),observed=await h.observe();
 assert.equal((await h.runtime.execute(h.command('tap',{x:3.9,y:4.9},observed))).status,'completed');
 assert.deepEqual(h.calls.find(call=>call.name==='click').args,[3,4]);
 const result=await h.runtime.execute(h.command('swipe',{from:[-1,0],to:[10,20]},observed));assert.equal(result.status,'rejected');assert.equal(h.mutations.filter(name=>name==='swipe').length,0);
});
test('logical ID targets tolerate caption changes while snapshot and text targets do not', async () => {
 for (const kind of ['id', 'text', 'snapshot']) {
  const h = harness(), observed = await h.observe();
  h.state.text = 'updated caption';
  const command = h.command('tap', { selector: { nodeId: observed.tree[0].nodeId } }, observed);
  if (kind !== 'snapshot') command.targetGuard = { kind: 'selector', fields: kind === 'id' ? ['id'] : ['id', 'text'] };
  const result = await h.runtime.execute(command);
  assert.equal(result.status, kind === 'id' ? 'completed' : 'rejected');
  assert.equal(h.mutations.includes('component.click'), kind === 'id');
 }
});

test('dispatch checks current foreground after geometry and never uses a stale window getter', async () => {
 for (const operation of ['tap', 'swipe']) {
  const h = harness(), observed = await h.observe();
  const before = h.calls.length;
  h.fixture.after = async name => { if (name === 'getDisplayRotation') h.state.app = 'org.example.other'; };
  const params = operation === 'tap' ? {x: 50, y: 120} : {from: [50, 120], to: [50, 200]};
  const result = await h.runtime.execute(h.command(operation, params, observed));
  assert.equal(result.status, 'rejected');
  assert.equal(h.mutations.length, 0);
  const reads = h.calls.slice(before).filter(call => call.name !== 'cleanup');
  assert.deepEqual(reads.at(-1), {name: 'findWindow', args: [{bundleName: 'dev.vilox.demo', focused: true}]});
  assert.equal(reads.some(call => call.name === 'window.getBundleName'), false);
 }
});
