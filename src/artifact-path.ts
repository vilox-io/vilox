import {z} from 'zod';

/** Evidence references use one canonical slash-separated namespace. Workspace
 * metadata and native ownership records are never artifact path components. */
export function isArtifactComponent(value:unknown):value is string {
  return typeof value==='string'&&/^[A-Za-z0-9_.-]+$/.test(value)&&value!=='.'&&value!=='..';
}
export function isArtifactPath(value:unknown):value is string {
  if(typeof value!=='string')return false;
  const parts=value.split('/');
  return parts.length>=3&&parts[0]==='artifacts'&&parts.slice(1).every(isArtifactComponent);
}
export const ArtifactPathSchema=z.string().refine(isArtifactPath,'Invalid artifact path');
