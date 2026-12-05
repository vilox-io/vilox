function native() {
  return "__TAURI_INTERNALS__" in window;
}

// The packaged webview is served from tauri://localhost, where a relative
// /v1/files URL cannot reach the Engine. Inside the desktop shell the bytes
// come through the operator-socket bridge instead of fetch.
async function nativeFileBytes(workspace: string, path: string) {
  const { invoke } = await import("@tauri-apps/api/core");
  const bytes = await invoke<number[]>("engine_file_read", { workspaceId: workspace, path });
  return new Uint8Array(bytes);
}

function nativeFileError(reason: unknown): Error {
  const message = reason instanceof Error ? reason.message : String(reason ?? "");
  if (message.includes("FILE_NOT_FOUND")) return new Error("文件不存在");
  const status = /FILE_UNAVAILABLE_(\d+)/.exec(message)?.[1];
  if (status) return new Error(`读取文件失败（${status}）`);
  return new Error("读取文件失败");
}

export function engineFileUrl(workspace: string, path: string) {
  return "/v1/files?" + new URLSearchParams({ workspaceId: workspace, path });
}

export async function fetchEngineFile(workspace: string, path: string) {
  const response = await fetch(engineFileUrl(workspace, path));
  if (!response.ok) {
    if (response.status === 404) throw new Error("文件不存在");
    throw new Error(`读取文件失败（${response.status}）`);
  }
  return response;
}

export async function readEngineBlob(workspace: string, path: string): Promise<Blob> {
  if (native()) {
    try {
      const bytes = await nativeFileBytes(workspace, path);
      return new Blob([bytes.buffer as ArrayBuffer]);
    } catch (reason) {
      throw nativeFileError(reason);
    }
  }
  return (await fetchEngineFile(workspace, path)).blob();
}

export async function readEngineText(workspace: string, path: string) {
  if (native()) {
    try {
      const bytes = await nativeFileBytes(workspace, path);
      return new TextDecoder().decode(bytes);
    } catch (reason) {
      throw nativeFileError(reason);
    }
  }
  return (await fetchEngineFile(workspace, path)).text();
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
