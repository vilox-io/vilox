import {execFile as callback} from 'node:child_process';
import {promisify, parseArgs} from 'node:util';
import {chmod, cp, mkdir, readFile, readdir, rm, writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {createRequire} from 'node:module';

const execFile = promisify(callback);
const require = createRequire(import.meta.url);
const JSON5 = require('json5');
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const sourceProject = path.join(root, 'harmony-demo');
const {values} = parseArgs({options: {device: {type: 'string'}, install: {type: 'boolean'}, 'signing-project': {type: 'string'}, 'bundle-id': {type: 'string'}}});
const hvigor = process.env.VILOX_HVIGOR_PATH ?? '/Applications/DevEco-Studio.app/Contents/tools/hvigor/bin/hvigorw';
const sdk = process.env.DEVECO_SDK_HOME ?? '/Applications/DevEco-Studio.app/Contents/sdk';
let project = sourceProject;
let bundleId = 'dev.vilox.demo';
if (values['signing-project']) {
  const signingProject = path.resolve(values['signing-project']);
  const target = path.join(root, 'outputs', 'harmony-demo-signed', 'source');
  await rm(target, {recursive: true, force: true});
  await mkdir(path.dirname(target), {recursive: true});
  await cp(sourceProject, target, {recursive: true, filter: source => !/(^|\/)(build|oh_modules)(\/|$)/.test(source)});
  const signing = JSON5.parse(await readFile(path.join(signingProject, 'build-profile.json5'), 'utf8'));
  const signingConfigs = signing.app?.signingConfigs;
  if (!Array.isArray(signingConfigs) || signingConfigs.length === 0) throw new Error('Signing project has no signing configuration');
  const configuredName = signing.app?.products?.[0]?.signingConfig;
  const signingConfig = configuredName ?? (signingConfigs.length === 1 ? signingConfigs[0].name : undefined);
  if (!signingConfig || !signingConfigs.some(config => config.name === signingConfig)) throw new Error('Signing project does not identify one signing configuration');
  const profileFile = path.join(target, 'build-profile.json5');
  const profile = JSON5.parse(await readFile(profileFile, 'utf8'));
  profile.app.signingConfigs = signingConfigs;
  profile.app.products[0].signingConfig = signingConfig;
  await writeFile(profileFile, JSON.stringify(profile, null, 2) + '\n');
  await chmod(profileFile, 0o600);
  bundleId = values['bundle-id'] ?? JSON5.parse(await readFile(path.join(signingProject, 'AppScope/app.json5'), 'utf8')).app.bundleName;
  if (!/^[A-Za-z0-9_.-]+$/.test(bundleId)) throw new Error('Invalid Harmony Demo bundle ID');
  const appFile = path.join(target, 'AppScope', 'app.json5');
  const app = JSON5.parse(await readFile(appFile, 'utf8'));
  app.app.bundleName = bundleId;
  await writeFile(appFile, JSON.stringify(app, null, 2) + '\n');
  project = target;
}
await execFile(hvigor, ['--mode', 'module', '-p', 'product=default', '-p', 'module=entry@default', 'assembleHap', '--no-daemon'], {cwd: project, env: {...process.env, DEVECO_SDK_HOME: sdk}, timeout: 600000, maxBuffer: 16 * 1024 * 1024});
const output = path.join(project, 'entry', 'build', 'default', 'outputs', 'default');
const names = await readdir(output);
const signed = names.filter(name => name.endsWith('-signed.hap'));
const unsigned = names.filter(name => name.endsWith('-unsigned.hap'));
const selected = signed[0] ?? unsigned[0];
if (!selected) throw new Error('Harmony Demo build produced no HAP');
const hap = path.join(output, selected);
if (values.install) {
  if (!values.device) throw new Error('Harmony Demo install requires --device SERIAL');
  if (!signed.length) throw new Error('Physical Harmony installation requires a signed HAP');
  const hdc = process.env.HDC_HOME ? path.join(process.env.HDC_HOME, process.platform === 'win32' ? 'hdc.exe' : 'hdc') : 'hdc';
  await execFile(hdc, ['-t', values.device, 'install', '-r', hap], {timeout: 120000, maxBuffer: 4 * 1024 * 1024});
}
console.log(JSON.stringify({hap, bundleId, signed: signed.length > 0, device: values.device, installed: values.install === true}, null, 2));
