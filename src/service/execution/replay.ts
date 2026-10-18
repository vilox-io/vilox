import {
  verifyTestDefinition,
  digest,
  ProjectSchema,
  AgentTraceSchema,
  agentTraceId,
  TestPlanSchema
} from '@vilox/wright';
import {z} from 'zod';
import {ActionRejectedError} from '@vilox/device/integration';
import type {ServiceContext} from '../context.js';
import type {RunExecution} from './run.js';

export class ReplayExecution {
  constructor(
    private readonly context: Pick<ServiceContext, 'store'>,
    private readonly runs: Pick<RunExecution, 'executeRun'>
  ) {}

  async run(input: unknown) {
    const value = z
      .object({
        traceId: z.string().min(1),
        planId: z.string().min(1),
        deviceId: z.string().min(1),
        caseIds: z.array(z.string().min(1)).optional(),
        captureNetwork: z.boolean().optional(),
        captureVideo: z.boolean().optional(),
        restartApp: z.boolean().default(false)
      })
      .strict()
      .parse(input);
    const trace = AgentTraceSchema.parse(await this.context.store.get('action-traces', value.traceId));
    if (trace.id !== value.traceId)
      throw new ActionRejectedError('Requested replay Trace record identity differs');
    if (!trace.complete)
      throw new ActionRejectedError('Replay execution requires a complete Agent trace');
    if (!value.caseIds?.length || !value.caseIds.includes(trace.caseId))
      throw new Error('Replay execution must include the trace caseId');
    const plan = TestPlanSchema.parse(await this.context.store.get('test-plans', value.planId));
    if (plan.id !== value.planId || !plan.projectSnapshot)
      throw new ActionRejectedError('Replay execution requires the selected frozen plan identity');
    verifyTestDefinition(plan);
    const project = ProjectSchema.parse({...plan.projectSnapshot, updatedAt: plan.createdAt});
    if (
      plan.projectId !== trace.projectId ||
      project.id !== trace.projectId ||
      project.appId !== plan.project.appId ||
      project.platform !== plan.project.platform ||
      project.profileId !== plan.project.profileId
    )
      throw new ActionRejectedError('Replay trace and frozen plan project identities differ');
    const testCase = plan.cases.find((candidate) => candidate.id === trace.caseId),
      step = testCase?.steps.find((candidate) => candidate.id === trace.stepId);
    if (
      !step ||
      step.action.type !== 'agent' ||
      step.action.goal !== trace.goal ||
      digest(step.action.constraints) !== digest(trace.constraints)
    )
      throw new ActionRejectedError('Replay trace does not match the frozen plan Agent step');
    if (
      agentTraceId(
        project,
        trace.caseId,
        trace.stepId,
        trace.goal,
        trace.constraints,
        trace.startFingerprint,
        trace.environmentHash
      ) !== trace.id
    )
      throw new ActionRejectedError('Replay trace content differs from its identity');
    return this.runs.executeRun(
      {
        planId: value.planId,
        deviceId: value.deviceId,
        caseIds: value.caseIds,
        agentCache: 'strict',
        captureNetwork: value.captureNetwork,
        captureVideo: value.captureVideo,
        restartApp: value.restartApp
      },
      {replayTrace: trace}
    );
  }
}
