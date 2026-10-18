import {
  ObservationRequestSchema,
  type ObservationOptions,
  UnsupportedDeviceOperation,
  diffObservation,
  ActionRejectedError,
  ObservationUnavailableError,
  DeviceSession,
  type Driver
} from '@vilox/device/integration';
import {
  UnknownActionOutcomeError,
  ActionSchema,
  type Observation,
  modelObservation,
  assessObservationHealth
} from '@vilox/wright';
import {id} from '../../store.js';
import {z} from 'zod';
import type {ServiceContext} from '../context.js';
import type {DebugSession, InspectorExecution} from './types.js';
import type {InspectorRecordings} from './recordings.js';
import {publicObservation, debugObservationError, inspectorBatchState, noteScreenAction} from './state.js';

export class DebugSessions {
  private readonly debugSessions = new Map<string, DebugSession>();
  private readonly debugClosings = new Map<string, Promise<unknown>>();

  has(id: string) {
    return this.debugSessions.has(id);
  }

  values() {
    return this.debugSessions.values();
  }

  constructor(
    private readonly context: Pick<ServiceContext, 'assertCurrentRuntime' | 'cleanupSessions' | 'deviceAllocator' | 'operationOwner' | 'store'>,
    private readonly recordings: Pick<InspectorRecordings, 'persistRecording'>
  ) {}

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
        observation: publicObservation(observation),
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
      return {sessionId: session.id, observation: publicObservation(observation), ...satisfaction};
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
    noteScreenAction(session, value.action, before);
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
          observation: publicObservation(observation),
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
        observation: publicObservation(observation),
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
        observation: publicObservation(session.observation),
        requiresObservation: true,
        observationError: session.observationError
      };
    }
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

  private async finishDebug(sessionId: string) {
    const session = this.debugSession(sessionId);
    const receipt = {
      sessionId,
      nativeSessionId: session.owner.id,
      closed: true,
      cleanup: {status: 'clean', proof: 'device_session_close_completed'}
    };
    try {
      await session.owner.close();
      if (session.inspector) await this.recordings.persistRecording(session, true);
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
      pendingBatch: session.inspectorBatch ? inspectorBatchState(session.inspectorBatch) : undefined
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
