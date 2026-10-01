import { z } from 'zod';
import { WorkspaceDatabase } from './workspace-db.js';
import { MockLibrary, DocumentContentSchema, type DocumentSelection } from './mock-library.js';
import { inspectInput, generateInputVariants } from './field-variants.js';
import { readTraffic } from './traffic.js';
import { RuleSchema, type Project, type RunRecord, type Scenario } from './contracts.js';
import { Store, digest } from './store.js';
import { parseExactJSON } from './exact-json.js';
import { requireBilibili } from './bilibili-workspace.js';
import { protocolQuery } from './protocol-query.js';
import { capturedMock } from './debug-mock.js';
import { getField } from './scenarios.js';
import { isDeepStrictEqual } from 'node:util';

type Call = (method: string, input: any) => Promise<any>;
type ReadInput = (runId: string) => Promise<{scenarioId: string; observedAt: string}>;
const selectionSchema = z.array(z.object({ documentId: z.string(), revision: z.number().int().positive() }).strict()).max(80);

/** Shared editor/automation service. It never controls a phone except through the session owner. */
export class Lab {
  readonly database: WorkspaceDatabase;
  readonly library: MockLibrary;
  private activating = new Set<string>();
  constructor(private store: Store, private call: Call, private readInput: ReadInput) {
    this.database = new WorkspaceDatabase(store.root);
    this.library = new MockLibrary(this.database, store);
  }

  recover() {
    this.database.transaction(() => {
      const pending = this.database.db.prepare("SELECT id,run_id FROM activations WHERE status='applying'").all();
      for (const row of pending) {
        this.database.db.prepare("UPDATE activations SET status='interrupted',error=?,updated_at=? WHERE id=?")
          .run('上次激活过程被中断，重新读取现场后才能确认生效', new Date().toISOString(), row.id!);
        this.database.event(String(row.run_id), 'activation.interrupted', { activationId: row.id });
      }
    });
  }

  async handle(method: string, input: any): Promise<unknown> {
    switch (method) {
      case 'lab.documents': {
        requireBilibili(await this.store.get<Project>('projects', z.string().parse(input.projectId)));
        return this.library.list(input.projectId, z.string().max(500).parse(input.query ?? ''));
      }
      case 'lab.document': return this.library.get(z.string().parse(input.id), input.revision === undefined ? undefined : z.number().int().positive().parse(input.revision));
      case 'lab.create': {
        requireBilibili(await this.store.get<Project>('projects', z.string().parse(input.projectId)));
        return this.library.create(input.projectId, input.content);
      }
      case 'lab.save': return this.library.save(z.string().parse(input.id), z.number().int().positive().parse(input.revision), input.content);
      case 'lab.draft': return this.library.draft(z.string().parse(input.id));
      case 'lab.draft.save': return this.library.saveDraft(z.string().parse(input.id), input.revision, input.baseRevision, input.payload);
      case 'lab.history': return { versions: this.library.history(z.string().parse(input.id)), conflicts: this.library.conflicts(input.id) };
      case 'lab.publish': return this.library.publish(z.string().parse(input.id), z.number().int().positive().parse(input.revision));
      case 'lab.export': return this.library.export(selectionSchema.parse(input.selections));
      case 'lab.import': {
        requireBilibili(await this.store.get<Project>('projects', z.string().parse(input.projectId)));
        return this.library.import(input.projectId, input.bundle);
      }
      case 'lab.from_scenario': {
        const scenario = await this.store.get<Scenario>('scenarios', z.string().parse(input.scenarioId));
        requireBilibili(await this.store.get<Project>('projects', scenario.projectId));
        return this.library.create(scenario.projectId, { title: input.title ?? scenario.name, folder: input.folder ?? '导入数据', rules: scenario.rules, source: { kind: 'import' } });
      }
      case 'lab.from_flow': return this.fromFlow(input);
      case 'lab.fields': {
        const document = this.library.get(z.string().parse(input.id), input.revision);
        const rule = document.rules[z.number().int().min(0).parse(input.ruleIndex ?? 0)];
        if (!rule) throw Error('规则不存在');
        return inspectInput(rule.body, z.string().max(500).parse(input.query ?? ''), input.limit ?? 200);
      }
      case 'lab.variants': return this.variants(input);
      case 'lab.activate': return this.activate(z.string().parse(input.runId), selectionSchema.parse(input.selections));
      case 'lab.materialize': {
        const project = requireBilibili(await this.store.get<Project>('projects', z.string().parse(input.projectId)));
        return this.library.materialize(project.id, selectionSchema.parse(input.selections));
      }
      case 'lab.activation': return this.activation(z.string().parse(input.runId));
      case 'lab.events': return this.database.events(input.after ?? 0, input.limit ?? 100, input.entityId);
      default: throw Error('Unknown lab operation');
    }
  }

  private async fromFlow(input: any) {
    const run = await this.store.get<RunRecord>('runs', z.string().parse(input.runId));
    const project = requireBilibili(await this.store.get<Project>('projects', run.projectId));
    const flow = (await readTraffic(this.store, run.id)).find(f => f.id === input.flowId);
    if (!flow || !flow.complete || flow.error || flow.truncated || flow.decodeError || flow.responseJson === undefined) throw Error('需要完整解码的响应，不能从缺失数据建立规则');
    const url = new URL(flow.url);
    if (url.port) throw Error('当前代理规则不支持独立端口');
    const grpc = flow.grpcStatus !== undefined || flow.contentType?.includes('application/grpc');
    if (grpc && (!flow.requestComplete || flow.requestError || flow.grpcStatus !== '0' || !project.schemaPath || !flow.schemaHash)) throw Error('PB 规则需要完整请求与一致的描述符');
    if (grpc && flow.schemaHash !== (await protocolQuery(this.store, project, {symbol: url.pathname})).schemaHash) throw Error('PB 规则需要完整请求与一致的描述符');
    const mode = z.enum(['replace','pb_patch']).parse(input.mode ?? 'replace');
    const requestFields = z.record(z.string().startsWith('/'), z.unknown()).refine(v => Object.keys(v).length <= 30).parse(input.requestFields ?? {});
    if (!grpc && (mode === 'pb_patch' || Object.keys(requestFields).length)) throw Error('PB 字段补丁与请求身份条件只适用于已解码的 gRPC 请求');
    for (const [pointer, value] of Object.entries(requestFields)) {
      if (!isDeepStrictEqual(getField(flow.requestJson, pointer), {exists:true, value})) throw Error('请求条件必须来自本次抓包，不能填写其他请求的值');
    }
    const title = z.string().trim().min(1).parse(input.title ?? url.pathname);
    const queryKeysInput = z.array(z.string()).max(30).parse(input.queryKeys ?? []);
    if (mode === 'pb_patch') {
      const listIdentities=z.array(z.object({collection:z.string().startsWith('/'),field:z.string().startsWith('/')}).strict()).max(30).parse(input.listIdentities??[]);
      const scene = capturedMock(project.id, run.id, flow, title, z.string().parse(input.text), queryKeysInput, {schemaHash:flow.schemaHash, requestFields,listIdentities});
      return this.library.create(project.id, {title, folder:input.folder ?? '日常调试', rules:scene.rules, source:{kind:'capture', runId:run.id, flowId:flow.id}});
    }
    const queryKeys = queryKeysInput, queryFields: Record<string, string> = {};
    for (const key of queryKeys) {
      if (url.searchParams.getAll(key).length !== 1 || ['__proto__', 'constructor', 'prototype'].includes(key)) throw Error('请选择原请求中唯一的查询条件');
      queryFields[key] = url.searchParams.get(key)!;
    }
    const rule = RuleSchema.parse({ id: this.database.key('rule'), host: url.hostname, path: url.pathname, method: flow.method,
      protocol: grpc ? 'grpc' : 'json', mode: 'replace', body: input.text === undefined ? flow.responseJson : parseExactJSON(z.string().max(8*1024*1024).parse(input.text), false), status: flow.status, queryFields, requestFields,
      schemaHash: grpc ? flow.schemaHash : undefined, headers: grpc ? {} : { 'Content-Type': 'application/json' } });
    return this.library.create(project.id, { title, folder: input.folder ?? '日常调试',
      rules: [rule], source: { kind: 'capture', runId: run.id, flowId: flow.id } });
  }

  private async variants(input: any) {
    const document = this.library.get(z.string().parse(input.id), z.number().int().positive().parse(input.revision));
    const index = z.number().int().min(0).parse(input.ruleIndex ?? 0), rule = document.rules[index];
    if (!rule) throw Error('规则不存在');
    if (rule.mode && rule.mode !== 'replace') throw Error('自动字段变体先用于完整响应规则；定点补丁需要带原始响应重新构造，不能沿用过期补丁');
    const generated = generateInputVariants(rule.body, input.design);
    if (!input.save) return generated;
    const { id, projectId, revision, hash, updatedAt, ...content } = document;
    const documents = [];
    for (const variant of generated.variants) documents.push(await this.library.create(projectId, {
      ...content, title: `${document.title} · ${variant.title}`.slice(0, 180),
      rules: content.rules.map((r, i) => i === index ? { ...r, body: variant.body } : r),
      source: { kind: 'variant', documentId: id, revision },
    }));
    return { ...generated, documents, source: { id, revision, hash } };
  }

  private async activate(runId: string, selections: DocumentSelection[]) {
    if (this.activating.has(runId)) throw Error('当前现场正在切换数据，请等待本次切换结果');
    this.activating.add(runId);
    let activationId: string | undefined;
    try {
      const run = await this.store.get<RunRecord>('runs', runId);
      const contract = await this.store.get<any>(`runs/${runId}`, 'contract');
      if (!contract.debug || run.status !== 'running') throw Error('只有正在抓包的手动现场可以切换规则');
      const scene = await this.library.materialize(run.projectId, selections);
      activationId = this.database.key('activation');
      const at = new Date().toISOString();
      this.database.transaction(() => {
        this.database.db.prepare('INSERT INTO activations VALUES(?,?,?,?,?,?,?,?,?)').run(activationId!, runId, run.projectId, scene.id, JSON.stringify(selections), 'applying', at, at, null);
        this.database.event(runId, 'activation.requested', { activationId, selections, scenarioId: scene.id });
      });
      await this.call('debug.apply', { runId, scenarioId: scene.id });
      this.database.transaction(() => {
        this.database.db.prepare("UPDATE activations SET status='replaced',updated_at=? WHERE run_id=? AND status='active'").run(new Date().toISOString(), runId);
        this.database.db.prepare("UPDATE activations SET status='active',updated_at=? WHERE id=?").run(new Date().toISOString(), activationId!);
        this.database.event(runId, 'activation.applied', { activationId, scenarioId: scene.id, selections });
      });
      return await this.activation(runId);
    } catch (error) {
      if (activationId) this.database.transaction(() => {
        this.database.db.prepare("UPDATE activations SET status='failed',error=?,updated_at=? WHERE id=?").run(String(error), new Date().toISOString(), activationId!);
        this.database.event(runId, 'activation.failed', { activationId, error: String(error) });
      });
      throw error;
    } finally { this.activating.delete(runId); }
  }

  async activation(runId: string) {
    const latest = this.database.db.prepare("SELECT * FROM activations WHERE run_id=? ORDER BY rowid DESC LIMIT 1").get(runId);
    const run = await this.store.get<RunRecord>('runs', runId);
    const lastAttempt = latest ? {id: latest.id, scenarioId: latest.scenario_id, status: latest.status, error: latest.error,
      selections: JSON.parse(String(latest.selections)), createdAt: latest.created_at} : undefined;
    const base = {sessionActive: run.status === 'running', lastAttempt};
    if (run.status !== 'running') return {...base, status: 'ended', selections: [], hits: 0, hitFlowIds: [], display: '会话已结束'};
    let current: Awaited<ReturnType<ReadInput>>;
    try { current = await this.readInput(runId); }
    catch (error) { return {...base, status: 'unknown', selections: [], hits: 0, hitFlowIds: [],
      error: String(error), display: '当前生效数据待核对 · 代理状态不可读'}; }
    const row = this.database.db.prepare('SELECT * FROM activations WHERE run_id=? AND scenario_id=? ORDER BY rowid DESC LIMIT 1').get(runId, current.scenarioId);
    if (!row) {
      // An initial capture-only scene has no document activation row. Establish
      // that from the frozen contract, never infer "no Mock" from missing rows.
      const contract = await this.store.get<any>(`runs/${runId}`, 'contract');
      if (contract.debug && contract.scenario?.id === current.scenarioId && contract.scenario.rules?.length === 0)
        return {...base, ...current, status: 'active', selections: [], hits: 0, hitFlowIds: [], display: '仅抓包 · 原始响应'};
      return {...base, ...current, status: 'unknown', selections: [], hits: 0, hitFlowIds: [], display: '当前生效数据待核对 · 未找到对应版本'};
    }
    const traffic = await readTraffic(this.store, runId);
    const hits = traffic.filter(f => f.scenarioId === row.scenario_id && f.ruleId && f.complete && !f.error && !f.patchSkipped);
    const selections = JSON.parse(String(row.selections));
    return { ...base, ...current, id: row.id, status: 'active', selections, createdAt: row.created_at,
      hits: hits.length, hitFlowIds: hits.map(f => f.id), lastHitAt: hits.at(-1)?.endedAt,
      display: selections.length === 0 ? '仅抓包 · 原始响应' : hits.length ? '已命中 · 页面待检查' : '已激活 · 等待请求' };
  }

  close() { this.database.close(); }
}
