import {
  ActionSchema,
  inspectObservation,
  renderInspectorTest,
  type Observation,
  assessObservationHealth
} from '@vilox/wright';
import {z} from 'zod';
import {ActionRejectedError} from '@vilox/device/integration';
import type {DebugSession, DebugScreen, InspectorBatchProgress} from './types.js';

export function inspectorRejected(reason: string, message: string) {
  return Object.assign(new ActionRejectedError(message), {code: reason});
}

export function debugObservationError(observation: Observation) {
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

export function publicObservation(observation: Observation) {
  return {
    ...observation,
    screenshot: observation.screenshot,
    tree: observation.tree,
    elementCount: observation.elements.length,
    health: assessObservationHealth(observation)
  };
}

export function inspectorBatchState(progress: InspectorBatchProgress) {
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

export function inspectorState(session: DebugSession) {
  if (!session.inspector) throw new Error('Session is not an Inspector session');
  return {
    sessionId: session.id,
    device: session.device,
    appId: session.appId,
    startedAt: session.startedAt,
    observation: publicObservation(session.observation),
    candidates: inspectObservation(session.observation),
    recordingId: session.id,
    title: session.inspector.title,
    generatedCode: renderInspectorTest(session.inspector.title, session.inspector.lines),
    recordedSteps: session.inspector.lines.length,
    requiresObservation: session.needsObservation,
    observationError: session.observationError,
    outcomeUnknown: session.outcomeUnknown,
    pendingBatch: session.inspectorBatch?.inFlight
      ? inspectorBatchState(session.inspectorBatch)
      : undefined
  };
}

export function noteScreenAction(session: DebugSession, action: z.infer<typeof ActionSchema>, observation: Observation) {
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
