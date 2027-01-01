import { basicSetup } from "codemirror";
import { json } from "@codemirror/lang-json";
import { foldEffect, HighlightStyle, syntaxHighlighting, syntaxTree, unfoldAll } from "@codemirror/language";
import { Diagnostic, linter, lintGutter } from "@codemirror/lint";
import {
  closeSearchPanel, findNext, findPrevious, getSearchQuery, openSearchPanel,
  search, SearchQuery, setSearchQuery,
} from "@codemirror/search";
import { Compartment, EditorState, Prec, type Extension } from "@codemirror/state";
import { EditorView, keymap } from "@codemirror/view";
import { createPortal } from "react-dom";
import { tags } from "@lezer/highlight";
import { useEffect, useMemo, useRef, useState } from "react";
import { ChevronDown, ChevronUp, ChevronsDownUp, Search, X } from "lucide-react";

const jsonHighlight = HighlightStyle.define([
  { tag: tags.propertyName, class: "cm-json-property" },
  { tag: tags.string, class: "cm-json-string" },
  { tag: tags.number, class: "cm-json-number" },
  { tag: [tags.bool, tags.null], class: "cm-json-atom" },
  { tag: tags.punctuation, class: "cm-json-punctuation" },
  { tag: tags.invalid, class: "cm-json-invalid" },
]);

function searchStatus(state: EditorState) {
  const query = getSearchQuery(state);
  let index = 0;
  let total = 0;
  if (query.valid) {
    const cursor = query.getCursor(state);
    const selection = state.selection.main;
    for (let match = cursor.next(); !match.done; match = cursor.next()) {
      total++;
      if (match.value.from === selection.from && match.value.to === selection.to) index = total;
    }
  }
  return { text: query.search, index, total };
}

function changeSearch(editor: EditorView, text: string) {
  const query = new SearchQuery({ search: text, literal: true });
  const first = query.valid ? query.getCursor(editor.state).next() : null;
  const match = first && !first.done ? first.value : null;
  editor.dispatch({
    effects: setSearchQuery.of(query),
    selection: match ? { anchor: match.from, head: match.to } : undefined,
    scrollIntoView: !!match,
  });
}

function escapePointer(segment: string) {
  return segment.replace(/~/g, "~0").replace(/\//g, "~1");
}

function childPointer(parent: string, segment: string) {
  return parent + "/" + escapePointer(segment);
}

function valueAtPoint(state: EditorState, position: number): { pointer: string; value: unknown } | null {
  const tree = syntaxTree(state);
  let result: { pointer: string; value: unknown } | null = null;
  function visit(node: typeof tree.topNode, pointer: string): void {
    if (result || position < node.from || position > node.to) return;
    if (node.name === "Property") {
      const nameNode = node.getChild("PropertyName");
      const valueNode = node.lastChild;
      if (!nameNode || !valueNode) return;
      let key = "";
      try {
        key = JSON.parse(state.doc.sliceString(nameNode.from, nameNode.to)) as string;
      } catch {
        return;
      }
      const next = childPointer(pointer, key);
      if (position >= nameNode.from && position <= nameNode.to) {
        try {
          result = { pointer: next, value: JSON.parse(state.doc.sliceString(valueNode.from, valueNode.to)) };
        } catch {
          result = { pointer: next, value: state.doc.sliceString(valueNode.from, valueNode.to) };
        }
        return;
      }
      visit(valueNode, next);
      return;
    }
    if (node.name === "Array") {
      let index = 0;
      let child = node.firstChild;
      while (child) {
        if (child.name !== "[" && child.name !== "]" && child.name !== ",") {
          if (position >= child.from && position <= child.to) {
            visit(child, childPointer(pointer, String(index)));
            return;
          }
          index++;
        }
        child = child.nextSibling;
      }
      return;
    }
    if (node.name === "Object" || node.name === "JsonText") {
      let child = node.firstChild;
      while (child) {
        visit(child, pointer);
        child = child.nextSibling;
      }
      return;
    }
    if (position >= node.from && position <= node.to) {
      try {
        result = { pointer, value: JSON.parse(state.doc.sliceString(node.from, node.to)) };
      } catch {
        result = { pointer, value: state.doc.sliceString(node.from, node.to) };
      }
    }
  }
  visit(tree.topNode, "");
  return result;
}

function jsonDiagnostics(view: EditorView): Diagnostic[] {
  const text = view.state.doc.toString();
  if (!text.trim()) return [];
  try {
    JSON.parse(text);
    return [];
  } catch (error) {
    const message = error instanceof Error ? error.message : "JSON 无效";
    const positionMatch = /position (\d+)/.exec(message);
    const lineMatch = /line (\d+)/.exec(message);
    let from = 0;
    if (positionMatch) from = Math.min(Number(positionMatch[1]), text.length);
    else if (lineMatch) {
      const line = view.state.doc.line(Math.min(Number(lineMatch[1]), view.state.doc.lines));
      from = line.from;
    }
    const line = view.state.doc.lineAt(from);
    return [{
      from: line.from,
      to: line.to,
      severity: "error",
      message: `第 ${line.number} 行：${message}`,
    }];
  }
}

function foldToDepth(view: EditorView, depth: number) {
  unfoldAll(view);
  const effects: ReturnType<typeof foldEffect.of>[] = [];
  const tree = syntaxTree(view.state);
  function visit(node: typeof tree.topNode, level: number) {
    if (node.name === "Object" || node.name === "Array") {
      if (level >= depth) {
        const first = view.state.doc.lineAt(node.from);
        const last = view.state.doc.lineAt(node.to);
        if (last.number > first.number) effects.push(foldEffect.of({ from: first.to, to: last.from }));
      }
      let child = node.firstChild;
      while (child) {
        visit(child, level + 1);
        child = child.nextSibling;
      }
      return;
    }
    let child = node.firstChild;
    while (child) {
      visit(child, level);
      child = child.nextSibling;
    }
  }
  visit(tree.topNode, 1);
  if (effects.length) view.dispatch({ effects });
}

export function CodeEditor({
  value,
  onChange,
  onBlur,
  onPointer,
  onSave,
  onComposition,
  readOnly = false,
  jsonLanguage = true,
  ariaLabel,
  id,
  "aria-describedby": describedBy,
  "aria-invalid": invalid,
  minHeight = 180,
  className = "",
}: {
  value: string;
  onChange?: (value: string) => void;
  onBlur?: () => void;
  onPointer?: (pointer: string, value: unknown) => void;
  onSave?: () => void;
  onComposition?: (composing: boolean) => void;
  readOnly?: boolean;
  jsonLanguage?: boolean;
  ariaLabel: string;
  id?: string;
  "aria-describedby"?: string;
  "aria-invalid"?: boolean | "true" | "false";
  minHeight?: number;
  className?: string;
}) {
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  const contentCompartment = useRef(new Compartment());
  const contentOptions = useMemo(() => [
    EditorState.readOnly.of(readOnly),
    EditorView.editable.of(!readOnly),
    EditorView.contentAttributes.of({
      tabindex: "0",
      "aria-label": ariaLabel,
      ...(id && { id }),
      ...(describedBy && { "aria-describedby": describedBy }),
      ...(invalid !== undefined && { "aria-invalid": String(invalid) }),
    }),
  ], [readOnly, ariaLabel, id, describedBy, invalid]);
  const callbacks = useRef({ onChange, onBlur, onPointer, onSave, onComposition });
  callbacks.current = { onChange, onBlur, onPointer, onSave, onComposition };
  const editing = useRef(false);
  const searchRef = useRef<HTMLInputElement>(null);
  const [panel, setPanel] = useState<HTMLElement | null>(null);
  const [searchState, setSearchState] = useState({ text: "", index: 0, total: 0 });
  const [foldDepth, setFoldDepth] = useState("2");

  useEffect(() => {
    if (!host.current) return;
    const save = () => {
      callbacks.current.onSave?.();
      return true;
    };
    const extensions: Extension[] = [
      basicSetup,
      jsonLanguage ? json() : [],
      jsonLanguage ? syntaxHighlighting(jsonHighlight) : [],
      jsonLanguage ? [linter(jsonDiagnostics), lintGutter()] : [],
      search({
        literal: true,
        createPanel(editor) {
          const dom = document.createElement("div");
          return {
            dom,
            top: true,
            mount() {
              setPanel(dom);
              setSearchState(searchStatus(editor.state));
            },
            update(update) {
              if (update.docChanged || update.selectionSet || getSearchQuery(update.startState) !== getSearchQuery(update.state)) {
                setSearchState(searchStatus(update.state));
              }
            },
            destroy() { setPanel(null); },
          };
        },
      }),
      contentCompartment.current.of(contentOptions),
      EditorView.lineWrapping,
      EditorView.theme({
        "&": {
          backgroundColor: "transparent",
          color: "var(--text)",
          fontSize: "12px",
          height: "100%",
        },
        ".cm-panels-top": { borderBottom: "none" },
        ".cm-scroller": { fontFamily: "var(--font-mono)", lineHeight: "1.65" },
        ".cm-content": { padding: "8px 0", caretColor: "var(--accent)" },
        ".cm-line": { padding: "0 10px" },
        ".cm-gutters": {
          backgroundColor: "transparent",
          color: "var(--text-weak)",
          border: "none",
        },
        ".cm-activeLine": { backgroundColor: "var(--hover)" },
        ".cm-activeLineGutter": { backgroundColor: "var(--hover)" },
        "&.cm-focused": { outline: "none" },
        ".cm-selectionBackground, ::selection": { backgroundColor: "rgba(10,132,255,.22)" },
        ".cm-cursor, .cm-dropCursor": { borderLeftColor: "var(--accent)" },
      }),
      EditorView.updateListener.of((update) => {
        if (update.docChanged && editing.current) {
          callbacks.current.onChange?.(update.state.doc.toString());
        }
      }),
      EditorView.domEventHandlers({
        blur: () => { callbacks.current.onBlur?.(); },
        compositionstart: () => { callbacks.current.onComposition?.(true); },
        compositionend: () => { callbacks.current.onComposition?.(false); },
        mousedown: (event, editor) => {
          if (!editor.state.readOnly || !callbacks.current.onPointer) return;
          const position = editor.posAtCoords({ x: event.clientX, y: event.clientY });
          if (position === null) return;
          const hit = valueAtPoint(editor.state, position);
          if (hit) callbacks.current.onPointer(hit.pointer, hit.value);
        },
      }),
      Prec.high(keymap.of([
        { key: "Escape", run: closeSearchPanel },
        { key: "Meta-s", run: save },
        { key: "Ctrl-s", run: save },
      ])),
    ];
    const editor = new EditorView({
      state: EditorState.create({ doc: value, extensions }),
      parent: host.current,
    });
    view.current = editor;
    editing.current = true;
    return () => {
      editor.destroy();
      view.current = null;
    };
  }, []);

  useEffect(() => {
    const editor = view.current;
    if (!editor || editor.state.doc.toString() === value) return;
    editing.current = false;
    editor.dispatch({ changes: { from: 0, to: editor.state.doc.length, insert: value } });
    editing.current = true;
  }, [value]);

  useEffect(() => {
    const editor = view.current;
    if (!editor) return;
    editor.dispatch({
      effects: contentCompartment.current.reconfigure(contentOptions),
    });
  }, [contentOptions]);

  useEffect(() => {
    if (panel) {
      searchRef.current?.focus();
      searchRef.current?.select();
    }
  }, [panel]);

  function toggleSearch() {
    const editor = view.current;
    if (!editor) return;
    if (panel) {
      closeSearchPanel(editor);
      editor.focus();
    } else openSearchPanel(editor);
  }

  function move(backwards: boolean) {
    const editor = view.current;
    if (editor && searchState.total) (backwards ? findPrevious : findNext)(editor);
  }

  return <div className={"ui-code-editor" + (readOnly ? " is-readonly" : "") + (className ? " " + className : "")}
    style={{ minHeight }} data-code-editor
    onKeyDown={event => {
      if (event.defaultPrevented || event.nativeEvent.isComposing) return;
      if (
        (event.metaKey || event.ctrlKey)
        && !event.altKey
        && !event.shiftKey
        && event.key.toLowerCase() === "s"
      ) {
        event.preventDefault();
        callbacks.current.onSave?.();
        return;
      }
      if (!panel || event.key !== "Escape") return;
      event.preventDefault();
      toggleSearch();
    }}>
    <div className="code-editor-tools">
      <button type="button" className="code-editor-tool" title="全部折叠到第 1 层"
        onClick={() => view.current && foldToDepth(view.current, 1)}>
        <ChevronsDownUp size={14} strokeWidth={1.75} /> 折叠
      </button>
      <label className="code-editor-fold">
        折叠到
        <select value={foldDepth} onChange={(event) => {
          setFoldDepth(event.target.value);
          if (view.current) foldToDepth(view.current, Number(event.target.value));
        }} aria-label="折叠到第几层">
          {[1, 2, 3, 4, 5, 6].map((depth) => <option key={depth} value={depth}>{depth} 层</option>)}
        </select>
      </label>
      <button type="button" className={"code-editor-tool" + (panel ? " is-active" : "")} title="搜索（⌘F）"
        onClick={toggleSearch}>
        <Search size={14} strokeWidth={1.75} /> 搜索
      </button>
      <span className="code-editor-spacer" />
      <span className="code-editor-mode">{readOnly ? "只读" : "可编辑"}</span>
    </div>
    {panel && createPortal(<div className="code-editor-search" role="search">
      <Search size={14} strokeWidth={1.75} />
      <input ref={searchRef} main-field="true" value={searchState.text} placeholder="搜索正文"
        onChange={(event) => { if (view.current) changeSearch(view.current, event.target.value); }}
        onKeyDown={(event) => {
          if (event.defaultPrevented || event.nativeEvent.isComposing) return;
          if (event.key === "Enter") {
            event.preventDefault();
            move(event.shiftKey);
          }
        }} />
      <span className="code-editor-count">
        {searchState.index ? `${searchState.index} / ${searchState.total}` : searchState.total ? `共 ${searchState.total} 项` : "无结果"}
      </span>
      <button type="button" className="code-editor-tool" aria-label="上一个结果" onClick={() => move(true)}><ChevronUp size={14} strokeWidth={1.75} /></button>
      <button type="button" className="code-editor-tool" aria-label="下一个结果" onClick={() => move(false)}><ChevronDown size={14} strokeWidth={1.75} /></button>
      <button type="button" className="code-editor-tool" aria-label="关闭搜索" onClick={toggleSearch}><X size={14} strokeWidth={1.75} /></button>
    </div>, panel)}
    <div className="code-editor-host" ref={host} />
  </div>;
}

