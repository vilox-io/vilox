const token = new URLSearchParams(location.hash.slice(1)).get('token') ?? '';

export async function call<T = unknown>(method: string, input: unknown = {}): Promise<T> {
  const response = await fetch('/api/call', {
    method: 'POST',
    headers: {Authorization: `Bearer ${token}`, 'Content-Type': 'application/json'},
    body: JSON.stringify({method, input}),
  });
  const value = await response.json();
  if (!response.ok) throw new Error(value.error ?? `Request failed (${response.status})`);
  return value as T;
}

export const artifactUrl = (path: string) => `/artifact/${encodeURIComponent(path)}`;

export async function loadArtifact(path:string):Promise<Blob>{
 const response=await fetch(artifactUrl(path),{headers:{Authorization:`Bearer ${token}`}});
 if(!response.ok)throw new Error(`Artifact request failed (${response.status})`);
 return response.blob();
}
