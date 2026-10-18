import type {
  ExplorationTrace,
  Project,
  Scenario,
  TestPlan,
  TestReport,
  TestRequest,
  RunAttempt
} from '@vilox/wright';
import type {Store} from './store.js';
import type {Recording} from './service/contracts.js';

/** The projection preserves concrete domain/resource types from its composition root. */
export interface WorkspaceStateSource<Resources extends object, Suite, Batch, Product> {
  store: Store;
  product: Product;
  suites: () => Promise<Suite[]>;
  batches: () => Promise<Batch[]>;
  resources: () => Promise<Resources>;
}

export async function readWorkspaceState<Resources extends object, Suite, Batch, Product>(
  source: WorkspaceStateSource<Resources, Suite, Batch, Product>
) {
  const [projects, requests, plans, scenarios, explorations, attempts, reports, recordings, suites, batches] =
    await Promise.all([
      source.store.list<Project>('projects'),
      source.store.list<TestRequest>('test-requests'),
      source.store.list<TestPlan>('test-plans'),
      source.store.list<Scenario>('scenarios'),
      source.store.list<ExplorationTrace>('explorations'),
      source.store.list<RunAttempt>('run-attempts'),
      source.store.list<TestReport>('test-reports'),
      source.store.list<Recording>('inspector-recordings'),
      source.suites(),
      source.batches()
    ]);
  return {
    product: source.product,
    projects,
    requests,
    plans,
    scenarios: scenarios.map((scenario) => ({
      id: scenario.id,
      name: scenario.name,
      projectId: scenario.projectId,
      caseIds: scenario.caseIds,
      ruleCount: scenario.rules.length,
      createdAt: scenario.createdAt
    })),
    explorations,
    attempts,
    reports,
    recordings,
    suites,
    batches,
    ...(await source.resources())
  };
}
