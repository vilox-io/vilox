import {id} from '../../store.js';
import {z} from 'zod';
import {
  ActionRejectedError,
  FrameWaitTimeoutError,
  type DeviceFrameSource,
  type DeviceFrame
} from '@vilox/device/integration';
import type {ServiceContext} from '../context.js';
import type {DebugSession, DebugScreen} from './types.js';
import type {DebugSessions} from './sessions.js';
import {inspectorBatchState} from './state.js';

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

export class DebugPreview {
  constructor(
    private readonly context: Pick<ServiceContext, 'store'>,
    private readonly sessions: Pick<DebugSessions, 'debugSession'>
  ) {}

  private debugScreenState(session: DebugSession, screen: DebugScreen, lastEventId = 0) {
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
        batch: session.inspectorBatch ? inspectorBatchState(session.inspectorBatch) : undefined,
        semanticObservationAt: session.observation.at
      },
      events: screen.events.filter((event) => event.id > lastEventId)
    };
  }

  private async screenOperation<T>(screen: DebugScreen, operation: () => Promise<T>): Promise<T> {
    const pending = screen.tail.then(operation, operation);
    screen.tail = pending.then(
      () => undefined,
      () => undefined
    );
    return pending;
  }

  private debugScreen(session: DebugSession) {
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

  private clearScreenLease(screen: DebugScreen) {
    clearTimeout(screen.leaseTimer);
    screen.leaseTimer = undefined;
  }

  private armScreenLease(session: DebugSession, screen: DebugScreen) {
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

  private screenFailure(error: unknown, screen: DebugScreen, source?: DeviceFrameSource, cleanup?: unknown) {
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

  private async openDebugScreen(session: DebugSession, screen: DebugScreen) {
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
      session = this.sessions.debugSession(value.sessionId),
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
}
