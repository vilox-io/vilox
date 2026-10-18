import {z} from 'zod';
import type {TestPlan, ExplorationTrace} from '@vilox/wright';
import type {ServiceContext} from './context.js';
import type {ProjectCatalog} from './catalog.js';
import {PlanPreparation} from './execution/planning.js';
import {MockAdmission} from './execution/admission.js';
import {RunPreparation} from './execution/preparation.js';
import {RunExecution} from './execution/run.js';
import {BatchExecution} from './execution/batch.js';
import {SuiteExecution} from './execution/suite.js';
import {ExplorationService} from './execution/exploration.js';
import {ReplayExecution} from './execution/replay.js';

/** Composes execution workflows around the shared Service owner and run pipeline. */
export class ExecutionService {
  private readonly planning: PlanPreparation;
  private readonly admission: MockAdmission;
  private readonly preparation: RunPreparation;
  private readonly runs: RunExecution;
  private readonly batches: BatchExecution;
  private readonly suites: SuiteExecution;
  private readonly exploration: ExplorationService;
  private readonly replay: ReplayExecution;

  constructor(
    private readonly context: ServiceContext,
    catalog: ProjectCatalog
  ) {
    this.planning = new PlanPreparation(context, catalog);
    this.admission = new MockAdmission(context);
    this.preparation = new RunPreparation(context, this.admission);
    this.runs = new RunExecution(context, this.preparation);
    this.batches = new BatchExecution(context, this.preparation, this.runs);
    this.suites = new SuiteExecution(context, this.runs, this.admission);
    this.exploration = new ExplorationService(context, catalog);
    this.replay = new ReplayExecution(context, this.runs);
  }

  readonly methods = [
    'suite.execute',
    'suite.collect',
    'runtime.bind',
    'runtime.receipt',
    'runtime.binding',
    'replay.profile.run',
    'plan.create',
    'plan.batch',
    'plan.file',
    'plan.get',
    'plan.list',
    'exploration.execute',
    'exploration.freeze',
    'exploration.report',
    'exploration.get',
    'exploration.list',
    'scenario.admit',
    'scenario.admission',
    'run.execute',
    'run.batch',
    'regress.execute'
  ] as const;

  executeSuite(input: unknown) {
    return this.suites.executeSuite(input);
  }

  async handle(method: string, input: unknown = {}): Promise<unknown> {
    switch (method) {
      case 'suite.execute':
        return this.executeSuite(input);
      case 'suite.collect':
        return this.suites.collect(input);
      case 'runtime.bind':
        return this.preparation.bindRuntime(input);
      case 'runtime.receipt':
        return this.context.store.get(
          'execution-receipts',
          z.object({id: z.string()}).strict().parse(input).id
        );
      case 'runtime.binding':
        return this.context.store.get(
          'runtime-bindings',
          z.object({id: z.string()}).strict().parse(input).id
        );
      case 'replay.profile.run':
        return this.replay.run(input);
      case 'plan.create':
        return this.planning.createPlan(input);
      case 'plan.batch':
        return this.planning.createPlanBatch(input);
      case 'plan.file':
        return this.planning.createPlanFile(input);
      case 'plan.get':
        return this.context.store.get('test-plans', z.object({id: z.string()}).parse(input).id);
      case 'plan.list':
        return this.context.store.list<TestPlan>('test-plans');
      case 'exploration.execute':
        return this.exploration.explore(input);
      case 'exploration.freeze':
        return this.exploration.freeze(input);
      case 'exploration.report':
        return this.exploration.report(input);
      case 'exploration.get':
        return this.context.store.get('explorations', z.object({id: z.string()}).parse(input).id);
      case 'exploration.list':
        return this.context.store.list<ExplorationTrace>('explorations');
      case 'scenario.admit':
        return this.admission.admitScenario(input);
      case 'scenario.admission':
        return this.context.store.get(
          'mock-admissions',
          z
            .object({id: z.string().min(1)})
            .strict()
            .parse(input).id
        );
      case 'run.execute':
        return this.runs.executeRun(input);
      case 'run.batch':
        return this.batches.executeBatch(input);
      case 'regress.execute':
        return this.runs.executeRun(input, {requireBaseline: true});
      default:
        throw new Error('Unknown execution operation ' + method);
    }
  }
}
