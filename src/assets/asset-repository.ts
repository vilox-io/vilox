import { CaseBundle, RequirementVersion, SuiteSnapshot, Identity, type ArtifactRef } from '@vela/wright';
import { WorkspaceDatabase } from '../workspace-db.js';
import { LocalArtifacts } from './artifacts.js';
import {
  AssetError, canonicalJson, versionHash, sourceKey, requirementSources, caseSources,
  validateRequirement, validateBundle, validateSuiteCoverage, requireValid, type AssetFiles,
} from './bundle.js';

/** Versioned assets and source mappings; import does not grant runtime acceptance. */
export class AssetRepository {
  readonly artifacts: LocalArtifacts;
  constructor(readonly database: WorkspaceDatabase) { this.artifacts = new LocalArtifacts(database); }

  saveRequirement(projectId: string, input: unknown, files: AssetFiles, expectedVersion: string | null): RequirementVersion {
    Identity.parse(projectId);
    const value = RequirementVersion.parse(input);
    requireValid(validateRequirement(value, files));
    const sources = requirementSources(value), names = [...new Set(sources.map(s => s.file))];
    if ([...files.keys()].some(name => !names.includes(name))) throw new AssetError('UNDECLARED_FILE', 'Requirement import contains undeclared files');
    const prepared = names.map(name => ({ path: name, artifact: this.artifacts.prepare(files.get(name)!, 'application/octet-stream') }));
    this.database.transaction(() => {
      if (this.existing('requirement', projectId, value.requirementId, value.versionId, value.hash)) return;
      this.checkHead(projectId, 'requirement', value.requirementId, expectedVersion);
      this.artifacts.index(prepared.map(f => f.artifact));
      this.database.db.prepare('INSERT INTO requirement_versions VALUES(?,?,?,?,?,?)').run(projectId, value.requirementId, value.versionId, value.hash, canonicalJson(value), new Date().toISOString());
      this.saveFiles(projectId, 'requirement', value.requirementId, value.versionId, prepared);
      this.saveSources(projectId, 'requirement', value.requirementId, value.versionId, sources, undefined, 'requirement-v2');
      this.head(projectId, 'requirement', value.requirementId, value.versionId);
    });
    return value;
  }

  saveCase(projectId: string, input: unknown, files: AssetFiles, expectedVersion: string | null): CaseBundle {
    Identity.parse(projectId);
    const value = CaseBundle.parse(input);
    const requirements = value.manifest.requirements.map(r => this.getRequirement(projectId, r.requirementId, r.versionId));
    requireValid(validateBundle(value, requirements, files));
    const prepared = [{ path: value.manifestFile, artifact: value.manifestArtifact }, ...value.files].map(f => {
      const actual = this.artifacts.prepare(files.get(f.path)!, f.artifact.mediaType);
      if (canonicalJson(actual) !== canonicalJson(f.artifact)) throw new AssetError('FILE_HASH_MISMATCH', f.path);
      return { path: f.path, artifact: actual };
    });
    this.database.transaction(() => {
      if (this.existing('case', projectId, value.caseId, value.versionId, value.hash)) return;
      this.checkHead(projectId, 'case', value.caseId, expectedVersion);
      // Requirement rows are immutable; no filesystem or external calls in this transaction.
      for (const r of value.manifest.requirements) {
        const row = this.database.db.prepare('SELECT payload_hash FROM requirement_versions WHERE project_id=? AND requirement_id=? AND version_id=?').get(projectId, r.requirementId, r.versionId);
        if (row?.payload_hash !== r.hash) throw new AssetError('REQUIREMENT_REFERENCE_INVALID', r.requirementId);
      }
      this.artifacts.index(prepared.map(f => f.artifact));
      this.database.db.prepare('INSERT INTO case_versions VALUES(?,?,?,?,?,?)').run(projectId, value.caseId, value.versionId, value.hash, canonicalJson(value), new Date().toISOString());
      this.saveFiles(projectId, 'case', value.caseId, value.versionId, prepared);
      this.saveSources(projectId, 'case', value.caseId, value.versionId, caseSources(value.manifest), value.manifest.parameters.hash, value.manifest.migration.converterVersion);
      for (const c of value.manifest.coverage) this.database.db.prepare('INSERT INTO case_coverage VALUES(?,?,?,?,?,?,?,?)').run(projectId, value.caseId, value.versionId, c.requirementId, c.requirementVersionId, c.clauseId, c.checkId, canonicalJson(c));
      this.head(projectId, 'case', value.caseId, value.versionId);
    });
    return value;
  }

  getRequirement(projectId: string, id: string, versionId?: string): RequirementVersion {
    const version = versionId ?? this.currentVersion(projectId, 'requirement', id);
    const row = this.database.db.prepare('SELECT * FROM requirement_versions WHERE project_id=? AND requirement_id=? AND version_id=?').get(projectId, id, version);
    if (!row) throw new AssetError('REQUIREMENT_NOT_FOUND', `${id}@${version}`);
    const value = RequirementVersion.parse(JSON.parse(String(row.payload)));
    if (value.hash !== row.payload_hash || versionHash(value) !== value.hash) throw new AssetError('REQUIREMENT_HASH_MISMATCH', id);
    requireValid(validateRequirement(value, this.files(projectId, 'requirement', id, version)));
    return value;
  }

  getCase(projectId: string, id: string, versionId?: string): CaseBundle {
    const version = versionId ?? this.currentVersion(projectId, 'case', id);
    const row = this.database.db.prepare('SELECT * FROM case_versions WHERE project_id=? AND case_id=? AND version_id=?').get(projectId, id, version);
    if (!row) throw new AssetError('CASE_NOT_FOUND', `${id}@${version}`);
    const value = CaseBundle.parse(JSON.parse(String(row.payload)));
    if (value.hash !== row.payload_hash || versionHash(value) !== value.hash) throw new AssetError('BUNDLE_HASH_MISMATCH', id);
    const requirements = value.manifest.requirements.map(r => this.getRequirement(projectId, r.requirementId, r.versionId));
    requireValid(validateBundle(value, requirements, this.files(projectId, 'case', id, version)));
    return value;
  }

  files(projectId: string, kind: 'requirement' | 'case', id: string, versionId: string): Map<string, Uint8Array> {
    const rows = this.database.db.prepare(`SELECT f.path,a.hash,a.size,a.media_type FROM asset_files f JOIN artifacts a ON a.hash=f.artifact_hash
      WHERE f.project_id=? AND f.kind=? AND f.entity_id=? AND f.version_id=? ORDER BY f.path`).all(projectId, kind, id, versionId);
    return new Map(rows.map(row => [String(row.path), this.artifacts.read({ hash: String(row.hash), size: Number(row.size), mediaType: String(row.media_type) })]));
  }

  saveSnapshot(projectId: string, input: unknown): SuiteSnapshot {
    Identity.parse(projectId);
    const value = SuiteSnapshot.parse(input), issues = validateSuiteCoverage(value);
    if (issues.length) throw new AssetError(issues[0]!.code, issues.map(i => i.message).join('; '));
    for (const r of value.requirements) if (canonicalJson(r) !== canonicalJson(this.getRequirement(projectId, r.requirementId, r.versionId))) throw new AssetError('REQUIREMENT_REFERENCE_INVALID', r.requirementId);
    for (const b of value.bundles) {
      if (canonicalJson(b) !== canonicalJson(this.getCase(projectId, b.caseId, b.versionId))) throw new AssetError('CASE_REFERENCE_INVALID', b.caseId);
      const validation = validateBundle(b, value.requirements, this.files(projectId, 'case', b.caseId, b.versionId));
      if (!validation.freezeable) throw new AssetError('ASSET_NOT_FREEZEABLE', validation.issues.map(i => i.message).join('; '));
    }
    this.database.transaction(() => {
      const old = this.database.db.prepare('SELECT payload_hash FROM suite_snapshots WHERE project_id=? AND snapshot_id=?').get(projectId, value.snapshotId);
      if (old) { if (old.payload_hash !== value.hash) throw new AssetError('SNAPSHOT_ID_CONFLICT', value.snapshotId); return; }
      this.database.db.prepare('INSERT INTO suite_snapshots VALUES(?,?,?,?,?)').run(projectId, value.snapshotId, value.hash, canonicalJson(value), new Date().toISOString());
    });
    return value;
  }

  getSnapshot(projectId: string, snapshotId: string): SuiteSnapshot {
    const row = this.database.db.prepare('SELECT * FROM suite_snapshots WHERE project_id=? AND snapshot_id=?').get(projectId, snapshotId);
    if (!row) throw new AssetError('SNAPSHOT_NOT_FOUND', snapshotId);
    const value = SuiteSnapshot.parse(JSON.parse(String(row.payload)));
    const issues = validateSuiteCoverage(value);
    if (value.hash !== row.payload_hash || issues.length) throw new AssetError('SNAPSHOT_HASH_MISMATCH', snapshotId);
    for (const r of value.requirements) if (canonicalJson(r) !== canonicalJson(this.getRequirement(projectId, r.requirementId, r.versionId))) throw new AssetError('REQUIREMENT_REFERENCE_INVALID', r.requirementId);
    for (const b of value.bundles) if (canonicalJson(b) !== canonicalJson(this.getCase(projectId, b.caseId, b.versionId))) throw new AssetError('CASE_REFERENCE_INVALID', b.caseId);
    return value;
  }

  listVersions(projectId: string, kind: 'requirement' | 'case', id: string) {
    const table = kind === 'case' ? 'case_versions' : 'requirement_versions', column = kind === 'case' ? 'case_id' : 'requirement_id';
    return this.database.db.prepare(`SELECT version_id,payload_hash,created_at FROM ${table} WHERE project_id=? AND ${column}=? ORDER BY created_at,version_id`).all(projectId, id)
      .map(r => ({ versionId: String(r.version_id), hash: String(r.payload_hash), createdAt: String(r.created_at) }));
  }

  sourceMappings(projectId: string, sourceHash: string) {
    return this.database.db.prepare('SELECT * FROM asset_sources WHERE project_id=? AND source_hash=? ORDER BY kind,entity_id,version_id,source_key').all(projectId, sourceHash)
      .map(r => ({ kind: String(r.kind), entityId: String(r.entity_id), versionId: String(r.version_id), sourceKey: String(r.source_key), source: JSON.parse(String(r.source)), parameterHash: r.parameter_hash === null ? null : String(r.parameter_hash), converterVersion: String(r.converter_version) }));
  }

  private currentVersion(projectId: string, kind: string, id: string): string {
    const row = this.database.db.prepare('SELECT version_id FROM asset_heads WHERE project_id=? AND kind=? AND entity_id=?').get(projectId, kind, id);
    if (!row) throw new AssetError('ASSET_NOT_FOUND', id);
    return String(row.version_id);
  }
  private checkHead(projectId: string, kind: string, id: string, expected: string | null) {
    const row = this.database.db.prepare('SELECT version_id FROM asset_heads WHERE project_id=? AND kind=? AND entity_id=?').get(projectId, kind, id);
    if ((row ? String(row.version_id) : null) !== expected) throw new AssetError('ASSET_VERSION_CONFLICT', 'Asset head changed; save a new version against the current head');
  }
  private head(projectId: string, kind: string, id: string, version: string) {
    this.database.db.prepare('INSERT INTO asset_heads VALUES(?,?,?,?) ON CONFLICT(project_id,kind,entity_id) DO UPDATE SET version_id=excluded.version_id').run(projectId, kind, id, version);
  }
  private existing(kind: 'requirement' | 'case', project: string, id: string, version: string, hash: string) {
    const table = kind === 'case' ? 'case_versions' : 'requirement_versions', column = kind === 'case' ? 'case_id' : 'requirement_id';
    const row = this.database.db.prepare(`SELECT payload_hash FROM ${table} WHERE project_id=? AND ${column}=? AND version_id=?`).get(project, id, version);
    if (row && row.payload_hash !== hash) throw new AssetError('IMMUTABLE_VERSION_CONFLICT', `${id}@${version}`);
    return !!row;
  }
  private saveFiles(project: string, kind: string, id: string, version: string, files: readonly { path: string; artifact: ArtifactRef }[]) {
    for (const file of files) this.database.db.prepare('INSERT INTO asset_files VALUES(?,?,?,?,?,?)').run(project, kind, id, version, file.path, file.artifact.hash);
  }
  private saveSources(project: string, kind: string, id: string, version: string, sources: ReturnType<typeof caseSources>, parameterHash: string | undefined, converter: string) {
    const unique = new Map(sources.map(source => [sourceKey(source, parameterHash), source]));
    for (const [key, source] of unique) this.database.db.prepare('INSERT INTO asset_sources VALUES(?,?,?,?,?,?,?,?,?)').run(project, kind, id, version, key, source.fileHash, canonicalJson(source), parameterHash ?? null, converter);
  }
}
