import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  source, config, fakeBackend, fakeEditor, deferred, actRequest, nativeLayout
} from './native-lane-harness.mjs';

async function runtimeFor(fake, editor = fakeEditor()) {
  const runtime = new source.NativeRuntime(config, fake.backend, editor, () => {});
  const sessionId = (await runtime.hello(config.deviceId)).session.sessionId;
  return { runtime, sessionId };
}

test('a preview screenshot settles before tap dispatch, and pending operations drop preview frames', async () => {
  const fake = fakeBackend();
  const screen = deferred();
  const entered = deferred();
  fake.hooks.screenCap = () => {
    entered.resolve();
    return screen.promise;
  };
  const { runtime, sessionId } = await runtimeFor(fake);

  const preview = fake.backend.previewScreenshot();
  assert.equal(fake.lane.exclusiveHeld(), false);
  await entered.promise;
  assert.equal(fake.lane.exclusiveHeld(), false);

  const pending = runtime.act(actRequest(sessionId));
  await Promise.resolve();
  assert.equal(fake.screenCapCalls, 1, 'operation waited behind the in-flight preview');
  assert.equal(fake.count('click:start'), 0, 'tap was not dispatched during the preview');

  // MJPEG's next scheduled cycle drops immediately while tap owns the waiter.
  const dropped = await fake.backend.previewScreenshot();
  assert.equal(dropped, undefined);
  assert.equal(fake.screenCapCalls, 1);
  assert.equal(fake.previewDrops, 1);

  screen.resolve(new ArrayBuffer(24));
  await preview;
  const result = await pending;
  assert.equal(result.effect, 'applied');
  assert.equal(result.failure, undefined);
  assert.ok(fake.eventSequence('screenCap:end') < fake.eventSequence('click:start'));
  assert.equal(fake.maxActive, 1, 'preview, dispatch, and cleanup remained serialized');
  assert.equal(fake.lane.exclusiveHeld(), false);
  assert.equal(runtime.session.status().state, 'idle');
});

test('observe waits for preview and completes without CAPTURE_FAILED or cleanup overlap', async () => {
  const fake = fakeBackend();
  const screen = deferred();
  const entered = deferred();
  fake.hooks.screenCap = () => {
    entered.resolve();
    return screen.promise;
  };
  const { runtime, sessionId } = await runtimeFor(fake);

  const preview = fake.backend.previewScreenshot();
  await entered.promise;
  const observing = runtime.observe(sessionId, 'combined');
  await Promise.resolve();
  assert.equal(fake.count('layout:start'), 0, 'observe did not enter the UiTest lane during preview');
  assert.equal((await fake.backend.previewScreenshot()), undefined);

  screen.resolve(new ArrayBuffer(24));
  await preview;
  const capture = await observing;
  assert.equal(capture.appContext, 'dev.vilox.demo');
  assert.equal(capture.treeComplete, true);
  assert.ok(fake.eventSequence('screenCap:end') < fake.eventSequence('layout:start'));
  assert.ok(fake.eventSequence('screenshot:end') < fake.eventSequence('cleanup:begin'));
  assert.equal(fake.maxActive, 1);
  assert.equal(fake.count('cleanup:begin'), 1, 'a read performs one exclusive cleanup');
  assert.equal(runtime.session.status().state, 'idle');
});

test('an operation whose deadline expires behind preview never dispatches input', async () => {
  const fake = fakeBackend();
  const screen = deferred();
  const entered = deferred();
  fake.hooks.screenCap = () => {
    entered.resolve();
    return screen.promise;
  };
  const { runtime, sessionId } = await runtimeFor(fake);

  const preview = fake.backend.previewScreenshot();
  await entered.promise;
  const result = await runtime.act(actRequest(sessionId, 'action-1', '1', 25));
  assert.equal(result.failure, 'TIMEOUT');
  assert.equal(result.effect, 'not_applied');
  assert.equal(fake.count('click:start'), 0);
  assert.equal(fake.cleanupCalls, 0);
  assert.equal(fake.lane.exclusiveHeld(), false);

  screen.resolve(new ArrayBuffer(24));
  await preview;
  assert.equal(runtime.session.status().state, 'idle');
});

test('cleanup keeps exclusive ownership until it settles and drops preview frames', async () => {
  const fake = fakeBackend();
  const cleanupEntered = deferred();
  const releaseCleanup = deferred();
  fake.hooks.cleanup = async () => {
    cleanupEntered.resolve();
    await releaseCleanup.promise;
  };
  const { runtime, sessionId } = await runtimeFor(fake);

  const observing = runtime.observe(sessionId, 'combined');
  await cleanupEntered.promise;
  assert.equal(fake.lane.exclusiveHeld(), true);
  assert.equal(await fake.backend.previewScreenshot(), undefined);
  assert.equal(fake.screenCapCalls, 0);

  const queued = fake.backend.acquireOperation(1000);
  let queuedLease;
  queued.then(lease => { queuedLease = lease; });
  await Promise.resolve();
  assert.equal(queuedLease, undefined, 'a new operation cannot enter during cleanup');
  assert.equal(fake.lane.exclusiveHeld(), true);

  releaseCleanup.resolve();
  const capture = await observing;
  assert.equal(capture.treeComplete, true);
  queuedLease = await queued;
  assert.ok(fake.eventSequence('cleanup:end') > 0);
  assert.equal(fake.lane.exclusiveHeld(), true, 'the queued operation receives the lane after cleanup releases it');
  queuedLease.release();
  assert.equal(fake.lane.exclusiveHeld(), false);
  assert.equal(fake.maxActive, 1);
});

test('stopping during cleanup does not release the lane before cleanup settles', async () => {
  const fake = fakeBackend();
  const cleanupEntered = deferred();
  const releaseCleanup = deferred();
  fake.hooks.cleanup = async () => {
    cleanupEntered.resolve();
    await releaseCleanup.promise;
  };
  const { runtime, sessionId } = await runtimeFor(fake);

  const observing = runtime.observe(sessionId, 'combined');
  await cleanupEntered.promise;
  const cleanupBegin = fake.eventSequence('cleanup:begin');
  const stopped = runtime.stop(sessionId);
  assert.equal(stopped.state, 'stopping');
  assert.equal(fake.lane.exclusiveHeld(), true);
  assert.equal(await fake.backend.previewScreenshot(), undefined);
  assert.equal(fake.count('cleanup:end', cleanupBegin), 0);

  const queued = fake.backend.acquireOperation(1000);
  let queuedLease;
  queued.then(lease => { queuedLease = lease; });
  await Promise.resolve();
  assert.equal(queuedLease, undefined, 'cleanup retains the lane after session stop');
  assert.equal(fake.lane.exclusiveHeld(), true);

  releaseCleanup.resolve();
  await assert.rejects(observing, error => error instanceof source.ExecutionStopped);
  const lease = await queued;
  assert.equal(fake.count('cleanup:end', cleanupBegin), 1);
  assert.equal(runtime.status(sessionId).state, 'stopped');
  assert.equal(fake.lane.exclusiveHeld(), true);
  assert.equal(await fake.backend.previewScreenshot(), undefined);
  lease.release();
  assert.equal(fake.lane.exclusiveHeld(), false);
  assert.equal(fake.maxActive, 1);
});

test('a deferred preview releases the lane only after settling, then cleanup acquires it', async () => {
  const fake = fakeBackend();
  const screen = deferred();
  const entered = deferred();
  fake.hooks.screenCap = () => {
    entered.resolve();
    return screen.promise;
  };
  const preview = fake.backend.previewScreenshot();
  await entered.promise;
  const cleanup = fake.backend.cleanup(true);
  let cleanupDone = false;
  cleanup.then(() => { cleanupDone = true; });
  await Promise.resolve();
  assert.equal(cleanupDone, false);
  assert.equal(await fake.backend.previewScreenshot(), undefined);

  screen.resolve(new ArrayBuffer(24));
  await preview;
  await cleanup;
  assert.ok(fake.eventSequence('screenCap:end') < fake.eventSequence('cleanup:begin'));
  assert.equal(fake.maxActive, 1);
  assert.equal(fake.lane.exclusiveHeld(), false);
});

test('a rejected SDK promise clears inFlight, runs cleanup once, preserves unknown effect, and admits the next call', async () => {
  const fake = fakeBackend();
  const click = deferred();
  const entered = deferred();
  fake.hooks.click = () => {
    entered.resolve();
    return click.promise;
  };
  const { runtime, sessionId } = await runtimeFor(fake);

  const pending = runtime.act(actRequest(sessionId));
  await entered.promise;
  const task = runtime.session.active;
  assert.equal(task.inFlight, true);
  assert.equal(task.effectUncertain, false);
  const cleanupBefore = fake.cleanupCalls;
  const clickStart = fake.eventSequence('click:start');

  click.reject(new Error('lost native click completion'));
  const result = await pending;
  assert.equal(result.effect, 'unknown');
  assert.equal(result.failure, 'INJECTION_UNCONFIRMED');
  assert.equal(task.inFlight, false);
  assert.equal(task.effectUncertain, true);
  assert.equal(fake.cleanupCalls - cleanupBefore, 1, 'cleanup ran exactly once after the rejected promise');
  assert.equal(fake.count('cleanup:begin', clickStart), 1);
  assert.equal(runtime.session.status().state, 'idle');
  assert.equal(fake.lane.exclusiveHeld(), false);

  fake.hooks.click = undefined;
  const capture = await runtime.observe(sessionId, 'combined');
  assert.equal(capture.appContext, 'dev.vilox.demo');
  assert.equal(runtime.session.status().state, 'idle');
});

test('a synchronous pre-dispatch throw still cleans up without claiming an uncertain effect', async () => {
  const fake = fakeBackend();
  const entered = deferred();
  fake.hooks.click = () => {
    entered.resolve();
    throw new Error('synchronous pre-dispatch failure');
  };
  const { runtime, sessionId } = await runtimeFor(fake);

  const result = await runtime.act(actRequest(sessionId));
  assert.equal(result.effect, 'not_applied');
  assert.notEqual(result.failure, 'INJECTION_UNCONFIRMED');
  assert.equal(fake.count('cleanup:begin', fake.eventSequence('click:throw')), 1);
  assert.equal(fake.count('click:start'), 1);
  assert.equal(runtime.session.status().state, 'idle');

  fake.hooks.click = undefined;
  const capture = await runtime.observe(sessionId, 'combined');
  assert.equal(capture.treeComplete, true);
});

test('a rejected layout promise runs one cleanup and admits a later observe', async () => {
  const fake = fakeBackend();
  const layout = deferred();
  const entered = deferred();
  fake.hooks.layout = () => {
    entered.resolve();
    return layout.promise;
  };
  const { runtime, sessionId } = await runtimeFor(fake);

  const observing = runtime.observe(sessionId, 'combined');
  await entered.promise;
  const cleanupBefore = fake.cleanupCalls;
  layout.reject(new Error('layout completion lost'));
  await assert.rejects(observing, error =>
    error instanceof source.NativeObservationFailure &&
    error.code === source.ObservationFailureCode.CaptureFailed);
  assert.equal(fake.cleanupCalls - cleanupBefore, 1);
  assert.equal(runtime.session.status().state, 'idle');
  assert.equal(fake.lane.exclusiveHeld(), false);

  fake.hooks.layout = undefined;
  const capture = await runtime.observe(sessionId, 'combined');
  assert.equal(capture.appContext, 'dev.vilox.demo');
  assert.equal(runtime.session.status().state, 'idle');
});

test('ExecutionSession separates settled promise state from effect uncertainty', async () => {
  const session = new source.ExecutionSession('session-1');
  const command = {
    protocolVersion: '2.0.0', requestId: 'request-1', sessionId: 'session-1', sequence: '1',
    operation: 'tap', params: {}, timeoutMs: 1000
  };

  const rejected = session.begin(command);
  rejected.deadline = performance.now() + 1000;
  const deferredClick = deferred();
  const rejecting = session.step(rejected, () => deferredClick.promise);
  assert.equal(rejected.inFlight, true);
  assert.equal(rejected.effectUncertain, false);
  deferredClick.reject(new Error('callback rejected'));
  await assert.rejects(rejecting);
  assert.equal(rejected.inFlight, false);
  assert.equal(rejected.effectUncertain, true);
  assert.equal(rejected.completedEffects, 0);
  session.finish(rejected);

  const synchronous = session.begin({ ...command, sequence: '2' });
  synchronous.deadline = performance.now() + 1000;
  await assert.rejects(session.step(synchronous, () => { throw new Error('before dispatch'); }));
  assert.equal(synchronous.inFlight, false);
  assert.equal(synchronous.effectUncertain, false);
  assert.equal(synchronous.completedEffects, 0);
  session.finish(synchronous);
});

test('execute clears inFlight on a rejected SDK promise, preserves SDK completion uncertainty, and cleans once', async () => {
  const fake = fakeBackend();
  const press = deferred();
  const entered = deferred();
  fake.hooks.triggerKey = () => {
    entered.resolve();
    return press.promise;
  };
  const { runtime, sessionId } = await runtimeFor(fake);
  const command = {
    protocolVersion: '2.0.0', requestId: 'execute-1', sessionId, sequence: '1',
    timeoutMs: 2000, operation: 'key', params: { app: 'dev.vilox.demo', key: 'Home' }
  };

  const pending = runtime.execute(command);
  await entered.promise;
  const task = runtime.session.active;
  assert.equal(task.inFlight, true);
  const cleanupBefore = fake.cleanupCalls;
  press.reject(new Error('lost home completion'));
  const reply = await pending;
  assert.equal(reply.status, 'interrupted');
  assert.equal(reply.code, 'NATIVE_SDK_COMPLETION_UNCONFIRMED');
  assert.equal(task.inFlight, false);
  assert.equal(task.effectUncertain, true);
  assert.equal(fake.cleanupCalls - cleanupBefore, 1);
  assert.equal(runtime.session.status().state, 'idle');
  assert.equal(fake.lane.exclusiveHeld(), false);

  const capture = await runtime.observe(sessionId, 'combined');
  assert.equal(capture.treeComplete, true);
});

test('launch rejects consistently for unconfirmed settlement, confirmed failure, and synchronous pre-dispatch throws', async () => {
  // The editor cannot prove its dispatched launch settled: retain SDK uncertainty.
  const unconfirmed = fakeBackend();
  const editor = fakeEditor();
  editor.settled = false;
  const firstLaunch = deferred();
  const firstEntered = deferred();
  editor.launch = () => {
    firstEntered.resolve();
    return firstLaunch.promise;
  };
  const first = await runtimeFor(unconfirmed, editor);
  const launchCommand = (sessionId, requestId, sequence) => ({
    protocolVersion: '2.0.0', requestId, sessionId, sequence, timeoutMs: 2000,
    operation: 'launch', params: { app: 'dev.vilox.demo', abilityName: 'EntryAbility' }
  });
  const unconfirmedPending = first.runtime.execute(launchCommand(first.sessionId, 'launch-1', '1'));
  await firstEntered.promise;
  const task = first.runtime.session.active;
  assert.equal(task.inFlight, true);
  const cleanupBefore = unconfirmed.cleanupCalls;
  firstLaunch.reject(new Error('launch completion lost'));
  const interrupted = await unconfirmedPending;
  assert.equal(interrupted.status, 'interrupted');
  assert.equal(interrupted.code, 'NATIVE_SDK_COMPLETION_UNCONFIRMED');
  assert.equal(task.inFlight, false);
  assert.equal(task.effectUncertain, true);
  assert.equal(unconfirmed.cleanupCalls - cleanupBefore, 1);
  assert.equal(first.runtime.session.status().state, 'idle');

  // A confirmed launch failure keeps its explicit failed completion and clears uncertainty.
  const confirmed = fakeBackend();
  const confirmedEditor = fakeEditor();
  const secondLaunch = deferred();
  const secondEntered = deferred();
  confirmedEditor.launch = () => {
    secondEntered.resolve();
    return secondLaunch.promise;
  };
  const second = await runtimeFor(confirmed, confirmedEditor);
  const confirmedPending = second.runtime.execute(launchCommand(second.sessionId, 'launch-2', '1'));
  await secondEntered.promise;
  const confirmedTask = second.runtime.session.active;
  secondLaunch.reject(new Error('launch command rejected after settlement'));
  const failed = await confirmedPending;
  assert.equal(failed.status, 'failed');
  assert.equal(failed.code, 'aa_start_completed_error');
  assert.equal(confirmedTask.inFlight, false);
  assert.equal(confirmedTask.effectUncertain, false);
  assert.equal(confirmed.cleanupCalls, 1);
  assert.equal(second.runtime.session.status().state, 'idle');

  // A synchronous throw before editor.launch returns a promise is not an effect.
  const synchronous = fakeBackend();
  const syncEditor = fakeEditor();
  syncEditor.launch = () => { throw new Error('launch rejected before dispatch'); };
  const third = await runtimeFor(synchronous, syncEditor);
  const rejected = await third.runtime.execute(launchCommand(third.sessionId, 'launch-3', '1'));
  assert.equal(rejected.status, 'rejected');
  assert.equal(rejected.code, 'NATIVE_OPERATION_FAILED');
  assert.equal(synchronous.cleanupCalls, 1);
  assert.equal(third.runtime.session.status().state, 'idle');
});

test('the fake backend fixture remains deterministic', () => {
  const fake = fakeBackend();
  assert.equal(fake.maxActive, 0);
  assert.deepEqual(JSON.parse(JSON.stringify(nativeLayout({ hash: 'x' }))).children[0].attributes.hashcode, 'x');
});
