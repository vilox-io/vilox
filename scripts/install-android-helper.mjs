import {readFile, mkdir} from 'node:fs/promises';
import {createHash} from 'node:crypto';
import {execFile as callback} from 'node:child_process';
import {promisify} from 'node:util';
import {fileURLToPath} from 'node:url';
import path from 'node:path';
import os from 'node:os';

const execFile = promisify(callback);
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const deviceId = process.argv[2];
if (!deviceId || deviceId.startsWith('-') || process.argv.length !== 3) throw new Error('Usage: node scripts/install-android-helper.mjs SERIAL');
const metadata = JSON.parse(await readFile(path.join(root, 'bin/vilox-helper.json'), 'utf8'));
const hash = async file => createHash('sha256').update(await readFile(file)).digest('hex');
const apk = path.join(root, 'bin/vilox-helper.apk');
if (await hash(apk) !== metadata.sha256) throw new Error('Helper APK checksum mismatch');
for (const [source, expected] of Object.entries(metadata.sourceFiles)) if (await hash(path.join(root, source)) !== expected) throw new Error(`Stale helper APK: ${source}`);
const adb = process.env.VILOX_ADB_PATH ?? path.join(os.homedir(), 'Android/sdk/platform-tools/adb');
const workspace = path.join(root, 'outputs', 'helper-install');
await mkdir(workspace, {recursive: true});
const {DeviceLock} = await import('../packages/device/dist/index.js');
const lock = new DeviceLock();
await lock.acquire({file: (...parts) => path.join(workspace, ...parts)}, deviceId);
try {
  const run = (args, timeout = 30000) => execFile(adb, ['-s', deviceId, ...args], {timeout, maxBuffer: 4 * 1024 * 1024});
  const listed = await run(['get-state']);
  if (listed.stdout.trim() !== 'device') throw new Error('Selected Android device is not online');
  const installed = await run(['install', '--no-incremental', '-r', apk], 120000);
  if (!installed.stdout.includes('Success')) throw new Error(`Helper install failed: ${installed.stdout} ${installed.stderr}`);
  const user = (await run(['shell', 'am', 'get-current-user'])).stdout.trim();
  const packagePath = (await run(['shell', 'pm', 'path', '--user', user, metadata.package])).stdout.split('\n').find(line => line.includes('/base.apk'))?.replace(/^package:/, '').trim();
  if (!packagePath) throw new Error('Installed helper base.apk was not found');
  const installedHash = (await run(['shell', 'sha256sum', packagePath])).stdout.trim().split(/\s+/)[0];
  if (installedHash !== metadata.sha256) throw new Error('Installed helper bytes differ from the built artifact');
  const enabled = (await run(['shell', 'settings', 'get', 'secure', 'enabled_accessibility_services'])).stdout.includes('dev.vilox.helper');
  if (!enabled) await run(['shell', 'am', 'start', '-n', 'dev.vilox.helper/.MainActivity']);
  console.log(JSON.stringify({deviceId, package: metadata.package, sha256: installedHash, accessibilityEnabled: enabled, next: enabled ? 'ready' : 'enable Vilox Device Helper in Accessibility settings'}, null, 2));
} finally { await lock.release(); }
