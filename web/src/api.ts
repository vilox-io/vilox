import {isArtifactPath} from '../../src/artifact-path';

const token = new URLSearchParams(location.hash.slice(1)).get('token') ?? '';
let runtime: Promise<string> | undefined;

async function request<T>(method: string, input: unknown, buildId?: string): Promise<T> {
  const response = await fetch('/api/call', {
    method: 'POST',
    headers: {Authorization: `Bearer ${token}`, 'Content-Type': 'application/json', ...(buildId ? {'X-Vela-Runtime': buildId} : {})},
    body: JSON.stringify({method, input}),
  });
  const value = await response.json();
  if (!response.ok) throw Object.assign(new Error(value.error ?? `Request failed (${response.status})`), {code: value.code, details: value.details});
  return value as T;
}

function pinnedRuntime(): Promise<string> {
  return runtime ??= request<{product?: {name?: string; apiVersion?: number}; buildId?: string}>('service.info', {}).then(info => {
    if (info.product?.name !== 'Vela' || info.product.apiVersion !== 1 || !info.buildId || !/^[a-f0-9]{64}$/.test(info.buildId)) throw new Error('Vela service identity or protocol is invalid');
    return info.buildId;
  }).catch(error => {runtime = undefined; throw error;});
}

export async function call<T = unknown>(method: string, input: unknown = {}): Promise<T> {
  return request<T>(method, input, await pinnedRuntime());
}

export const artifactUrl = (path: string) => {if(!isArtifactPath(path))throw new Error('Invalid artifact path');return `/artifact/${encodeURIComponent(path)}`;};

export async function loadArtifact(path:string):Promise<Blob>{
 const response=await fetch(artifactUrl(path),{headers:{Authorization:`Bearer ${token}`,'X-Vela-Runtime':await pinnedRuntime()}});
 if(!response.ok)throw new Error(`Artifact request failed (${response.status})`);
 return response.blob();
}
