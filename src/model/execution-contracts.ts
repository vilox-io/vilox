import { z } from 'zod';
import { CaseExecutionBudgets, Hash, Identity, JsonValue, ModelUsage, StrategyRegistration } from '@vela/wright';

const endpoint = z.string().url().refine(value => {
  const url = new URL(value);
  return !url.username && !url.password && !url.search && !url.hash &&
    (url.protocol === 'https:' || url.protocol === 'http:' && ['127.0.0.1', 'localhost', '[::1]'].includes(url.hostname));
}, 'A configured HTTPS endpoint or local test endpoint is required');
export const ExecutionModelSettings = z.object({
  budgets: CaseExecutionBudgets,
  strategy: StrategyRegistration,
  provider: z.object({ kind: z.literal('responses'), model: z.string().min(1).max(200), baseUrl: endpoint,
    credentialEnv: z.string().regex(/^[A-Za-z_][A-Za-z0-9_]*$/), maxOutputTokens: z.number().int().min(1).max(32768),
  }).strict(),
}).strict();
export type ExecutionModelSettings = z.infer<typeof ExecutionModelSettings>;
/** Internal Control-created policy. No credential value or worker-mintable permission. */
export const ExecutionModelPolicy = z.object({
  schemaVersion: z.literal(2), attemptId: Identity, generation: z.number().int().positive(), ownerId: Identity,
  projectId: Identity, runId: Identity, bundleHash: Hash, mode: z.enum(['learn', 'replay', 'relearn']),
  scopeGoals: z.record(Identity, z.string().min(1)), settings: ExecutionModelSettings,
  createdAtMs: z.number().int().nonnegative().safe(), deadlineAtMs: z.number().int().positive().safe(),
}).strict();
export type ExecutionModelPolicy = z.infer<typeof ExecutionModelPolicy>;
export const ExecutionModelReply = z.object({ value: JsonValue, usage: ModelUsage, responseModel: z.string().min(1).max(200).optional() }).strict();
export type ExecutionModelReply = z.infer<typeof ExecutionModelReply>;
