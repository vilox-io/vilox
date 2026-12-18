import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { test } from 'node:test';
import {
  source, env, installFs, preparationId, fakeEditor, deferred, nativeLayout
} from './native-lane-harness.mjs';

function directHarness(options = {}) {
  const cache = fs.mkdtempSync(path.join(os.tmpdir(), 'vilox-direct-preview-'));
  const events = [];
  const calls = { screenCap: 0, dumpLayout: 0, click: 0 };
  let active = 0;
  let maxActive = 0;
  const sdk = {
    async click(x, y) {
      active++;
      maxActive = Math.max(maxActive, active);
      calls.click++;
      events.push(['click:start', x, y]);
      await Promise.resolve();
      events.push(['click:end']);
      active--;
    },
    async dumpLayout(name) {
      active++;
      maxActive = Math.max(maxActive, active);
      calls.dumpLayout++;
      events.push(['layout:start']);
      fs.writeFileSync(name, JSON.stringify(nativeLayout()));
      events.push(['layout:end']);
      active--;
      return true;
    },
    async screenCap(name) {
      active++;
      maxActive = Math.max(maxActive, active);
      calls.screenCap++;
      events.push(['screenCap:start', path.basename(name)]);
      if (options.screenCap !== undefined) { await options.screenCap(name); }
      if (!fs.existsSync(name) || fs.statSync(name).size < 24) { fs.writeFileSync(name, Buffer.alloc(24, 7)); }
      events.push(['screenCap:end', path.basename(name)]);
      active--;
      return true;
    },
    async findWindow() { return null; },
    async getDisplaySize() { return { x: 400, y: 800 }; },
    async getDisplayRotation() { return 0; },
    async pressBack() {},
    async pressHome() {},
    async triggerKey() {},
    async triggerCombineKeys() {},
    async swipe() {},
    async drag() {},
    async inputText() {},
    async createUIEventObserver() { return { once() {} }; },
    async injectMultiPointerAction() { return true; }
  };
  env.driver = sdk;
  env.ax = { async findComponents() { return []; } };
  installFs(options);
  const backend = new source.DirectUiTest(cache, preparationId, fakeEditor());
  return {
    cache,
    events,
    calls,
    sdk,
    backend,
    active: () => active,
    maxActive: () => maxActive
  };
}

function mjpegConnection() {
  const listeners = new Map();
  const sends = [];
  let closed = false;
  return {
    sends,
    closed: () => closed,
    closeToClients() {
      const callback = listeners.get('close');
      if (callback !== undefined) { callback(); }
    },
    on(event, callback) { listeners.set(event, callback); },
    off(event) { listeners.delete(event); },
    async send({ data }) {
      if (closed) { throw new Error('connection closed'); }
      sends.push(data);
    },
    async close() { closed = true; }
  };
}

function installMjpegImageMock() {
  env.image = {
    PixelMapFormat: { RGBA_8888: 3 },
    createImageSource() {
      return {
        async getImageInfo() { return { size: { width: 24, height: 16 } }; },
        async createPixelMap() { return { async release() {} }; },
        async release() {}
      };
    },
    createImagePacker() {
      return {
        async packToData() { return new Uint8Array([1, 2, 3, 4]).buffer; },
        async release() {}
      };
    }
  };
}

test('MJPEG waits for preview settlement before an operation and drops frames while an operation is pending', async () => {
  installMjpegImageMock();
  const screen = deferred();
  const entered = deferred();
  const h = directHarness({
    screenCap: async () => {
      entered.resolve();
      await screen.promise;
    }
  });
  const stream = new source.MjpegStream(h.backend);
  const connection = mjpegConnection();
  stream.add(connection, 15, 1024);
  await entered.promise;
  assert.equal(h.calls.screenCap, 1);

  let operationLease;
  const acquiring = h.backend.acquireOperation(1000).then(lease => { operationLease = lease; return lease; });
  await Promise.resolve();
  assert.equal(operationLease, undefined, 'operation waited for the in-flight screenshot');
  assert.equal(await h.backend.previewScreenshot(), undefined, 'preview drops while an operation waits');
  assert.equal(h.calls.screenCap, 1);

  screen.resolve();
  const lease = await acquiring;
  assert.equal(h.backend['session'].lane.exclusiveHeld(), true);
  await h.backend.click(30, 40);
  const before = h.calls.screenCap;
  assert.equal(await h.backend.previewScreenshot(), undefined);
  assert.equal(h.calls.screenCap, before);
  await h.backend.cleanupOwned(true);
  lease.release();
  assert.equal(h.maxActive(), 1);
  assert.ok(h.events.findIndex(entry => entry[0] === 'screenCap:end') <
    h.events.findIndex(entry => entry[0] === 'click:start'));

  connection.closeToClients();
  await new Promise(resolve => setTimeout(resolve, 0));
});

test('operation cleanup never deletes a preview capture file', async () => {
  installMjpegImageMock();
  const h = directHarness({
    refuse: name => path.basename(name).startsWith('vilox-preview-')
  });
  assert.equal(await h.backend.previewScreenshot().then(() => 'ok', () => 'refused'), 'refused');
  const previewFiles = fs.readdirSync(h.cache).filter(name => name.startsWith('vilox-preview-'));
  assert.equal(previewFiles.length, 1, 'the preview intentionally left its own capture file behind');

  const lease = await h.backend.acquireOperation(1000);
  try {
    await h.backend.cleanupOwned(true);
    assert.equal(fs.existsSync(path.join(h.cache, previewFiles[0])), true,
      'operation cleanup must not unlink a preview-owned capture file');
  } finally {
    lease.release();
  }
});

test('cleanup waits for an in-flight preview to settle and preview does not delete operation files', async () => {
  installMjpegImageMock();
  const screen = deferred();
  const entered = deferred();
  const h = directHarness({
    screenCap: async () => {
      entered.resolve();
      await screen.promise;
    }
  });
  const preview = h.backend.previewScreenshot();
  await entered.promise;
  const previewFile = fs.readdirSync(h.cache).find(name => name.startsWith('vilox-preview-'));
  assert.ok(previewFile);

  let cleanupDone = false;
  const cleanup = h.backend.cleanup(true).then(() => { cleanupDone = true; });
  await Promise.resolve();
  assert.equal(cleanupDone, false, 'cleanup waited for the preview screenshot');
  assert.equal(fs.existsSync(path.join(h.cache, previewFile)), true);

  screen.resolve();
  await preview;
  await cleanup;
  assert.equal(cleanupDone, true);
  assert.equal(fs.existsSync(path.join(h.cache, previewFile)), false);
  assert.equal(h.maxActive(), 1);
});

test('a failed tracked capture stays in the operation cleanup ledger', async () => {
  installMjpegImageMock();
  let refuseOperation = true;
  const h = directHarness({
    refuse: name => path.basename(name).startsWith('vilox-preview-') ||
      (path.basename(name).startsWith('vilox-' + preparationId + '-') && refuseOperation)
  });
  const lease = await h.backend.acquireOperation(1000);
  try {
    await assert.rejects(h.backend.layout('screen'), /unlink refused/);
    const operationFiles = fs.readdirSync(h.cache).filter(name =>
      name.startsWith('vilox-' + preparationId + '-'));
    assert.equal(operationFiles.length, 1);
    refuseOperation = false;
    await h.backend.cleanupOwned(true);
    assert.deepEqual(fs.readdirSync(h.cache), []);
  } finally {
    lease.release();
  }
});
