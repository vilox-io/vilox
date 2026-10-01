import React, { useEffect, useRef } from 'react';
// The supported standalone entry point registers editor contributions before the first editor is created.
import 'monaco-editor/editor/editor.main.js';
import * as monaco from 'monaco-editor/editor/editor.api.js';
import { jsonDefaults } from 'monaco-editor/languages/features/json/register.js';
import type { DocumentEditorModels } from './document-editor-models';
import EditorWorker from 'monaco-editor/editor/editor.worker.js?worker';
import JsonWorker from 'monaco-editor/languages/features/json/json.worker.js?worker';

(self as any).MonacoEnvironment = { getWorker: (_id: string, label: string) => label === 'json' ? new JsonWorker() : new EditorWorker() };
jsonDefaults.setDiagnosticsOptions({ validate: true, allowComments: false, enableSchemaRequest: false, schemas: [] });
monaco.editor.defineTheme('mtest-json', { base: 'vs', inherit: true, rules: [], colors: { 'editor.background': '#f8faff', 'editorLineNumber.foreground': '#b3bfd0', 'editorGutter.background': '#f8faff', 'editor.lineHighlightBackground': '#edf3fc', 'editor.selectionBackground': '#dce9ff' } });

type Props = {
  value: string;
  original?: string;
  readOnly?: boolean;
  onChange?: (value: string) => void;
  label?: string;
  editorModels?: DocumentEditorModels;
  documentId?: string;
  ruleId?: string;
};

export default function JsonEditor(p: Props) {
  const container = useRef<HTMLDivElement>(null);
  const instance = useRef<monaco.editor.IStandaloneCodeEditor | monaco.editor.IStandaloneDiffEditor | undefined>(undefined);
  const model = useRef<monaco.editor.ITextModel | undefined>(undefined);
  const original = useRef<monaco.editor.ITextModel | undefined>(undefined);
  const callback = useRef(p.onChange);
  const synchronizing = useRef(false);
  callback.current = p.onChange;

  useEffect(() => {
    if (!container.current) return;
    const managed = p.editorModels && p.documentId !== undefined && p.ruleId !== undefined
      ? p.editorModels.acquire(p.documentId, p.ruleId, p.value)
      : undefined;
    const current = managed?.model ?? monaco.editor.createModel(p.value, 'json');
    model.current = current;
    const options = {
      theme: 'mtest-json', automaticLayout: true, minimap: { enabled: false }, fontSize: 12,
      lineNumbersMinChars: 3, scrollBeyondLastLine: false, wordWrap: 'on' as const, tabSize: 2,
      readOnly: !!p.readOnly, ariaLabel: p.label ?? 'JSON 编辑器', padding: { top: 12, bottom: 12 },
      renderValidationDecorations: 'on' as const,
    };
    if (p.original !== undefined) {
      const before = monaco.editor.createModel(p.original, 'json');
      original.current = before;
      const diff = monaco.editor.createDiffEditor(container.current, { ...options, readOnly: true, renderSideBySide: false, originalEditable: false });
      diff.setModel({ original: before, modified: current });
      instance.current = diff;
    } else {
      const editor = monaco.editor.create(container.current, { ...options, model: current });
      editor.restoreViewState(managed?.viewState ?? null);
      instance.current = editor;
    }
    const listener = current.onDidChangeContent(() => {
      if (!synchronizing.current) callback.current?.(current.getValue());
    });
    return () => {
      if (managed) p.editorModels?.saveViewState(managed.key, (instance.current?.saveViewState() as monaco.editor.ICodeEditorViewState | null) ?? null);
      listener.dispose();
      instance.current?.dispose();
      if (!managed) current.dispose();
      original.current?.dispose();
      instance.current = undefined;
      model.current = undefined;
      original.current = undefined;
    };
  }, [p.original !== undefined, p.readOnly, p.editorModels, p.documentId, p.ruleId]);

  // Prop-driven model updates are synchronization, not user input. Open document/rule models live
  // in the workbench-owned store; an explicit replacement resets that model's undo and view state.
  useEffect(() => {
    const current = model.current;
    if (!current || current.getValue() === p.value) return;
    synchronizing.current = true;
    try {
      current.setValue(p.value);
      if (p.editorModels && p.documentId !== undefined && p.ruleId !== undefined) {
        p.editorModels.resetViewState(p.documentId, p.ruleId);
        if (instance.current && 'restoreViewState' in instance.current) instance.current.restoreViewState(null);
      }
    } finally {
      synchronizing.current = false;
    }
  }, [p.value, p.editorModels, p.documentId, p.ruleId]);

  useEffect(() => {
    if (original.current && p.original !== undefined && original.current.getValue() !== p.original) original.current.setValue(p.original);
  }, [p.original]);

  const action = (name: string) => {
    const editor = instance.current;
    if (editor && 'getAction' in editor) void editor.getAction(name)?.run();
  };
  return <div className="code-editor"><div className="code-toolbar"><span>{p.original === undefined ? 'JSON' : '字段差异'}</span>{p.original === undefined && <><button type="button" onClick={() => action('actions.find')}>搜索</button><button type="button" onClick={() => action('editor.foldAll')}>折叠</button><button type="button" onClick={() => action('editor.unfoldAll')}>展开</button></>}<small>{p.readOnly ? '只读' : '修改将保存为独立版本'}</small></div><div ref={container} className="monaco-host" /></div>;
}
