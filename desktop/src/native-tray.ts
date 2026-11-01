export type TrayStatus = { online: boolean; workspace: string; devices: number; loadedActiveRuns: number };
let tail = Promise.resolve();
export async function updateTray(status: TrayStatus) {
  if (!("__TAURI_INTERNALS__" in window)) return;
  const task = tail.then(async () => {
    const { invoke } = await import("@tauri-apps/api/core");
    await invoke("studio_tray_status", { status });
  });
  tail = task.catch(() => {});
  await task;
}
