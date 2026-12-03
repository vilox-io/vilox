import { useEffect, useMemo, useRef, useState } from "react";
import { Eraser, Plus, Type } from "lucide-react";
import {
  createManualTextEditor,
  type ManualTextMode,
  type ManualTextRequest,
  type ManualTextTarget,
  type ManualTextView,
} from "../manual-text";
import { Button, Field } from "../ui";
import "../styles/inspector.css";

export function ManualTextControls({
  view,
  hasTarget,
  enabled,
  edit,
  compose,
  submit,
}: {
  view: ManualTextView;
  hasTarget: boolean;
  enabled: boolean;
  edit: (text: string) => void;
  compose: (active: boolean) => void;
  submit: (mode: ManualTextMode) => void;
}) {
  const blocked = !enabled || !hasTarget || view.pending || view.composing;
  const hint = view.pending
    ? "正在等待本次输入结果；草稿不会自动发送。"
    : !view.scope
      ? "先从元素树选择输入目标。"
      : view.composing
        ? "正在使用输入法；完成组合后可提交。"
        : "每次提交只发送一次，空文本替换会清空设备字段。";
  return (
    <div className="manual-text-input">
      <Field label="设备文本" hint={hint}>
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
      </Field>
      <div className="manual-text-actions">
        <Button
          type="button"
          variant="secondary"
          size="sm"
          icon={<Type size={16} strokeWidth={1.75} />}
          disabled={blocked}
          onClick={() => submit("replace")}
        >
          替换
        </Button>
        <Button
          type="button"
          variant="secondary"
          size="sm"
          icon={<Plus size={16} strokeWidth={1.75} />}
          disabled={blocked || !view.text}
          onClick={() => submit("append")}
        >
          追加
        </Button>
        <Button
          type="button"
          variant="ghost"
          size="sm"
          icon={<Eraser size={16} strokeWidth={1.75} />}
          disabled={blocked}
          onClick={() => submit("clear")}
        >
          清空
        </Button>
      </div>
    </div>
  );
}

export function ManualTextInput({
  scope,
  target,
  enabled,
  submit,
}: {
  scope: string;
  target: ManualTextTarget | null;
  enabled: boolean;
  submit: (request: ManualTextRequest) => Promise<unknown>;
}) {
  const context = useRef({ scope, target, enabled });
  context.current = { scope, target, enabled };
  const dispatch = useRef(submit);
  dispatch.current = submit;
  const [view, setView] = useState<ManualTextView>({
    scope,
    text: "",
    composing: false,
    pending: false,
  });
  const editor = useMemo(
    () =>
      createManualTextEditor(
        () => context.current,
        setView,
        (request) => dispatch.current(request),
      ),
    [],
  );
  useEffect(() => {
    editor.sync();
    return () => editor.invalidate();
  }, [editor, scope]);
  const visible =
    view.scope === scope
      ? view
      : { scope, text: "", composing: false, pending: false };
  return (
    <ManualTextControls
      view={visible}
      hasTarget={!!target}
      enabled={enabled}
      edit={editor.edit}
      compose={editor.compose}
      submit={(mode) => {
        void editor.submit(mode);
      }}
    />
  );
}
