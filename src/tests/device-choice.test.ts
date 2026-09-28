import test from 'node:test';
import assert from 'node:assert/strict';
import { preferredDeviceId } from '../device-choice.js';
import type { Device } from '../contracts.js';

const simulator: Device = { id: 'emulator-5554', name: 'Android emulator', platform: 'android', kind: 'simulator', status: 'device' };
const phone: Device = { id: 'phone-1', name: 'Android phone', platform: 'android', kind: 'physical', status: 'device' };

test('a single available Android device is selected; multiple devices require a choice', () => {
  assert.equal(preferredDeviceId([phone, simulator], '', ''), '');
  assert.equal(preferredDeviceId([phone], '', ''), phone.id);
  assert.equal(preferredDeviceId([simulator, { ...simulator, id: 'emulator-5556' }], '', ''), '');
});

test('explicit device choice remains pinned even if the device goes offline', () => {
  assert.equal(preferredDeviceId([phone, simulator], '', phone.id), phone.id);
  assert.equal(preferredDeviceId([simulator], phone.id, ''), phone.id);
});
