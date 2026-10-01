import test from 'node:test';
import assert from 'node:assert/strict';
import { preferredDeviceId } from '../device-choice.js';
import type { Device } from '../contracts.js';

const simulator: Device = { id: 'emulator-5554', name: 'Android emulator', platform: 'android', kind: 'simulator', status: 'device' };
const phone: Device = { id: 'phone-1', name: 'Android phone', platform: 'android', kind: 'physical', status: 'device' };
const iphone: Device = { id: 'iphone', name: 'iPhone simulator', platform: 'ios', kind: 'simulator', status: 'device' };
const pura: Device = { id: 'pura', name: 'Harmony simulator', platform: 'harmony', kind: 'simulator', status: 'device' };

test('a single available Android device is selected; multiple devices require a choice', () => {
  assert.equal(preferredDeviceId([phone, simulator], 'android', '', ''), '');
  assert.equal(preferredDeviceId([phone], 'android', '', ''), phone.id);
  assert.equal(preferredDeviceId([simulator, { ...simulator, id: 'emulator-5556' }], 'android', '', ''), '');
});

test('device choice stays within the selected platform and retains known offline devices', () => {
  assert.equal(preferredDeviceId([phone, simulator, iphone], 'android', '', phone.id), phone.id);
  assert.equal(preferredDeviceId([iphone, pura], 'ios', phone.id, ''), iphone.id);
  assert.equal(preferredDeviceId([iphone, pura], 'harmony', '', phone.id), pura.id);
  assert.equal(preferredDeviceId([{ ...iphone, status: 'offline' }, simulator], 'ios', iphone.id, ''), iphone.id);
  assert.equal(preferredDeviceId([simulator], 'ios', iphone.id, ''), '');
});
