import {createHash, randomUUID} from 'node:crypto';
import {copyFile, cp, lstat, mkdir, mkdtemp, readFile, readdir, rename, rm, writeFile} from 'node:fs/promises';
import path from 'node:path';
import {fileURLToPath} from 'node:url';
import {parseArgs} from 'node:util';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const {values}=parseArgs({options:{source:{type:'string'},output:{type:'string'}}});
const source = path.resolve(values.source??path.join(root, 'bin'));
const packageDir = path.join(root, 'packages/device');
const destination = path.resolve(values.output??path.join(packageDir, 'assets'));
const stageParent=path.dirname(destination);await mkdir(stageParent,{recursive:true});
const allowed = ['inventory.json', 'host-ocr', 'ios-wda', 'harmony-runner', 'notices', 'vilox-helper.apk', 'vilox-helper.json', 'scrcpy-server.jar'];
const notices = [
  ['third_party/artemis/LICENSE', 'ARTEMIS-LICENSE'],
  ['third_party/scrcpy/LICENSE', 'SCRCPY-LICENSE'],
  ['agents/android/PROVENANCE.md', 'ARTEMIS-PROVENANCE.md'],
  ['android-helper/PROVENANCE.md', 'ANDROID-HELPER-PROVENANCE.md'],
  ['vendor/WebDriverAgent/LICENSE', 'WDA-LICENSE'],
  ['vendor/WebDriverAgent/VILOX_PATCHES.md', 'WDA-PATCHES.md'],
];
const sha256 = bytes => createHash('sha256').update(bytes).digest('hex');
const fail = message => { throw new Error(`Native asset staging: ${message}`); };
function safe(relative) {
  if (typeof relative !== 'string' || !relative || path.isAbsolute(relative) || relative.includes('\\') || relative.split('/').some(part => !part || part === '.' || part === '..')) fail(`unsafe path ${JSON.stringify(relative)}`);
  if (/(^|\/)(physical|debug-iphoneos|iphoneos)(\/|$)/i.test(relative) || /\.(mobileprovision|p12|p8|key|pem|cer|csr)$/i.test(relative)) fail(`device-specific signing product is not distributable: ${relative}`);
  return relative;
}
async function bytes(file, label) {
  const info = await lstat(file);
  if (!info.isFile() || info.isSymbolicLink()) fail(`${label} is not a regular file`);
  const data = await readFile(file);
  return {data, bytes: data.length, sha256: sha256(data)};
}
async function inventory(directory) {
  const files = [];
  async function visit(current, relative = '') {
    for (const entry of await readdir(current, {withFileTypes: true})) {
      const child = relative ? `${relative}/${entry.name}` : entry.name;
      safe(child);
      const full = path.join(current, entry.name);
      const info = await lstat(full);
      if (info.isSymbolicLink()) fail(`symlink is not allowed: ${child}`);
      if (info.isDirectory()) await visit(full, child);
      else if (info.isFile()) { const value = await readFile(full); files.push({path: child, bytes: value.length, sha256: sha256(value)}); }
      else fail(`unsupported entry: ${child}`);
    }
  }
  await visit(directory);
  return files.sort((a, b) => a.path.localeCompare(b.path));
}
async function verifySources(sourceFiles, label) {
  if (!sourceFiles || typeof sourceFiles !== 'object' || Array.isArray(sourceFiles) || !Object.keys(sourceFiles).length) fail(`${label} has no source provenance`);
  for (const [relative, expected] of Object.entries(sourceFiles)) {
    safe(relative);
    if (!/^[a-f0-9]{64}$/.test(expected)) fail(`${label} source hash is invalid: ${relative}`);
    const actual = await bytes(path.join(root, ...relative.split('/')), `${label} source ${relative}`);
    if (actual.sha256 !== expected) fail(`${label} is stale: ${relative}`);
  }
}
async function copyVerified(from, to, label, expected) {
  const before = await bytes(from, label);
  if (expected && (before.bytes !== expected.bytes || before.sha256 !== expected.sha256)) fail(`${label} bytes/hash mismatch`);
  await mkdir(path.dirname(to), {recursive: true});
  await copyFile(from, to);
  const after = await bytes(to, `copied ${label}`);
  if (before.bytes !== after.bytes || before.sha256 !== after.sha256) fail(`${label} changed while copying`);
}

let previous;
const temporary = await mkdtemp(path.join(stageParent, '.native-assets-stage-'));
try {
  const helperMetadataFile = path.join(source, 'vilox-helper.json');
  const helperMetadata = JSON.parse((await readFile(helperMetadataFile, 'utf8')));
  if (helperMetadata.package !== 'dev.vilox.helper' || helperMetadata.protocol !== 1 || !/^[a-f0-9]{64}$/.test(helperMetadata.sha256 ?? '')) fail('Android helper metadata is invalid');
  await verifySources(helperMetadata.sourceFiles, 'Android helper');
  await copyVerified(path.join(source, 'vilox-helper.apk'), path.join(temporary, 'vilox-helper.apk'), 'Android helper APK', helperMetadata);
  await copyVerified(helperMetadataFile, path.join(temporary, 'vilox-helper.json'), 'Android helper metadata');
  const sourceLock=JSON.parse(await readFile(path.join(root,'third_party/source-lock.json'),'utf8'));
  const captureServer=sourceLock.sources.find(source=>source.project==='Genymobile/scrcpy'&&source.version==='3.3.3')?.files.find(file=>file.vendored==='third_party/scrcpy/scrcpy-server.jar');
  if(!captureServer)fail('Pinned Android capture server is missing');
  const captureSource=path.join(root,captureServer.vendored);
  if((await bytes(captureSource,'Android capture server')).sha256!==captureServer.sha256)fail('Android capture server hash differs');
  await copyVerified(captureSource,path.join(temporary,'scrcpy-server.jar'),'Android capture server');

  // Host OCR ships separately from device backends; only actually built slices are admitted.
  const hostRoot=path.join(source,'host-ocr');
  const hostArchitectures=await readdir(hostRoot);
  if(!hostArchitectures.length||hostArchitectures.some(name=>!['darwin-arm64','darwin-x64'].includes(name)))fail('Host OCR architecture set is invalid');
  for(const name of hostArchitectures){
    const directory=path.join(hostRoot,name),manifest=JSON.parse(await readFile(path.join(directory,'manifest.json'),'utf8'));
    if(manifest.schema!==1||manifest.kind!=='vilox-host-screen-text'||manifest.protocolVersion!==1||manifest.provider!=='apple-vision'||manifest.platform!=='darwin'||name!=='darwin-'+manifest.arch||manifest.file!=='vilox-screen-text'||manifest.minimumMacOS!=='13.0'||manifest.architecture!==(manifest.arch==='x64'?'x86_64':'arm64'))fail('Host OCR manifest is invalid');
    if(JSON.stringify((await readdir(directory)).sort())!==JSON.stringify(['manifest.json','vilox-screen-text']))fail('Host OCR file membership differs');
    if(JSON.stringify(Object.keys(manifest.sourceFiles??{}).sort())!==JSON.stringify(['host-ocr/main.swift','scripts/build-host-ocr.mjs']))fail('Host OCR source membership differs');
    await verifySources(manifest.sourceFiles,'Host OCR');
    const executable=path.join(directory,manifest.file),info=await lstat(executable);
    if(!(info.mode&0o111))fail('Host OCR helper is not executable');
    await copyVerified(executable,path.join(temporary,'host-ocr',name,manifest.file),'Host OCR executable',manifest);
    await copyVerified(path.join(directory,'manifest.json'),path.join(temporary,'host-ocr',name,'manifest.json'),'Host OCR manifest');
  }

  // Consumers sign TestKit on their own Mac. Never ship account-bound HAPs or profiles.
  const harmonySource = path.join(temporary, 'harmony-runner', 'source');
  for (const relative of ['harmony-runner/Capture.test.ets', 'scripts/build-harmony-runner.mjs', 'skills/vilox-testing/assets/vilox-icon.png']) {
    const expected = await bytes(path.join(root, relative), 'Harmony runner source ' + relative);
    await copyVerified(path.join(root, relative), path.join(harmonySource, ...relative.split('/')), 'Harmony runner source ' + relative, expected);
  }

  const wda = path.join(source, 'ios-wda', 'simulator');
  const wdaManifest = JSON.parse(await readFile(path.join(wda, 'manifest.json'), 'utf8'));
  if (wdaManifest.kind !== 'simulator' || wdaManifest.backend !== 'vilox-vendored-wda' || wdaManifest.frameStream !== 'authenticated-loopback-mjpeg' || wdaManifest.snapshotSource !== 'xctest-paired-raw-values-v2' || !/^[A-Za-z0-9_.-]+\.xctestrun$/.test(wdaManifest.xctestrun ?? '')) fail('Simulator WDA metadata is invalid or has no authenticated stream/full-value snapshot contract');
  await verifySources(wdaManifest.sourceFiles, 'Simulator WDA');
  const wdaFiles = await inventory(wda);
  if (!wdaManifest.productFiles || typeof wdaManifest.productFiles !== 'object' || Array.isArray(wdaManifest.productFiles)) fail('Simulator WDA has no product inventory');
  const actualProducts = Object.fromEntries(wdaFiles.filter(file => file.path !== 'manifest.json').map(file => [file.path, {bytes: file.bytes, sha256: file.sha256}]));
  const productNames = Object.keys(actualProducts).sort(), declaredNames = Object.keys(wdaManifest.productFiles).sort();
  if (JSON.stringify(productNames) !== JSON.stringify(declaredNames) || productNames.some(name => JSON.stringify(actualProducts[name]) !== JSON.stringify(wdaManifest.productFiles[name]))) fail('Simulator WDA product inventory is stale');
  const required = [
    `Products/${wdaManifest.xctestrun}`,
    'Products/Debug-iphonesimulator/WebDriverAgentRunner-Runner.app/Info.plist',
    'Products/Debug-iphonesimulator/WebDriverAgentRunner-Runner.app/WebDriverAgentRunner-Runner',
    'Products/Debug-iphonesimulator/WebDriverAgentRunner-Runner.app/PlugIns/WebDriverAgentRunner.xctest/Info.plist',
    'Products/Debug-iphonesimulator/WebDriverAgentRunner-Runner.app/PlugIns/WebDriverAgentRunner.xctest/WebDriverAgentRunner',
  ];
  for (const name of required) if (!wdaFiles.some(file => file.path === name)) fail(`Simulator WDA is missing ${name}`);
  await mkdir(path.join(temporary, 'ios-wda'), {recursive: true});
  await cp(wda, path.join(temporary, 'ios-wda', 'simulator'), {recursive: true, force: false, errorOnExist: true});
  const copiedWda = await inventory(path.join(temporary, 'ios-wda', 'simulator'));
  if (JSON.stringify(copiedWda) !== JSON.stringify(wdaFiles)) fail('Simulator WDA changed while copying');

  // iPhone signing happens on the consumer's Mac, using the same licensed sources.
  const wdaSource = path.join(temporary, 'ios-wda', 'source');
  for (const [relative, sha256] of Object.entries(wdaManifest.sourceFiles)) {
    const original = path.join(root, ...relative.split('/'));
    const expected = await bytes(original, `WDA build source ${relative}`);
    if (expected.sha256 !== sha256) fail(`WDA build source changed: ${relative}`);
    await copyVerified(original, path.join(wdaSource, ...relative.split('/')), `WDA build source ${relative}`, expected);
  }
  await writeFile(path.join(wdaSource, 'source-manifest.json'), JSON.stringify({upstreamCommit: wdaManifest.upstreamCommit, sourceFiles: wdaManifest.sourceFiles}, null, 2) + '\n', {flag: 'wx'});

  for (const [relative, name] of notices) await copyVerified(path.join(root, relative), path.join(temporary, 'notices', name), name);
  const files = await inventory(temporary);
  const manifest = {schema: 1, kind: 'vilox-native-assets', files};
  await writeFile(path.join(temporary, 'inventory.json'), JSON.stringify(manifest, null, 2) + '\n', {flag: 'wx', mode: 0o644});

  try {
    const info = await lstat(destination);
    if (!info.isDirectory() || info.isSymbolicLink()) fail('existing destination is not a regular directory');
    for (const name of await readdir(destination)) if (!allowed.includes(name)) fail(`refusing to remove unowned output ${name}`);
    previous = path.join(stageParent, `.native-assets-backup-${process.pid}-${randomUUID()}`);
    await rename(destination, previous);
  } catch (error) { if (error.code !== 'ENOENT') throw error; }
  try { await rename(temporary, destination); }
  catch (error) {
    if (previous) await rename(previous, destination);
    throw error;
  }
  if (previous) await rm(previous, {recursive: true, force: false});
  console.log(`Staged ${files.length} verified device asset files at ${destination}`);
} catch (error) {
  await rm(temporary, {recursive: true, force: true});
  throw error;
}
