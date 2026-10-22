import { useEffect, useMemo, useRef, useState } from "react";
import { createManualTextEditor, type ManualTextMode, type ManualTextRequest, type ManualTextTarget, type ManualTextView } from "../manual-text";

export function ManualTextControls({ view, hasTarget, enabled, edit, compose, submit }: {
  view: ManualTextView; hasTarget: boolean; enabled: boolean;
  edit: (text: string) => void; compose: (active: boolean) => void;
  submit: (mode: ManualTextMode) => void;
}) {
  const blocked = !enabled || !hasTarget || view.pending || view.composing;
  return <div className="manual-text-input">
    <label>
      本地文本草稿
      <textarea
        aria-label="设备输入文本"
        value={view.text}
        disabled={!view.scope}
        maxLength={16384}
        placeholder="先从当前元素树选择目标；支持中文输入法和粘贴，点击下方按钮才发送。"
        onChange={(event) => edit(event.currentTarget.value)}
        onCompositionStart={() => compose(true)}
        onCompositionEnd={() => compose(false)}
      />
    </label>
    <div className="actions">
      <button type="button" disabled={blocked} onClick={() => submit("replace")}>替换文本</button>
      <button type="button" disabled={blocked || !view.text} onClick={() => submit("append")}>追加文本</button>
      <button type="button" disabled={blocked} onClick={() => submit("clear")}>清空设备字段</button>
    </div>
    <p className="muted" role="status">
      {view.pending ? "正在等待本次输入回执；可继续编辑本地草稿，不会自动发送。"
        : !view.scope ? "请从当前元素树选择输入目标。"
        : view.composing ? "正在使用输入法；完成组合后可提交。"
        : "每次明确提交只发送一次；草稿保留在此处，空文本替换会清空设备字段。"}
    </p>
  </div>;
}

export function ManualTextInput({ scope, target, enabled, submit }: {
  scope: string; target: ManualTextTarget | null; enabled: boolean;
  submit: (request: ManualTextRequest) => Promise<unknown>;
}) {
  const context = useRef({ scope, target, enabled });
  context.current = { scope, target, enabled };
  const dispatch = useRef(submit);
  dispatch.current = submit;
  const [view, setView] = useState<ManualTextView>({ scope, text: "", composing: false, pending: false });
  const editor = useMemo(() => createManualTextEditor(() => context.current, setView, (request) => dispatch.current(request)), []);
  useEffect(() => {
    editor.sync();
    return () => editor.invalidate();
  }, [editor, scope]);
  const visible = view.scope === scope ? view : { scope, text: "", composing: false, pending: false };
  return <ManualTextControls view={visible} hasTarget={!!target} enabled={enabled}
    edit={editor.edit} compose={editor.compose} submit={(mode) => { void editor.submit(mode); }} />;
}
