import assert from 'node:assert/strict';
import test from 'node:test';
import {mkdtemp, rm} from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import {createScenario, digest, ProjectSchema, RuleSchema, type Project, type Scenario} from '@vilox/wright';
import {z} from 'zod';
import {OperationRegistry} from '../service/operations.js';
import {Service} from '../service.js';
import {Store} from '../store.js';
import {draftRuleFromFlow, TrafficDraftSchema} from '../traffic.js';
import type {workspaceSearch} from '../workspace-summary.js';
import {defaultStudioPreferences, readStudioPreferences} from '../studio-preferences.js';

test('domain registration refuses shadowing atomically and retains the original handler', async () => {
  const registry = new OperationRegistry();
  registry.register('one', ['project.read'], async () => ({owner: 'one'}));
  assert.throws(
    () => registry.register('two', ['new.read', 'project.read'], async () => ({owner: 'two'})),
    /Duplicate/
  );
  assert.equal(registry.get('new.read'), undefined);
  assert.deepEqual(await registry.get('project.read')!({}), {owner: 'one'});
  assert.throws(() => registry.register('invalid', ['invalid method'], async () => undefined), /invalid/);
});

async function fixture(work: (service: Service, store: Store) => Promise<void>) {
  const directory = await mkdtemp(path.join(os.tmpdir(), 'vilox-domain-contracts-')),
    store = new Store(directory);
  const service = new Service(store, {
    profilePlugins: [],
    deviceAllocator: {
      list: async () => {
        throw Error('Catalog must not discover devices');
      },
      open: () => {
        throw Error('Catalog must not open devices');
      },
      acquire: async () => {
        throw Error('Catalog must not acquire devices');
      }
    }
  });
  try {
    await service.init();
    await service.call('project.save', {
      id: 'project',
      name: 'Project',
      appId: 'dev.vilox.demo',
      platform: 'android'
    });
    await work(service, store);
  } finally {
    await service.close();
    store.close();
    await rm(directory, {recursive: true, force: true});
  }
}

const rule = RuleSchema.parse({
  id: 'mock',
  host: 'api.example.test',
  path: '/items',
  protocol: 'json',
  method: 'GET',
  body: {name: 'before'}
});
test('project catalog accepts only the current format and never rewrites rejected records or their history', async () =>
  fixture(async (service, store) => {
    const current = await store.get<Project>('projects', 'project');
    assert.deepEqual(await service.call('project.list'), [current]);
    const legacy = {
      id: 'old-demo', name: 'Old demo', appId: 'dev.vilox.demo', platform: 'android',
      maxActions: 20, timeoutSeconds: 180, updatedAt: new Date().toISOString()
    };
    const historical = {id: 'retained-report', projectId: legacy.id, frozen: true};
    await store.put('projects', legacy.id, legacy);
    await store.put('test-reports', historical.id, historical, true);
    await assert.rejects(service.call('project.list'), (error) =>
      error instanceof z.ZodError && error.issues.some((issue) =>
        issue.code === 'unrecognized_keys' && issue.keys.includes('maxActions') && issue.keys.includes('timeoutSeconds')
      )
    );
    assert.deepEqual(await store.get('projects', legacy.id), legacy);
    assert.deepEqual(await store.get('test-reports', historical.id), historical);
    await store.delete('projects', legacy.id);
    const listed = await service.call<Project[]>('project.list');
    assert.deepEqual(listed, [current]);
    ProjectSchema.array().parse(listed);
    assert.deepEqual(await store.get('test-reports', historical.id), historical);
  }));

test('an edited Scenario saves a new verified identity while the original and its receipts remain immutable', async () =>
  fixture(async (service, store) => {
    const base = createScenario('project', 'Original', [rule]);
    await service.call('scenario.save', base);
    const edited = {...base, name: 'Edited', rules: [{...rule, body: {name: 'after'}}]};
    const revised = await service.call<Scenario>('scenario.revise', {
      id: base.id,
      baseHash: base.hash,
      scenario: edited
    });
    assert.notEqual(revised.id, base.id);
    assert.notEqual(revised.hash, base.hash);
    assert.deepEqual(await store.get('scenarios', base.id), base);
    assert.deepEqual((await store.get<Scenario>('scenarios', revised.id)).rules[0]!.body, {name: 'after'});
    assert.equal(
      (await store.get<{previousId: string}>('scenario-revisions', revised.id)).previousId,
      base.id
    );
    await assert.rejects(
      service.call('scenario.revise', {id: base.id, baseHash: 'changed', scenario: edited}),
      /identity changed/
    );
    await assert.rejects(
      service.call('scenario.revise', {
        id: base.id,
        baseHash: base.hash,
        scenario: {...edited, projectId: 'another'}
      }),
      /project/
    );
  }));

test('Draft revisions retain original evidence and must validate their own exact rule before Scenario creation', async () =>
  fixture(async (service, store) => {
    const flow = {
      id: 'a'.repeat(24),
      scenarioId: 'captured',
      method: 'GET',
      url: 'https://api.example.test/items',
      startedAt: new Date().toISOString(),
      status: 200,
      complete: true,
      responseJson: {name: 'before'}
    };
    const original = TrafficDraftSchema.parse({
      ...draftRuleFromFlow(flow as Parameters<typeof draftRuleFromFlow>[0], 'project', 'run'),
      sourceFlowHash: digest(flow)
    });
    await store.put('traffic-drafts', original.id, original, true);
    const savedOriginal = await store.get('traffic-drafts', original.id);
    await service.call('traffic.dry-run', {id: original.id});
    const revised = await service.call<typeof original>('traffic.draft.update', {
      id: original.id,
      rule: {...original.rule, body: {name: 'after'}}
    });
    assert.notEqual(revised.id, original.id);
    assert.equal(revised.previousDraftId, original.id);
    assert.equal(revised.schemaStatus, 'unverified');
    assert.deepEqual(await store.get('traffic-drafts', original.id), savedOriginal);
    await assert.rejects(
      service.call('traffic.activate', {id: revised.id, name: 'Edited'}),
      /Missing traffic-draft-checks/
    );
    const check = await service.call<{status: string; nativeSchemaVerified: boolean}>('traffic.dry-run', {
      id: revised.id
    });
    assert.equal(check.status, 'passed');
    assert.equal(check.nativeSchemaVerified, false);
    const savedRevision = await store.get('traffic-drafts', revised.id);
    const saved = await service.call<{
      scenario: Scenario;
      activation: {draftId: string; proxyApplied: boolean};
    }>('traffic.activate', {id: revised.id, name: 'Edited'});
    assert.equal(saved.activation.draftId, revised.id);
    assert.equal(saved.activation.proxyApplied, false);
    assert.deepEqual(saved.scenario.rules[0]!.body, {name: 'after'});
    assert.deepEqual(
      await store.get('traffic-drafts', revised.id),
      savedRevision,
      'Activation cannot rewrite the immutable draft'
    );
  }));

test('history search scopes and paginates literal metadata without loading evidence bodies', async () =>
  fixture(async (service, store) => {
    for (const [id, projectId, title] of [
      ['one', 'project', 'Release 50%_ready'],
      ['two', 'project', 'Release alpha'],
      ['three', 'project', 'Release beta'],
      ['other', 'another', 'Release 50%_ready']
    ]) {
      await store.put(
        'test-requests',
        id!,
        {id, projectId, title, goal: 'private-body-needle'.repeat(10000)},
        true
      );
    }
    const list = store.list,
      get = store.get;
    store.list = async () => {
      throw Error('Search cannot load historical bodies');
    };
    store.get = async () => {
      throw Error('Search cannot load historical bodies');
    };
    try {
      type Page = Awaited<ReturnType<typeof workspaceSearch>>;
      const first = await service.call<Page>('workspace.search', {
        collection: 'requests',
        projectId: 'project',
        query: 'release',
        limit: 2
      });
      assert.equal(first.total, 3);
      assert.equal(first.items.length, 2);
      assert.equal(first.nextOffset, 2);
      const last = await service.call<Page>('workspace.search', {
        collection: 'requests',
        projectId: 'project',
        query: 'release',
        offset: first.nextOffset,
        limit: 2
      });
      assert.equal(last.items.length, 1);
      assert.equal(last.nextOffset, undefined);
      assert.equal(new Set([...first.items, ...last.items].map((row) => row.id)).size, 3);
      assert.ok([...first.items, ...last.items].every((row) => !('goal' in row)));
      const literal = await service.call<Page>('workspace.search', {
        collection: 'requests',
        projectId: 'project',
        query: '%_'
      });
      assert.deepEqual(
        literal.items.map((row) => row.id),
        ['one']
      );
      for (const query of ['private-body-needle', "' OR 1=1 --"]) {
        assert.equal(
          (await service.call<Page>('workspace.search', {collection: 'requests', query})).total,
          0
        );
      }
      await assert.rejects(service.call('workspace.search', {collection: 'requests', limit: 101}));
    } finally {
      store.list = list;
      store.get = get;
    }
  }));

test('Studio preferences persist in the owning workspace and invalid writes retain the previous selection', async () =>
  fixture(async (service, store) => {
    assert.deepEqual(await service.call('workspace.preferences.get'), defaultStudioPreferences);
    const value = {
      ...defaultStudioPreferences,
      rememberPage: true,
      projectId: 'project',
      lastPage: 'reports',
      reduceMotion: true
    };
    assert.deepEqual(await service.call('workspace.preferences.save', value), value);
    assert.deepEqual(await readStudioPreferences(store), value);
    await assert.rejects(service.call('workspace.preferences.save', {...value, lastPage: 'missing'}));
    await assert.rejects(service.call('workspace.preferences.save', {...value, shortcuts: 'true'}));
    assert.deepEqual(await service.call('workspace.preferences.get'), value);
  }));
