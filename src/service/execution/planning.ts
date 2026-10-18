import {PlanBatchInputSchema} from '../../run-input.js';
import {
  ProjectInputSchema,
  freezeRunProject,
  TestRequestInputSchema,
  TestRequestSchema,
  type Project,
  type SourceDocument,
  type TestPlan,
  TestPlanner,
  parseExactJSON
} from '@vilox/wright';
import {id} from '../../store.js';
import {freezeNetworkSchema} from '../../network-schema.js';
import {z} from 'zod';
import path from 'node:path';
import {readFile} from 'node:fs/promises';
import type {ServiceContext} from '../context.js';
import type {ProjectCatalog} from '../catalog.js';

const PlanCreateSchema = z
  .object({project: ProjectInputSchema.optional(), request: TestRequestInputSchema})
  .strict();

export class PlanPreparation {
  constructor(
    private readonly context: Pick<
      ServiceContext,
      | 'activeOperations'
      | 'assertCurrentRuntime'
      | 'createNetworkWorker'
      | 'modelFactory'
      | 'profiles'
      | 'store'
    >,
    private readonly catalog: Pick<ProjectCatalog, 'project' | 'saveProject' | 'importSource'>
  ) {}

  async createPlan(input: unknown, preparedProject?: Project, parentSignal?: AbortSignal) {
    const value = PlanCreateSchema.parse(input);
    if (value.project && value.request.projectId !== value.project.id)
      throw new Error('Plan request and project identities differ');
    const selectedProject =
      preparedProject ??
      (value.project
        ? await this.catalog.saveProject(value.project)
        : await this.catalog.project(value.request.projectId));
    if (value.request.projectId !== selectedProject.id)
      throw new Error('Plan request and project identities differ');
    const request = TestRequestSchema.parse({
      ...value.request,
      id: id('request'),
      createdAt: new Date().toISOString()
    });
    const sources: SourceDocument[] = [];
    for (const sourceId of request.sourceIds)
      sources.push(await this.context.store.get<SourceDocument>('sources', sourceId));
    const profile = this.context.profiles.profileFor(selectedProject.profileId),
      controller = new AbortController();
    const signal = parentSignal ? AbortSignal.any([parentSignal, controller.signal]) : controller.signal;
    this.context.activeOperations.set(request.id, {
      kind: 'planning',
      controller,
      startedAt: request.createdAt,
      label: request.title
    });
    try {
      const project = freezeRunProject(
        preparedProject ??
          (await freezeNetworkSchema(
            this.context.store,
            selectedProject,
            (runId, options) => this.context.createNetworkWorker(runId, options),
            signal
          ))
      );
      const plan = await new TestPlanner(profile, this.context.modelFactory(project, profile)).plan(
        project,
        request,
        sources,
        signal
      );
      signal.throwIfAborted();
      await this.context.store.put('test-requests', request.id, request, true);
      await this.context.store.put('test-plans', plan.id, plan, true);
      return plan;
    } finally {
      this.context.activeOperations.delete(request.id);
    }
  }

  async createPlanBatch(input: unknown) {
    await this.context.assertCurrentRuntime();
    const value = PlanBatchInputSchema.parse(input),
      projectId = value.requests[0]!.projectId;
    if (
      value.requests.some((request) => request.projectId !== projectId) ||
      (value.project && value.project.id !== projectId)
    )
      throw new Error('Plan batch requests must belong to one project');
    const operationId = id('preparation'),
      controller = new AbortController();
    this.context.activeOperations.set(operationId, {
      kind: 'planning',
      controller,
      startedAt: new Date().toISOString(),
      label: 'Prepare plan batch'
    });
    try {
      const selected = value.project
        ? await this.catalog.saveProject(value.project)
        : await this.catalog.project(projectId);
      const project = freezeRunProject(
          await freezeNetworkSchema(
            this.context.store,
            selected,
            (runId, options) => this.context.createNetworkWorker(runId, options),
            controller.signal
          )
        ),
        plans: TestPlan[] = [];
      for (const request of value.requests) {
        controller.signal.throwIfAborted();
        plans.push(await this.createPlan({request}, project, controller.signal));
      }
      return {plans};
    } finally {
      this.context.activeOperations.delete(operationId);
    }
  }

  async createPlanFile(input: unknown) {
    const value = z
      .object({path: z.string().min(1)})
      .strict()
      .parse(input);
    const document = z
      .object({
        project: ProjectInputSchema.optional(),
        request: TestRequestInputSchema,
        sourcePaths: z.array(z.string()).max(20).default([])
      })
      .strict()
      .parse(parseExactJSON(await readFile(path.resolve(value.path), 'utf8')));
    const sourceIds = [...document.request.sourceIds];
    for (const sourcePath of document.sourcePaths)
      sourceIds.push((await this.catalog.importSource(sourcePath)).sourceId);
    return this.createPlan({project: document.project, request: {...document.request, sourceIds}});
  }
}
