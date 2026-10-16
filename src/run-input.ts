import {EnvironmentSettingsSchema} from '@vilox/device/integration';
import {z} from 'zod';
import {ProjectInputSchema,TestRequestInputSchema} from '@vilox/wright';

export const RunInputSchema = z.object({
  runtimeBindingId:z.string().min(1).optional(),
  planId: z.string().min(1),
  deviceId: z.string().min(1),
  caseIds: z.array(z.string().min(1)).optional(),
  scenarioId: z.string().min(1).optional(),
  mockAdmissionId:z.string().min(1).optional(),
  captureNetwork: z.boolean().optional(),
  captureVideo: z.boolean().default(false),
  restartApp: z.boolean().default(false),
  environment:EnvironmentSettingsSchema.optional(),
  diagnostics:z.object({performance:z.boolean().default(false),crashes:z.boolean().default(true)}).strict().optional(),
  suiteTimeoutMs:z.number().int().min(1000).max(86400000).optional(),
  allocationTimeoutMs:z.number().int().min(100).max(600000).optional(),
  setupTimeoutMs:z.number().int().min(100).max(600000).optional(),
  cleanupTimeoutMs:z.number().int().min(100).max(600000).optional(),
  caseTimeoutMs:z.number().int().min(1000).max(3600000).optional(),
  agentCache:z.enum(['strict','fallback','semantic','off']).optional(),
  caseMaxActions:z.number().int().min(1).max(200).optional(),
  baselineReportId: z.string().min(1).optional(),
}).strict();

export const PlanBatchInputSchema=z.object({project:ProjectInputSchema.optional(),requests:z.array(TestRequestInputSchema).min(1)}).strict();
export const RunBatchInputSchema=z.object({
  runs:z.array(RunInputSchema).min(1),
  timeoutMs:z.number().int().min(1000).max(86400000),
  cleanupTimeoutMs:z.number().int().min(100).max(600000).default(30000),
  stopOnFailure:z.boolean().default(true),
  environmentScope:z.enum(['run','batch']).default('run'),
}).strict();
