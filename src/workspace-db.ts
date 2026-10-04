import { DatabaseSync } from 'node:sqlite';
import { mkdirSync, chmodSync } from 'node:fs';
import path from 'node:path';
import { randomUUID } from 'node:crypto';
import { WORKSPACE_SCHEMA, WORKSPACE_SCHEMA_VERSION } from './workspace-schema.js';
export { WORKSPACE_SCHEMA_VERSION } from './workspace-schema.js';

export interface WorkspaceEvent {
  sequence: number; entityId: string; type: string; at: string; data: unknown;
}

/** One transactional workspace store. Artifacts remain immutable files. */
export class WorkspaceDatabase {
  private connection?: DatabaseSync;
  private inTransaction = false;
  constructor(readonly root: string) {}

  get db(): DatabaseSync {
    if (this.connection) return this.connection;
    mkdirSync(this.root, { recursive: true, mode: 0o700 });
    const file = path.join(this.root, 'workspace.sqlite'), db = new DatabaseSync(file);
    const currentVersion = () => Number(db.prepare('PRAGMA user_version').get()!.user_version);
    const checkVersion = (version: number) => {
      if (version !== 0 && version !== WORKSPACE_SCHEMA_VERSION) throw Error(`Unsupported workspace schema ${version}; select a new workspace. The existing database was not converted.`);
      if (version === 0 && db.prepare("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' LIMIT 1").get()) throw Error('Unrecognized nonempty workspace database; automatic conversion is not supported');
    };
    try {
      checkVersion(currentVersion());
      chmodSync(file, 0o600);
      db.exec('PRAGMA busy_timeout=5000; PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON; PRAGMA synchronous=FULL; BEGIN IMMEDIATE;');
      try {
        const version = currentVersion(); checkVersion(version);
        if (version === 0) db.exec(WORKSPACE_SCHEMA + `\nPRAGMA user_version=${WORKSPACE_SCHEMA_VERSION};`);
        db.exec('COMMIT');
      } catch (error) { db.exec('ROLLBACK'); throw error; }
      this.connection = db; return db;
    } catch (error) { db.close(); throw error; }
  }

  transaction<T>(fn: () => T): T {
    if (this.inTransaction) throw Error('Nested workspace transactions are not supported');
    if (fn.constructor.name === 'AsyncFunction') throw Error('Workspace transactions must not await external actions');
    const db = this.db;
    db.exec('BEGIN IMMEDIATE');
    this.inTransaction = true;
    try {
      const result = fn();
      if (result && (typeof result === 'object' || typeof result === 'function') && 'then' in result && typeof result.then === 'function') throw Error('Workspace transactions must not return thenables');
      db.exec('COMMIT');
      return result;
    } catch (error) {
      db.exec('ROLLBACK');
      throw error;
    } finally { this.inTransaction = false; }
  }

  event(entityId: string, type: string, data: unknown): WorkspaceEvent {
    const at = new Date().toISOString();
    const result = this.db.prepare('INSERT INTO workspace_events(entity_id,type,at,data) VALUES(?,?,?,?)')
      .run(entityId, type, at, JSON.stringify(data));
    return { sequence: Number(result.lastInsertRowid), entityId, type, at, data };
  }

  events(after = 0, limit = 100, entityId?: string): WorkspaceEvent[] {
    if (!Number.isSafeInteger(after) || after < 0 || !Number.isInteger(limit) || limit < 1 || limit > 1000) throw Error('Invalid activity page');
    const rows = entityId
      ? this.db.prepare('SELECT * FROM workspace_events WHERE sequence>? AND entity_id=? ORDER BY sequence LIMIT ?').all(after, entityId, limit)
      : this.db.prepare('SELECT * FROM workspace_events WHERE sequence>? ORDER BY sequence LIMIT ?').all(after, limit);
    return rows.map(row => ({ sequence: Number(row.sequence), entityId: String(row.entity_id), type: String(row.type), at: String(row.at), data: JSON.parse(String(row.data)) }));
  }

  key(prefix: string) { return `${prefix}_${randomUUID().replaceAll('-', '').slice(0, 16)}`; }
  close() { this.connection?.close(); this.connection = undefined; }
}
