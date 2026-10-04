import { CaseBundle, SuiteSnapshot } from '@vela/wright';
import { AssetRepository } from '../assets/asset-repository.js';
import { AssetError, validateBundle, validateRequirement, versionHash, type AssetFiles, type AssetValidation } from '../assets/bundle.js';
import { FreezeSuiteRequest } from './contracts.js';

/** Static asset operations only. No Device, runner, Python/TS module loading or model calls. */
export class AssetService {
  constructor(readonly repository: AssetRepository) {}

  importRequirement(projectId: string, input: unknown, files: AssetFiles) { return this.repository.saveRequirement(projectId, input, files, null); }
  saveRequirementVersion(projectId: string, input: unknown, files: AssetFiles, expectedVersion: string) { return this.repository.saveRequirement(projectId, input, files, expectedVersion); }
  importDraft(projectId: string, input: unknown, files: AssetFiles) { return this.repository.saveCase(projectId, input, files, null); }
  saveVersion(projectId: string, input: unknown, files: AssetFiles, expectedVersion: string) { return this.repository.saveCase(projectId, input, files, expectedVersion); }
  validateRequirement(input: unknown, files: AssetFiles) { return validateRequirement(input, files); }

  validate(projectId: string, input: unknown, files: AssetFiles, capabilities?: readonly string[], readiness: AssetValidation['readiness'] = 'unknown') {
    const parsed = CaseBundle.safeParse(input);
    if (!parsed.success) return validateBundle(input, [], files, capabilities, readiness);
    const requirements = parsed.data.manifest.requirements.flatMap(ref => {
      try { return [this.repository.getRequirement(projectId, ref.requirementId, ref.versionId)]; }
      catch (error) {
        if (error instanceof AssetError && ['REQUIREMENT_NOT_FOUND', 'ASSET_NOT_FOUND'].includes(error.code)) return [];
        throw error; // Corrupted bytes are a storage error, not valid/missing source metadata.
      }
    });
    return validateBundle(parsed.data, requirements, files, capabilities, readiness);
  }

  show(projectId: string, caseId: string, versionId?: string, capabilities?: readonly string[], readiness: AssetValidation['readiness'] = 'unknown') {
    const bundle = this.repository.getCase(projectId, caseId, versionId);
    return { schemaVersion: 2 as const, bundle, validation: this.validate(projectId, bundle, this.repository.files(projectId, 'case', caseId, bundle.versionId), capabilities, readiness) };
  }

  freeze(input: unknown): SuiteSnapshot {
    const request = FreezeSuiteRequest.parse(input);
    if (!request.cases.length) throw new AssetError('EMPTY_SUITE', 'Regression/exploration snapshot requires at least one case; regression start is invalid input (64)');
    const bundles = request.cases.map(c => this.repository.getCase(request.projectId, c.id, c.versionId));
    const requirements = request.requirements.map(r => this.repository.getRequirement(request.projectId, r.id, r.versionId));
    const snapshot = { schemaVersion: 2 as const, kind: request.kind, snapshotId: request.snapshotId, suiteId: request.suiteId, hash: '0'.repeat(64), executionApplicability: request.executionApplicability, requirements, bundles };
    snapshot.hash = versionHash(snapshot);
    return this.repository.saveSnapshot(request.projectId, snapshot);
  }
}
