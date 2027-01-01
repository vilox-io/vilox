import { forwardRef, useEffect, useImperativeHandle, useRef } from "react";
import { basicSetup } from "codemirror";
import { javascript } from "@codemirror/lang-javascript";
import { HighlightStyle, syntaxHighlighting } from "@codemirror/language";
import { EditorState } from "@codemirror/state";
import { EditorView, keymap, scrollPastEnd } from "@codemirror/view";
import { tags } from "@lezer/highlight";

const typescriptHighlight = HighlightStyle.define([
  { tag: [tags.keyword, tags.controlKeyword, tags.moduleKeyword, tags.operatorKeyword], class: "cm-ts-keyword" },
  { tag: [tags.string, tags.regexp], class: "cm-ts-string" },
  { tag: [tags.number, tags.bool, tags.null], class: "cm-ts-number" },
  { tag: [tags.comment, tags.lineComment, tags.blockComment], class: "cm-ts-comment" },
  { tag: [tags.typeName, tags.className], class: "cm-ts-type" },
  { tag: tags.propertyName, class: "cm-ts-property" },
  { tag: tags.function(tags.variableName), class: "cm-ts-function" },
]);

export interface CodeViewHandle {
  revealLine: (line: number) => void;
}

interface CodeViewProps {
  value: string;
  onChange?: (value: string) => void;
  onSave?: () => void;
  onBlur?: () => void;
  ariaLabel: string;
  readOnly?: boolean;
}

export const CodeView = forwardRef<CodeViewHandle, CodeViewProps>(function CodeView({
  value,
  onChange,
  onSave,
  onBlur,
  ariaLabel,
  readOnly = false,
}, ref) {
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  const syncing = useRef(false);
  const callbacks = useRef({ onChange, onSave, onBlur });
  callbacks.current = { onChange, onSave, onBlur };

  useImperativeHandle(ref, () => ({
    revealLine(line: number) {
      const editor = view.current;
      if (!editor || !Number.isFinite(line) || line < 1) return;
      const target = editor.state.doc.line(Math.min(Math.floor(line), editor.state.doc.lines));
      editor.dispatch({
        selection: { anchor: target.from },
        effects: EditorView.scrollIntoView(target.from, { y: "center" }),
      });
      editor.focus();
    },
  }), []);

  useEffect(() => {
    if (!host.current) return;
    const save = () => {
      callbacks.current.onSave?.();
      return true;
    };
    const state = EditorState.create({
      doc: value,
      extensions: [
        basicSetup,
        javascript({ typescript: true }),
        syntaxHighlighting(typescriptHighlight),
        EditorView.lineWrapping,
        scrollPastEnd(),
        EditorState.tabSize.of(2),
        EditorState.readOnly.of(readOnly),
        EditorView.editable.of(!readOnly),
        EditorView.contentAttributes.of({ "aria-label": ariaLabel, tabindex: "0" }),
        keymap.of([
          { key: "Meta-s", run: save },
          { key: "Ctrl-s", run: save },
        ]),
        EditorView.updateListener.of(update => {
          if (update.docChanged && !syncing.current) callbacks.current.onChange?.(update.state.doc.toString());
        }),
        EditorView.domEventHandlers({
          blur: () => {
            callbacks.current.onBlur?.();
            return false;
          },
        }),
      ],
    });
    const editor = new EditorView({ state, parent: host.current });
    view.current = editor;
    if (!readOnly && !document.activeElement?.closest(".ui-segmented")) editor.focus();
    return () => {
      view.current = null;
      editor.destroy();
    };
  }, [readOnly]);

  useEffect(() => {
    const editor = view.current;
    if (!editor) return;
    const current = editor.state.doc.toString();
    if (current === value) return;
    syncing.current = true;
    editor.dispatch({
      changes: { from: 0, to: current.length, insert: value },
    });
    syncing.current = false;
  }, [value]);

  return <div className="case-code-editor" ref={host} />;
});
