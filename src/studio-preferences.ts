import {z} from 'zod';
import type {Store} from './store.js';

export const StudioPageSchema = z.enum([
  'overview',
  'devices',
  'plan',
  'explore',
  'inspect',
  'run',
  'traffic',
  'reports',
  'settings'
]);
export type StudioPage = z.infer<typeof StudioPageSchema>;
export const StudioPreferencesSchema = z
  .object({
    rememberPage: z.boolean().default(false),
    shortcuts: z.boolean().default(true),
    reduceMotion: z.boolean().default(false),
    projectId: z
      .string()
      .regex(/^(?:[a-zA-Z0-9_.-]+)?$/)
      .max(128)
      .default(''),
    lastPage: StudioPageSchema.default('overview')
  })
  .strict();
export type StudioPreferences = z.infer<typeof StudioPreferencesSchema>;
export const defaultStudioPreferences = StudioPreferencesSchema.parse({});

export async function readStudioPreferences(store: Store) {
  try {
    return StudioPreferencesSchema.parse(await store.get('studio-preferences', 'desktop'));
  } catch (error) {
    if (error && typeof error === 'object' && 'code' in error && error.code === 'ENOENT')
      return {...defaultStudioPreferences};
    throw error;
  }
}

export async function saveStudioPreferences(store: Store, input: unknown) {
  const value = StudioPreferencesSchema.parse(input);
  await store.put('studio-preferences', 'desktop', value);
  return value;
}
