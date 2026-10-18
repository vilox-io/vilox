import {type RunAttempt, type TestReport} from '@vilox/wright';
import {recoveryStatus} from '../recovery.js';
import {z} from 'zod';
import {hostname} from 'node:os';
import {processExited} from '@vilox/device/integration';
import type {ServiceContext} from './context.js';
import type {BatchResult} from './contracts.js';
import type {SuiteExecutionResult} from './execution.js';

const SuiteOwnerSchema = z
  .object({
    serviceId: z.string().min(1),
    pid: z.number().int().positive(),
    host: z.string().min(1),
    workspace: z.string().min(1),
    startedAt: z.string().datetime(),
    runtime: z.string().regex(/^[a-f0-9]{64}$/)
  })
  .strict();
interface SuiteResultRecord {
  id: string;
  config: string;
  startedAt: string;
  status: string;
  owner?: unknown;
  report?: SuiteExecutionResult['report'];
  error?: string;
  finishedAt?: string;
  [key: string]: unknown;
}
interface SuiteRunLink {
  suiteId: string;
  specId: string;
  planId: string;
  deviceId: string;
  sessionId?: string;
  startedAt: string;
}

export class WorkspaceHistory {
  constructor(private readonly context: ServiceContext) {}

  readonly methods = [
    'suite.list',
    'suite.get',
    'batch.list',
    'batch.get',
    'run.get',
    'run.list',
    'run.events'
  ] as const;

  suiteOwnership(record: {id: string; status: string; owner?: unknown}) {
    if (this.context.activeOperations.has(record.id)) return 'active';
    if (record.status !== 'running') return record.status === 'interrupted' ? 'interrupted' : 'finished';
    const parsed = SuiteOwnerSchema.safeParse(record.owner);
    if (!parsed.success) return 'unverified';
    const owner = parsed.data;
    if (owner.host !== hostname() || owner.workspace !== this.context.workspacePath) return 'other_host';
    return processExited(owner.pid) ? 'owner_exited' : 'live_or_unconfirmed';
  }

  async batchResults(recordId?: string) {
    const records = recordId
      ? [await this.context.store.get<BatchResult>('batch-results', recordId)]
      : await this.context.store.list<BatchResult>('batch-results');
    return records.map((record) => ({...record, ownership: this.suiteOwnership(record)}));
  }

  async suiteResults(recordId?: string) {
    const [records, links, attempts, reports, traffic, recovery] = await Promise.all([
      recordId
        ? this.context.store.get<SuiteResultRecord>('suite-results', recordId).then((value) => [value])
        : this.context.store.list<SuiteResultRecord>('suite-results'),
      this.context.store.list<SuiteRunLink>('suite-runs'),
      this.context.store.list<RunAttempt>('run-attempts'),
      this.context.store.list<TestReport>('test-reports'),
      this.context.store.list<{id: string; workerId?: string}>('traffic-cleanup'),
      recoveryStatus(this.context.store)
    ]);
    return records.map((record) => {
      const runs = links.filter((link) => link.suiteId === record.id),
        specIds = new Set(runs.map((run) => run.specId)),
        sessions = new Set(runs.map((run) => run.sessionId).filter(Boolean));
      const ownedAttempts = attempts.filter((attempt) => specIds.has(attempt.specId)),
        attemptIds = new Set(ownedAttempts.map((attempt) => attempt.id));
      const workers = new Set(
        traffic
          .filter((item) => attemptIds.has(item.id))
          .map((item) => item.workerId)
          .filter(Boolean)
      );
      return {
        ...record,
        ownership: this.suiteOwnership(record),
        related: {
          runs,
          attempts: ownedAttempts.map((attempt) => ({
            id: attempt.id,
            status: attempt.status,
            verdict: attempt.verdict,
            cleanup: attempt.cleanup
          })),
          reports: reports
            .filter((report) => attemptIds.has(report.attemptId))
            .map((report) => ({id: report.id, attemptId: report.attemptId, verdict: report.verdict})),
          pendingRecoveryIds: [
            ...recovery.devices
              .filter((item) => item.sessionId && sessions.has(item.sessionId))
              .map((item) => item.id),
            ...recovery.networks.filter((item) => workers.has(item.id)).map((item) => item.id)
          ]
        }
      };
    });
  }

  async handle(method: string, input: unknown = {}): Promise<unknown> {
    switch (method) {
      case 'suite.list':
        return this.suiteResults();
      case 'suite.get':
        return (
          await this.suiteResults(
            z
              .object({id: z.string().min(1)})
              .strict()
              .parse(input).id
          )
        )[0];
      case 'batch.list':
        return this.batchResults();
      case 'batch.get':
        return (
          await this.batchResults(
            z
              .object({id: z.string().min(1)})
              .strict()
              .parse(input).id
          )
        )[0];
      case 'run.get':
        return this.context.store.get('run-attempts', z.object({id: z.string()}).parse(input).id);
      case 'run.list':
        return this.context.store.list('run-attempts');
      case 'run.events':
        return this.context.store.events(z.object({id: z.string()}).parse(input).id);
      default:
        throw new Error('Unknown history operation ' + method);
    }
  }
}
