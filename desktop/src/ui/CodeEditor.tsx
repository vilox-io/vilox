import { basicSetup } from "codemirror";
import { json } from "@codemirror/lang-json";
import { foldEffect, HighlightStyle, syntaxHighlighting, syntaxTree, unfoldAll } from "@codemirror/language";
import { Diagnostic, linter, lintGutter } from "@codemirror/lint";
import { Compartment, EditorState, Prec, StateEffect, StateField, type Extension } from "@codemirror/state";
import { Decoration, EditorView, keymap, type DecorationSet } from "@codemirror/view";
import { tags } from "@lezer/highlight";
import { useEffect, useImperativeHandle, useRef, useState, type Ref } from "react";
import { ChevronDown, ChevronUp, ChevronsDownUp, Search, X } from "lucide-react";

export interface CodeEditorHandle {
  focus: () => void;
  save: () => void;
}

interface SearchResult {
  from: number;
  to: number;
}

const jsonHighlight = HighlightStyle.define([
  { tag: tags.propertyName, class: "cm-json-property" },
  { tag: tags.string, class: "cm-json-string" },
  { tag: tags.number, class: "cm-json-number" },
  { tag: [tags.bool, tags.null], class: "cm-json-atom" },
  { tag: tags.punctuation, class: "cm-json-punctuation" },
  { tag: tags.invalid, class: "cm-json-invalid" },
]);

const setSearchMarks = StateEffect.define<readonly SearchResult[]>();
const searchMarks = StateField.define<DecorationSet>({
  create: () => Decoration.none,
  update(value, transaction) {
    let next = value.map(transaction.changes);
    for (const effect of transaction.effects) {
      if (!effect.is(setSearchMarks)) continue;
      next = Decoration.set(
        effect.value.map((match) => Decoration.mark({ class: "cm-code-search" }).range(match.from, match.to)),
        true,
      );
    }
    return next;
  },
  provide: (field) => EditorView.decorations.from(field),
});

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
  minHeight = 180,
  className = "",
  handle,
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
  minHeight?: number;
  className?: string;
  handle?: Ref<CodeEditorHandle>;
}) {
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  const readOnlyCompartment = useRef(new Compartment());
  const callbacks = useRef({ onChange, onBlur, onPointer, onSave, onComposition });
  callbacks.current = { onChange, onBlur, onPointer, onSave, onComposition };
  const editing = useRef(false);
  const searchRef = useRef<HTMLInputElement>(null);
  const matching = useRef<SearchResult[]>([]);
  const activeMatch = useRef(-1);
  const [searchOpen, setSearchOpen] = useState(false);
  const [query, setQuery] = useState("");
  const [searchState, setSearchState] = useState({ index: 0, total: 0 });
  const [foldDepth, setFoldDepth] = useState("2");

  function moveToMatch(index: number) {
    const editor = view.current;
    const matches = matching.current;
    if (!editor || !matches.length) {
      setSearchState({ index: 0, total: 0 });
      return;
    }
    const bounded = (index + matches.length) % matches.length;
    activeMatch.current = bounded;
    const match = matches[bounded];
    editor.dispatch({
      selection: { anchor: match.from, head: match.to },
      effects: EditorView.scrollIntoView(match.from, { y: "center" }),
    });
    setSearchState({ index: bounded + 1, total: matches.length });
  }

  function runSearch(text: string, useSelection = false) {
    const editor = view.current;
    if (!editor) return;
    const needle = text.trim().toLowerCase();
    const source = editor.state.doc.toString();
    if (!needle) {
      matching.current = [];
      activeMatch.current = -1;
      editor.dispatch({ effects: setSearchMarks.of([]) });
      setSearchState({ index: 0, total: 0 });
      return;
    }
    const matches: SearchResult[] = [];
    for (let at = 0; at <= source.length - needle.length;) {
      const found = source.toLowerCase().indexOf(needle, at);
      if (found < 0) break;
      matches.push({ from: found, to: found + needle.length });
      at = found + Math.max(needle.length, 1);
    }
    matching.current = matches;
    editor.dispatch({ effects: setSearchMarks.of(matches) });
    if (!matches.length) {
      activeMatch.current = -1;
      setSearchState({ index: 0, total: 0 });
      return;
    }
    let index = 0;
    if (useSelection) {
      const head = editor.state.selection.main.head;
      index = matches.findIndex((match) => match.from >= head);
      if (index < 0) index = 0;
    }
    moveToMatch(index);
  }

  useImperativeHandle(handle, () => ({
    focus: () => view.current?.focus(),
    save: () => callbacks.current.onSave?.(),
  }), []);

  useEffect(() => {
    if (!host.current) return;
    const extensions: Extension[] = [
      basicSetup,
      jsonLanguage ? json() : [],
      jsonLanguage ? syntaxHighlighting(jsonHighlight) : [],
      jsonLanguage ? [linter(jsonDiagnostics), lintGutter()] : [],
      searchMarks,
      readOnlyCompartment.current.of([
        EditorState.readOnly.of(readOnly),
        EditorView.editable.of(!readOnly),
      ]),
      EditorView.lineWrapping,
      EditorView.theme({
        "&": {
          backgroundColor: "transparent",
          color: "var(--text)",
          fontSize: "12px",
          height: "100%",
        },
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
          if (query) runSearch(query);
        }
      }),
      EditorView.domEventHandlers({
        blur: () => { callbacks.current.onBlur?.(); },
        compositionstart: () => { callbacks.current.onComposition?.(true); },
        compositionend: () => { callbacks.current.onComposition?.(false); },
        mousedown: (event) => {
          if (!readOnly || !callbacks.current.onPointer) return;
          const position = view.current?.posAtCoords({ x: event.clientX, y: event.clientY });
          if (position === null || position === undefined) return;
          const hit = valueAtPoint(view.current!.state, position);
          if (hit) callbacks.current.onPointer(hit.pointer, hit.value);
        },
      }),
      Prec.high(keymap.of([
        {
          key: "Mod-f",
          run: () => {
            setSearchOpen(true);
            requestAnimationFrame(() => searchRef.current?.select());
            return true;
          },
        },
        {
          key: "Mod-s",
          run: () => {
            callbacks.current.onSave?.();
            return true;
          },
        },
        {
          key: "Escape",
          run: () => {
            if (!searchOpen) return false;
            setSearchOpen(false);
            runSearch("");
            return true;
          },
        },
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
    if (searchOpen && query) runSearch(query);
  }, [value, searchOpen, query]);

  useEffect(() => {
    const editor = view.current;
    if (!editor) return;
    editor.dispatch({
      effects: readOnlyCompartment.current.reconfigure([
        EditorState.readOnly.of(readOnly),
        EditorView.editable.of(!readOnly),
      ]),
    });
  }, [readOnly]);

  useEffect(() => {
    if (searchOpen) requestAnimationFrame(() => searchRef.current?.focus());
  }, [searchOpen]);

  function closeSearch() {
    setSearchOpen(false);
    runSearch("");
  }

  return <div className={"ui-code-editor" + (readOnly ? " is-readonly" : "") + (className ? " " + className : "")}
    style={{ minHeight }} data-code-editor>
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
      <button type="button" className={"code-editor-tool" + (searchOpen ? " is-active" : "")} title="搜索（⌘F）"
        onClick={() => setSearchOpen((open) => !open)}>
        <Search size={14} strokeWidth={1.75} /> 搜索
      </button>
      {readOnly && <span className="code-editor-hint">点击字段复制路径</span>}
      <span className="code-editor-spacer" />
      <span className="code-editor-mode">{readOnly ? "只读" : "可编辑"}</span>
    </div>
    {searchOpen && <div className="code-editor-search" role="search">
      <Search size={14} strokeWidth={1.75} />
      <input ref={searchRef} value={query} placeholder="搜索正文"
        onChange={(event) => { setQuery(event.target.value); runSearch(event.target.value); }}
        onKeyDown={(event) => {
          if (event.key === "Enter") {
            event.preventDefault();
            moveToMatch(activeMatch.current + (event.shiftKey ? -1 : 1));
          } else if (event.key === "Escape") {
            event.preventDefault();
            closeSearch();
          }
        }} />
      <span className="code-editor-count">{searchState.total ? `${searchState.index} / ${searchState.total}` : "无结果"}</span>
      <button type="button" className="code-editor-tool" aria-label="上一个结果" onClick={() => moveToMatch(activeMatch.current - 1)}><ChevronUp size={14} strokeWidth={1.75} /></button>
      <button type="button" className="code-editor-tool" aria-label="下一个结果" onClick={() => moveToMatch(activeMatch.current + 1)}><ChevronDown size={14} strokeWidth={1.75} /></button>
      <button type="button" className="code-editor-tool" aria-label="关闭搜索" onClick={closeSearch}><X size={14} strokeWidth={1.75} /></button>
    </div>}
    <div className="code-editor-host" ref={host} aria-label={ariaLabel} />
  </div>;
}

export { foldToDepth };
