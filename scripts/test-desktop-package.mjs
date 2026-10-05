import assert from 'node:assert/strict';
import {createHash} from 'node:crypto';
import {execFile as callback} from 'node:child_process';
import {promisify} from 'node:util';
import {lstat, readdir, readFile, writeFile, mkdir, mkdtemp, rm} from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import {fileURLToPath,pathToFileURL} from 'node:url';
import * as asar from '@electron/asar';

const execFile = promisify(callback);
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const output = path.resolve(root, 'build/desktop');
const reportPath = process.env.VELA_DESKTOP_PACKAGE_REPORT ? path.resolve(process.env.VELA_DESKTOP_PACKAGE_REPORT) : path.join(output, 'desktop-package-acceptance.json');
const sha256 = bytes => createHash('sha256').update(bytes).digest('hex');
async function apps(directory, depth = 0) {
  if (depth > 4) return [];
  const result = [];
  for (const entry of await readdir(directory, {withFileTypes: true}).catch(() => [])) {
    if (!entry.isDirectory() || entry.isSymbolicLink()) continue;
    const full = path.join(directory, entry.name);
    if (entry.name.endsWith('.app')) result.push(full);
    else result.push(...await apps(full, depth + 1));
  }
  return result;
}
async function files(directory, relative = '') {
  const result = [];
  for (const entry of await readdir(directory, {withFileTypes: true})) {
    const child = relative ? `${relative}/${entry.name}` : entry.name;
    const full = path.join(directory, entry.name), info = await lstat(full);
    assert.equal(info.isSymbolicLink(), false, `symlink in package: ${child}`);
    if (info.isDirectory()) result.push(...await files(full, child));
    else { const data = await readFile(full); result.push({path: child, bytes: data.length, sha256: sha256(data)}); }
  }
  return result.sort((a, b) => a.path.localeCompare(b.path));
}

const report = {schema: 1, status: 'running', startedAt: new Date().toISOString(), checks: [], limitations: []};
try {
  await execFile(process.execPath, ['scripts/stage-device-assets.mjs'], {cwd: root, timeout: 120000});
  const candidates = process.argv[2] ? [path.resolve(process.argv[2])] : await apps(output);
  assert.equal(candidates.length, 1, `expected one .app, found ${candidates.length}`);
  const app = candidates[0];
  const resources = path.join(app, 'Contents/Resources');
  const archive = path.join(resources, 'app.asar');
  const native = path.join(resources, 'native-assets');
  const network = path.join(resources, 'bin/vela-network');
  const sourceInventory = JSON.parse(await readFile(path.join(root, 'packages/device/assets/inventory.json'), 'utf8'));
  const packaged = await files(native);
  assert.deepEqual(packaged.filter(item => item.path !== 'inventory.json'), sourceInventory.files);
  assert.equal(packaged.some(item => item.path.includes('/physical/') || /\.(p12|mobileprovision|cer)$/.test(item.path)), false);
  report.checks.push({name: 'native-assets', status: 'passed', files: packaged.length});

  const archiveEntries = asar.listPackage(archive).map(value => value.replace(/^\//, ''));
  for (const required of ['dist/cli.js', 'dist/service.js', 'electron/main.cjs', 'node_modules/@vela/device/package.json', 'node_modules/@vela/device/dist/index.js', 'node_modules/@vela/wright/package.json', 'node_modules/@vela/wright/dist/index.js', 'node_modules/@vela/wright/schema/suite-report.schema.json', 'node_modules/@vela/profile-bilibili/package.json', 'node_modules/@vela/profile-bilibili/dist/index.js']) assert.ok(archiveEntries.includes(required), `missing ${required}`);
  const manifest = JSON.parse(asar.extractFile(archive, 'node_modules/@vela/device/package.json').toString('utf8'));
  assert.equal(manifest.version, '1.0.0');
  assert.deepEqual(Object.keys(manifest.exports).sort(), ['.', './integration', './protocol']);
  const wright = JSON.parse(asar.extractFile(archive, 'node_modules/@vela/wright/package.json').toString('utf8'));
  assert.equal(wright.version, '1.0.0');
  assert.deepEqual(Object.keys(wright.exports).sort(), ['.', './contracts', './inspector', './intelligence', './locator', './schema/suite-report']);
  const profile = JSON.parse(asar.extractFile(archive, 'node_modules/@vela/profile-bilibili/package.json').toString('utf8'));
  assert.equal(profile.version, '1.0.0');
  assert.deepEqual(Object.keys(profile.exports).sort(), ['.']);
  report.checks.push({name: 'asar-current-surface', status: 'passed', entries: archiveEntries.length});

  const executable = path.join(app, 'Contents/MacOS', path.basename(app, '.app'));
  const {stdout} = await execFile(executable, [path.join(archive, 'dist/cli.js'), 'help'], {env: {...process.env, ELECTRON_RUN_AS_NODE: '1'}, timeout: 30000});
  assert.match(stdout, /vela plan/);
  assert.match(stdout, /vela mcp/);
  const health = await execFile(network, ['--help'], {timeout: 10000}).then(() => 'available', error => String(error.stdout ?? error.stderr ?? error));
  assert.ok(health.length > 0);
  report.checks.push({name: 'packaged-cli-and-network', status: 'passed'});
  const testRoot=await mkdtemp(path.join(os.tmpdir(),'vela-packaged-worker-'));
  try{
    const config=path.join(testRoot,'vela.config.mjs'),module=pathToFileURL(path.join(archive,'node_modules/@vela/wright/dist/index.js')).href;
    await writeFile(config,`export default {testDir:'.',targets:[{name:'fixture',project:{id:'fixture',name:'Fixture',platform:'android',appId:'dev.example'}}]};`);
    await writeFile(path.join(testRoot,'packaged.vela.mjs'),`import {test} from ${JSON.stringify(module)};test('packaged worker collection',async()=>{throw new Error('Collection must not execute the test');});`);
    const result=await execFile(executable,[path.join(archive,'dist/cli.js'),'list','--config',config],{env:{...process.env,ELECTRON_RUN_AS_NODE:'1'},timeout:30000});
    const tests=JSON.parse(result.stdout);assert.equal(tests.length,1);assert.equal(tests[0].title,'packaged worker collection');
    report.checks.push({name:'packaged-code-worker',status:'passed'});
  }finally{await rm(testRoot,{recursive:true,force:true});}

  report.limitations.push('This check validates package layout and local startup; physical-device and Bilibili business acceptance are separate.');
  report.status = 'passed';
  report.finishedAt = new Date().toISOString();
  report.artifact = app;
  await mkdir(path.dirname(reportPath), {recursive: true});
  await writeFile(reportPath, JSON.stringify(report, null, 2) + '\n');
  console.log(JSON.stringify({report: reportPath, status: report.status, checks: report.checks.length}, null, 2));
} catch (error) {
  report.status = 'failed';
  report.finishedAt = new Date().toISOString();
  report.failure = error instanceof Error ? error.stack : String(error);
  await mkdir(path.dirname(reportPath), {recursive: true});
  await writeFile(reportPath, JSON.stringify(report, null, 2) + '\n');
  console.error(report.failure);
  process.exitCode = 1;
}
