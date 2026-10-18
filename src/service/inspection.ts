import {z} from 'zod';
import type {ServiceContext} from './context.js';
import type {SuiteExecutionResult} from './contracts.js';
import {DebugSessions} from './inspection/sessions.js';
import {DebugObservations} from './inspection/observations.js';
import {DebugPreview} from './inspection/preview.js';
import {InspectorRecordings} from './inspection/recordings.js';
import {InspectorCommands} from './inspection/commands.js';
import {InspectionConnections} from './inspection/connections.js';
import {inspectorRejected} from './inspection/state.js';
import type {inspectorState} from './inspection/state.js';

export type InspectorState = ReturnType<typeof inspectorState>;
export type ScreenTextRead = Awaited<ReturnType<DebugObservations['debugScreenText']>>;
export type InspectorClose = Awaited<ReturnType<InspectorCommands['inspectorClose']>>;

/** Composes Inspector capabilities around one set of owned device sessions. */
export class InspectionService {
  private readonly sessions: DebugSessions;
  private readonly observations: DebugObservations;
  private readonly preview: DebugPreview;
  private readonly recordings: InspectorRecordings;
  private readonly commands: InspectorCommands;
  private readonly connections: InspectionConnections;

  constructor(
    private readonly context: ServiceContext,
    runSuite: (input: unknown) => Promise<SuiteExecutionResult>
  ) {
    this.recordings = new InspectorRecordings(context.store, runSuite);
    this.sessions = new DebugSessions(context, this.recordings);
    this.observations = new DebugObservations(context, this.sessions);
    this.preview = new DebugPreview(context, this.sessions);
    this.commands = new InspectorCommands(context, this.sessions, this.recordings);
    this.connections = new InspectionConnections(context, this.sessions);
  }

  readonly methods = [
    'connection.state',
    'connection.reconcile',
    'run.history',
    'debug.start',
    'debug.screen-text',
    'debug.snapshot',
    'debug.attach',
    'debug.observe',
    'debug.act',
    'debug.screen',
    'debug.close',
    'recording.list',
    'recording.get',
    'recording.run',
    'recording.export',
    'inspector.start',
    'inspector.observe',
    'inspector.act',
    'inspector.batch',
    'inspector.close'
  ] as const;

  async handle(method: string, input: unknown = {}): Promise<unknown> {
    switch (method) {
      case 'connection.state':
        return this.connections.connectionState(input);
      case 'connection.reconcile':
        return this.connections.reconcileConnection(input);
      case 'run.history':
        return this.connections.runHistory(input);
      case 'debug.start':
        return this.sessions.openDebug(input, 'launch');
      case 'debug.screen-text':
        return this.observations.debugScreenText(input);
      case 'debug.snapshot':
        return this.observations.debugSnapshot(input);
      case 'debug.attach':
        return this.sessions.openDebug(input, 'attach');
      case 'debug.observe':
        return this.sessions.queuedSession(input, () => this.sessions.debugObserve(input));
      case 'debug.act': {
        const session = this.sessions.debugSession(z.object({sessionId: z.string()}).parse(input).sessionId);
        if (session.inspectorBatch)
          throw inspectorRejected(
            'batch_in_flight',
            'Inspector batch is still settling; additional actions cannot be replayed'
          );
        return this.sessions.queuedSession(input, () => this.sessions.debugAct(input));
      }
      case 'debug.screen':
        return this.preview.debugScreenOperation(input);
      case 'debug.close':
        return this.sessions.closeDebug(z.object({sessionId: z.string()}).parse(input).sessionId);
      case 'recording.list':
        return this.context.store.list('inspector-recordings');
      case 'recording.get':
        return this.context.store.get(
          'inspector-recordings',
          z
            .object({id: z.string().min(1)})
            .strict()
            .parse(input).id
        );
      case 'recording.run':
        return this.recordings.runRecording(input, (id) => this.sessions.has(id));
      case 'recording.export':
        return this.recordings.exportRecording(input);
      case 'inspector.start':
        return this.commands.inspectorStart(input);
      case 'inspector.observe':
        return this.sessions.queuedSession(input, () => this.commands.inspectorObserve(input));
      case 'inspector.act': {
        const session = this.sessions.debugSession(z.object({sessionId: z.string()}).parse(input).sessionId);
        if (session.inspectorBatch)
          throw inspectorRejected(
            'batch_in_flight',
            'Inspector batch is still settling; additional commands cannot be replayed'
          );
        return this.sessions.queuedSession(input, () => this.commands.inspectorAct(input));
      }
      case 'inspector.batch':
        return this.commands.inspectorBatch(input);
      case 'inspector.close':
        return this.commands.inspectorClose(input);
      default:
        throw new Error('Unknown inspection operation ' + method);
    }
  }

  listSessions() {
    return this.sessions.listSessions();
  }

  completeCleanup(id: string) {
    return this.sessions.completeCleanup(id);
  }

  closeAll() {
    return this.sessions.closeAll();
  }
}
