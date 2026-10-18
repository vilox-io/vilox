import {
  ExplorationCoordinator,
  ExplorationInputSchema,
  ExplorationTraceSchema,
  FreezeExplorationInputSchema,
  ProjectSchema,
  freezeRunProject,
  freezeExploration,
  explorationReport,
  type ExplorationTrace,
  type SourceDocument
} from '@vilox/wright';
import {id} from '../../store.js';
import {freezeNetworkSchema} from '../../network-schema.js';
import {z} from 'zod';
import type {ServiceContext} from '../context.js';
import type {ProjectCatalog} from '../catalog.js';

export class ExplorationService {
  constructor(
    private readonly context: Pick<
      ServiceContext,
      | 'activeOperations'
      | 'assertCurrentRuntime'
      | 'cleanupSessions'
      | 'createNetworkWorker'
      | 'deviceAllocator'
      | 'modelFactory'
      | 'profiles'
      | 'screenTextProviderFactory'
      | 'store'
      | 'trackCleanup'
    >,
    private readonly catalog: Pick<ProjectCatalog, 'project'>
  ) {}

  async explore(input: unknown) {
    await this.context.assertCurrentRuntime();
    const operationId = id('exploration'),
      controller = new AbortController();
    this.context.activeOperations.set(operationId, {
      kind: 'exploration',
      controller,
      startedAt: new Date().toISOString(),
      label: '智能探索'
    });
    try {
      const value = ExplorationInputSchema.parse(input),
        project = freezeRunProject(
          await freezeNetworkSchema(
            this.context.store,
            await this.catalog.project(value.projectId),
            (runId, options) => this.context.createNetworkWorker(runId, options),
            controller.signal
          )
        ),
        profile = this.context.profiles.profileFor(project.profileId);
      controller.signal.throwIfAborted();
      const model = this.context.modelFactory(project, profile);
      if (!model) throw new Error('Intelligent exploration requires an explicitly configured project model');
      return await new ExplorationCoordinator(this.context.store, profile, model, {
        signal: controller.signal,
        traceId: operationId,
        deviceAllocator: this.context.deviceAllocator,
        screenTextProviderFactory: this.context.screenTextProviderFactory,
        onCleanupFailure: (id, session) => this.context.cleanupSessions.set(id, session),
        onCleanupPending: (id, device, completion) => this.context.trackCleanup(id, device.id, completion)
      }).explore(value, project);
    } finally {
      this.context.activeOperations.delete(operationId);
    }
  }

  async freeze(input: unknown) {
    const value = FreezeExplorationInputSchema.parse(input);
    for (const sourceId of value.sourceIds) await this.context.store.get<SourceDocument>('sources', sourceId);
    const trace = ExplorationTraceSchema.parse(
      await this.context.store.get<ExplorationTrace>('explorations', value.explorationId)
    );
    const project = ProjectSchema.parse({...trace.projectSnapshot, updatedAt: trace.startedAt}),
      profile = this.context.profiles.profileFor(project.profileId);
    const {request, plan} = freezeExploration(value, trace, project, profile);
    await this.context.store.put('test-requests', request.id, request, true);
    await this.context.store.put('test-plans', plan.id, plan, true);
    return plan;
  }

  async report(input: unknown) {
    const value = z
      .object({id: z.string().min(1)})
      .strict()
      .parse(input);
    const trace = ExplorationTraceSchema.parse(
      await this.context.store.get<ExplorationTrace>('explorations', value.id)
    );
    return explorationReport(trace);
  }
}
