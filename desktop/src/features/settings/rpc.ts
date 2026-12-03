import { call } from "../../bridge";
import type {
  InstalledPlugin,
  MockFromRecordingResult,
  MockLibrary,
  MockLibraryWriteResult,
  MockMigrationResult,
  ProtocolSource,
  ProtocolSourceError,
  ReproExportResult,
  ReproImportResult,
  Workspace,
} from "../../generated/protocol";

export type {
  MockFromRecordingResult,
  MockLibrary,
  MockMigrationResult,
  ProtocolSource,
  ProtocolSourceError,
  ReproExportResult,
  ReproImportResult,
  Workspace,
};

export type ProtocolSourceState = ProtocolSource["state"];

export interface JSONSchema {
  type?: string | string[];
  title?: string;
  description?: string;
  default?: unknown;
  enum?: unknown[];
  properties?: Record<string, JSONSchema>;
  required?: string[];
}

export interface PluginMigration {
  id: string;
  name: string;
  command: string;
  input: JSONSchema;
}

export interface PluginWithMigrations extends InstalledPlugin {
  migrations?: PluginMigration[];
}

export interface MigrationInput {
  pluginId: string;
  migrationId: string;
  input: Record<string, unknown>;
}

export type RecordingSceneResult = MockFromRecordingResult;

export function listProtocolSources(): Promise<ProtocolSource[]> {
  return call("protocol.sources.list", undefined, {});
}

export function updateProtocolSource(sourceId: string, branch: string): Promise<ProtocolSource> {
  return call("protocol.source.update", "", { sourceId, branch });
}

export function updateCaptureHosts(workspace: string, captureHosts: string[]): Promise<Workspace> {
  return call("workspace.update", workspace, { captureHosts });
}

export function listPlugins(): Promise<PluginWithMigrations[]> {
  return call("plugin.list", undefined, {}) as Promise<InstalledPlugin[]> as Promise<PluginWithMigrations[]>;
}

export function migrateMock(workspace: string, value: MigrationInput): Promise<MockMigrationResult> {
  return call("mock.migrate", workspace, value);
}

export function sceneFromRecording(workspace: string, runId: string, attemptId: string, sceneName: string): Promise<RecordingSceneResult> {
  return call("mock.fromRecording", workspace, { runId, attemptId, sceneName });
}

export function exportRepro(workspace: string, runId: string, attemptId: string): Promise<ReproExportResult> {
  return call("repro.export", workspace, { runId, attemptId });
}

export function importRepro(workspace: string, path: string): Promise<ReproImportResult> {
  return call("repro.import", workspace, { path });
}

export function getMockLibrary(workspace: string): Promise<MockLibrary> {
  return call("mock.library.get", workspace, {});
}

export function activateMockScene(workspace: string, expectedHash: string, sceneId: string): Promise<MockLibraryWriteResult> {
  return call("mock.scene.activate", workspace, { expectedHash, sceneId });
}

export function nativeDesktop() {
  return typeof window !== "undefined" && "__TAURI_INTERNALS__" in window;
}

export async function pickReproZip(): Promise<string | null> {
  if (!nativeDesktop())
    throw new Error("导入复现包需要在 Vilox Studio 桌面版中操作。");
  const { invoke } = await import("@tauri-apps/api/core");
  try {
    const result = await invoke<string[] | null>("studio_pick", { request: { mode: "repro" } });
    return result?.[0] ?? null;
  } catch (reason) {
    const messages: Record<string, string> = {
      PICKER_ALREADY_OPEN: "已有一个文件选择窗口，请先完成或取消该窗口。",
      PICKER_SELECTION_TYPE_INVALID: "请选择 .zip 复现包。",
      PICKER_SELECTION_UNAVAILABLE: "所选文件当前不可访问。",
    };
    const code = typeof reason === "string" ? reason : "";
    throw new Error(messages[code] ?? "文件选择未完成，请重新选择。");
  }
}

export async function revealInFinder(path: string): Promise<void> {
  if (!nativeDesktop())
    throw new Error("在 Finder 中显示需要在 Vilox Studio 桌面版中操作。");
  const { invoke } = await import("@tauri-apps/api/core");
  await invoke("studio_reveal", { path });
}
