export function engineFileUrl(workspace: string, path: string) {
  return "/v1/files?" + new URLSearchParams({ workspaceId: workspace, path });
}

export async function fetchEngineFile(workspace: string, path: string, signal?: AbortSignal) {
  const response = await fetch(engineFileUrl(workspace, path), { signal });
  if (!response.ok) {
    if (response.status === 404) throw new Error("文件不存在");
    throw new Error(`读取文件失败（${response.status}）`);
  }
  return response;
}

export async function readEngineBlob(workspace: string, path: string, signal?: AbortSignal) {
  return (await fetchEngineFile(workspace, path, signal)).blob();
}

export async function readEngineText(workspace: string, path: string, signal?: AbortSignal) {
  return (await fetchEngineFile(workspace, path, signal)).text();
}

export function fileName(path: string) {
  return path.replace(/[\\/]+$/, "").split(/[\\/]/).pop() || "vilox-run.vilox.zip";
}

export async function downloadEngineFile(workspace: string, path: string, name = fileName(path)) {
  const blob = await readEngineBlob(workspace, path);
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = name;
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 30_000);
}
