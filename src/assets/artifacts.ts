import { constants, mkdirSync, openSync, closeSync, writeFileSync, readFileSync, fsyncSync, linkSync, unlinkSync, fstatSync } from 'node:fs';
import path from 'node:path';
import { randomUUID } from 'node:crypto';
import { ArtifactRef } from '@vela/wright';
import { WorkspaceDatabase } from '../workspace-db.js';
import { AssetError, bytesHash } from './bundle.js';

/** Immutable local bytes. Write+fsync+no-replace publication happens before any SQL reference. */
export class LocalArtifacts {
  readonly directory: string;
  constructor(readonly database: WorkspaceDatabase) { this.directory = path.join(database.root, 'assets', 'blobs'); }

  prepare(bytes: Uint8Array, mediaType: string): ArtifactRef {
    const copy = Buffer.from(bytes), ref = ArtifactRef.parse({ hash: bytesHash(copy), size: copy.length, mediaType });
    mkdirSync(this.directory, { recursive: true, mode: 0o700 });
    const temporary = path.join(this.directory, `.pending-${randomUUID()}`), destination = path.join(this.directory, ref.hash);
    const fd = openSync(temporary, constants.O_WRONLY | constants.O_CREAT | constants.O_EXCL, 0o400);
    try { writeFileSync(fd, copy); fsyncSync(fd); } finally { closeSync(fd); }
    try {
      try { linkSync(temporary, destination); }
      catch (error) { if ((error as NodeJS.ErrnoException).code !== 'EEXIST') throw error; }
      this.verifyFile(ref);
      const directory = openSync(this.directory, constants.O_RDONLY);
      try { fsyncSync(directory); } finally { closeSync(directory); }
    } finally { unlinkSync(temporary); }
    return ref;
  }

  /** SQL only. Call inside the caller's synchronous transaction after prepare(). */
  index(refs: readonly ArtifactRef[]) {
    for (const ref of refs) {
      const existing = this.database.db.prepare('SELECT * FROM artifacts WHERE hash=?').get(ref.hash);
      if (existing) {
        // MIME is a versioned reference label, not part of the byte identity.
        if (Number(existing.size) !== ref.size) throw new AssetError('ARTIFACT_IDENTITY_CONFLICT', 'Hash already has a different byte length');
      } else this.database.db.prepare('INSERT INTO artifacts VALUES(?,?,?)').run(ref.hash, ref.size, ref.mediaType);
    }
  }

  putVerified(bytes: Uint8Array, mediaType = 'application/octet-stream'): ArtifactRef {
    const ref = this.prepare(bytes, mediaType);
    this.database.transaction(() => this.index([ref]));
    return ref;
  }

  read(input: ArtifactRef): Buffer {
    const ref = ArtifactRef.parse(input), row = this.database.db.prepare('SELECT * FROM artifacts WHERE hash=?').get(ref.hash);
    if (!row || Number(row.size) !== ref.size) throw new AssetError('ARTIFACT_REFERENCE_INVALID', 'Artifact is not durably indexed with this byte identity');
    return this.verifyFile(ref);
  }

  private verifyFile(ref: ArtifactRef): Buffer {
    const fd = openSync(path.join(this.directory, ref.hash), constants.O_RDONLY | constants.O_NOFOLLOW);
    try {
      if (!fstatSync(fd).isFile()) throw new AssetError('ARTIFACT_INVALID', 'Artifact is not a regular file');
      const bytes = readFileSync(fd);
      if (bytes.length !== ref.size || bytesHash(bytes) !== ref.hash) throw new AssetError('ARTIFACT_HASH_MISMATCH', 'Immutable artifact is missing or corrupted');
      return bytes;
    } finally { closeSync(fd); }
  }
}
