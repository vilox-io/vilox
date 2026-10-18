import type {ScreenTextProvider, ScreenTextConfig} from '@vilox/device/integration';
import {DebugScreenTextInputSchema, DebugSnapshotInputSchema} from '../../screen-text-input.js';
import {
  screenTextCapture,
  validateScreenTextResult,
  readScreenTextConditions,
  observeSession,
  observationSessionSummary,
  ExecutionBudget
} from '@vilox/wright';
import type {Observation} from '@vilox/wright';
import {id} from '../../store.js';
import {ActionRejectedError} from '@vilox/device/integration';
import type {ServiceContext} from '../context.js';
import type {DebugSession, InspectorExecution} from './types.js';
import type {DebugSessions} from './sessions.js';
import {publicObservation} from './state.js';

export class DebugObservations {
  constructor(
    private readonly context: Pick<ServiceContext, 'activeOperations' | 'assertCurrentRuntime' | 'screenTextProviderFactory' | 'store'>,
    private readonly sessions: Pick<DebugSessions, 'debugSession' | 'readDebugObservation'>
  ) {}

  private assertDebugObservationAllowed(session: DebugSession) {
    if (session.screen?.paused)
      throw new ActionRejectedError('Screen text is paused with the private device preview');
    if (session.inspectorBatch && !session.inspectorBatch.complete)
      throw new ActionRejectedError('Inspector batch is still in flight');
    if (session.screenTextCleanupPending)
      throw new ActionRejectedError(
        'Host OCR cleanup is unconfirmed; close this session before recognition or input'
      );
  }

  private async readDebugText(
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
        (await this.sessions.readDebugObservation(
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
      session = this.sessions.debugSession(value.sessionId);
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
            this.sessions.readDebugObservation(session.driver, {request}, session.id, execution, false),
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
      session = this.sessions.debugSession(value.sessionId);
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
          observation: publicObservation(last.observation),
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
}
