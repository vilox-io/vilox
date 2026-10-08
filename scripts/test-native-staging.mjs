import assert from 'node:assert/strict';
import test from 'node:test';
import {execFile as callback} from 'node:child_process';
import {promisify} from 'node:util';
import {readFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';

const execFile = promisify(callback);
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
await test('native staging is deterministic and contains only current Driver assets', {timeout: 180000}, async () => {
  await execFile(process.execPath, ['scripts/stage-device-assets.mjs'], {cwd: root, timeout: 120000});
  const first = await readFile(path.join(root, 'packages/device/assets/inventory.json'), 'utf8');
  await execFile(process.execPath, ['scripts/stage-device-assets.mjs'], {cwd: root, timeout: 120000});
  const second = await readFile(path.join(root, 'packages/device/assets/inventory.json'), 'utf8');
  assert.equal(second, first);
  const inventory = JSON.parse(first);
  assert.equal(inventory.kind, 'vela-native-assets');
  assert.ok(inventory.files.some(item => item.path === 'vela-helper.apk'));
  assert.ok(inventory.files.some(item => item.path === 'harmony-runner/source/harmony-runner/Capture.test.ets'));
  assert.ok(inventory.files.some(item => item.path === 'harmony-runner/source/scripts/build-harmony-runner.mjs'));
  assert.equal(inventory.files.some(item => /\.(hap|p7b)$/.test(item.path)), false);
  assert.ok(inventory.files.some(item => item.path.includes('ios-wda/simulator/Products/')));
  assert.ok(inventory.files.some(item=>item.path==='ios-wda/source/vendor/WebDriverAgent/WebDriverAgent.xcodeproj/project.pbxproj'));
  assert.ok(inventory.files.some(item=>item.path==='ios-wda/source/scripts/build-ios-wda.mjs'));
  const iosBuilder=await readFile(path.join(root,'packages/device/assets/ios-wda/source/scripts/build-ios-wda.mjs'),'utf8');
  assert.match(iosBuilder,/dev\.vela\.WebDriverAgentRunner/);assert.doesNotMatch(iosBuilder,/team\.toLowerCase\(\).*WebDriverAgentRunner/);
  assert.equal(inventory.files.some(item => item.path.includes('/physical/') || /\.(p12|mobileprovision|cer)$/.test(item.path)), false);
});
