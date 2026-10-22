export type ManualTextTarget = {
  readonly scope: string;
  readonly observationId: string;
  readonly nodeId: string;
};
export type ManualTextRequest = {
  readonly target: ManualTextTarget;
  readonly text: string;
  readonly replace: boolean;
};
export type ManualTextMode = "replace" | "append" | "clear";
export type ManualTextView = {
  readonly scope: string;
  readonly text: string;
  readonly composing: boolean;
  readonly pending: boolean;
};
type Context = { scope: string; target: ManualTextTarget | null; enabled: boolean };

// This is local form state only. Dispatch and recording remain owned by the
// DeviceCard's existing manual.input path; editing never sends native input.
export function createManualTextEditor(
  context: () => Context,
  notify: (view: ManualTextView) => void,
  dispatch: (request: ManualTextRequest) => Promise<unknown>,
) {
  let generation = 0;
  let view: ManualTextView = { scope: context().scope, text: "", composing: false, pending: false };
  function sync() {
    const scope = context().scope;
    if (scope !== view.scope) {
      generation++;
      view = { scope, text: "", composing: false, pending: false };
    }
    notify(view);
  }
  function edit(text: string) {
    sync();
    if (!view.scope) return;
    view = { ...view, text };
    notify(view);
  }
  function compose(composing: boolean) {
    sync();
    view = { ...view, composing };
    notify(view);
  }
  async function submit(mode: ManualTextMode) {
    const changedScope = context().scope !== view.scope;
    sync();
    if (changedScope) return;
    const current = context(), target = current.target;
    if (!current.enabled || !current.scope || !target || target.scope !== current.scope ||
        !target.observationId || !target.nodeId || view.pending || view.composing ||
        mode === "append" && !view.text) return;
    const request: ManualTextRequest = {
      target: { ...target }, text: mode === "clear" ? "" : view.text, replace: mode !== "append",
    };
    const started = generation;
    view = { ...view, pending: true };
    notify(view);
    try { await dispatch(request); }
    finally {
      // A late result can only release this form's own pending indicator. It
      // never clears text edited while waiting or updates a different scope.
      if (generation === started && context().scope === request.target.scope) {
        view = { ...view, pending: false };
        notify(view);
      }
    }
  }
  function invalidate() { generation++; view = { ...view, pending: false }; }
  return { sync, edit, compose, submit, invalidate };
}

export function manualCanvasKey(event: { key: string; isComposing?: boolean; metaKey?: boolean; ctrlKey?: boolean; altKey?: boolean }) {
  if (event.isComposing || event.metaKey || event.ctrlKey || event.altKey) return null;
  return ["Enter", "Backspace", "Escape"].includes(event.key) ? event.key : null;
}
