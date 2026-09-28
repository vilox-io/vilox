import { DatabaseSync } from 'node:sqlite';
import { mkdirSync, chmodSync } from 'node:fs';
import path from 'node:path';
import { randomUUID } from 'node:crypto';

export interface WorkspaceEvent {
  sequence: number;
  entityId: string;
  type: string;
  at: string;
  data: unknown;
}

/** Transactional, local workspace state. Run artifacts remain in the evidence store. */
export class WorkspaceDatabase {
  private connection?: DatabaseSync;
  constructor(readonly root: string) {}

  get db(): DatabaseSync {
    if (this.connection) return this.connection;
    mkdirSync(this.root, { recursive: true, mode: 0o700 });
    const file = path.join(this.root, 'workspace.sqlite');
    const db = new DatabaseSync(file);
    chmodSync(file, 0o600);
    db.exec(`PRAGMA busy_timeout=5000; PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON;
      CREATE TABLE IF NOT EXISTS documents (
        id TEXT PRIMARY KEY, project_id TEXT NOT NULL, revision INTEGER NOT NULL,
        title TEXT NOT NULL, folder TEXT NOT NULL, starred INTEGER NOT NULL DEFAULT 0,
        tags TEXT NOT NULL, updated_at TEXT NOT NULL, endpoints TEXT NOT NULL
      );
      CREATE TABLE IF NOT EXISTS document_versions (
        document_id TEXT NOT NULL REFERENCES documents(id), revision INTEGER NOT NULL,
        content TEXT NOT NULL, hash TEXT NOT NULL, created_at TEXT NOT NULL,
        PRIMARY KEY(document_id, revision)
      );
      CREATE TABLE IF NOT EXISTS releases (
        id TEXT PRIMARY KEY, document_id TEXT NOT NULL, revision INTEGER NOT NULL,
        hash TEXT NOT NULL, created_at TEXT NOT NULL,
        FOREIGN KEY(document_id,revision) REFERENCES document_versions(document_id,revision)
      );
      CREATE TABLE IF NOT EXISTS workspace_events (
        sequence INTEGER PRIMARY KEY AUTOINCREMENT, entity_id TEXT NOT NULL,
        type TEXT NOT NULL, at TEXT NOT NULL, data TEXT NOT NULL
      );
      CREATE INDEX IF NOT EXISTS workspace_events_entity ON workspace_events(entity_id,sequence);
      CREATE TABLE IF NOT EXISTS edit_conflicts (
        id TEXT PRIMARY KEY, document_id TEXT NOT NULL, revision INTEGER NOT NULL,
        content TEXT NOT NULL, created_at TEXT NOT NULL
      );
      CREATE TABLE IF NOT EXISTS document_drafts (
        document_id TEXT PRIMARY KEY REFERENCES documents(id), revision INTEGER NOT NULL,
        base_revision INTEGER NOT NULL, payload TEXT NOT NULL, updated_at TEXT NOT NULL
      );
      CREATE TABLE IF NOT EXISTS activations (
        id TEXT PRIMARY KEY, run_id TEXT NOT NULL, project_id TEXT NOT NULL,
        scenario_id TEXT NOT NULL, selections TEXT NOT NULL, status TEXT NOT NULL,
        created_at TEXT NOT NULL, updated_at TEXT NOT NULL, error TEXT
      );
      CREATE INDEX IF NOT EXISTS activations_run ON activations(run_id,created_at);
      PRAGMA user_version=1;
    `);
    this.connection = db;
    return db;
  }

  transaction<T>(fn: () => T): T {
    this.db.exec('BEGIN IMMEDIATE');
    try {
      const result = fn();
      if (result instanceof Promise) throw Error('Workspace transactions must not await external actions');
      this.db.exec('COMMIT');
      return result;
    } catch (error) {
      this.db.exec('ROLLBACK');
      throw error;
    }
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
