import {z} from 'zod';
import {Platform} from '@vela/device/protocol';
import {VisionAdapterSchema} from './vision.js';

export const Identifier = z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]{0,159}$/);
export const Timestamp = z.string().datetime();
export const ProxyClientIpSchema=z.ipv4().refine(address=>{
  const first=Number(address.split('.')[0]);
  return address!=='0.0.0.0'&&address!=='255.255.255.255'&&(first<224||first>239);
},'Proxy clients require exact unicast IPv4 addresses');
export const ProxyAllowedClientsSchema=z.array(ProxyClientIpSchema).min(1).max(64).refine(clients=>new Set(clients).size===clients.length,'Proxy allowedClients must not contain duplicates');

export const ModelConfigSchema = z.object({
  provider: Identifier,
  model: z.string().min(1),
  baseUrl: z.string().url().optional(),
  apiKeyEnv: z.string().regex(/^[A-Z][A-Z0-9_]*$/).default('OPENAI_API_KEY'),
  authentication:z.enum(['api-key','bearer']).optional(),
  reasoningEffort: z.enum(['low', 'medium', 'high', 'xhigh', 'max']).optional(),
  vision:VisionAdapterSchema.optional(),
  agentAdapter:z.object({family:z.enum(['ui-tars','auto-glm']),coordinates:z.enum(['normalized-1','normalized-1000','pixels']),image:VisionAdapterSchema.shape.image}).strict().refine(value=>value.family!=='auto-glm'||value.coordinates==='normalized-1000','AutoGLM requires normalized-1000 coordinates').optional(),
  contextWindowTokens: z.number().int().min(1024).optional(),
  maxOutputTokens: z.number().int().min(512).max(32768).default(8192),
}).strict();
export type ModelConfig = z.infer<typeof ModelConfigSchema>;

export const ModelBudgetSchema=z.object({
  maxInputTokens:z.number().int().positive().optional(),maxTotalTokens:z.number().int().positive().optional(),
  maxCostUsd:z.number().positive().optional(),imageTokensUpperBound:z.number().int().positive().optional(),
  pricing:z.object({inputUsdPerMillion:z.number().nonnegative(),outputUsdPerMillion:z.number().nonnegative(),imageUsdUpperBound:z.number().nonnegative().optional()}).strict().optional(),
}).strict();
export const ProjectSchema = z.object({
  id: Identifier,
  name: z.string().trim().min(1).max(120),
  appId: z.string().regex(/^[A-Za-z0-9_.-]+$/),
  platform: Platform,
  profileId: Identifier.optional(),
  repositoryPath: z.string().min(1).optional(),
  fixtureRoots: z.array(z.string().min(1)).max(8).default([]),
  deviceId: z.string().min(1).optional(),
  model: ModelConfigSchema.optional(),
  modelBudget:ModelBudgetSchema.optional(),
  modelRoles:z.object({planner:ModelConfigSchema.optional(),actor:ModelConfigSchema.optional(),reviewer:ModelConfigSchema.optional(),insight:ModelConfigSchema.optional()}).strict().optional(),
  secretEnv: z.record(Identifier, z.string().regex(/^[A-Z][A-Z0-9_]*$/)).default({}),
  schemaPath: z.string().min(1).optional(),
  networkRoute:z.object({mode:z.literal('app-proxy'),host:z.ipv4().default('127.0.0.1'),port:z.number().int().min(1024).max(65535),devicePort:z.number().int().min(1024).max(65535).optional(),tokenEnv:z.string().regex(/^[A-Z][A-Z0-9_]*$/).optional(),clientIp:ProxyClientIpSchema.optional(),allowedClients:ProxyAllowedClientsSchema.optional()}).strict()
    .refine(route=>route.host==='127.0.0.1'||Boolean(route.tokenEnv)||Boolean(route.allowedClients?.length),'A LAN proxy requires an explicit proxy credential or exact allowedClients')
    .refine(route=>route.clientIp===undefined||route.host!=='127.0.0.1','clientIp scopes a shared LAN listener and is invalid for loopback routing')
    .refine(route=>route.clientIp===undefined||route.allowedClients===undefined||route.allowedClients.includes(route.clientIp),'The scoped clientIp must belong to allowedClients').optional(),
  schemaSnapshot: z.object({
    reference: z.string().min(1),
    hash: z.string().min(1),
    moduleCommits: z.record(z.string(), z.string()),
    failedModules: z.record(z.string(), z.string()),
  }).strict().optional(),
  caseMaxActions: z.number().int().min(1).max(200).default(40),
  caseTimeoutMs:z.number().int().min(1000).max(3600000).default(600000),
  updatedAt: Timestamp,
}).strict();
export type Project = z.infer<typeof ProjectSchema>;
export const ProjectInputSchema=ProjectSchema.omit({updatedAt:true});
export type ProjectInput=z.infer<typeof ProjectInputSchema>;
export const RunProjectSnapshotSchema=ProjectInputSchema;
export function toProjectInput(project:Project):ProjectInput {const {updatedAt:_updatedAt,...input}=ProjectSchema.parse(project);return ProjectInputSchema.parse(input);}
/** Snapshot owns its nested configuration and cannot change after model/driver construction. */
export function freezeRunProject(project:Project):Project {
  const freeze=(value:unknown):void=>{if(value&&typeof value==='object'){for(const child of Object.values(value))freeze(child);Object.freeze(value);}};
  const snapshot=ProjectSchema.parse(structuredClone(project));freeze(snapshot);return snapshot;
}
