import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { randomUUID } from 'node:crypto';
import { after, test } from 'node:test';

import { source, harness as executionHarness } from './native-harness.mjs';
const app = 'dev.vilox.demo';
function node(nativeId, id, children = [], overrides = {}) {
  return { attributes: { accessibilityId: String(nativeId), hostWindowId: '7', hashcode: '41:' + nativeId,
    id, type: 'Button', text: 'Repeated', description: '', hint: '', bounds: '[10,20][90,60]',
    enabled: 'true', clickable: 'true', visible: 'true', focused: 'false', selected: 'false',
    scrollable: 'false', checkable: 'false', checked: 'false', ...overrides }, children };
}
function layout() {
  return { attributes: {}, children: [node(1, 'window', [
    node(2, 'left', [node(3, 'duplicate')], { type: 'Column' }),
    node(4, 'right', [node(5, 'duplicate')], { type: 'Column' }),
  ], { bundleName: app, type: 'WindowScene' })] };
}
function parse(value = layout()) { return source.parseNativeLayout(JSON.stringify(value), app, '9', 100, 200); }

test('bulk layout preserves actual ancestry and separate AX identities despite duplicate business ids/text', () => {
  const value = layout();
  value.children.push(node(6, 'foreign', [], { bundleName: 'another.app' }));
  const result = parse(value);
  assert.equal(result.tree.length, 1);
  assert.equal(result.nodes.length, 5);
  assert.equal(result.tree[0].children[0].children[0].id, 'duplicate');
  assert.equal(result.tree[0].children[1].children[0].id, 'duplicate');
  assert.equal(result.tree[0].children[0].children[0], result.nodes[2]);
  assert.deepEqual(result.identities.map(i => i.accessibilityId), ['1', '2', '3', '4', '5']);
});

test('layout keeps platform visibility, known empty text and safe clipped bounds', () => {
  const value = layout(), field = value.children[0].children[0];
  Object.assign(field.attributes, { type: 'TextInput', text: '', bounds: '[-30,-10][20,40]', visible: 'false' });
  const actual = parse(value).nodes[1];
  assert.equal(actual.text, ''); assert.equal(actual.visible, false);
  assert.equal(actual.inputProtection, 'unknown'); assert.equal(actual.editable, true);
  assert.deepEqual(actual.bounds, [0, 0, 20, 40]);
});

test('layout preserves original text and metadata without policy transformation', () => {
  const value = layout(), field = value.children[0].children[0];
  Object.assign(field.attributes, { type: 'TextInput', text: 'Token=原始值; password=unchanged',
    description: 'Cookie=session-value', hint: 'original-hint' });
  const actual = parse(value).nodes[1];
  assert.equal(actual.text, field.attributes.text);
  assert.equal(actual.label, field.attributes.description);
  assert.equal(actual.hint, field.attributes.hint);
});

test('actual zero-valued window root and int32 selector boundary retain their native identities and ancestry', () => {
  const value = layout();
  Object.assign(value.children[0].attributes, { accessibilityId: '0', hashcode: '7:0', type: 'root', clickable: 'false' });
  const result = parse(value);
  assert.equal(result.tree[0], result.nodes[0]);
  assert.equal(result.tree[0].class, 'root');
  assert.deepEqual(result.identities[0], { accessibilityId: '0', windowId: '7', hashcode: '7:0' });
  assert.equal(result.tree[0].children[0], result.nodes[1]);
  assert.deepEqual(result.identities.map(identity => identity.accessibilityId), ['0', '2', '3', '4', '5']);
  value.children[0].attributes.accessibilityId = '2147483647';
  assert.equal(parse(value).identities[0].accessibilityId, '2147483647');
});

test('capture retains wide Web AX IDs exactly alongside actionable native nodes', () => {
  const value = layout();
  value.children[0].children[1].children.push(node('9895604649985', 'web-root', [
    node('9007199254740993', 'web-field', [], { type: 'textField' }),
    node('18446744073709551615', 'web-button', [], { type: 'button' }),
  ], { type: 'rootWebArea' }));
  const captured = parse(value);
  assert.equal(captured.nodes.length, 8);
  assert.deepEqual(captured.identities.slice(-3).map(i => i.accessibilityId),
    ['9895604649985', '9007199254740993', '18446744073709551615']);
  assert.equal(captured.tree[0].children[0].children[0].id, 'duplicate');
  assert.equal(captured.tree[0].children[1].children[1].children[0].id, 'web-field');
});

test('malformed identities/attributes/hierarchy cannot create partial capture or a rounded native selector', () => {
  for (const override of [{ accessibilityId: '18446744073709551616' }, { accessibilityId: '123456789012345678901' },
    { accessibilityId: '-1' }, { accessibilityId: '00' }, { accessibilityId: '01' }, { accessibilityId: '+1' },
    { accessibilityId: '3.5' }, { hashcode: '' },
    { enabled: 'unknown' }, { visible: undefined }, { bounds: '[2,2][1,1]' }]) {
    const value = layout(); Object.assign(value.children[0].children[0].attributes, override);
    assert.throws(() => parse(value));
  }
  const missing = layout(); missing.children[0].children[0].children = null;
  assert.throws(() => parse(missing));
  const foreign = layout(); foreign.children[0].attributes.bundleName = 'another.app';
  assert.throws(() => parse(foreign));
  const deep = layout(); let current = deep.children[0];
  for (let i = 0; i < 101; i++) { const child = node(20 + i, 'nested'); current.children = [child]; current = child; }
  assert.throws(() => parse(deep));
});


function captureHarness(){
 const h=executionHarness();let snapshots=[layout(),layout()];
 const original=h.driver.layout;h.driver.layout=async purpose=>({text:JSON.stringify(snapshots.shift()??layout()),basis:'merged'});
 h.state.width=100;h.state.height=200;
 h.driver.forObservation=check=>({...h.driver,forObservation:h.driver.forObservation,layout:async purpose=>{check();const value=await h.driver.layout(purpose);check();return value;}});
 return{...h,setSnapshots(value){snapshots=value;},original};
}
test('capture uses two hierarchical snapshots around one screenshot and commits only after cleanup',async()=>{
 const h=captureHarness(),observed=await h.observe();
 assert.equal(observed.treeStructure,'hierarchical');assert.equal(observed.tree.length,1);
 assert.equal(observed.capture.method,'harmony-uitest-bookends-v1');assert.deepEqual(observed.capture.source,{sessionId:h.id()});
 assert.deepEqual(observed.tree,observed.capture.peerTree);assert.notEqual(observed.tree,observed.capture.peerTree);
 assert.equal(h.runtime.executor.frames.length,1);assert.equal(h.calls.filter(call=>call.name==='screenshot').length,1);
});
test('changed native identity between snapshots returns capture invalidation and no retained frame',async()=>{
 const h=captureHarness(),changed=layout();changed.children[0].children[0].attributes.hashcode='replacement';h.setSnapshots([layout(),changed]);
 await assert.rejects(h.observe(),error=>error.code===source.ObservationFailureCode.CaptureChanged);
 assert.equal(h.runtime.executor.frames.length,0);assert.equal(h.runtime.executor.seq,0);assert.equal(h.status().state,'idle');
});
test('a stopped and reopened session discards all capture handles and rejects its former session',async()=>{
 const h=captureHarness(),old=h.id();await h.observe();h.stop();const hello=await h.runtime.open(old);
 assert.notEqual(hello.session.sessionId,old);assert.equal(h.runtime.executor.frames.length,0);assert.equal(h.runtime.executor.seq,0);
 await assert.rejects(h.runtime.observe(old,"combined"),error=>error.code==='NATIVE_OBSERVATION_SESSION_CHANGED');
});
test('candidate takes one layout without screenshots or retained input handles',async()=>{
 const h=captureHarness(),candidate=await h.runtime.candidate(h.id());
 assert.equal(candidate.sessionId,h.id());assert.equal(candidate.captureSeq,'1');assert.equal(h.runtime.executor.frames.length,0);
 assert.equal(h.calls.some(call=>call.name==='screenshot'),false);assert.equal(Object.hasOwn(candidate,'source'),false);
});
test('tree observation retains actionable hierarchy without requesting pixels',async()=>{
 const h=executionHarness();
 h.fixture.hook=async name=>{if(name==='screenshot')throw new Error('tree capture requested pixels');};
 const observed=await h.observe('tree');
 assert.equal(observed.projection,'tree');assert.equal(observed.capture.method,'tree-only-v1');
 assert.equal(observed.tree[0].id,h.state.id);assert.equal(observed.screenshot,undefined);
 assert.equal(observed.capture.peerTree,undefined);
 assert.equal(h.calls.filter(call=>call.name==='layout').length,1);
 assert.equal(h.runtime.executor.frames[0].png.byteLength,0);
 const reply=await h.runtime.execute(h.command('type',{selector:{nodeId:observed.tree[0].nodeId},text:'tree input',replace:true},observed));
 assert.equal(reply.status,'completed');assert.equal(h.state.text,'tree input');
});
test('pixels observation captures the screen without reading or claiming a hierarchy',async()=>{
 const h=executionHarness();
 h.fixture.hook=async name=>{if(name==='layout')throw new Error('pixels capture requested hierarchy');};
 const observed=await h.observe('pixels');
 assert.equal(observed.projection,'pixels');assert.equal(observed.capture.method,'pixels-only-v1');
 assert.equal(observed.tree,undefined);assert.equal(observed.treeComplete,undefined);
 assert.equal(observed.treeStructure,undefined);assert.equal(observed.capture.peerTree,undefined);
 assert.equal(typeof observed.screenshot,'string');
 assert.equal(h.calls.filter(call=>call.name==='screenshot').length,1);
});
test('SDK diagnostics retain checked int32 codes only',()=>{
 for(const value of [0,1,-1,2147483647,-2147483648])assert.equal(source.nativeSDKCode({code:value}),value);
 for(const value of ['1',1.5,Infinity,2147483648,undefined])assert.equal(source.nativeSDKCode({code:value,message:'private'}),undefined);
});

test('missing optional scrollable stays unavailable while malformed present facts still reject capture', () => {
  const value = layout(); delete value.children[0].attributes.scrollable;
  const captured = parse(value);
  assert.equal(captured.nodes[0].scrollable, undefined);
  assert.throws(() => source.resolveNativeSelector(captured.tree, {scrollable: true}, () => {}), source.NativeSelectorUnavailable);
  assert.throws(() => source.resolveNativeSelector(captured.tree, {scrollable: false}, () => {}), source.NativeSelectorUnavailable);
  for (const invalid of ['unknown', '', 'TRUE', true, null]) {
    value.children[0].attributes.scrollable = invalid;
    assert.throws(() => parse(value));
  }
});
