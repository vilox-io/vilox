import assert from 'node:assert/strict';
import test from 'node:test';
import {execFile as callback} from 'node:child_process';
import {promisify,parseArgs} from 'node:util';
import {readFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';

const execFile = promisify(callback);
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const {values}=parseArgs({options:{source:{type:'string'},output:{type:'string'}}});
const output=path.resolve(values.output??path.join(root,'packages/device/assets'));
const stageArgs=['scripts/stage-device-assets.mjs',...(values.source?['--source',values.source]:[]),...(values.output?['--output',values.output]:[])];
await test('native staging is deterministic and contains only current Driver assets', {timeout: 180000}, async () => {
  await execFile(process.execPath, stageArgs, {cwd: root, timeout: 120000});
  const first = await readFile(path.join(output,'inventory.json'), 'utf8');
  await execFile(process.execPath, stageArgs, {cwd: root, timeout: 120000});
  const second = await readFile(path.join(output,'inventory.json'), 'utf8');
  assert.equal(second, first);
  const inventory = JSON.parse(first);
  assert.equal(inventory.kind, 'vilox-native-assets');
  assert.ok(inventory.files.some(item=>/^host-ocr\/darwin-(arm64|x64)\/vilox-screen-text$/.test(item.path)));
  for(const file of inventory.files.filter(item=>/^host-ocr\/.*\/manifest.json$/.test(item.path))){const manifest=JSON.parse(await readFile(path.join(output,file.path),'utf8'));assert.equal(manifest.provider,'apple-vision');assert.equal(inventory.files.find(item=>item.path===file.path.replace('manifest.json','vilox-screen-text')).sha256,manifest.sha256);}
  assert.ok(inventory.files.some(item => item.path === 'vilox-helper.apk'));
  assert.ok(inventory.files.some(item => item.path === 'harmony-runner/source/harmony-runner/Capture.test.ets'));
  assert.ok(inventory.files.some(item => item.path === 'harmony-runner/source/scripts/build-harmony-runner.mjs'));
  assert.equal(inventory.files.some(item => /\.(hap|p7b)$/.test(item.path)), false);
  assert.ok(inventory.files.some(item => item.path.includes('ios-wda/simulator/Products/')));
  assert.ok(inventory.files.some(item=>item.path==='ios-wda/source/vendor/WebDriverAgent/WebDriverAgent.xcodeproj/project.pbxproj'));
  assert.ok(inventory.files.some(item=>item.path==='ios-wda/source/scripts/build-ios-wda.mjs'));
  const iosBuilder=await readFile(path.join(output,'ios-wda/source/scripts/build-ios-wda.mjs'),'utf8');
  assert.match(iosBuilder,/dev\.vilox\.WebDriverAgentRunner/);assert.doesNotMatch(iosBuilder,/team\.toLowerCase\(\).*WebDriverAgentRunner/);
  assert.equal(inventory.files.some(item => item.path.includes('/physical/') || /\.(p12|mobileprovision|cer)$/.test(item.path)), false);
});
