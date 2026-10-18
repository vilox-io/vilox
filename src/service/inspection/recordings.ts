import {renderInspectorTest} from '@vilox/wright';
import {id} from '../../store.js';
import {z} from 'zod';
import path from 'node:path';
import {writeFile} from 'node:fs/promises';
import {RecordingSchema, RecordingRunInputSchema} from '../contracts.js';
import type {Store} from '../../store.js';
import type {SuiteExecutionResult} from '../contracts.js';
import type {DebugSession} from './types.js';

export class InspectorRecordings {
  constructor(
    private readonly store: Store,
    private readonly runSuite: (input: unknown) => Promise<SuiteExecutionResult>
  ) {}

  async persistRecording(session: DebugSession, closed = false) {
    if (!session.inspector) throw new Error('Session is not an Inspector session');
    const recording = RecordingSchema.parse({
      id: session.id,
      title: session.inspector.title,
      appId: session.appId,
      platform: session.device.platform,
      lines: session.inspector.lines,
      generatedCode: renderInspectorTest(session.inspector.title, session.inspector.lines),
      recordedSteps: session.inspector.lines.length,
      createdAt: session.startedAt,
      updatedAt: new Date().toISOString(),
      closed
    });
    await this.store.put('inspector-recordings', recording.id, recording);
    return recording;
  }

  async runRecording(input: unknown, isSessionActive: (id: string) => boolean) {
    const value = RecordingRunInputSchema.parse(input);
    const recording = RecordingSchema.parse(await this.store.get('inspector-recordings', value.id));
    if (isSessionActive(recording.id))
      throw new Error('Close the recording session before running its test');
    if (recording.appId !== value.project.appId || recording.platform !== value.project.platform)
      throw new Error('Recording and selected project App or platform differ');
    if (!recording.lines.some((line) => line.startsWith('await expect(')))
      throw new Error('Recording requires an explicit expectation before regression execution');
    const owner = id('recording_run');
    // Retain portable source as the artifact. This execution copy resolves the
    // installed SDK explicitly because a workspace need not contain node_modules.
    const source = recording.generatedCode.replace(
      "'@vilox/wright'",
      JSON.stringify(import.meta.resolve('@vilox/wright'))
    );
    await this.store.blob(owner, 'recording.vilox.ts', source);
    const config = await this.store.blob(
      owner,
      'vilox.config.mjs',
      `export default ${JSON.stringify({testDir: '.', testMatch: ['recording.vilox.ts'], reporters: [], targets: [{name: 'recording', device: {id: value.deviceId}, project: value.project, ...(value.restartApp === undefined ? {} : {restartApp: value.restartApp})}]})};\n`
    );
    const result = await this.runSuite({config: this.store.file(config)});
    await this.store.event(recording.id, 'recording_run', {suiteId: result.id});
    return result;
  }

  async exportRecording(input: unknown) {
    const value = z
        .object({id: z.string().min(1), file: z.string().min(1)})
        .strict()
        .parse(input),
      recording = RecordingSchema.parse(await this.store.get('inspector-recordings', value.id));
    await writeFile(path.resolve(value.file), recording.generatedCode, {flag: 'wx', mode: 0o600});
    return {file: path.resolve(value.file), recordingId: recording.id};
  }
}
