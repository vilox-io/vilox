import { z } from 'zod';
import { RuleSchema, type MockRule, type Scenario } from './contracts.js';
import { Store, digest } from './store.js';
import { createScenario, validateScenario } from './scenarios.js';
import { WorkspaceDatabase } from './workspace-db.js';
import { isDeepStrictEqual } from 'node:util';
import { documentFieldPatches } from './pb-document-edit.js';

import {DocumentContentSchema, type DocumentContent, type MockDocument, type DocumentSelection} from './mock-document-contract.js';
export {DocumentContentSchema, type DocumentContent, type MockDocument, type DocumentSelection} from './mock-document-contract.js';

function validated(input: unknown): DocumentContent {
  const content = DocumentContentSchema.parse(input);
  if (Buffer.byteLength(JSON.stringify(content)) > 12 * 1024 * 1024) throw Error('规则数据超过 12 MB，请拆分为独立数据组');
  if (new Set(content.rules.map(r => r.id)).size !== content.rules.length) throw Error('数据组内规则身份重复');
  validateScenario(createScenario('validation', content.title, content.rules));
  return content;
}
const endpoints = (rules: MockRule[]) => rules.map(r => ({ id: r.id, host: r.host, path: r.path, method: r.method, protocol: r.protocol }));

/** Mutable editor heads point to immutable rule versions; activation never mutates them. */
export class MockLibrary {
  constructor(readonly database: WorkspaceDatabase, private store: Store) {}

  get(id: string, revision?: number): MockDocument {
    const head = this.database.db.prepare('SELECT * FROM documents WHERE id=?').get(id);
    if (!head) throw Error('规则文档不存在');
    const row = this.database.db.prepare('SELECT * FROM document_versions WHERE document_id=? AND revision=?').get(id, revision ?? Number(head.revision));
    if (!row) throw Error('规则版本不存在');
    const content = DocumentContentSchema.parse(JSON.parse(String(row.content)));
    if (digest(content) !== row.hash) throw Error('规则版本内容校验失败');
    return { ...content, id, projectId: String(head.project_id), revision: Number(row.revision), hash: String(row.hash), updatedAt: String(row.created_at) };
  }

  list(projectId: string, query = '') {
    const needle = query.trim().toLowerCase();
    return this.database.db.prepare('SELECT * FROM documents WHERE project_id=? ORDER BY starred DESC,updated_at DESC,id').all(projectId)
      .map(row => ({ id: String(row.id), projectId, title: String(row.title), folder: String(row.folder), starred: !!row.starred,
        tags: JSON.parse(String(row.tags)) as string[], revision: Number(row.revision), updatedAt: String(row.updated_at),
        endpoints: JSON.parse(String(row.endpoints)) as ReturnType<typeof endpoints> }))
      .filter(d => !needle || [d.title, d.folder, ...d.tags, ...d.endpoints.map(r => r.host + r.path)].join(' ').toLowerCase().includes(needle))
      .map(d => ({ ...d, ruleCount: d.endpoints.length }));
  }

  async create(projectId: string, input: unknown): Promise<MockDocument> {
    await this.store.get('projects', projectId);
    const content = validated(input), id = this.database.key('document'), at = new Date().toISOString();
    this.database.transaction(() => {
      this.database.db.prepare('INSERT INTO documents VALUES(?,?,?,?,?,?,?,?,?)').run(id, projectId, 1, content.title, content.folder, +content.starred, JSON.stringify(content.tags), at, JSON.stringify(endpoints(content.rules)));
      this.database.db.prepare('INSERT INTO document_versions VALUES(?,?,?,?,?)').run(id, 1, JSON.stringify(content), digest(content), at);
      this.database.event(id, 'document.created', { projectId, revision: 1, title: content.title });
    });
    return this.get(id);
  }

  save(id: string, revision: number, input: unknown): MockDocument {
    const edited = DocumentContentSchema.parse(input), base = this.get(id, revision);
    // The editor changes the displayed body. For live patches the wire executor
    // consumes operations instead: derive guarded edits from this exact version.
    for (const rule of edited.rules) {
      if (rule.mode !== 'pb_patch' && rule.mode !== 'json_patch') continue;
      const previous = base.rules.find(r => r.id === rule.id && r.mode === rule.mode);
      if (!previous || !isDeepStrictEqual(rule.patches, previous.patches) || isDeepStrictEqual(rule.body, previous.body)) continue;
      const changes = documentFieldPatches(previous.body, rule.body, previous.patches);
      rule.patches.push(...changes);
      if (rule.patches.length > 256) throw Error('字段补丁超过 256 条，请从新的抓包响应建立规则');
    }
    const content = validated(edited);
    const conflict = this.database.transaction(() => {
      const before = this.get(id);
      if (before.revision !== revision) {
        const key = this.database.key('conflict');
        this.database.db.prepare('INSERT INTO edit_conflicts VALUES(?,?,?,?,?)').run(key, id, revision, JSON.stringify(content), new Date().toISOString());
        this.database.event(id, 'document.conflict', { conflictId: key, requestedRevision: revision, currentRevision: before.revision });
        return key;
      }
      const hash = digest(content);
      if (hash === before.hash) return undefined;
      const next = revision + 1, at = new Date().toISOString();
      this.database.db.prepare('INSERT INTO document_versions VALUES(?,?,?,?,?)').run(id, next, JSON.stringify(content), hash, at);
      this.database.db.prepare('UPDATE documents SET revision=?,title=?,folder=?,starred=?,tags=?,updated_at=?,endpoints=? WHERE id=? AND revision=?').run(next, content.title, content.folder, +content.starred, JSON.stringify(content.tags), at, JSON.stringify(endpoints(content.rules)), id, revision);
      this.database.event(id, 'document.saved', { revision: next, previousRevision: revision, hash });
      return undefined;
    });
    if (conflict) throw Error(`文档已在其他窗口更新。你的修改已保留为冲突副本：${conflict}`);
    return this.get(id);
  }

  history(id: string) {
    this.get(id);
    return this.database.db.prepare('SELECT revision,hash,created_at FROM document_versions WHERE document_id=? ORDER BY revision DESC').all(id)
      .map(r => ({ revision: Number(r.revision), hash: String(r.hash), createdAt: String(r.created_at) }));
  }

  draft(id: string) {
    this.get(id);
    const row = this.database.db.prepare('SELECT * FROM document_drafts WHERE document_id=?').get(id);
    return row ? { revision: Number(row.revision), baseRevision: Number(row.base_revision), payload: JSON.parse(String(row.payload)), updatedAt: String(row.updated_at) }
      : { revision: 0, baseRevision: 0, payload: null, updatedAt: null };
  }

  saveDraft(id: string, revision: number, baseRevision: number, payload: unknown) {
    z.number().int().min(0).parse(revision); z.number().int().positive().parse(baseRevision);
    const text = JSON.stringify(payload);
    if (!text || Buffer.byteLength(text) > 12 * 1024 * 1024) throw Error('草稿超过本地保存预算');
    const result = this.database.transaction(() => {
      this.get(id, baseRevision);
      const old = this.draft(id);
      if (old.revision !== revision) {
        const conflict = this.database.key('editor_conflict');
        this.database.db.prepare('INSERT INTO edit_conflicts VALUES(?,?,?,?,?)').run(conflict, id, baseRevision, text, new Date().toISOString());
        return { conflict };
      }
      this.database.db.prepare('INSERT INTO document_drafts VALUES(?,?,?,?,?) ON CONFLICT(document_id) DO UPDATE SET revision=excluded.revision,base_revision=excluded.base_revision,payload=excluded.payload,updated_at=excluded.updated_at')
        .run(id, revision + 1, baseRevision, text, new Date().toISOString());
      return { conflict: undefined };
    });
    if (result.conflict) throw Error('草稿已在另一窗口更新，你的输入已保留：' + result.conflict);
    return this.draft(id);
  }

  conflicts(id: string) {
    this.get(id);
    return this.database.db.prepare('SELECT * FROM edit_conflicts WHERE document_id=? ORDER BY created_at DESC').all(id)
      .map(r => ({ id: String(r.id), revision: Number(r.revision), content: JSON.parse(String(r.content)), createdAt: String(r.created_at) }));
  }

  publish(id: string, revision: number) {
    return this.database.transaction(() => {
      const d = this.get(id, revision), releaseId = this.database.key('release'), at = new Date().toISOString();
      this.database.db.prepare('INSERT INTO releases VALUES(?,?,?,?,?)').run(releaseId, id, revision, d.hash, at);
      this.database.event(id, 'document.published', { releaseId, revision, hash: d.hash });
      return { id: releaseId, documentId: id, revision, hash: d.hash, createdAt: at };
    });
  }

  async materialize(projectId: string, selections: DocumentSelection[]): Promise<Scenario> {
    z.array(z.object({ documentId: z.string(), revision: z.number().int().positive() }).strict()).max(80).parse(selections);
    if (new Set(selections.map(s => s.documentId)).size !== selections.length) throw Error('同一数据文档只能激活一个版本');
    const docs = selections.map(s => this.get(s.documentId, s.revision));
    if (docs.some(d => d.projectId !== projectId)) throw Error('不能激活其他工作空间的数据');
    const rules: MockRule[] = [];
    for (const d of docs) for (const [i, r] of d.rules.entries()) rules.push({ ...r, id: `${d.id}_v${d.revision}_${i}` });
    // Equal request scopes cannot be ordered by edit time; callers must disambiguate them.
    const scopes = new Set<string>();
    for (const r of rules) {
      const scope = digest({ host: r.host, path: r.path, method: r.method, query: r.queryFields, request: r.requestFields });
      if (scopes.has(scope)) throw Error('选中的规则匹配同一个请求，请停用冲突规则或增加请求条件');
      scopes.add(scope);
    }
    const scene = createScenario(projectId, docs.length ? docs.map(d => d.title).join(' + ') : '仅抓包', rules);
    scene.notes = JSON.stringify({ documentVersions: docs.map(d => ({ id: d.id, revision: d.revision, hash: d.hash })) });
    await this.store.put('scenarios', scene.id, scene, true);
    return scene;
  }

  export(selections: DocumentSelection[]) {
    const documents = selections.map(s => this.get(s.documentId, s.revision));
    const content = { format: 'mtest-documents-v1', documents };
    return { ...content, hash: digest(content) };
  }

  async import(projectId: string, input: unknown) {
    const bundle = z.object({ format: z.literal('mtest-documents-v1'), documents: z.array(z.unknown()).min(1).max(500), hash: z.string() }).strict().parse(input);
    const { hash, ...content } = bundle;
    if (digest(content) !== hash) throw Error('导入包校验失败');
    const documents = bundle.documents.map(raw => {
      const d = raw as MockDocument;
      const { id, projectId: sourceProject, revision, hash: savedHash, updatedAt, ...value } = d;
      const parsed = validated(value);
      if (digest(parsed) !== savedHash) throw Error('导入规则内容校验失败');
      return parsed;
    });
    // Validate the complete bundle before any imports. Original histories are not modified.
    await this.store.get('projects', projectId);
    const imported: MockDocument[] = [];
    for (const d of documents) imported.push(await this.create(projectId, d));
    return imported;
  }
}
