export interface ScreenPreviewState {
  sessionId: string;
  streamId: string;
  paused: boolean;
  stopped: boolean;
  source?: string;
  droppedFrames?: number;
  quality?: {
    deliveredFrames: number;
    skippedFrames: number;
    lastSequence?: number;
    sourceDroppedFrames?: number;
  };
  activity?: {
    pendingWork: number;
    requiresObservation: boolean;
    outcomeUnknown: boolean;
    cleanupPending: boolean;
    batch?: {inFlight?: {stage: string}};
    semanticObservationAt: string;
  };
  events?: {
    id: number;
    at: string;
    kind: 'tap' | 'drag';
    point?: {x: number; y: number};
    from?: {x: number; y: number};
    to?: {x: number; y: number};
  }[];
  waiting?: {code: 'FRAME_WAIT_TIMEOUT'; afterSequence: number; timeoutMs: number};
  frame?: {
    sequence: number;
    screenshot: string;
    mimeType: string;
    viewport?: {width: number; height: number};
    [key: string]: unknown;
  };
}

type ScreenRequest = {
  sessionId: string;
  action: 'start' | 'frame' | 'pause' | 'stop';
  streamId?: string;
  afterSequence?: number;
  lastEventId?: number;
  timeoutMs?: number;
};
type PreviewTimer = ReturnType<typeof setTimeout> | number;

type PreviewOptions = {
  request: (input: ScreenRequest) => Promise<ScreenPreviewState>;
  pixels: (state: ScreenPreviewState | undefined) => void;
  error: (message: string) => void;
  halted?: () => void;
  waiting?: (waiting: boolean) => void;
  status?: (state: ScreenPreviewState | undefined) => void;
  schedule?: (callback: () => void, delay: number) => PreviewTimer;
  cancel?: (timer: PreviewTimer) => void;
};

/** One preview owner serializes transitions and frames across React rerenders. */
export class ScreenPreview {
  private sessionId?: string;
  private active = false;
  private generation = 0;
  private tail: Promise<void> = Promise.resolve();
  private timer?: PreviewTimer;
  private streamId?: string;
  private sequence?: number;
  private lastEventId = 0;
  private events: NonNullable<ScreenPreviewState['events']> = [];
  private readonly suspendedSessions = new Set<string>();
  private readonly retiredSessions = new Set<string>();
  private readonly closingSessions = new Map<string, Promise<unknown>>();
  private readonly options: PreviewOptions;
  constructor(options: PreviewOptions) {
    this.options = options;
  }

  configure(sessionId: string | undefined, active: boolean): Promise<void> {
    if (sessionId && this.suspendedSessions.has(sessionId)) return this.tail;
    active = Boolean(sessionId && active);
    if (this.sessionId === sessionId && this.active === active) return this.tail;
    const previous = this.sessionId,
      wasActive = this.active,
      generation = ++this.generation;
    this.sessionId = sessionId;
    this.active = active;
    this.clear();
    return this.enqueue(async () => {
      if (
        previous &&
        !this.suspendedSessions.has(previous) &&
        (previous !== sessionId || (wasActive && !active))
      )
        await this.options.request({sessionId: previous, action: previous === sessionId ? 'pause' : 'stop'});
      if (!this.current(generation) || !active || !sessionId) return;
      await this.start(sessionId, generation);
    }, generation);
  }

  /** Closing owns preview quiescence and backend retirement as one operation. */
  closeSession<T>(sessionId: string, close: () => Promise<T>): Promise<T> {
    const existing = this.closingSessions.get(sessionId);
    if (existing) return existing as Promise<T>;
    if (this.retiredSessions.has(sessionId))
      return Promise.reject(new Error('Inspector session is already closed'));
    const ownsPreview = this.sessionId === sessionId || this.sessionId === undefined;
    this.suspend(sessionId);
    const generation = this.generation;
    if (ownsPreview) this.options.error('');
    const operation = this.tail
      .then(async () => {
        if (this.retiredSessions.has(sessionId)) throw new Error('Inspector session is already closed');
        // The session remains alive while the last frame and native source stop.
        await this.options.request({sessionId, action: 'stop'});
        if (this.retiredSessions.has(sessionId)) throw new Error('Inspector session is already closed');
        const result = await close();
        this.retiredSessions.add(sessionId);
        return result;
      })
      .catch((error) => {
        if (ownsPreview && this.current(generation)) {
          this.options.error(error instanceof Error ? error.message : String(error));
          this.options.halted?.();
        }
        throw error;
      });
    this.closingSessions.set(sessionId, operation);
    this.tail = operation.then(
      () => undefined,
      () => undefined
    );
    const settled = () => {
      if (this.closingSessions.get(sessionId) === operation) this.closingSessions.delete(sessionId);
    };
    void operation.then(settled, settled);
    return operation;
  }

  /** A backend/workspace acknowledgement needs no stop RPC to a removed owner. */
  retireSession(sessionId: string) {
    this.suspend(sessionId);
    this.retiredSessions.add(sessionId);
  }

  private suspend(sessionId: string) {
    this.suspendedSessions.add(sessionId);
    if (this.sessionId === sessionId || this.sessionId === undefined) {
      this.generation++;
      this.sessionId = undefined;
      this.active = false;
      this.clear();
    }
  }

  private current(generation: number) {
    return generation === this.generation;
  }
  private clear() {
    if (this.timer) (this.options.cancel ?? clearTimeout)(this.timer);
    this.timer = undefined;
    this.streamId = undefined;
    this.sequence = undefined;
    this.lastEventId = 0;
    this.events = [];
    this.options.pixels(undefined);
    this.options.status?.(undefined);
    this.options.waiting?.(false);
  }
  private enqueue(operation: () => Promise<void>, generation: number) {
    const task = this.tail.then(operation).catch((error) => {
      if (!this.current(generation)) return;
      this.active = false;
      this.clear();
      const details = (error as {details?: {nextAction?: string}})?.details;
      const guidance =
        details?.nextAction === 'close_session'
          ? '请关闭会话并确认清理后再连接。'
          : '请处理错误后点击“恢复”。';
      this.options.error(`${error instanceof Error ? error.message : String(error)}。${guidance}`);
      this.options.halted?.();
    });
    this.tail = task;
    return task;
  }
  private schedule(generation: number, delay: number, operation: () => Promise<void>) {
    if (!this.current(generation) || !this.active) return;
    this.timer = (this.options.schedule ?? setTimeout)(() => {
      this.timer = undefined;
      if (this.current(generation) && this.active) void this.enqueue(operation, generation);
    }, delay);
  }
  private async start(sessionId: string, generation: number) {
    if (!this.current(generation) || !this.active) return;
    const state = await this.options.request({sessionId, action: 'start'});
    if (!this.accept(state, generation)) return;
    // Starting a source returns metadata. Always request its first frame.
    this.schedule(generation, 0, () => this.frame(sessionId, generation));
  }
  private async frame(sessionId: string, generation: number) {
    if (!this.current(generation) || !this.active) return;
    const state = await this.options.request({
      sessionId,
      action: 'frame',
      streamId: this.streamId,
      afterSequence: this.sequence,
      lastEventId: this.lastEventId,
      timeoutMs: 2500
    });
    if (!this.accept(state, generation)) return;
    this.schedule(generation, state.frame ? 200 : 300, () => this.frame(sessionId, generation));
  }
  private accept(state: ScreenPreviewState, generation: number) {
    if (!this.current(generation) || !this.active) return false;
    if (state.sessionId !== this.sessionId || !state.streamId)
      throw new Error('Preview response belongs to a foreign session or missing stream');
    if (
      state.frame &&
      (!Number.isSafeInteger(state.frame.sequence) ||
        state.frame.sequence < 1 ||
        (this.streamId === state.streamId &&
          this.sequence !== undefined &&
          state.frame.sequence <= this.sequence))
    )
      throw new Error('Preview response has a stale or invalid frame sequence');
    if (state.paused || state.stopped) {
      this.active = false;
      this.clear();
      this.options.halted?.();
      return false;
    }
    if (this.streamId !== state.streamId) {
      this.options.pixels(undefined);
      this.streamId = state.streamId;
      this.sequence = undefined;
      this.events = [];
      this.lastEventId = 0;
    }
    if (state.events?.length) {
      this.lastEventId = state.events.at(-1)!.id;
      this.events.push(...state.events);
    }
    this.events = this.events.filter((event) => Date.now() - Date.parse(event.at) < 1800);
    if (state.frame) {
      this.sequence = state.frame.sequence;
      this.options.pixels({...state, events: [...this.events]});
    }
    this.options.status?.(state);
    this.options.waiting?.(Boolean(state.waiting));
    this.options.error('');
    return true;
  }
}

/** The preview owns pixels; Inspector state only retains semantics and code. */
export function withoutInspectorPixels<T extends {observation?: {screenshot?: string}}>(state: T): T {
  if (!state.observation) return state;
  const {screenshot: _, ...observation} = state.observation;
  return {...state, observation} as T;
}
