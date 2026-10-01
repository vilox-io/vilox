import test from 'node:test';
import assert from 'node:assert/strict';
import { workPresentation } from '../work-state.js';
test('blocked materialization never looks like active understanding and offers a concrete recovery', () => {
  const p = workPresentation({ control: 'automatic' }, { status: 'blocked', stage: 'understanding', summary: 'Scenario content changed after materialization' });
  assert.equal(p.state, 'blocked'); assert.equal(p.action, 'reprepare'); assert.doesNotMatch(p.title, /正在/);
});
test('completed but inconclusive work never claims passed and unfinished work remains distinct', () => {
  assert.equal(workPresentation({}, { status: 'completed', verdict: 'inconclusive' }).title, '执行结束，仍有未确认项');
  assert.equal(workPresentation({}, { status: 'waiting_device' }).state, 'waiting_device');
  assert.equal(workPresentation({ control: 'finished' }, { status: 'cancelled' }).state, 'finished');
  assert.equal(workPresentation({ control: 'paused', error: '目标鸿蒙 App yylx.danmaku.bili 未安装' }).actionLabel, '安装后继续');
});
