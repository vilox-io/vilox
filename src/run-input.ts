import {EnvironmentSettingsSchema} from '@vela/device/integration';
import {z} from 'zod';

export const RunInputSchema = z.object({
  planId: z.string().min(1),
  deviceId: z.string().min(1),
  caseIds: z.array(z.string().min(1)).optional(),
  scenarioId: z.string().min(1).optional(),
  captureNetwork: z.boolean().optional(),
  captureVideo: z.boolean().default(false),
  restartApp: z.boolean().default(true),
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
