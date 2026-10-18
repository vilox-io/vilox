import {type TestReport, type executeSuite} from '@vilox/wright';
import {z} from 'zod';
import {ProjectInputSchema} from '@vilox/wright/project';
export const RecordingRunInputSchema = z
  .object({
    id: z.string().min(1),
    deviceId: z.string().min(1),
    project: ProjectInputSchema,
    restartApp: z.boolean().optional()
  })
  .strict();
export interface BatchReport {
  index: number;
  deviceId: string;
  planId: string;
  scenarioId?: string;
  reportId: string;
  attemptId: string;
  verdict: TestReport['verdict'];
  durationMs: number;
}
export interface BatchResult {
  id: string;
  owner: unknown;
  startedAt: string;
  finishedAt?: string;
  status: string;
  verdict: TestReport['verdict'];
  phase?: 'preparing' | 'running' | 'cleanup' | 'finished';
  timings?: {preparationMs: number; executionMs: number; finalizationMs: number; totalMs: number};
  reports: BatchReport[];
  unexecuted: {index: number; deviceId: string; reason: string}[];
  cleanup: {status: 'pending' | 'complete' | 'failed'; errors: string[]};
  error?: string;
}
export const RecordingSchema = z
  .object({
    id: z.string().min(1),
    title: z.string().min(1),
    appId: z.string().min(1),
    platform: z.enum(['android', 'ios', 'harmony']),
    lines: z.array(z.string()),
    generatedCode: z.string(),
    recordedSteps: z.number().int().nonnegative(),
    createdAt: z.string(),
    updatedAt: z.string(),
    closed: z.boolean()
  })
  .strict();
export type Recording = z.infer<typeof RecordingSchema>;

export type SuiteExecutionResult = Awaited<ReturnType<typeof executeSuite>> & {id: string};
