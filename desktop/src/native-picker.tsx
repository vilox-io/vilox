import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";

export type PickerRequest = { mode: "workspace" | "document" | "plugin" | "author"; root?: string };
type PickerView = { busy: boolean; error: string };
type PickerContext = { scope: string; enabled: boolean };
type Invoke = (request: PickerRequest) => Promise<unknown>;

export function nativePickerAvailable() {
  return typeof window !== "undefined" && "__TAURI_INTERNALS__" in window;
}

const messages: Record<string, string> = {
  PICKER_ALREADY_OPEN: "已有一个文件选择窗口，请先完成或取消该窗口。",
  PICKER_ROOT_REQUIRED: "请先选择有效的作者工作区。",
  PICKER_ROOT_UNAVAILABLE: "作者项目目录当前不可访问，请检查目录后重试。",
  PICKER_OUTSIDE_WORKSPACE: "请选择当前作者工作区内的文件或子目录；外部附件请先自行放入工作区。",
  PICKER_SELECTION_TYPE_INVALID: "所选项目类型不符，请选择对应的文件或目录。",
  PICKER_SELECTION_UNAVAILABLE: "所选文件或目录当前不可访问。",
  PICKER_SELECTION_UNREPRESENTABLE: "所选相对路径的开头或末尾含空白，无法填入逐行路径表单；请先调整文件名。",
};
function pickerError(error: unknown) {
  const code = error instanceof Error ? error.message : String(error);
  return messages[code] ?? "文件选择未完成，请重新选择；当前表单内容已保留。";
}

// This controller only fills a form. File identity and workspace containment
// are checked by Rust; the Engine still validates the eventual request.
export function createPathPicker(
  context: () => PickerContext,
  notify: (view: PickerView) => void,
  invoke: Invoke = async (request) => {
    const { invoke } = await import("@tauri-apps/api/core");
    return invoke("studio_pick", { request });
  },
  available: () => boolean = nativePickerAvailable,
) {
  let revision = 0, busy = false;
  function invalidate() { revision++; busy = false; notify({ busy: false, error: "" }); }
  async function pick(request: PickerRequest, accept: (paths: string[]) => void) {
    if (!available() || !context().enabled || busy) return;
    const owner = context().scope, currentRevision = ++revision;
    const current = () => revision === currentRevision && context().enabled && context().scope === owner;
    busy = true;
    notify({ busy: true, error: "" });
    let error = "";
    try {
      const result = await invoke(request);
      if (!current() || result === null) return;
      if (!Array.isArray(result) || !result.length || result.length > 256 ||
          (request.mode === "workspace" || request.mode === "plugin") && result.length !== 1 ||
          result.some((item) => typeof item !== "string" || !item || item.length > 4096 || /[\x00-\x1f\x7f]/.test(item)))
        throw new Error("PICKER_RESPONSE_INVALID");
      accept(result as string[]);
    } catch (cause) {
      if (current()) error = pickerError(cause);
    } finally {
      if (current()) { busy = false; notify({ busy: false, error }); }
    }
  }
  return { pick, invalidate };
}

export function appendPickedPaths(source: string, paths: string[]): string {
  return [...new Set([...source.split("\n").map((path) => path.trim()).filter(Boolean), ...paths])].join("\n");
}

export function PathPicker({ mode, root, scope, enabled, onPick, children }: {
  mode: PickerRequest["mode"]; root?: string; scope: string; enabled: boolean;
  onPick: (paths: string[]) => void; children: ReactNode;
}) {
  const [view, setView] = useState<PickerView>({ busy: false, error: "" });
  const available = nativePickerAvailable();
  const context = useRef<PickerContext>({ scope: "", enabled: false });
  context.current = { scope: scope + "\n" + mode + "\n" + (root ?? ""), enabled: enabled && available && (mode === "workspace" || mode === "plugin" || !!root) };
  const controller = useMemo(() => createPathPicker(() => context.current, setView), []);
  useEffect(() => {
    controller.invalidate();
    return () => controller.invalidate();
  }, [controller, enabled, scope, root, mode]);
  if (!available) return null;
  return <>
    <button type="button" disabled={!context.current.enabled || view.busy} onClick={() =>
      void controller.pick({ mode, ...(mode !== "workspace" && mode !== "plugin" ? { root } : {}) }, onPick)}>
      {view.busy ? "正在选择…" : children}
    </button>
    {view.error && <p className="warning-text" role="alert">{view.error}</p>}
  </>;
}
