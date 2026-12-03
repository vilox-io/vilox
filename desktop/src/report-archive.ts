export async function pickRunBundle(): Promise<string | null> {
  if (!("__TAURI_INTERNALS__" in window))
    throw new Error("请在 Vilox Studio 中选择复现包");
  const { invoke } = await import("@tauri-apps/api/core");
  const paths = await invoke<string[] | null>("studio_pick", {
    request: { mode: "repro" },
  });
  return paths?.[0] ?? null;
}
