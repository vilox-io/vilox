import test from 'node:test';
import assert from 'node:assert/strict';
import { resolvePhysicalIos } from '../../packages/device/dist/ios-wda.js';

const entry = (connection = {}) => ({ hardwareProperties: { reality: 'physical', platform: 'iOS', udid: 'phone' }, deviceProperties: { name: 'Phone' }, connectionProperties: { tunnelState: 'disconnected', pairingState: 'paired', transportType: 'wired', ...connection } });
const listed = (device = entry()) => ({ result: { devices: [device] } });
const ready = () => ({ info: { outcome: 'success' }, result: entry({ tunnelState: 'connected' }) });

test('paired wired iPhone with dormant tunnel is verified once before reporting ready', async () => {
  let calls = 0;
  const devices = await resolvePhysicalIos(listed(), true, async id => { assert.equal(id, 'phone'); calls++; return ready(); });
  assert.equal(calls, 1); assert.equal(devices[0]!.status, 'device');
  assert.equal((await resolvePhysicalIos(listed(), false, async () => ready()))[0]!.status, 'driver_unavailable');
});
test('failed, foreign and incomplete details never promote an offline device', async () => {
  const foreign = ready(); foreign.result.hardwareProperties.udid = 'other';
  for (const probe of [foreign, {}, { ...ready(), info: { outcome: 'failure' } }, { info: { outcome: 'success' }, result: entry() }]) {
    assert.equal((await resolvePhysicalIos(listed(), true, async () => probe))[0]!.status, 'offline');
  }
  assert.equal((await resolvePhysicalIos(listed(), true, async () => { throw Error('timeout'); }))[0]!.status, 'offline');
});
test('discovery does not probe wireless, unpaired, or already connected devices', async () => {
  for (const connection of [{ transportType: 'network' }, { pairingState: 'unpaired' }, { tunnelState: 'connected' }]) {
    let calls = 0;
    await resolvePhysicalIos(listed(entry(connection)), true, async () => { calls++; return ready(); });
    assert.equal(calls, 0);
  }
});
