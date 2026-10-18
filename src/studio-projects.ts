import {ProjectSchema, toProjectInput, type ProjectInput} from '@vilox/wright/project';

export function studioProjects(value: unknown): ProjectInput[] {
  return ProjectSchema.array().parse(value).map(toProjectInput);
}
