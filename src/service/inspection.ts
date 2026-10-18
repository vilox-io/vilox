import {
  ObservationRequestSchema,
  type ObservationOptions,
  type ScreenTextProvider,
  type ScreenTextConfig
} from '@vilox/device/integration';
import {DebugScreenTextInputSchema, DebugSnapshotInputSchema} from '../screen-text-input.js';
import {
  screenTextCapture,
  validateScreenTextResult,
  readScreenTextConditions,
  observeSession,
  observationSessionSummary
} from '@vilox/wright';
import {UnsupportedDeviceOperation} from '@vilox/device/integration';
import {
  UnknownActionOutcomeError,
  ActionSchema,
  InspectorCommandSchema,
  InspectorProgramStepSchema,
  locateObservation,
  compileInspectorCommand,
  inspectObservation,
  renderInspectorTest,
  type InspectorCommand,
  type LocatorExpression,
  type Observation
} from '@vilox/wright';
import {modelObservation, assessObservationHealth, ExecutionBudget} from '@vilox/wright';
import {id} from '../store.js';
import {z} from 'zod';
import path from 'node:path';
import {writeFile} from 'node:fs/promises';
import {
  diffObservation,
  ActionRejectedError,
  FrameWaitTimeoutError,
  ObservationUnavailableError,
  DeviceSession,
  targetRect,
  type Driver,
  type DeviceFrameSource,
  type DeviceFrame
} from '@vilox/device/integration';
import type {Device} from '@vilox/device/protocol';
import {ConnectionStateInputSchema, ConnectionReconcileInputSchema} from '../connection-input.js';
import {LocalDriverRecord, AndroidChannelReceiptSchema} from '@vilox/device/integration';
import type {ServiceContext} from './context.js';
import type {SuiteExecutionResult} from './execution.js';
import {RecordingSchema, RecordingRunInputSchema} from './contracts.js';

interface DebugSession {
  id: string;
  device: Device;
  appId: string;
  connection: 'launch' | 'attach';
  driver: Driver;
  observation: Observation;
  startedAt: string;
  needsObservation: boolean;
  observationError?: string;
  outcomeUnknown: boolean;
  screenTextCleanupPending?: boolean;
  owner: DeviceSession;
  inspector?: {title: string; lines: string[]};
  inspectorBatch?: InspectorBatchProgress;
  screen?: DebugScreen;
}

interface InspectorBatchProgress {
  id: string;
  deadline: number;
  dispatched: number[];
  rejected: number[];
  unknown: number[];
  settled: number[];
  results: {step: number; observationId: string; recordedSteps: number}[];
  inFlight?: {
    step: number;
    stage: 'queued' | 'observation' | 'action' | 'post_action_observation' | 'recording';
  };
  complete: boolean;
  stopReason?: string;
  stoppedAt?: number;
  error?: string;
}
interface InspectorExecution {
  readonly nativeDeadline: number;
  assertBudget(): void;
  stage(stage: NonNullable<InspectorBatchProgress['inFlight']>['stage']): void;
  dispatched(): void;
  settled(): void;
  failed(dispatched: false | 'unknown'): void;
}

function inspectorRejected(reason: string, message: string) {
  return Object.assign(new ActionRejectedError(message), {code: reason});
}

function debugObservationError(observation: Observation) {
  const coverage = observation.coverage;
  if (!coverage || coverage.satisfied) return;
  const reasons: string[] = [];
  if (coverage.tree.state === 'unavailable' || coverage.tree.state === 'partial')
    reasons.push(
      coverage.tree.reason ??
        (coverage.tree.state === 'partial'
          ? 'Requested native tree scope is incomplete'
          : 'Requested native tree is unavailable')
    );
  if (coverage.image.state === 'unavailable')
    reasons.push(coverage.image.reason ?? 'Requested image is unavailable');
  return reasons.join('; ') || 'Requested observation evidence is unsatisfied';
}

interface DebugScreen {
  source?: DeviceFrameSource;
  streamId: string;
  paused: boolean;
  stopped: boolean;
  registered: boolean;
  tail: Promise<void>;
  events: {
    id: number;
    kind: 'tap' | 'drag';
    at: string;
    point?: {x: number; y: number};
    from?: {x: number; y: number};
    to?: {x: number; y: number};
  }[];
  eventSequence: number;
  leaseTimer?: ReturnType<typeof setTimeout>;
  cleanupPending?: boolean;
}

function frameDimensions(frame: DeviceFrame) {
  const bytes = frame.bytes;
  if (
    frame.mimeType === 'image/png' &&
    bytes.length >= 24 &&
    bytes.toString('hex', 0, 8) === '89504e470d0a1a0a'
  )
    return {width: bytes.readUInt32BE(16), height: bytes.readUInt32BE(20)};
  if (frame.mimeType === 'image/jpeg' && bytes.length >= 4 && bytes[0] === 0xff && bytes[1] === 0xd8) {
    let offset = 2;
    while (offset + 4 <= bytes.length) {
      while (offset < bytes.length && bytes[offset] !== 0xff) offset++;
      while (offset < bytes.length && bytes[offset] === 0xff) offset++;
      if (offset >= bytes.length) break;
      const marker = bytes[offset++]!;
      if (marker === 0xd8 || marker === 0xd9 || marker === 0x01) continue;
      if (offset + 2 > bytes.length) break;
      const length = bytes.readUInt16BE(offset);
      if (length < 2 || offset + length > bytes.length) break;
      if (
        [0xc0, 0xc1, 0xc2, 0xc3, 0xc5, 0xc6, 0xc7, 0xc9, 0xca, 0xcb, 0xcd, 0xce, 0xcf].includes(marker) &&
        length >= 7
      )
        return {height: bytes.readUInt16BE(offset + 3), width: bytes.readUInt16BE(offset + 5)};
      offset += length;
    }
  }
  throw new Error('Live screen frame has invalid image dimensions');
}

export class InspectionService {
  private readonly debugSessions = new Map<string, DebugSession>();
  private readonly debugClosings = new Map<string, Promise<unknown>>();
  constructor(
    private readonly context: ServiceContext,
    private readonly runSuite: (input: unknown) => Promise<SuiteExecutionResult>
  ) {}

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

  publicObservation(observation: Observation) {
    return {
      ...observation,
      screenshot: observation.screenshot,
      tree: observation.tree,
      elementCount: observation.elements.length,
      health: assessObservationHealth(observation)
    };
  }

  async readDebugObservation(
    driver: Driver,
    options: ObservationOptions,
    eventOwner?: string,
    execution?: InspectorExecution,
    retryTransitions = true
  ) {
    const deadline = Date.now() + 15000;
    for (;;) {
      execution?.assertBudget();
      try {
        return await driver.observe(options);
      } catch (error) {
        if (!retryTransitions || !(error instanceof ObservationUnavailableError) || Date.now() >= deadline)
          throw error;
        if (eventOwner)
          await this.context.store.event(eventOwner, 'debug_observation_unavailable', {
            code: error.code,
            message: error.message
          });
        execution?.assertBudget();
        await new Promise((resolve) =>
          setTimeout(resolve, Math.min(100, Math.max(1, deadline - Date.now())))
        );
      }
    }
  }

  async openDebug(input: unknown, connection: 'launch' | 'attach') {
    await this.context.assertCurrentRuntime();
    const value = z
      .object({
        deviceId: z.string().min(1),
        appId: z.string().regex(/^[A-Za-z0-9_.-]+$/),
        restartApp: z.boolean().optional(),
        screenshot: z.boolean().default(true),
        tree: z.boolean().default(true),
        request: ObservationRequestSchema.optional()
      })
      .strict()
      .parse(input);
    if (connection === 'attach' && value.restartApp !== undefined)
      throw new ActionRejectedError('Attaching a current window does not accept restartApp');
    const device = (await this.context.deviceAllocator.list()).find(
      (candidate) => candidate.id === value.deviceId
    );
    if (!device || device.status !== 'device') throw new Error('Selected device is not ready');
    const sessionId = id('debug');
    const owner = await DeviceSession.acquire(this.context.deviceAllocator, this.context.store, device, {
      onCleanupFailure: (session) => {
        this.context.cleanupSessions.set(sessionId, session);
      }
    });
    const driver = owner.driver;
    try {
      if (driver.runTask)
        await driver.runTask({
          id: sessionId,
          title: connection === 'attach' ? '连接当前窗口' : '交互调试',
          appId: value.appId,
          phase: 'connected'
        });
      let launch: Awaited<ReturnType<Driver['launch']>> = undefined,
        attached: Observation | void = undefined;
      if (connection === 'attach') {
        if (!driver.attach)
          throw new UnsupportedDeviceOperation('Current-window attachment is unavailable for this driver');
        attached = await driver.attach(value.appId, {
          screenshot: value.screenshot,
          tree: value.tree,
          request: value.request
        });
      } else launch = await driver.launch(value.appId, value.restartApp ?? false);
      const observation =
        attached ??
        (await this.readDebugObservation(
          driver,
          {screenshot: value.screenshot, tree: value.tree, request: value.request},
          owner.id
        ));
      if (observation.appId !== value.appId)
        throw new ActionRejectedError(
          `Foreground App is ${observation.appId || '(unknown)'}, expected ${value.appId}`
        );
      const observationError = debugObservationError(observation);
      const session: DebugSession = {
        id: sessionId,
        device,
        appId: value.appId,
        connection,
        driver,
        owner,
        observation,
        startedAt: new Date().toISOString(),
        needsObservation: Boolean(observationError),
        observationError,
        outcomeUnknown: false
      };
      await this.context.store.event(session.id, 'debug_started', {
        nativeSessionId: owner.id,
        serviceOwner: this.context.operationOwner(),
        device,
        appId: value.appId,
        connection,
        launch
      });
      this.debugSessions.set(session.id, session);
      driver.controlSignal?.addEventListener(
        'abort',
        () => {
          session.needsObservation = true;
          session.observationError = 'Phone stopped the task or its control lease expired';
          void this.closeDebug(session.id).catch(async (error) => {
            await this.context.store.event(session.id, 'run_local_stop_cleanup_pending', {
              error: String(error)
            });
          });
        },
        {once: true}
      );
      return {
        sessionId: session.id,
        nativeSessionId: owner.id,
        serviceOwner: this.context.operationOwner(),
        device,
        appId: value.appId,
        connection,
        observation: this.publicObservation(observation),
        ...(observationError ? {requiresObservation: true, observationError} : {})
      };
    } catch (error) {
      try {
        await owner.close();
      } catch (cleanup) {
        const key = id('cleanup');
        this.context.cleanupSessions.set(key, owner);
        throw new AggregateError([error, cleanup], `Device startup failed; cleanup retained as ${key}`);
      }
      throw error;
    }
  }

  debugSession(input: unknown) {
    const sessionId = z.string().min(1).parse(input);
    const session = this.debugSessions.get(sessionId);
    if (!session) throw new Error('Unknown debug session');
    return session;
  }

  queuedSession<T>(input: unknown, operation: () => Promise<T>) {
    const {sessionId} = z.object({sessionId: z.string().min(1)}).parse(input);
    return this.debugSession(sessionId).owner.run(operation);
  }

  async debugObserve(input: unknown, execution?: InspectorExecution) {
    const value = z
      .object({
        sessionId: z.string().min(1),
        sinceObservationId: z.string().optional(),
        screenshot: z.boolean().default(true),
        tree: z.boolean().default(true),
        completeTree: z.boolean().default(false),
        request: ObservationRequestSchema.optional()
      })
      .strict()
      .parse(input);
    const session = this.debugSession(value.sessionId);
    const previous = session.observation;
    execution?.stage('observation');
    session.needsObservation = true;
    let observation: Observation;
    try {
      observation = await this.readDebugObservation(
        session.driver,
        {
          screenshot: value.screenshot,
          tree: value.tree,
          completeTree: value.completeTree,
          request: value.request
        },
        session.id,
        execution
      );
      if (observation.appId !== session.appId)
        throw new ActionRejectedError(
          `Foreground App is ${observation.appId || '(unknown)'}, expected ${session.appId}`
        );
    } catch (error) {
      session.observationError = error instanceof Error ? error.message : String(error);
      throw error;
    }
    const observationError = debugObservationError(observation);
    session.observation = observation;
    session.observationError = observationError;
    try {
      await this.context.store.event(session.id, 'debug_observation', {
        id: observation.id,
        appId: observation.appId,
        at: observation.at,
        health: assessObservationHealth(observation)
      });
    } catch (error) {
      session.observationError = error instanceof Error ? error.message : String(error);
      throw error;
    }
    session.needsObservation = Boolean(observationError);
    const satisfaction = observationError ? {requiresObservation: true, observationError} : {};
    if (value.sinceObservationId === undefined)
      return {sessionId: session.id, observation: this.publicObservation(observation), ...satisfaction};
    const completeProjection = (frame: Observation) => {
      const view = modelObservation(frame, false);
      return !view.omittedElements && !view.truncatedFields;
    };
    const delta = diffObservation(
      value.sinceObservationId === previous.id &&
        completeProjection(previous) &&
        completeProjection(observation)
        ? previous
        : undefined,
      observation
    );
    // A delta is still a public observation result. Keep the health projection
    // beside it so clients never have to infer whether the current frame is
    // complete, ambiguous or usable from element changes alone.
    return {sessionId: session.id, delta, health: assessObservationHealth(observation), ...satisfaction};
  }

  assertDebugObservationAllowed(session: DebugSession) {
    if (session.screen?.paused)
      throw new ActionRejectedError('Screen text is paused with the private device preview');
    if (session.inspectorBatch && !session.inspectorBatch.complete)
      throw new ActionRejectedError('Inspector batch is still in flight');
    if (session.screenTextCleanupPending)
      throw new ActionRejectedError(
        'Host OCR cleanup is unconfirmed; close this session before recognition or input'
      );
  }

  async readDebugText(
    session: DebugSession,
    config: ScreenTextConfig,
    provider: ScreenTextProvider,
    operationId: string,
    execution: InspectorExecution,
    budget: ExecutionBudget,
    providerDeadline: () => number,
    source?: Observation,
    savedImage?: string
  ) {
    this.assertDebugObservationAllowed(session);
    budget.check();
    const captureBegan = performance.now(),
      observation =
        source ??
        (await this.readDebugObservation(
          session.driver,
          {request: {image: 'screen'}},
          session.id,
          execution
        )),
      captureMs = source ? 0 : performance.now() - captureBegan;
    budget.check();
    if (observation.appId !== session.appId || observation.deviceId !== session.device.id)
      throw new ActionRejectedError('Screen text device or foreground differs from the owned App');
    const capture = screenTextCapture(observation, session.device.platform);
    let raw: Awaited<ReturnType<typeof provider.recognize>>;
    try {
      raw = await provider.recognize({
        png: Buffer.from(observation.screenshot!, 'base64'),
        capture,
        config,
        deadline: providerDeadline(),
        signal: budget.signal
      });
    } catch (error) {
      session.screenTextCleanupPending = true;
      throw new ActionRejectedError(
        'Host OCR did not provide a typed terminal receipt; close this session before input',
        {cause: error}
      );
    }
    if (raw.issue?.stage === 'cleanup') session.screenTextCleanupPending = true;
    budget.check();
    const persistenceBegan = performance.now(),
      result = validateScreenTextResult(raw, observation, config, session.device.platform);
    const imageArtifact =
      savedImage ??
      (await this.context.store.blob(
        session.id,
        observation.id + '.png',
        Buffer.from(observation.screenshot!, 'base64')
      ));
    const textArtifact = await this.context.store.blob(
      session.id,
      result.resultId + '.json',
      JSON.stringify(result)
    );
    budget.check();
    const event = await this.context.store.event(session.id, 'debug_screen_text', {
      operationId,
      observationId: observation.id,
      resultId: result.resultId,
      status: result.status,
      imageArtifact,
      textArtifact,
      imageHash: result.imageHash,
      configHash: result.configHash,
      nativeSessionId: session.owner.id,
      readonly: true
    });
    budget.check();
    return {
      observation,
      result,
      imageArtifact,
      textArtifact,
      evidenceId: event.id,
      timings: {
        captureMs,
        recognitionMs: result.timings.recognitionMs,
        cleanupMs: result.timings.cleanupMs,
        persistenceMs: performance.now() - persistenceBegan
      }
    };
  }

  async debugSnapshot(input: unknown) {
    await this.context.assertCurrentRuntime();
    const value = DebugSnapshotInputSchema.parse(input),
      session = this.debugSession(value.sessionId);
    this.assertDebugObservationAllowed(session);
    const operationId = id('snapshot'),
      controller = new AbortController(),
      budget = new ExecutionBudget('Observation session', value.timeoutMs, controller.signal),
      began = performance.now();
    const end = () =>
      Math.min(budget.deadline, Date.now() + Math.max(0, value.timeoutMs - (performance.now() - began)));
    this.context.activeOperations.set(operationId, {
      kind: 'device',
      controller,
      startedAt: new Date().toISOString(),
      label: 'Read one observation session'
    });
    try {
      return await session.owner.run(async () => {
        this.assertDebugObservationAllowed(session);
        budget.check();
        const execution: InspectorExecution = {
          nativeDeadline: end(),
          assertBudget: () => budget.check(),
          stage: () => {},
          dispatched: () => {},
          settled: () => {},
          failed: () => {}
        };
        let provider: ScreenTextProvider | undefined, imageArtifact: string | undefined;
        const result = await observeSession(value.observation, {
          device: session.device,
          appId: session.appId,
          deadline: execution.nativeDeadline,
          signal: budget.signal,
          observe: (request) =>
            this.readDebugObservation(session.driver, {request}, session.id, execution, false),
          recognize: async (observation, config, deadline) => {
            const read = await this.readDebugText(
              session,
              config,
              (provider ??= this.context.screenTextProviderFactory(session.owner.ownership)),
              operationId,
              execution,
              budget,
              () => Math.min(deadline, end()),
              observation,
              imageArtifact
            );
            imageArtifact = read.imageArtifact;
            return {result: read.result, evidenceId: read.evidenceId};
          }
        });
        budget.check();
        const artifact = await this.context.store.blob(
          session.id,
          result.id + '.json',
          JSON.stringify(result)
        );
        budget.check();
        await this.context.store.event(session.id, 'observation_session', {
          session: observationSessionSummary(result),
          observationId: result.observationId,
          operationId,
          nativeSessionId: session.owner.id,
          path: artifact,
          readonly: true
        });
        budget.check();
        return {
          sessionId: session.id,
          nativeSessionId: session.owner.id,
          operationId,
          snapshot: result,
          artifact,
          readonly: true,
          requiresObservation: session.needsObservation,
          outcomeUnknown: session.outcomeUnknown
        };
      });
    } catch (error) {
      await this.context.store.event(session.id, 'observation_session_failed', {
        operationId,
        readonly: true,
        error: String(error)
      });
      throw error;
    } finally {
      budget.close();
      this.context.activeOperations.delete(operationId);
    }
  }

  async debugScreenText(input: unknown) {
    await this.context.assertCurrentRuntime();
    const value = DebugScreenTextInputSchema.parse(input),
      session = this.debugSession(value.sessionId);
    const allowed = () => this.assertDebugObservationAllowed(session);
    allowed();
    const operationId = id('screen_text'),
      controller = new AbortController(),
      budget = new ExecutionBudget('screen text', value.timeoutMs, controller.signal),
      began = performance.now();
    this.context.activeOperations.set(operationId, {
      kind: 'device',
      controller,
      startedAt: new Date().toISOString(),
      label: 'Read current screen text'
    });
    try {
      return await session.owner.run(async () => {
        allowed();
        budget.check();
        const execution: InspectorExecution = {
          nativeDeadline: Date.now() + Math.max(0, value.timeoutMs - (performance.now() - began)),
          assertBudget: () => budget.check(),
          stage: () => {},
          dispatched: () => {},
          settled: () => {},
          failed: () => {}
        };
        const provider = this.context.screenTextProviderFactory(session.owner.ownership);
        let last:
          | {
              observation: Observation;
              result: Awaited<ReturnType<typeof provider.recognize>>;
              imageArtifact: string;
              textArtifact: string;
            }
          | undefined;
        const read = async (end: number) => {
          allowed();
          budget.check();
          const sampleExecution = {...execution, nativeDeadline: Math.min(execution.nativeDeadline, end)};
          const result = await this.readDebugText(
            session,
            value.config,
            provider,
            operationId,
            sampleExecution,
            budget,
            () => Math.min(end, Date.now() + Math.max(0, value.timeoutMs - (performance.now() - began)))
          );
          last = result;
          return result;
        };
        const conditions = value.queries
          ? await readScreenTextConditions(
              {
                config: value.config,
                queries: value.queries,
                ...(value.pollIntervalMs === undefined
                  ? {}
                  : {wait: {timeoutMs: value.timeoutMs, pollIntervalMs: value.pollIntervalMs}})
              },
              {deadline: execution.nativeDeadline, signal: budget.signal, read}
            )
          : undefined;
        if (!value.queries) await read(execution.nativeDeadline);
        budget.check();
        if (!last)
          throw new ActionRejectedError('No screen text capture was obtained within the original budget');
        if (conditions)
          await this.context.store.event(session.id, 'debug_screen_text_conditions', {
            operationId,
            nativeSessionId: session.owner.id,
            readonly: true,
            ...conditions,
            result: conditions.result
              ? {
                  resultId: conditions.result.resultId,
                  capture: conditions.result.capture,
                  imageHash: conditions.result.imageHash
                }
              : undefined
          });
        budget.check();
        // Text conditions do not replace native coverage or reconcile unknown input.
        return {
          sessionId: session.id,
          nativeSessionId: session.owner.id,
          operationId,
          observation: this.publicObservation(last.observation),
          result: last.result,
          imageArtifact: last.imageArtifact,
          textArtifact: last.textArtifact,
          conditions,
          readonly: true,
          requiresObservation: session.needsObservation,
          outcomeUnknown: session.outcomeUnknown
        };
      });
    } catch (error) {
      await this.context.store.event(session.id, 'debug_screen_text_failed', {
        operationId,
        code: budget.signal.aborted ? 'SCREEN_TEXT_CANCELLED' : 'SCREEN_TEXT_REJECTED',
        readonly: true
      });
      throw error;
    } finally {
      budget.close();
      this.context.activeOperations.delete(operationId);
    }
  }

  debugScreenState(session: DebugSession, screen: DebugScreen, lastEventId = 0) {
    return {
      sessionId: session.id,
      deviceId: session.device.id,
      platform: session.device.platform,
      appId: session.appId,
      streamId: screen.streamId,
      paused: screen.paused,
      stopped: screen.stopped,
      source: screen.source?.source,
      mode: screen.source?.mode,
      droppedFrames: screen.source?.droppedFrames?.(),
      quality: screen.source?.quality?.(),
      activity: {
        pendingWork: session.owner.pendingWork,
        requiresObservation: session.needsObservation,
        outcomeUnknown: session.outcomeUnknown,
        cleanupPending: Boolean(screen.cleanupPending),
        batch: session.inspectorBatch ? this.inspectorBatchState(session.inspectorBatch) : undefined,
        semanticObservationAt: session.observation.at
      },
      events: screen.events.filter((event) => event.id > lastEventId)
    };
  }

  async screenOperation<T>(screen: DebugScreen, operation: () => Promise<T>): Promise<T> {
    const pending = screen.tail.then(operation, operation);
    screen.tail = pending.then(
      () => undefined,
      () => undefined
    );
    return pending;
  }

  debugScreen(session: DebugSession) {
    return (session.screen ??= {
      streamId: id('screen'),
      paused: false,
      stopped: false,
      registered: false,
      tail: Promise.resolve(),
      events: [],
      eventSequence: 0
    });
  }

  clearScreenLease(screen: DebugScreen) {
    clearTimeout(screen.leaseTimer);
    screen.leaseTimer = undefined;
  }

  armScreenLease(session: DebugSession, screen: DebugScreen) {
    this.clearScreenLease(screen);
    const timer = setTimeout(() => {
      void this.screenOperation(screen, async () => {
        // An expiry already queued behind a renewed request cannot close its source.
        if (screen.leaseTimer !== timer) return;
        this.clearScreenLease(screen);
        const source = screen.source;
        if (!source) return;
        try {
          await source.close();
        } catch (error) {
          screen.cleanupPending = true;
          throw error;
        }
        if (screen.source === source) {
          screen.source = undefined;
          screen.streamId = id('screen');
          screen.cleanupPending = false;
        }
        await this.context.store.event(session.id, 'debug_screen_lease_expired', {});
      }).catch(() => {});
    }, 5000);
    screen.leaseTimer = timer;
    timer.unref();
  }

  screenFailure(error: unknown, screen: DebugScreen, source?: DeviceFrameSource, cleanup?: unknown) {
    const diagnostic = {
      source: source?.source,
      streamId: screen.streamId,
      cleanupConfirmed: !screen.cleanupPending,
      nextAction: screen.cleanupPending ? 'close_session' : 'resume_preview'
    };
    return Object.assign(
      cleanup
        ? new AggregateError(
            [error, cleanup],
            'Live screen cleanup remains unconfirmed; close the session before resuming'
          )
        : new Error(
            screen.cleanupPending
              ? 'Live screen cleanup remains unconfirmed; close the session before resuming'
              : `Live screen source failed: ${error instanceof Error ? error.message : String(error)}; resolve the cause before explicitly resuming`,
            {cause: error}
          ),
      {
        code: screen.cleanupPending ? 'RECOVERY_REQUIRED' : 'FRAME_SOURCE_FAILED',
        diagnostic: {...diagnostic, cause: error instanceof Error ? error.message : String(error)}
      }
    );
  }

  async openDebugScreen(session: DebugSession, screen: DebugScreen) {
    if (screen.cleanupPending)
      throw this.screenFailure(new Error('Source cleanup is pending'), screen, screen.source);
    if (screen.paused || screen.stopped) return;
    if (!session.driver.openFrameSource)
      throw new ActionRejectedError('Selected device has no live screen source');
    if (!screen.registered) {
      await session.owner.addCleanup(
        'live-screen:' + session.id,
        async () => {
          this.clearScreenLease(screen);
          const source = screen.source;
          try {
            await source?.close();
          } catch (error) {
            screen.cleanupPending = true;
            throw error;
          }
          if (screen.source === source) {
            screen.source = undefined;
            screen.cleanupPending = false;
          }
        },
        session.id
      );
      screen.registered = true;
    }
    if (!screen.source) {
      screen.source = await session.owner.run(() => session.driver.openFrameSource!());
      screen.streamId = id('screen');
      await this.context.store.event(session.id, 'debug_screen_started', {
        streamId: screen.streamId,
        source: screen.source.source,
        mode: screen.source.mode
      });
    }
  }

  async debugScreenOperation(input: unknown) {
    const value = z
        .object({
          sessionId: z.string().min(1),
          action: z.enum(['start', 'frame', 'pause', 'resume', 'stop']),
          streamId: z.string().min(1).optional(),
          afterSequence: z.number().int().nonnegative().optional(),
          lastEventId: z.number().int().nonnegative().default(0),
          timeoutMs: z.number().int().min(100).max(10000).default(2500)
        })
        .strict()
        .parse(input),
      session = this.debugSession(value.sessionId),
      screen = this.debugScreen(session);
    return this.screenOperation(screen, async () => {
      if (value.action === 'pause' || value.action === 'stop') {
        this.clearScreenLease(screen);
        screen.paused = value.action === 'pause';
        screen.stopped = value.action === 'stop';
        const source = screen.source;
        try {
          await source?.close();
        } catch (error) {
          screen.cleanupPending = true;
          throw this.screenFailure(error, screen, source);
        }
        if (screen.source === source) {
          screen.source = undefined;
          screen.cleanupPending = false;
        }
        screen.streamId = id('screen');
        screen.events = [];
        await this.context.store.event(
          session.id,
          value.action === 'pause' ? 'debug_screen_paused' : 'debug_screen_stopped',
          {}
        );
        return this.debugScreenState(session, screen, value.lastEventId);
      }
      if (screen.cleanupPending)
        throw this.screenFailure(new Error('Source cleanup is pending'), screen, screen.source);
      if (value.action === 'resume') {
        screen.paused = false;
        screen.stopped = false;
        await this.openDebugScreen(session, screen);
        this.armScreenLease(session, screen);
        await this.context.store.event(session.id, 'debug_screen_resumed', {streamId: screen.streamId});
        return this.debugScreenState(session, screen, value.lastEventId);
      }
      if (value.action === 'start') {
        screen.paused = false;
        screen.stopped = false;
        await this.openDebugScreen(session, screen);
        this.armScreenLease(session, screen);
        return this.debugScreenState(session, screen, value.lastEventId);
      }
      if (screen.paused || screen.stopped) return this.debugScreenState(session, screen, value.lastEventId);
      this.clearScreenLease(screen);
      await this.openDebugScreen(session, screen);
      const source = screen.source!;
      // Sequence numbers belong to one frame source, including after lease expiry.
      const request = {
        afterSequence: value.streamId === screen.streamId ? value.afterSequence : undefined,
        timeoutMs: value.timeoutMs
      };
      let frame: DeviceFrame, dimensions: {width: number; height: number};
      try {
        frame =
          source.mode === 'snapshot'
            ? await session.owner.run(() => source.next(request))
            : await source.next(request);
        dimensions = frameDimensions(frame);
      } catch (error) {
        if (
          source.mode === 'continuous' &&
          error instanceof FrameWaitTimeoutError &&
          error.diagnostic.deviceId === session.device.id &&
          error.diagnostic.source === source.source
        ) {
          this.armScreenLease(session, screen);
          return {
            ...this.debugScreenState(session, screen, value.lastEventId),
            waiting: {
              code: error.code,
              afterSequence: error.diagnostic.afterSequence,
              timeoutMs: error.diagnostic.timeoutMs
            }
          };
        }
        try {
          await source.close();
          if (screen.source === source) {
            screen.source = undefined;
            screen.cleanupPending = false;
            screen.streamId = id('screen');
          }
        } catch (cleanup) {
          screen.cleanupPending = true;
          throw this.screenFailure(error, screen, source, cleanup);
        }
        throw this.screenFailure(error, screen, source);
      }
      this.armScreenLease(session, screen);
      return {
        ...this.debugScreenState(session, screen, value.lastEventId),
        frame: {
          id: `${screen.streamId}_${frame.sequence}`,
          deviceId: session.device.id,
          sequence: frame.sequence,
          receivedAt: frame.receivedAt,
          mimeType: frame.mimeType,
          width: dimensions.width,
          height: dimensions.height,
          viewport: {width: session.observation.width, height: session.observation.height},
          pixelToPoint: [
            session.observation.width / dimensions.width,
            session.observation.height / dimensions.height
          ],
          screenshot: frame.bytes.toString('base64')
        }
      };
    });
  }

  noteScreenAction(session: DebugSession, action: z.infer<typeof ActionSchema>, observation: Observation) {
    const screen = session.screen;
    if (!screen || screen.paused || screen.stopped) return;
    let event: DebugScreen['events'][number] | undefined,
      at = new Date().toISOString();
    if ('elementId' in action && ['tap', 'double_tap', 'long_press'].includes(action.type)) {
      const element = observation.elements.find((item) => item.id === action.elementId);
      if (element)
        event = {
          id: ++screen.eventSequence,
          kind: 'tap',
          at,
          point: {
            x: (element.bounds[0] + element.bounds[2]) / 2,
            y: (element.bounds[1] + element.bounds[3]) / 2
          }
        };
    } else if (action.type === 'tap_point')
      event = {
        id: ++screen.eventSequence,
        kind: 'tap',
        at,
        point: {x: action.x * observation.width, y: action.y * observation.height}
      };
    else if (action.type === 'swipe')
      event = {
        id: ++screen.eventSequence,
        kind: 'drag',
        at,
        from: {x: action.fromX * observation.width, y: action.fromY * observation.height},
        to: {x: action.toX * observation.width, y: action.toY * observation.height}
      };
    if (event) screen.events.push(event);
    if (screen.events.length > 32) screen.events.splice(0, screen.events.length - 32);
  }

  async debugAct(input: unknown, execution?: InspectorExecution) {
    const value = z
      .object({
        sessionId: z.string().min(1),
        action: ActionSchema,
        screenshot: z.boolean().default(true),
        tree: z.boolean().default(true),
        request: ObservationRequestSchema.optional()
      })
      .strict()
      .parse(input);
    const session = this.debugSession(value.sessionId);
    if (value.action.type === 'fill' && value.action.sensitive)
      throw new ActionRejectedError('Sensitive input requires a Wright fillSecret context');
    if (session.screenTextCleanupPending)
      throw new ActionRejectedError('Host OCR cleanup is unconfirmed; close this session before input');
    if (session.outcomeUnknown)
      throw new ActionRejectedError(
        'Previous action outcome is unknown; close this session before continuing'
      );
    if (session.needsObservation)
      throw new ActionRejectedError('A fresh observation is required before the next action');
    if ('observationId' in value.action && value.action.observationId !== session.observation.id)
      throw new ActionRejectedError('Observation was replaced; observe before acting');
    const recordedAction =
      value.action.type === 'fill' && value.action.sensitive
        ? {...value.action, text: '[REDACTED]'}
        : value.action;
    await this.context.store.event(session.id, 'debug_action_intent', {action: recordedAction});
    const before = session.observation;
    execution?.assertBudget();
    execution?.stage('action');
    execution?.dispatched();
    try {
      await session.driver.act(
        value.action,
        session.observation,
        execution ? {deadline: execution.nativeDeadline} : undefined
      );
    } catch (error) {
      execution?.failed(error instanceof ActionRejectedError ? false : 'unknown');
      session.needsObservation = true;
      if (!(error instanceof ActionRejectedError)) session.outcomeUnknown = true;
      await this.context.store.event(session.id, 'debug_action_failed', {
        type: value.action.type,
        dispatched: error instanceof ActionRejectedError ? false : 'unknown',
        outcome: 'not_replayed',
        error: error instanceof Error ? error.message : String(error)
      });
      throw error instanceof ActionRejectedError
        ? error
        : new UnknownActionOutcomeError(error instanceof Error ? error.message : String(error), {
            cause: error
          });
    }
    execution?.settled();
    this.noteScreenAction(session, value.action, before);
    if (value.action.type === 'switch_context') session.appId = value.action.appId;
    session.needsObservation = true;
    await this.context.store.event(session.id, 'debug_action_completed', {type: value.action.type});
    execution?.stage('post_action_observation');
    try {
      const observation = await session.driver.observe({
        screenshot: value.screenshot,
        tree: value.tree,
        request: value.request
      });
      if (observation.appId !== session.appId)
        throw new ActionRejectedError(
          `Foreground App is ${observation.appId || '(unknown)'}, expected ${session.appId}`
        );
      const observationError = debugObservationError(observation);
      session.observation = observation;
      session.needsObservation = Boolean(observationError);
      session.observationError = observationError;
      if (observationError) {
        await this.context.store.event(session.id, 'debug_post_action_observation_failed', {
          type: value.action.type,
          id: observation.id,
          error: observationError,
          coverage: observation.coverage
        });
        return {
          sessionId: session.id,
          observation: this.publicObservation(observation),
          requiresObservation: true,
          observationError
        };
      }
      await this.context.store.event(session.id, 'debug_post_action_observation', {
        id: observation.id,
        appId: observation.appId,
        at: observation.at
      });
      return {
        sessionId: session.id,
        observation: this.publicObservation(observation),
        requiresObservation: false
      };
    } catch (error) {
      session.needsObservation = true;
      session.observationError = error instanceof Error ? error.message : String(error);
      await this.context.store.event(session.id, 'debug_post_action_observation_failed', {
        type: value.action.type,
        error: session.observationError
      });
      return {
        sessionId: session.id,
        observation: this.publicObservation(session.observation),
        requiresObservation: true,
        observationError: session.observationError
      };
    }
  }

  inspectorState(session: DebugSession) {
    if (!session.inspector) throw new Error('Session is not an Inspector session');
    return {
      sessionId: session.id,
      device: session.device,
      appId: session.appId,
      startedAt: session.startedAt,
      observation: this.publicObservation(session.observation),
      candidates: inspectObservation(session.observation),
      recordingId: session.id,
      title: session.inspector.title,
      generatedCode: renderInspectorTest(session.inspector.title, session.inspector.lines),
      recordedSteps: session.inspector.lines.length,
      requiresObservation: session.needsObservation,
      observationError: session.observationError,
      outcomeUnknown: session.outcomeUnknown,
      pendingBatch: session.inspectorBatch?.inFlight
        ? this.inspectorBatchState(session.inspectorBatch)
        : undefined
    };
  }

  async inspectorStart(input: unknown) {
    const value = z
      .object({
        deviceId: z.string().min(1),
        appId: z.string().regex(/^[A-Za-z0-9_.-]+$/),
        restartApp: z.boolean().default(false),
        title: z.string().trim().min(1).max(200).default('Recorded mobile flow')
      })
      .strict()
      .parse(input);
    const started = await this.openDebug(
      {deviceId: value.deviceId, appId: value.appId, restartApp: value.restartApp},
      'launch'
    );
    const session = this.debugSession((started as {sessionId: string}).sessionId);
    session.inspector = {title: value.title, lines: []};
    await this.persistRecording(session);
    await this.context.store.event(session.id, 'inspector_started', {title: value.title});
    return this.inspectorState(session);
  }

  async inspectorObserve(input: unknown) {
    const value = z
      .object({
        sessionId: z.string().min(1),
        screenshot: z.boolean().default(true),
        tree: z.boolean().default(true),
        request: ObservationRequestSchema.optional()
      })
      .strict()
      .parse(input);
    await this.debugObserve(value);
    const session = this.debugSession(value.sessionId);
    await this.persistRecording(session);
    return this.inspectorState(session);
  }

  async inspectorAct(input: unknown, selectorIntent?: LocatorExpression, execution?: InspectorExecution) {
    const value = z
      .object({sessionId: z.string().min(1), command: InspectorCommandSchema})
      .strict()
      .parse(input);
    const session = this.debugSession(value.sessionId);
    if (!session.inspector) throw new Error('Session is not an Inspector session');
    const command = value.command,
      expectation = command.type.startsWith('expect_');
    if (session.screenTextCleanupPending && !expectation && command.type !== 'observe')
      throw inspectorRejected(
        'host_cleanup_pending',
        'Host OCR cleanup is unconfirmed; close this session before input'
      );
    if (session.outcomeUnknown && !expectation && command.type !== 'observe')
      throw inspectorRejected(
        'action_unknown',
        'Previous action outcome is unknown; close this session before continuing'
      );
    // An element ref identifies the user's chosen semantic intent, not a reusable
    // snapshot. Keep that intent while refreshing and resolving the native tree.
    const selector =
      selectorIntent ??
      ('elementId' in command
        ? inspectObservation(session.observation).find(
            (candidate) => candidate.elementId === command.elementId
          )?.locator
        : undefined);
    if ('elementId' in command && !selector)
      throw inspectorRejected(
        'target_missing',
        'Selected element has no stable semantic locator in the Inspector observation'
      );
    execution?.assertBudget();
    await this.debugObserve(
      {sessionId: session.id, screenshot: true, tree: true, completeTree: true},
      execution
    );
    execution?.assertBudget();
    let freshCommand = command,
      element: Observation['elements'][number] | undefined;
    if (selector) {
      if (session.observation.treeError || session.observation.treeErrorCode)
        throw inspectorRejected(
          'tree_unavailable',
          'UI tree is unavailable; the Inspector cannot prove target state'
        );
      const matches = locateObservation(session.observation, selector);
      if (matches.length > 1)
        throw inspectorRejected('ambiguous_target', 'Inspector target is ambiguous in the fresh observation');
      element = matches[0];
      if (!element && session.observation.treeComplete !== true)
        throw inspectorRejected('incomplete_tree', 'Incomplete UI tree cannot prove target absence');
      if (!element && !(command.type === 'expect_visible' && !command.visible))
        throw inspectorRejected('target_missing', 'Inspector target is missing from the fresh observation');
      if (element && 'elementId' in command) freshCommand = {...command, elementId: element.id};
    }
    const compiled = compileInspectorCommand(freshCommand, session.observation, {selector});
    if (expectation) {
      const actual =
        command.type === 'expect_visible'
          ? element
            ? element.visible === undefined
              ? undefined
              : Boolean(targetRect({...element, enabled: true}, session.observation))
            : false
          : command.type === 'expect_enabled'
            ? element?.enabled
            : command.type === 'expect_checked'
              ? element?.checked
              : command.type === 'expect_text'
                ? element?.textAvailable === false
                  ? undefined
                  : element?.text
                : undefined;
      const expected =
        command.type === 'expect_visible'
          ? command.visible
          : command.type === 'expect_enabled'
            ? command.enabled
            : command.type === 'expect_checked'
              ? command.checked
              : command.type === 'expect_text'
                ? command.text
                : undefined;
      if (actual === undefined)
        throw inspectorRejected(
          'unknown_state',
          'Native observation does not expose the requested target state'
        );
      const passed =
        command.type === 'expect_text' && command.negated ? actual !== expected : actual === expected;
      if (!passed)
        throw inspectorRejected(
          'expectation_failed',
          `Inspector expectation does not match the fresh observation (expected ${JSON.stringify(expected)}, actual ${JSON.stringify(actual)})`
        );
      execution?.settled();
    } else {
      if (compiled.kind === 'action')
        await this.debugAct({sessionId: session.id, action: compiled.action}, execution);
      else execution?.settled();
    }
    execution?.stage('recording');
    session.inspector.lines.push(compiled.code);
    try {
      await this.persistRecording(session);
    } catch (error) {
      session.needsObservation = true;
      throw error;
    }
    await this.context.store.event(session.id, 'inspector_step_recorded', {
      kind: compiled.kind,
      code: compiled.code,
      observationId: session.observation.id
    });
    return this.inspectorState(session);
  }

  inspectorBatchState(progress: InspectorBatchProgress) {
    return {
      id: progress.id,
      complete: progress.complete,
      completedSteps: progress.results.length,
      dispatchedSteps: progress.dispatched.length,
      dispatchedStepIndices: [...progress.dispatched],
      rejectedStepIndices: [...progress.rejected],
      unknownStepIndices: [...progress.unknown],
      settledSteps: progress.settled.length,
      settledStepIndices: [...progress.settled],
      recordedSteps: progress.results.length,
      stoppedAt: progress.stoppedAt,
      stopReason: progress.stopReason,
      error: progress.error,
      inFlight: progress.inFlight ? {...progress.inFlight} : undefined,
      results: progress.results.map((result) => ({...result}))
    };
  }

  async inspectorBatch(input: unknown) {
    const value = z
        .object({
          sessionId: z.string().min(1),
          steps: z.array(InspectorProgramStepSchema).min(1).max(20),
          timeoutMs: z.number().int().min(1000).max(120000).default(90000)
        })
        .strict()
        .parse(input),
      session = this.debugSession(value.sessionId);
    if (!session.inspector) throw new Error('Session is not an Inspector session');
    if (session.inspectorBatch)
      throw inspectorRejected(
        'batch_in_flight',
        'An Inspector batch is still settling; inspect its completed prefix before issuing more commands'
      );
    const progress: InspectorBatchProgress = {
      id: id('batch'),
      deadline: performance.now() + value.timeoutMs,
      dispatched: [],
      rejected: [],
      unknown: [],
      settled: [],
      results: [],
      inFlight: {step: 0, stage: 'queued'},
      complete: false
    };
    session.inspectorBatch = progress;
    const snapshot = () => ({...this.inspectorState(session), batch: this.inspectorBatchState(progress)});
    const execution: InspectorExecution = {
      nativeDeadline: Date.now() + Math.max(0, progress.deadline - performance.now()),
      assertBudget: () => {
        if (performance.now() >= progress.deadline)
          throw inspectorRejected('time_budget', 'Inspector batch exceeded its whole-operation time budget');
      },
      stage: (stage) => {
        if (progress.inFlight) progress.inFlight.stage = stage;
      },
      dispatched: () => {
        progress.dispatched.push(progress.inFlight!.step);
      },
      settled: () => {
        progress.settled.push(progress.inFlight!.step);
      },
      failed: (dispatched) => {
        const step = progress.inFlight!.step;
        if (dispatched === false) {
          progress.dispatched = progress.dispatched.filter((index) => index !== step);
          progress.rejected.push(step);
        } else progress.unknown.push(step);
      }
    };
    const operation = session.owner.run(async () => {
      try {
        for (const [index, step] of value.steps.entries()) {
          progress.inFlight = {step: index, stage: 'observation'};
          execution.assertBudget();
          // Resolution happens inside inspectorAct after its fresh observation.
          // The placeholder ref is never sent to a driver or written to code.
          const command: InspectorCommand =
            'selector' in step
              ? (() => {
                  const {selector: _, ...rest} = step;
                  return {...rest, elementId: 'inspector_selector'} as InspectorCommand;
                })()
              : (step as InspectorCommand);
          const state = await this.inspectorAct(
            {sessionId: session.id, command},
            'selector' in step ? step.selector : undefined,
            execution
          );
          progress.results.push({
            step: index,
            observationId: state.observation.id,
            recordedSteps: state.recordedSteps
          });
          if (state.requiresObservation)
            throw inspectorRejected(
              'observation_unavailable',
              state.observationError ??
                'Post-action observation is unavailable; completed input must not be replayed'
            );
          execution.assertBudget();
        }
        progress.complete = true;
      } catch (error) {
        progress.stopReason =
          (error as {code?: string}).code ?? (session.outcomeUnknown ? 'action_unknown' : 'step_failed');
        progress.stoppedAt = progress.inFlight?.step;
        progress.error = error instanceof Error ? error.message : String(error);
      } finally {
        progress.inFlight = undefined;
        await this.context.store.event(
          session.id,
          'inspector_batch_settled',
          this.inspectorBatchState(progress)
        );
      }
      return snapshot();
    });
    // A deadline ends the request's wait, not ownership of dispatched native
    // work. Retain the entire operation for shutdown and reject action replay.
    this.context.pending.add(operation);
    const settled = () => {
      this.context.pending.delete(operation);
      if (session.inspectorBatch === progress) session.inspectorBatch = undefined;
    };
    void operation.then(settled, settled);
    let timer: ReturnType<typeof setTimeout> | undefined;
    try {
      return await Promise.race([
        operation,
        new Promise<ReturnType<typeof snapshot>>((resolve) => {
          const expire = () => {
            const remaining = progress.deadline - performance.now();
            if (remaining > 0) {
              timer = setTimeout(expire, Math.ceil(remaining));
              return;
            }
            progress.complete = false;
            progress.stopReason = 'time_budget';
            progress.stoppedAt = progress.inFlight?.step;
            resolve(snapshot());
          };
          timer = setTimeout(expire, Math.ceil(Math.max(0, progress.deadline - performance.now())));
        })
      ]);
    } finally {
      clearTimeout(timer);
    }
  }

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
    await this.context.store.put('inspector-recordings', recording.id, recording);
    return recording;
  }

  async runRecording(input: unknown) {
    const value = RecordingRunInputSchema.parse(input);
    const recording = RecordingSchema.parse(await this.context.store.get('inspector-recordings', value.id));
    if (this.debugSessions.has(recording.id))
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
    await this.context.store.blob(owner, 'recording.vilox.ts', source);
    const config = await this.context.store.blob(
      owner,
      'vilox.config.mjs',
      `export default ${JSON.stringify({testDir: '.', testMatch: ['recording.vilox.ts'], reporters: [], targets: [{name: 'recording', device: {id: value.deviceId}, project: value.project, ...(value.restartApp === undefined ? {} : {restartApp: value.restartApp})}]})};\n`
    );
    const result = await this.runSuite({config: this.context.store.file(config)});
    await this.context.store.event(recording.id, 'recording_run', {suiteId: result.id});
    return result;
  }

  async inspectorClose(input: unknown) {
    const value = z
        .object({sessionId: z.string().min(1)})
        .strict()
        .parse(input),
      session = this.debugSession(value.sessionId);
    // Persist the user artifact independently of the device session. A failed
    // close retains both the recording and the retryable live owner.
    await this.persistRecording(session);
    await this.closeDebug(session.id);
    const recording = RecordingSchema.parse(await this.context.store.get('inspector-recordings', session.id));
    return {...this.inspectorState(session), recording, closed: true};
  }

  async closeDebug(sessionId: string) {
    const pending = this.debugClosings.get(sessionId);
    if (pending) return pending;
    if (!this.debugSessions.has(sessionId)) {
      try {
        return await this.context.store.get('debug-closures', sessionId);
      } catch (error: any) {
        if (error.code !== 'ENOENT') throw error;
        throw new Error('Unknown debug session');
      }
    }
    const task = this.finishDebug(sessionId);
    this.debugClosings.set(sessionId, task);
    try {
      return await task;
    } finally {
      this.debugClosings.delete(sessionId);
    }
  }

  async finishDebug(sessionId: string) {
    const session = this.debugSession(sessionId);
    const receipt = {
      sessionId,
      nativeSessionId: session.owner.id,
      closed: true,
      cleanup: {status: 'clean', proof: 'device_session_close_completed'}
    };
    try {
      await session.owner.close();
      if (session.inspector) await this.persistRecording(session, true);
      await this.context.store.event(session.id, 'debug_closed', {
        nativeSessionId: session.owner.id,
        serviceOwner: this.context.operationOwner(),
        cleanup: {status: 'clean', proof: 'device_session_close_completed'}
      });
      await this.context.store.put('debug-closures', sessionId, receipt, true);
    } catch (error) {
      this.context.cleanupSessions.set(sessionId, session.owner);
      throw error;
    }
    this.context.cleanupSessions.delete(sessionId);
    this.debugSessions.delete(sessionId);
    return receipt;
  }

  connectionOwner(id: string) {
    const debug = [...this.debugSessions.values()].find(
      (session) => session.id === id || session.owner.id === id
    );
    const owner =
      debug?.owner ??
      this.context.cleanupSessions.get(id) ??
      [...this.context.cleanupSessions.values()].find((session) => session.id === id);
    return {debug, owner};
  }

  async connectionState(input: unknown) {
    const {id} = ConnectionStateInputSchema.parse(input),
      {debug, owner} = this.connectionOwner(id);
    if (owner) {
      let record: z.infer<typeof LocalDriverRecord> | undefined;
      if (owner.device.platform === 'android')
        try {
          record = LocalDriverRecord.parse(await this.context.store.get('native-drivers', owner.id));
        } catch (error: any) {
          if (error.code !== 'ENOENT') throw error;
        }
      return {
        id,
        nativeSessionId: owner.id,
        deviceId: owner.device.id,
        liveOwner: true,
        persistence: record ? 'native-driver-journal' : 'memory_only',
        driverState: record?.state,
        uncertain: record?.uncertain,
        channel: owner.driver.connectionState?.(),
        outcomeUnknown: debug?.outcomeUnknown,
        requiresObservation: debug?.needsObservation
      };
    }
    const record = LocalDriverRecord.parse(await this.context.store.get('native-drivers', id));
    return {
      id,
      nativeSessionId: record.sessionId,
      deviceId: record.deviceId,
      liveOwner: false,
      channel: record.androidChannel,
      driverState: record.state,
      uncertain: record.uncertain,
      note: 'Durable history only. An exited owner or missing port is not native closure proof; this endpoint does not acquire a device.'
    };
  }

  async reconcileConnection(input: unknown) {
    const {id, wirelessAddress, ...request} = ConnectionReconcileInputSchema.parse(input),
      {debug, owner} = this.connectionOwner(id);
    if (!owner || owner.device.platform !== 'android' || !owner.driver.reconcileConnection)
      throw Object.assign(
        new ActionRejectedError(
          'Android reconciliation requires the original live owner; inspect connection.state and retained recovery records'
        ),
        {code: 'RECOVERY_REQUIRED'}
      );
    await this.context.assertCurrentRuntime();
    await this.context.store.event(id, 'android_channel_reconciliation_requested', {
      nativeSessionId: owner.id,
      deviceId: owner.device.id,
      serviceOwner: this.context.operationOwner(),
      ...request
    });
    // A new channel makes all old targets stale. Even a failed attempt must not
    // clear the original unknown input or reopen a failed cleanup queue.
    if (debug) debug.needsObservation = true;
    try {
      const receipt = AndroidChannelReceiptSchema.parse(
        await owner.reconcileConnection(request, wirelessAddress)
      );
      if (
        receipt.status !== 'proved' ||
        !receipt.healthRequestId ||
        !receipt.nativeQuiescent ||
        !receipt.retiredPrevious ||
        receipt.candidateCleanupPending ||
        receipt.requestId !== request.requestId ||
        receipt.expectedGeneration !== request.expectedGeneration ||
        receipt.expectedHelperInstance !== request.expectedHelperInstance ||
        receipt.generation !== request.expectedGeneration + 1
      )
        throw new Error('Android channel recovery receipt does not prove the requested binding');
      await this.context.store.event(id, 'android_channel_reconciled', {nativeSessionId: owner.id, receipt});
      return {
        id,
        nativeSessionId: owner.id,
        deviceId: owner.device.id,
        receipt,
        released: false,
        requiresObservation: true,
        outcomeUnknown: debug?.outcomeUnknown,
        businessOutcome: 'unchanged'
      };
    } catch (error) {
      await this.context.store.event(id, 'android_channel_reconciliation_failed', {
        nativeSessionId: owner.id,
        requestId: request.requestId,
        channel: owner.driver.connectionState?.()
      });
      throw error;
    }
  }

  async handle(method: string, input: unknown = {}): Promise<unknown> {
    switch (method) {
      case 'connection.state':
        return this.connectionState(input);
      case 'connection.reconcile':
        return this.reconcileConnection(input);
      case 'run.history': {
        const session = this.debugSession(z.object({id: z.string()}).strict().parse(input).id);
        if (!session.driver.runHistory)
          throw new UnsupportedDeviceOperation('This platform has no Run diagnostics');
        return session.driver.runHistory();
      }
      case 'debug.start':
        return this.openDebug(input, 'launch');
      case 'debug.screen-text':
        return this.debugScreenText(input);
      case 'debug.snapshot':
        return this.debugSnapshot(input);
      case 'debug.attach':
        return this.openDebug(input, 'attach');
      case 'debug.observe':
        return this.queuedSession(input, () => this.debugObserve(input));
      case 'debug.act': {
        const session = this.debugSession(z.object({sessionId: z.string()}).parse(input).sessionId);
        if (session.inspectorBatch)
          throw inspectorRejected(
            'batch_in_flight',
            'Inspector batch is still settling; additional actions cannot be replayed'
          );
        return this.queuedSession(input, () => this.debugAct(input));
      }
      case 'debug.screen':
        return this.debugScreenOperation(input);
      case 'debug.close':
        return this.closeDebug(z.object({sessionId: z.string()}).parse(input).sessionId);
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
        return this.runRecording(input);
      case 'recording.export': {
        const value = z
            .object({id: z.string().min(1), file: z.string().min(1)})
            .strict()
            .parse(input),
          recording = RecordingSchema.parse(await this.context.store.get('inspector-recordings', value.id));
        await writeFile(path.resolve(value.file), recording.generatedCode, {flag: 'wx', mode: 0o600});
        return {file: path.resolve(value.file), recordingId: recording.id};
      }
      case 'inspector.start':
        return this.inspectorStart(input);
      case 'inspector.observe':
        return this.queuedSession(input, () => this.inspectorObserve(input));
      case 'inspector.act': {
        const session = this.debugSession(z.object({sessionId: z.string()}).parse(input).sessionId);
        if (session.inspectorBatch)
          throw inspectorRejected(
            'batch_in_flight',
            'Inspector batch is still settling; additional commands cannot be replayed'
          );
        return this.queuedSession(input, () => this.inspectorAct(input));
      }
      case 'inspector.batch':
        return this.inspectorBatch(input);
      case 'inspector.close':
        return this.inspectorClose(input);
      default:
        throw new Error('Unknown inspection operation ' + method);
    }
  }

  listSessions() {
    return [...this.debugSessions.values()].map((session) => ({
      id: session.id,
      device: session.device,
      appId: session.appId,
      connection: session.connection,
      startedAt: session.startedAt,
      observationId: session.observation.id,
      run: session.driver.runStatus?.(),
      mode: session.inspector ? 'inspector' : 'debug',
      outcomeUnknown: session.outcomeUnknown,
      pendingBatch: session.inspectorBatch ? this.inspectorBatchState(session.inspectorBatch) : undefined
    }));
  }

  async completeCleanup(id: string) {
    if (this.debugSessions.has(id)) await this.closeDebug(id);
  }

  async closeAll() {
    const errors: unknown[] = [];
    for (const id of [...this.debugSessions.keys()])
      try {
        await this.closeDebug(id);
      } catch (error) {
        errors.push(error);
      }
    if (errors.length) throw new AggregateError(errors, 'Inspection cleanup failed');
  }
}
