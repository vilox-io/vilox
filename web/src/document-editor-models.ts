import * as monaco from 'monaco-editor/editor/editor.api.js';

type EditorViewState = monaco.editor.ICodeEditorViewState;

interface DocumentEditorModelEntry {
  documentId: string;
  model: monaco.editor.ITextModel;
  viewState: EditorViewState | null;
}

export function documentEditorModelKey(documentId: string, ruleId: string): string {
  return JSON.stringify([documentId, ruleId]);
}

/** Owns editor models only for documents that are open in the current workbench. */
export class DocumentEditorModels {
  private readonly entries = new Map<string, DocumentEditorModelEntry>();

  acquire(documentId: string, ruleId: string, value: string): { key: string; model: monaco.editor.ITextModel; viewState: EditorViewState | null } {
    const key = documentEditorModelKey(documentId, ruleId);
    let entry = this.entries.get(key);
    if (!entry || entry.documentId !== documentId || entry.model.isDisposed()) {
      entry?.model.dispose();
      entry = { documentId, model: monaco.editor.createModel(value, 'json'), viewState: null };
      this.entries.set(key, entry);
    } else if (entry.model.getValue() !== value) {
      // A changed workbench value is an explicit document replacement: discard its old undo/view state.
      entry.model.setValue(value);
      entry.viewState = null;
    }
    return { key, model: entry.model, viewState: entry.viewState };
  }

  saveViewState(key: string, viewState: EditorViewState | null): void {
    const entry = this.entries.get(key);
    if (entry) entry.viewState = viewState;
  }

  resetViewState(documentId: string, ruleId: string): void {
    const entry = this.entries.get(documentEditorModelKey(documentId, ruleId));
    if (entry) entry.viewState = null;
  }

  disposeDocument(documentId: string): void {
    for (const [key, entry] of this.entries) {
      if (entry.documentId === documentId) {
        entry.model.dispose();
        this.entries.delete(key);
      }
    }
  }

  disposeAll(): void {
    for (const entry of this.entries.values()) entry.model.dispose();
    this.entries.clear();
  }
}
