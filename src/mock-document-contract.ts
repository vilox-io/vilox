import {z} from 'zod';
import {RuleSchema} from './contracts.js';

export const DocumentContentSchema = z.object({
  title: z.string().trim().min(1).max(180),
  folder: z.string().trim().max(120).default('日常调试'),
  tags: z.array(z.string().trim().min(1).max(50)).max(30).default([]),
  starred: z.boolean().default(false),
  rules: z.array(RuleSchema).min(1).max(80),
  source: z.object({ kind: z.enum(['capture', 'import', 'variant', 'manual']), runId: z.string().optional(), flowId: z.string().optional(), documentId: z.string().optional(), revision: z.number().int().positive().optional() }).strict().optional(),
}).strict();
export type DocumentContent = z.infer<typeof DocumentContentSchema>;
export interface MockDocument extends DocumentContent { id: string; projectId: string; revision: number; hash: string; updatedAt: string; }
export interface DocumentSelection { documentId: string; revision: number; }

