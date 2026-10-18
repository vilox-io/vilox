import assert from 'node:assert/strict';
import test from 'node:test';
import {createStudioRefresh as createRefresh} from '../studio-refresh.js';

function deferred<T>() {
  let resolve!: (value: T) => void,
    reject!: (cause: unknown) => void;
  const promise = new Promise<T>((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return {promise, resolve, reject};
}

function workspace() {
  let mounted = true;
  const overviewReads: ReturnType<typeof deferred<string>>[] = [],
    inventoryReads: ReturnType<typeof deferred<{devices: string[]; projects: string[]}>>[] = [],
    overviews: string[] = [],
    inventories: {devices: string[]; projects: string[]}[] = [],
    errors: unknown[] = [];
  const owner = createRefresh({
    mounted: () => mounted,
    readOverview: () => {
      const request = deferred<string>();
      overviewReads.push(request);
      return request.promise;
    },
    readInventory: () => {
      const request = deferred<{devices: string[]; projects: string[]}>();
      inventoryReads.push(request);
      return request.promise;
    },
    overview: (value) => overviews.push(value),
    inventory: (value) => inventories.push(value),
    failed: (cause) => errors.push(cause)
  });
  return {
    owner,
    overviewReads,
    inventoryReads,
    overviews,
    inventories,
    errors,
    unmount: () => {
      mounted = false;
      owner.invalidate();
    },
    remount: () => {
      mounted = true;
    }
  };
}

test('new overview polling retains a slower inventory without accepting an older overview', async () => {
  const current = workspace(),
    inventory = {devices: ['new-phone'], projects: ['saved-project']};
  const full = current.owner.refresh(true),
    poll = current.owner.refresh();
  current.overviewReads[1]!.resolve('latest');
  await poll;
  assert.deepEqual(current.overviews, ['latest']);
  assert.deepEqual(current.inventories, []);
  current.inventoryReads[0]!.resolve(inventory);
  current.overviewReads[0]!.resolve('older');
  await full;
  assert.deepEqual(current.inventories, [inventory]);
  assert.deepEqual(current.overviews, ['latest']);
  assert.equal(current.inventoryReads.length, 1, 'Overview polls must not rediscover devices');
});

test('the newer inventory wins even when an older inventory completes later', async () => {
  const current = workspace(),
    latest = {devices: ['latest-phone'], projects: ['latest-project']};
  const older = current.owner.refresh(true),
    newer = current.owner.refresh(true);
  current.overviewReads[1]!.resolve('latest');
  current.inventoryReads[1]!.resolve(latest);
  await newer;
  current.overviewReads[0]!.resolve('older');
  current.inventoryReads[0]!.resolve({devices: ['old-phone'], projects: ['old-project']});
  await older;
  assert.deepEqual(current.overviews, ['latest']);
  assert.deepEqual(current.inventories, [latest]);
});

test('unmount prevents pending overview and inventory from publishing', async () => {
  const current = workspace(),
    pending = current.owner.refresh(true);
  current.unmount();
  current.overviewReads[0]!.resolve('departed');
  current.inventoryReads[0]!.resolve({devices: ['departed'], projects: ['departed']});
  await pending;
  assert.deepEqual(current.overviews, []);
  assert.deepEqual(current.inventories, []);
  assert.deepEqual(current.errors, []);
});

test('a remount cannot revive results from the previous mount', async () => {
  const current = workspace(),
    departed = current.owner.refresh(true);
  current.unmount();
  current.remount();
  const fresh = current.owner.refresh(true),
    inventory = {devices: ['fresh-phone'], projects: ['fresh-project']};
  current.overviewReads[0]!.resolve('departed');
  current.inventoryReads[0]!.resolve({devices: ['departed'], projects: ['departed']});
  await departed;
  assert.deepEqual(current.overviews, []);
  assert.deepEqual(current.inventories, []);
  current.overviewReads[1]!.resolve('fresh');
  current.inventoryReads[1]!.resolve(inventory);
  await fresh;
  assert.deepEqual(current.overviews, ['fresh']);
  assert.deepEqual(current.inventories, [inventory]);
});

test('an inventory failure still rejects and reports its original error after a newer overview', async () => {
  const current = workspace(),
    failure = new Error('Device discovery failed'),
    full = current.owner.refresh(true),
    rejected = assert.rejects(full, (cause) => cause === failure),
    poll = current.owner.refresh();
  current.overviewReads[1]!.resolve('latest');
  await poll;
  current.inventoryReads[0]!.reject(failure);
  await rejected;
  current.overviewReads[0]!.resolve('older');
  assert.deepEqual(current.errors, [failure]);
  assert.deepEqual(current.overviews, ['latest']);
  assert.deepEqual(current.inventories, []);
});

test('unmount suppresses error publication while preserving the rejected request', async () => {
  const current = workspace(),
    failure = new Error('Overview read failed'),
    pending = current.owner.refresh(true),
    rejected = assert.rejects(pending, (cause) => cause === failure);
  current.unmount();
  current.overviewReads[0]!.reject(failure);
  current.inventoryReads[0]!.resolve({devices: [], projects: []});
  await rejected;
  assert.deepEqual(current.errors, []);
  assert.deepEqual(current.overviews, []);
  assert.deepEqual(current.inventories, []);
});
