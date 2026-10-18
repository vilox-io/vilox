import {ObservationRequestSchema, targetRect} from '@vilox/device/integration';
import {
  InspectorCommandSchema,
  InspectorProgramStepSchema,
  locateObservation,
  compileInspectorCommand,
  inspectObservation,
  type InspectorCommand,
  type LocatorExpression,
  type Observation
} from '@vilox/wright';
import {id} from '../../store.js';
import {z} from 'zod';
import type {ServiceContext} from '../context.js';
import {RecordingSchema} from '../contracts.js';
import type {InspectorBatchProgress, InspectorExecution} from './types.js';
import type {DebugSessions} from './sessions.js';
import type {InspectorRecordings} from './recordings.js';
import {inspectorState, inspectorBatchState, inspectorRejected} from './state.js';

export class InspectorCommands {
  constructor(
    private readonly context: Pick<ServiceContext, 'pending' | 'store'>,
    private readonly sessions: Pick<DebugSessions, 'openDebug' | 'debugSession' | 'debugObserve' | 'debugAct' | 'closeDebug'>,
    private readonly recordings: Pick<InspectorRecordings, 'persistRecording'>
  ) {}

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
    const started = await this.sessions.openDebug(
      {deviceId: value.deviceId, appId: value.appId, restartApp: value.restartApp},
      'launch'
    );
    const session = this.sessions.debugSession((started as {sessionId: string}).sessionId);
    session.inspector = {title: value.title, lines: []};
    await this.recordings.persistRecording(session);
    await this.context.store.event(session.id, 'inspector_started', {title: value.title});
    return inspectorState(session);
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
    await this.sessions.debugObserve(value);
    const session = this.sessions.debugSession(value.sessionId);
    await this.recordings.persistRecording(session);
    return inspectorState(session);
  }

  async inspectorAct(input: unknown, selectorIntent?: LocatorExpression, execution?: InspectorExecution) {
    const value = z
      .object({sessionId: z.string().min(1), command: InspectorCommandSchema})
      .strict()
      .parse(input);
    const session = this.sessions.debugSession(value.sessionId);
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
    await this.sessions.debugObserve(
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
        await this.sessions.debugAct({sessionId: session.id, action: compiled.action}, execution);
      else execution?.settled();
    }
    execution?.stage('recording');
    session.inspector.lines.push(compiled.code);
    try {
      await this.recordings.persistRecording(session);
    } catch (error) {
      session.needsObservation = true;
      throw error;
    }
    await this.context.store.event(session.id, 'inspector_step_recorded', {
      kind: compiled.kind,
      code: compiled.code,
      observationId: session.observation.id
    });
    return inspectorState(session);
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
      session = this.sessions.debugSession(value.sessionId);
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
    const snapshot = () => ({...inspectorState(session), batch: inspectorBatchState(progress)});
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
          inspectorBatchState(progress)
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

  async inspectorClose(input: unknown) {
    const value = z
        .object({sessionId: z.string().min(1)})
        .strict()
        .parse(input),
      session = this.sessions.debugSession(value.sessionId);
    // Persist the user artifact independently of the device session. A failed
    // close retains both the recording and the retryable live owner.
    await this.recordings.persistRecording(session);
    await this.sessions.closeDebug(session.id);
    const recording = RecordingSchema.parse(await this.context.store.get('inspector-recordings', session.id));
    return {...inspectorState(session), recording, closed: true};
  }
}
