// The upload endpoint stages browser-selected bytes on the Engine host and
// returns a host path usable by app.install and run.import.
export async function uploadEngineFile(workspace: string, file: File): Promise<string> {
  const body = new FormData();
  body.append("file", file, file.name);
  const response = await fetch("/v1/uploads?workspaceId=" + encodeURIComponent(workspace), { method: "POST", body });
  if (response.status === 404 || response.status === 405 || response.status === 501) {
    throw new Error("后端上传通道未就绪");
  }
  if (!response.ok) throw new Error(`上传失败（${response.status}）`);
  let value: { path?: unknown };
  try {
    value = await response.json() as { path?: unknown };
  } catch {
    throw new Error("上传通道没有返回文件路径");
  }
  if (typeof value.path !== "string" || !value.path) throw new Error("上传通道没有返回文件路径");
  return value.path;
}
