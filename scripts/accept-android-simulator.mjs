#!/usr/bin/env node
import {execFile as execFileCallback} from 'node:child_process';
import {createHash} from 'node:crypto';
import {mkdir, readFile, writeFile} from 'node:fs/promises';
import path from 'node:path';
import {promisify} from 'node:util';
import {fileURLToPath} from 'node:url';
import {DeviceRuntime} from '../packages/device/dist/runtime.js';
import {AndroidDriver} from '../packages/device/dist/index.js';
import {AndroidTreeReader} from '../packages/device/dist/android-tree.js';

const execFile = promisify(execFileCallback);
const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const evidenceRoot = path.resolve(repoRoot, '../work/vela-enterprise-goal/android');
const adb = '/Users/aeatho/Android/sdk/platform-tools/adb';
const expectedAvd = 'AndroidWorldAvd';
const demoPackage = 'dev.vela.demo';
const helperPackage = 'dev.mtest.helper';
const acceptanceCount = 20;
const sourceFiles = [
  'android-helper/src/dev/mtest/helper/TreeService.java',
  'agents/android/src/dev/mtest/helper/artemis/HierarchyDumper.java',
  'packages/device/src/android-tree.ts',
  'packages/device/src/index.ts',
  'packages/device/src/runtime.ts',
  'packages/device/src/runtime-contract.ts',
  'android-demo/src/dev/vela/demo/MainActivity.java',
  'scripts/build-helper.py',
  'scripts/accept-android-simulator.mjs',
];

function parseArgs(argv) {
  const phase = argv[0];
  if (!['baseline', 'post'].includes(phase)) {
    throw new Error('Usage: node scripts/accept-android-simulator.mjs <baseline|post> --device emulator-N [--install]');
  }
  let deviceId;
  let install = false;
  const rest = argv.slice(1);
  for (let index = 0; index < rest.length; index++) {
    if (rest[index] === '--device') {
      if (deviceId !== undefined || !rest[index + 1]) throw new Error('Provide exactly one --device emulator-N argument');
      deviceId = rest[++index];
    } else if (rest[index] === '--install') {
      if (install) throw new Error('The optional --install flag may be supplied only once');
      install = true;
    } else {
      throw new Error(`Unsupported argument: ${rest[index]}`);
    }
  }
  if (!/^emulator-\d+$/.test(deviceId ?? '')) throw new Error('An explicit --device emulator-N argument is required');
  return {phase, deviceId, install};
}

function sha256(bytes) {
  return createHash('sha256').update(bytes).digest('hex');
}

async function hashFile(relative) {
  const absolute = path.resolve(repoRoot, relative);
  if (!absolute.startsWith(repoRoot + path.sep)) throw new Error(`Unsafe source path in build manifest: ${relative}`);
  const bytes = await readFile(absolute);
  return {sha256: sha256(bytes), bytes: bytes.length};
}

async function verifyBuiltArtifact(apkRelative, manifestRelative, expectedPackage) {
  const manifest = JSON.parse(await readFile(path.join(repoRoot, manifestRelative), 'utf8'));
  const apk = await readFile(path.join(repoRoot, apkRelative));
  if (manifest.package !== expectedPackage || manifest.bytes !== apk.length || manifest.sha256 !== sha256(apk)) {
    throw new Error(`Refusing stale or invalid build artifact: ${manifestRelative}`);
  }
  for (const [relative, expected] of Object.entries(manifest.sourceFiles ?? {})) {
    const current = await hashFile(relative);
    if (current.sha256 !== expected) throw new Error(`Build artifact is stale for ${relative}; rebuild before acceptance`);
  }
  return {package: manifest.package, collectorRevision: manifest.collectorRevision, sha256: manifest.sha256, bytes: manifest.bytes};
}

async function adbRun(args, timeout = 15000) {
  try {
    const {stdout, stderr} = await execFile(adb, ['-s', deviceId, ...args], {
      cwd: repoRoot,
      encoding: 'utf8',
      timeout,
      maxBuffer: 16 * 1024 * 1024,
    });
    return {stdout: String(stdout).trim(), stderr: String(stderr).trim()};
  } catch (error) {
    const detail = error?.stderr || error?.stdout || error?.message || String(error);
    throw new Error(`adb -s ${deviceId} ${args.join(' ')} failed: ${String(detail).trim()}`);
  }
}

function assert(condition, message) {
  if (!condition) throw new Error(message);
}

async function emulatorIdentity() {
  const state = await adbRun(['get-state']);
  assert(state.stdout === 'device', `Only ${deviceId} is permitted; get-state returned ${state.stdout || state.stderr || '(empty)'}`);
  const [qemu, avdProp, model, release, sdk] = await Promise.all([
    adbRun(['shell', 'getprop', 'ro.kernel.qemu']),
    adbRun(['shell', 'getprop', 'ro.boot.qemu.avd_name']),
    adbRun(['shell', 'getprop', 'ro.product.model']),
    adbRun(['shell', 'getprop', 'ro.build.version.release']),
    adbRun(['shell', 'getprop', 'ro.build.version.sdk']),
  ]);
  const consoleAvd = await adbRun(['emu', 'avd', 'name']);
  const avdName = (avdProp.stdout || consoleAvd.stdout.split(/\r?\n/)[0] || '').trim();
  assert(qemu.stdout === '1', `Refusing non-emulator target ${deviceId}: ro.kernel.qemu=${qemu.stdout || '(empty)'}`);
  assert(avdName === expectedAvd, `Refusing unexpected AVD '${avdName || '(unknown)'}'; expected ${expectedAvd}`);
  return {serial: deviceId, kind: 'simulator', avdName, model: model.stdout, androidRelease: release.stdout, apiLevel: sdk.stdout};
}

async function settingsSnapshot() {
  const [enabled, services] = await Promise.all([
    adbRun(['shell', 'settings', 'get', 'secure', 'accessibility_enabled']),
    adbRun(['shell', 'settings', 'get', 'secure', 'enabled_accessibility_services']),
  ]);
  return {accessibilityEnabled: enabled.stdout, enabledAccessibilityServices: services.stdout};
}

function serviceIsEnabled(settings) {
  const services = settings.enabledAccessibilityServices.split(':');
  return settings.accessibilityEnabled === '1' && services.some(value =>
    value === `${helperPackage}/.TreeService` || value === `${helperPackage}/dev.mtest.helper.TreeService`);
}

function copySnapshot(snapshot) {
  return snapshot == null ? null : JSON.parse(JSON.stringify(snapshot));
}

function rowFeatures(snapshot) {
  const rows = (snapshot?.elements ?? [])
    .filter(element => /^场景\s*\d+$/.test(element.text ?? ''))
    .map(element => ({
      label: (element.text.match(/\d+/) ?? [''])[0],
      text: element.text,
      description: element.description,
      bounds: element.bounds,
    }));
  const labels = new Set(rows.map(row => row.label));
  const byLabel = new Map(rows.map(row => [row.label, row]));
  return {rows, labels: [...labels].sort((a, b) => Number(a) - Number(b)), byLabel};
}

function compareRows(before, after, expectedDirection) {
  const oldRows = rowFeatures(before);
  const newRows = rowFeatures(after);
  const added = newRows.labels.filter(label => !oldRows.labels.includes(label));
  const removed = oldRows.labels.filter(label => !newRows.labels.includes(label));
  const moved = [];
  for (const label of oldRows.labels) {
    const oldRow = oldRows.byLabel.get(label);
    const newRow = newRows.byLabel.get(label);
    if (newRow && JSON.stringify(oldRow.bounds) !== JSON.stringify(newRow.bounds)) moved.push(label);
  }
  const shared = oldRows.labels.filter(label => newRows.labels.includes(label));
  const directionDelta = shared
    .map(label => ({label, beforeY: oldRows.byLabel.get(label).bounds?.[1], afterY: newRows.byLabel.get(label).bounds?.[1]}))
    .filter(row => Number.isFinite(row.beforeY) && Number.isFinite(row.afterY) && row.beforeY !== row.afterY);
  const expectedMotion = expectedDirection === 'forward'
    ? directionDelta.some(row => row.afterY < row.beforeY) || added.some(label => Number(label) > Math.max(-1, ...oldRows.labels.map(Number)))
    : directionDelta.some(row => row.afterY > row.beforeY) || added.some(label => Number(label) < Math.min(Infinity, ...oldRows.labels.map(Number)));
  return {
    beforeLabels: oldRows.labels,
    afterLabels: newRows.labels,
    addedLabels: added,
    removedLabels: removed,
    movedLabels: moved,
    changed: added.length > 0 || removed.length > 0 || moved.length > 0,
    expectedMotion,
    rowEvidenceAvailable: oldRows.rows.length > 0 && newRows.rows.length > 0,
  };
}

function percentile(values, fraction) {
  if (!values.length) return null;
  const sorted = [...values].sort((a, b) => a - b);
  return sorted[Math.max(0, Math.ceil(fraction * sorted.length) - 1)];
}

async function writeReport(report) {
  await mkdir(evidenceRoot, {recursive: true});
  const stamp = new Date().toISOString().replaceAll(':', '').replaceAll('.', '-');
  const destination = path.join(evidenceRoot, `${report.phase}-${stamp}.json`);
  await writeFile(destination, `${JSON.stringify(report, null, 2)}\n`, {flag: 'wx', mode: 0o600});
  return destination;
}

const {phase, deviceId, install} = parseArgs(process.argv.slice(2));
const report = {
  schemaVersion: 1,
  phase,
  startedAt: new Date().toISOString(),
  device: {serial: deviceId, expectedAvd, kind: 'simulator', asserted: false},
  test: {
    appPackage: demoPackage,
    operationCountTarget: acceptanceCount,
    alternatingGestures: ['finger-up/content-forward', 'finger-down/content-backward'],
    gesture: {x: 0.5, fromY: 0.78, toY: 0.32, durationMs: 300},
    assertion: 'Each accepted sample requires a completed dispatched runtime act, a non-error after-tree, and changed Vela Demo row labels or bounds in the expected direction.',
    retryPolicy: 'No action retry. Stop the sequence on the first incomplete/ambiguous observation or operation.',
    budgetAndGuards: 'Use the built helper and public DeviceRuntime unchanged; do not inflate the 1500 ms collector read contract. Runtime owns freshness, foreground and stale-reference guards.',
  },
  exclusiveLease: `DeviceRuntime.open session lease on ${deviceId}`,
  settingsMutation: 'None: only read accessibility settings; installation uses the verified APKs and does not enable or rewrite services.',
  sourceHashes: {},
  rawObservations: [],
  setupOperations: [],
  operations: [],
  errors: [],
};

let runtime;
let session;
let driver;
let beforeSettings;
let finalSnapshot;
let completedAll = false;
const runtimeObservations = [];

try {
  for (const relative of sourceFiles) report.sourceHashes[relative] = await hashFile(relative);
  report.artifacts = {
    helper: await verifyBuiltArtifact('bin/mtest-helper.apk', 'bin/mtest-helper.json', helperPackage),
    demo: await verifyBuiltArtifact('bin/vela-demo.apk', 'bin/vela-demo.json', demoPackage),
  };
  report.device = {...await emulatorIdentity(), expectedAvd, asserted: true};
  beforeSettings = await settingsSnapshot();
  report.settingsBefore = beforeSettings;

  if (install) {
    const helperInstall = await adbRun(['install', '-r', path.join(repoRoot, 'bin/mtest-helper.apk')], 120000);
    assert(/\bSuccess\b/.test(helperInstall.stdout), `Verified helper installation failed: ${helperInstall.stdout} ${helperInstall.stderr}`);
    report.setupOperations.push({kind: 'install-helper', ...helperInstall, collectorRevision: report.artifacts.helper.collectorRevision});
    const demoInstall = await adbRun(['install', '-r', path.join(repoRoot, 'bin/vela-demo.apk')], 120000);
    assert(/\bSuccess\b/.test(demoInstall.stdout), `Verified Demo installation failed: ${demoInstall.stdout} ${demoInstall.stderr}`);
    report.setupOperations.push({kind: 'install-demo', ...demoInstall});
  }

  const installedPackages = await adbRun(['shell', 'pm', 'list', 'packages']);
  report.installedPackages = installedPackages.stdout.split(/\r?\n/).filter(Boolean);
  assert(report.installedPackages.includes(`package:${demoPackage}`), `Vela Demo is not installed on ${deviceId}`);
  assert(report.installedPackages.includes(`package:${helperPackage}`), `MTest helper is not installed on ${deviceId}`);
  assert(serviceIsEnabled(beforeSettings), 'MTest accessibility service is not enabled; enable it manually without replacing other enabled services, then rerun');

  const device = {id: deviceId, platform: 'android', kind: 'simulator', name: expectedAvd, status: 'device'};
  runtime = new DeviceRuntime(path.join(evidenceRoot, `.runtime-${phase}`), {
    discover: async () => [device],
    makeDriver: selected => {
      assert(selected.id === deviceId && selected.kind === 'simulator', 'Runtime attempted to select a non-assigned target');
      driver = new AndroidDriver(selected);
      const observe = driver.observe.bind(driver);
      driver.observe = async options => {
        const observation = await observe(options);
        runtimeObservations.push(copySnapshot({
          id: observation.id,
          at: observation.at,
          width: observation.width,
          height: observation.height,
          treeComplete: observation.treeComplete,
          treeScope: observation.treeScope,
          treeSource: observation.treeSource,
          treeError: observation.treeError,
          timings: observation.timings,
          elements: observation.elements,
          tree: observation.tree,
        }));
        return observation;
      };
      return driver;
    },
  });

  session = await runtime.open({
    deviceId,
    appId: demoPackage,
    owner: 'android-simulator-dynamic-observation-acceptance',
    launch: 'reuse',
    startupTimeoutMs: 15000,
  });
  assert(session.device.id === deviceId && session.device.kind === 'simulator', 'Runtime returned a different or non-simulator device');
  assert(session.observation, 'Runtime open did not return an initial observation');
  report.open = {sessionId: session.id, device: session.device, appId: session.appId, state: session.state};

  const reader = new AndroidTreeReader(driver, deviceId);
  try {
    report.helperHealth = await reader.health();
  } finally {
    await reader.close();
  }
  assert(report.helperHealth.collectorRevision === report.artifacts.helper.collectorRevision,
    `Installed helper revision ${report.helperHealth.collectorRevision} differs from built revision ${report.artifacts.helper.collectorRevision}`);

  const initialSnapshot = session.observation;
  assert(!initialSnapshot.treeError, `Initial Demo observation failed: ${initialSnapshot.treeError}`);
  report.initialSnapshot = copySnapshot(initialSnapshot);
  const startPageReceipt = await runtime.execute(session.id, 'acceptance-refresh-demo-start-page', 'snapshot', {});
  report.setupOperations.push({kind: 'refresh-demo-start-page', receipt: copySnapshot(startPageReceipt)});
  assert(startPageReceipt.status === 'completed' && startPageReceipt.result && !startPageReceipt.result.treeError,
    `Could not establish a fresh Vela Demo start-page precondition: ${startPageReceipt.error ?? startPageReceipt.status}`);
  let snapshot = startPageReceipt.result;
  report.settledStartSnapshot = copySnapshot(snapshot);
  const entry = snapshot.elements.find(element => element.text.trim() === '滚动诊断面板' || element.description.trim() === '滚动诊断面板');
  assert(entry, 'Action required: navigate within Vela Demo to its dashboard showing “滚动诊断面板”, then rerun; do not navigate outside Vela Demo. The harness will not guess how to leave an unexpected screen.');

  const setupReceipt = await runtime.execute(session.id, 'acceptance-open-scroll-panel', 'act', {
    snapshotId: snapshot.id,
    action: {type: 'tap', ref: entry.ref},
    observeAfter: true,
  });
  report.setupOperations.push({kind: 'open-scroll-panel', receipt: copySnapshot(setupReceipt)});
  assert(setupReceipt.status === 'completed' && setupReceipt.dispatched === true, `Opening the scroll panel failed: ${setupReceipt.error ?? setupReceipt.status}`);
  snapshot = setupReceipt.result?.observation;
  assert(snapshot && !snapshot.treeError, `Scroll-panel observation failed: ${snapshot?.treeError ?? 'missing observation'}`);
  const panelReady = await runtime.execute(session.id, 'acceptance-wait-scroll-panel', 'wait', {
    selector: {description: 'mtest-list'}, state: 'visible', stableMs: 100, timeoutMs: 5000,
  });
  report.setupOperations.push({kind: 'wait-scroll-panel', receipt: copySnapshot(panelReady)});
  assert(panelReady.status === 'completed', `Scroll panel did not become visible: ${panelReady.error ?? panelReady.status}`);
  snapshot = panelReady.result;
  const scrollContainer = snapshot.elements.find(element => element.scrollable && element.description === 'mtest-list');
  assert(scrollContainer, 'The Demo scroll scenario did not expose the expected scrollable mtest-list container');
  assert(rowFeatures(snapshot).rows.length > 0, 'The Demo scroll scenario did not expose any numbered visible rows');

  for (let index = 0; index < acceptanceCount; index++) {
    const expectedDirection = index % 2 === 0 ? 'forward' : 'backward';
    const traceStart = runtimeObservations.length;
    const started = performance.now();
    let receipt;
    try {
      receipt = await runtime.execute(session.id, `alternating-scroll-${String(index + 1).padStart(2, '0')}`, 'act', {
        snapshotId: snapshot.id,
        action: {
          type: 'swipe',
          fromX: 0.5,
          fromY: expectedDirection === 'forward' ? 0.78 : 0.32,
          toX: 0.5,
          toY: expectedDirection === 'forward' ? 0.32 : 0.78,
          durationMs: 300,
        },
        observeAfter: true,
      });
    } catch (error) {
      const operation = {
        index,
        expectedDirection,
        status: 'threw',
        wholeOperationWallMs: performance.now() - started,
        before: copySnapshot(snapshot),
        error: String(error),
        readEvidence: runtimeObservations.slice(traceStart),
        accepted: false,
      };
      report.operations.push(operation);
      report.errors.push({operation: index, error: String(error), dispatched: 'unknown; no retry'});
      break;
    }
    const after = receipt.result?.observation;
    const delta = compareRows(snapshot, after, expectedDirection);
    const reads = runtimeObservations.slice(traceStart);
    const finalRead = reads.at(-1);
    const reasons = [];
    if (receipt.status !== 'completed') reasons.push(`runtime status ${receipt.status}`);
    if (receipt.dispatched !== true) reasons.push('action was not reported as dispatched');
    if (!after) reasons.push('runtime act returned no after-observation');
    if (after?.treeError) reasons.push(`after-tree error ${after.treeError}`);
    if (!delta.rowEvidenceAvailable) reasons.push('numbered row evidence missing before or after the gesture');
    if (!delta.changed) reasons.push('no actual row-content or row-bounds change');
    if (!delta.expectedMotion) reasons.push(`row movement did not match expected ${expectedDirection} direction`);
    const accepted = reasons.length === 0;
    const deviceReadMs = finalRead?.timings?.totalMs ?? null;
    const runtimeObserveMs = after?.durationMs ?? null;
    const operation = {
      index,
      expectedDirection,
      status: receipt.status,
      dispatched: receipt.dispatched,
      error: receipt.error,
      errorCode: receipt.errorCode,
      nativeCalls: receipt.nativeCalls,
      wholeOperationMs: receipt.durationMs,
      wholeOperationWallMs: performance.now() - started,
      before: copySnapshot(snapshot),
      after: copySnapshot(after),
      rowDelta: {
        beforeLabels: delta.beforeLabels,
        afterLabels: delta.afterLabels,
        addedLabels: delta.addedLabels,
        removedLabels: delta.removedLabels,
        movedLabels: delta.movedLabels,
        changed: delta.changed,
        expectedMotion: delta.expectedMotion,
        rowEvidenceAvailable: delta.rowEvidenceAvailable,
      },
      readAttempts: reads.map(read => ({
        id: read.id,
        treeError: read.treeError,
        treeScope: read.treeScope,
        treeComplete: read.treeComplete,
        timings: read.timings,
        elementCount: read.elements?.length,
      })),
      postActionDeviceReadMs: deviceReadMs,
      postActionRuntimeObserveMs: runtimeObserveMs,
      accepted,
      rejectionReasons: reasons,
    };
    report.operations.push(operation);

    if (!accepted) {
      report.errors.push({operation: index, status: receipt.status, dispatched: receipt.dispatched, error: receipt.error, errorCode: receipt.errorCode, reasons});
      break;
    }
    snapshot = after;
    finalSnapshot = snapshot;
  }

  completedAll = report.operations.length === acceptanceCount && report.operations.every(operation => operation.accepted);
  const acceptedOps = report.operations.filter(operation => operation.accepted);
  const operationTimes = acceptedOps.map(operation => operation.wholeOperationMs).filter(Number.isFinite);
  const readTimes = acceptedOps.map(operation => operation.postActionDeviceReadMs).filter(Number.isFinite);
  const runtimeReadTimes = acceptedOps.map(operation => operation.postActionRuntimeObserveMs).filter(Number.isFinite);
  report.statistics = {
    attempted: report.operations.length,
    completeSamples: acceptedOps.length,
    targetSamples: acceptanceCount,
    eligibleForMedianAndP95: acceptedOps.length >= acceptanceCount,
    wholeOperationMs: {median: percentile(operationTimes, 0.5), p95: percentile(operationTimes, 0.95), samples: operationTimes},
    postActionDeviceReadMs: {median: percentile(readTimes, 0.5), p95: percentile(readTimes, 0.95), samples: readTimes},
    postActionRuntimeObserveMs: {median: percentile(runtimeReadTimes, 0.5), p95: percentile(runtimeReadTimes, 0.95), samples: runtimeReadTimes},
  };
  report.acceptancePassed = completedAll;

  if (completedAll && finalSnapshot) {
    const cleanup = await runtime.execute(session.id, 'acceptance-restore-demo-dashboard', 'act', {
      snapshotId: finalSnapshot.id,
      action: {type: 'back'},
      observeAfter: true,
    });
    report.setupOperations.push({kind: 'restore-demo-dashboard', receipt: copySnapshot(cleanup)});
    if (cleanup.status !== 'completed' || cleanup.dispatched !== true || cleanup.result?.observation?.treeError) {
      report.errors.push({kind: 'restore-demo-dashboard', status: cleanup.status, error: cleanup.error, errorCode: cleanup.errorCode});
      report.acceptancePassed = false;
    }
  }

  if (!report.acceptancePassed) throw new Error(`Simulator acceptance incomplete: ${report.statistics.completeSamples}/${acceptanceCount} valid alternating operations`);
} catch (error) {
  report.failure = String(error);
  if (!report.errors.some(item => item.error === report.failure)) report.errors.push({stage: 'harness', error: report.failure});
} finally {
  if (runtime) {
    try {
      if (session) await runtime.close(session.id);
    } catch (error) {
      report.errors.push({stage: 'runtime-close', error: String(error)});
      report.acceptancePassed = false;
    }
    try {
      const shutdown = await runtime.shutdown();
      report.runtimeShutdown = shutdown;
      if (!shutdown.closed || shutdown.errors?.length) {
        report.errors.push({stage: 'runtime-shutdown', error: JSON.stringify(shutdown)});
        report.acceptancePassed = false;
      }
    } catch (error) {
      report.errors.push({stage: 'runtime-shutdown', error: String(error)});
      report.acceptancePassed = false;
    }
  }
  if (report.device.asserted) {
    try {
      const logs = await adbRun(['logcat', '-d', '-v', 'threadtime', '-t', '1000', '-s', 'MTestCollector:V', 'ArtemisHierarchyDumper:V']);
      report.collectorLogcat = logs.stdout;
      report.collectorLogcatStderr = logs.stderr;
    } catch (error) {
      report.errors.push({stage: 'collector-logcat', error: String(error)});
    }
  }
  report.rawObservations = runtimeObservations;
  if (beforeSettings) {
    try {
      report.settingsAfter = await settingsSnapshot();
      report.settingsUnchanged = JSON.stringify(report.settingsBefore) === JSON.stringify(report.settingsAfter);
      if (!report.settingsUnchanged) report.errors.push({stage: 'settings-audit', error: 'Accessibility settings changed during acceptance; harness made no settings writes'});
    } catch (error) {
      report.errors.push({stage: 'settings-audit', error: String(error)});
    }
  }
  report.finishedAt = new Date().toISOString();
  report.acceptancePassed = report.acceptancePassed === true && report.errors.length === 0;
  try {
    report.evidenceFile = await writeReport(report);
    console.log(JSON.stringify({phase, acceptancePassed: report.acceptancePassed, evidenceFile: report.evidenceFile, failure: report.failure, statistics: report.statistics}, null, 2));
  } catch (error) {
    console.error(`Could not save acceptance evidence: ${String(error)}`);
    process.exitCode = 1;
  }
}

if (!report.acceptancePassed) process.exitCode = 1;
