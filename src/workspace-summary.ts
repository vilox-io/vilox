import {z} from 'zod';
import type {Store} from './store.js';

const collections = {
  projects: {
    kind: 'projects',
    fields: {
      name: 'name',
      appId: 'appId',
      platform: 'platform',
      profileId: 'profileId',
      deviceId: 'deviceId',
      updatedAt: 'updatedAt'
    }
  },
  requests: {kind: 'test-requests', fields: {projectId: 'projectId', title: 'title', createdAt: 'createdAt'}},
  plans: {
    kind: 'test-plans',
    fields: {
      projectId: 'projectId',
      requestId: 'requestId',
      title: 'title',
      appId: 'project.appId',
      platform: 'project.platform',
      profileId: 'project.profileId',
      sourceHash: 'sourceHash',
      createdAt: 'createdAt'
    }
  },
  scenarios: {kind: 'scenarios', fields: {projectId: 'projectId', name: 'name', createdAt: 'createdAt'}},
  explorations: {
    kind: 'explorations',
    fields: {
      projectId: 'projectId',
      status: 'status',
      appId: 'project.appId',
      platform: 'project.platform',
      deviceId: 'device.id',
      cleanupStatus: 'cleanup.status',
      startedAt: 'startedAt',
      endedAt: 'endedAt'
    }
  },
  attempts: {
    kind: 'run-attempts',
    fields: {
      specId: 'specId',
      projectId: 'projectId',
      planId: 'planId',
      deviceId: 'device.id',
      platform: 'device.platform',
      status: 'status',
      verdict: 'verdict',
      evidenceBundleId: 'evidenceBundleId',
      cleanupStatus: 'cleanup.status',
      startedAt: 'startedAt',
      endedAt: 'endedAt'
    }
  },
  reports: {
    kind: 'test-reports',
    fields: {
      attemptId: 'attemptId',
      projectId: 'projectId',
      planId: 'planId',
      verdict: 'verdict',
      evidenceBundleId: 'evidenceBundleId',
      total: 'summary.total',
      passed: 'summary.passed',
      failed: 'summary.failed',
      blocked: 'summary.blocked',
      inconclusive: 'summary.inconclusive',
      createdAt: 'createdAt'
    }
  },
  recordings: {
    kind: 'inspector-recordings',
    fields: {
      title: 'title',
      appId: 'appId',
      platform: 'platform',
      recordedSteps: 'recordedSteps',
      closed: 'closed',
      createdAt: 'createdAt',
      updatedAt: 'updatedAt'
    }
  },
  suites: {
    kind: 'suite-results',
    fields: {
      status: 'status',
      config: 'config',
      startedAt: 'startedAt',
      finishedAt: 'finishedAt',
      reportStatus: 'report.status'
    }
  },
  batches: {
    kind: 'batch-results',
    fields: {
      status: 'status',
      verdict: 'verdict',
      startedAt: 'startedAt',
      finishedAt: 'finishedAt',
      cleanupStatus: 'cleanup.status'
    }
  }
} as const;
export const WorkspaceCollectionSchema = z.enum([
  'projects',
  'requests',
  'plans',
  'scenarios',
  'explorations',
  'attempts',
  'reports',
  'recordings',
  'suites',
  'batches'
]);
export type WorkspaceCollection = z.infer<typeof WorkspaceCollectionSchema>;
export const WorkspaceSummaryRowSchema = z.object({
  id: z.string(),
  name: z.string().optional(),
  title: z.string().optional(),
  appId: z.string().optional(),
  platform: z.string().optional(),
  projectId: z.string().optional(),
  profileId: z.string().optional(),
  deviceId: z.string().optional(),
  requestId: z.string().optional(),
  planId: z.string().optional(),
  specId: z.string().optional(),
  attemptId: z.string().optional(),
  sourceHash: z.string().optional(),
  evidenceBundleId: z.string().optional(),
  status: z.string().optional(),
  verdict: z.string().optional(),
  cleanupStatus: z.string().optional(),
  reportStatus: z.string().optional(),
  config: z.string().optional(),
  createdAt: z.string().optional(),
  updatedAt: z.string().optional(),
  startedAt: z.string().optional(),
  endedAt: z.string().optional(),
  finishedAt: z.string().optional(),
  total: z.number().optional(),
  passed: z.number().optional(),
  failed: z.number().optional(),
  blocked: z.number().optional(),
  inconclusive: z.number().optional(),
  recordedSteps: z.number().optional(),
  closed: z.boolean().optional()
});
export type WorkspaceSummaryRow = z.infer<typeof WorkspaceSummaryRowSchema>;
export interface HistoryPage {
  returned: number;
  total: number;
  nextCursor?: string;
}
export const WorkspaceReadInputSchema = z
  .object({
    collection: WorkspaceCollectionSchema.optional(),
    id: z
      .string()
      .regex(/^[a-zA-Z0-9_.-]+$/)
      .optional(),
    cursor: z.string().min(1).max(2048).optional(),
    limit: z.number().int().min(1).max(100).default(20)
  })
  .strict()
  .superRefine((input, context) => {
    if ((input.id || input.cursor) && !input.collection)
      context.addIssue({code: 'custom', message: 'A record ID or cursor requires its collection'});
    if (input.id && input.cursor)
      context.addIssue({code: 'custom', message: 'Record detail and history pagination cannot be combined'});
  });
export const WorkspaceRecordInputSchema = z
  .object({collection: WorkspaceCollectionSchema, id: z.string().regex(/^[a-zA-Z0-9_.-]+$/)})
  .strict();
export const WorkspaceSearchInputSchema = z
  .object({
    collection: WorkspaceCollectionSchema,
    query: z.string().trim().max(120).default(''),
    projectId: z
      .string()
      .regex(/^[a-zA-Z0-9_.-]+$/)
      .optional(),
    offset: z.number().int().nonnegative().default(0),
    limit: z.number().int().min(1).max(100).default(40)
  })
  .strict();

export async function workspaceSearch(store: Store, input: unknown) {
  const value = WorkspaceSearchInputSchema.parse(input),
    descriptor = collections[value.collection];
  const page = await store.searchPage(descriptor.kind, descriptor.fields, value);
  return {
    collection: value.collection,
    query: value.query,
    projectId: value.projectId,
    offset: value.offset,
    limit: value.limit,
    total: page.total,
    items: page.items.map((row) => WorkspaceSummaryRowSchema.parse(row)),
    nextOffset: page.nextOffset,
    consistency: 'live' as const
  };
}

export function workspaceReadRequest(input: unknown) {
  const value = WorkspaceReadInputSchema.parse(input);
  return value.id
    ? {method: 'workspace.record', input: {collection: value.collection!, id: value.id}}
    : {
        method: 'workspace.overview',
        input: {collection: value.collection, cursor: value.cursor, limit: value.limit}
      };
}
export function workspaceRecordKind(collection: z.infer<typeof WorkspaceCollectionSchema>) {
  return collections[collection].kind;
}

export async function workspaceSummary(store: Store, input: unknown) {
  const value = WorkspaceReadInputSchema.parse(input);
  if (value.id) throw Error('Use workspace.record for full record detail');
  const selected = value.collection ? [value.collection] : WorkspaceCollectionSchema.options;
  const pages = await Promise.all(
    selected.map(async (name) => {
      const descriptor = collections[name];
      return {
        name,
        page: await store.summaryPage(descriptor.kind, descriptor.fields, {
          limit: value.limit,
          cursor: value.cursor
        })
      };
    })
  );
  const records: Partial<Record<WorkspaceCollection, WorkspaceSummaryRow[]>> = {};
  const counts: Partial<Record<WorkspaceCollection, number>> = {};
  const historyPages: Partial<Record<WorkspaceCollection, HistoryPage>> = {};
  for (const {name, page} of pages) {
    records[name] = page.items.map((row) => WorkspaceSummaryRowSchema.parse(row));
    counts[name] = page.total;
    historyPages[name] = {
      returned: page.items.length,
      total: page.total,
      ...(page.nextCursor ? {nextCursor: page.nextCursor} : {})
    };
  }
  return {
    history: {
      mode: 'summary' as const,
      consistency: 'live' as const,
      limit: value.limit,
      counts,
      pages: historyPages
    },
    ...records
  };
}
