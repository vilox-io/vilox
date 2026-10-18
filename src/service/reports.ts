import {exportReport} from '../report-export.js';
import {reportTrace} from '../report-trace.js';
import {ArtifactPathSchema} from '../artifact-path.js';
import {type TestReport} from '@vilox/wright';
import {z} from 'zod';
import {createReadStream} from 'node:fs';
import {createHash} from 'node:crypto';
import type {ServiceContext} from './context.js';

export class ReportService {
  constructor(private readonly context: ServiceContext) {}

  readonly methods = [
    'report.export',
    'report.trace',
    'acceptance.capsule',
    'report.get',
    'report.list',
    'evidence.get',
    'artifact.describe'
  ] as const;

  async describeArtifacts(input: unknown) {
    const {paths} = z
      .object({paths: z.array(ArtifactPathSchema).max(500)})
      .strict()
      .parse(input);
    return Promise.all(
      paths.map(async (relative) => {
        const owned = await this.context.store.ownedArtifact(relative),
          hash = createHash('sha256');
        await new Promise<void>((resolve, reject) => {
          const stream = createReadStream(owned.path);
          stream.on('data', (chunk) => hash.update(chunk));
          stream.once('error', reject);
          stream.once('end', resolve);
        });
        return {path: relative, size: owned.size, sha256: hash.digest('hex')};
      })
    );
  }

  async handle(method: string, input: unknown = {}): Promise<unknown> {
    switch (method) {
      case 'report.export': {
        const value = z
          .object({id: z.string(), directory: z.string().min(1)})
          .strict()
          .parse(input);
        return exportReport(this.context.store, value.id, value.directory);
      }
      case 'report.trace':
        return reportTrace(this.context.store, z.object({id: z.string()}).strict().parse(input).id);
      case 'acceptance.capsule': {
        const value = z
            .object({reportId: z.string().min(1)})
            .strict()
            .parse(input),
          trace = await reportTrace(this.context.store, value.reportId);
        return trace.acceptanceCapsule;
      }
      case 'report.get':
        return this.context.store.get('test-reports', z.object({id: z.string()}).parse(input).id);
      case 'report.list':
        return this.context.store.list<TestReport>('test-reports');
      case 'evidence.get':
        return this.context.store.get('evidence-bundles', z.object({id: z.string()}).parse(input).id);
      case 'artifact.describe':
        return this.describeArtifacts(input);
      default:
        throw new Error('Unknown reports operation ' + method);
    }
  }
}
