import path from 'node:path';
import {pathToFileURL} from 'node:url';
import {z} from 'zod';
import {EnvironmentSettingsSchema} from '@vela/device/integration';
import {JsonValue,ProjectSchema} from '../contracts.js';

const ProjectInputSchema=ProjectSchema.omit({updatedAt:true});
export const DeviceCriteriaSchema=z.object({id:z.string().min(1).optional(),kind:z.enum(['physical','simulator']).optional(),name:z.string().min(1).optional(),osVersion:z.string().min(1).optional()}).strict();
export const TargetSchema=z.object({
  environment:EnvironmentSettingsSchema.optional(),
  diagnostics:z.object({performance:z.boolean().default(false),crashes:z.boolean().default(true)}).strict().optional(),
  name:z.string().regex(/^[A-Za-z0-9][A-Za-z0-9_.-]{0,79}$/),project:ProjectInputSchema,device:DeviceCriteriaSchema.default({}),
  captureNetwork:z.boolean().default(false),captureVideo:z.boolean().default(false),scenarioId:z.string().optional(),
}).strict();
export const ReporterSchema=z.union([
  z.enum(['line','json','junit','html','markdown']),
  z.object({type:z.enum(['json','junit','html','markdown']),output:z.string().min(1)}).strict(),
  z.object({type:z.literal('custom'),module:z.string().min(1),options:z.record(z.string(),JsonValue).optional()}).strict(),
]);
export const VelaConfigSchema=z.object({
  inputs:z.array(z.string().min(1)).default([]),
  testDir:z.string().min(1).default('tests'),testMatch:z.array(z.string().min(1)).default(['**/*.vela.{ts,js,mjs}']),
  targets:z.array(TargetSchema).min(1),workers:z.number().int().min(1).max(32).default(1),retries:z.number().int().min(0).max(5).default(0),
  fullyParallel:z.boolean().default(false),
  forbidOnly:z.boolean().default(false),
  maxFailures:z.number().int().min(0).max(100000).default(0),
  allocationTimeoutMs:z.number().int().min(100).max(600000).default(30000),
  suiteTimeoutMs:z.number().int().min(1000).max(86400000).optional(),
  setupTimeoutMs:z.number().int().min(100).max(600000).default(120000),
  cleanupTimeoutMs:z.number().int().min(100).max(600000).default(30000),
  teardownTimeoutMs:z.number().int().min(100).max(60000).default(5000),
  caseTimeoutMs:z.number().int().min(1000).max(3600000).default(600000),reporters:z.array(ReporterSchema).default(['line','json']),
  outputDir:z.string().min(1).default('vela-results'),variables:z.record(z.string(),z.string()).default({}),
}).strict().superRefine((config,context)=>{const names=new Set<string>();for(const [index,target] of config.targets.entries()){if(names.has(target.name))context.addIssue({code:'custom',path:['targets',index,'name'],message:'Target names must be unique'});names.add(target.name);}});
export type VelaConfig=z.infer<typeof VelaConfigSchema>;
export function defineConfig(config:z.input<typeof VelaConfigSchema>):VelaConfig{return VelaConfigSchema.parse(config);}
export async function loadConfig(file:string):Promise<{config:VelaConfig;path:string;root:string}>{
  const resolved=path.resolve(file),module=await import(pathToFileURL(resolved).href+`?vela=${Date.now()}`),config=VelaConfigSchema.parse(module.default??module.config);
  return{config,path:resolved,root:path.dirname(resolved)};
}
