import {ProjectSchema, toProjectInput, type ProjectInput} from '@vilox/wright/project';

export interface StudioProjectIssue {
  index: number;
  id?: string;
  name?: string;
  problems: {field: string; message: string}[];
}

/** Invalid historical records remain visible without becoming editable project inputs. */
export function studioProjects(value: unknown): {
  projects: ProjectInput[];
  invalidProjects: StudioProjectIssue[];
} {
  if (!Array.isArray(value)) throw new TypeError('Vilox project.list response must be an array');
  const records: readonly unknown[] = value,
    projects: ProjectInput[] = [],
    invalidProjects: StudioProjectIssue[] = [];
  for (const [index, record] of records.entries()) {
    const parsed = ProjectSchema.safeParse(record);
    if (parsed.success) {
      projects.push(toProjectInput(parsed.data));
      continue;
    }
    const identity: {id?: string; name?: string} = {};
    if (record && typeof record === 'object' && !Array.isArray(record)) {
      if ('id' in record && typeof record.id === 'string' && record.id.trim()) identity.id = record.id;
      if ('name' in record && typeof record.name === 'string' && record.name.trim())
        identity.name = record.name;
    }
    invalidProjects.push({
      index,
      ...identity,
      problems: parsed.error.issues.flatMap((issue) => {
        const paths =
          issue.code === 'unrecognized_keys'
            ? issue.keys.map((key) => [...issue.path, key])
            : [issue.path];
        return paths.map((path) => ({
          field: path.length ? path.map(String).join('.') : '$',
          message: issue.message
        }));
      })
    });
  }
  return {projects, invalidProjects};
}
