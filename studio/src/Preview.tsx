import { useEffect, useLayoutEffect, useRef, useState, type MutableRefObject, type PointerEvent } from "react";
import { Image, MonitorOff, RotateCw } from "lucide-react";
import { canvasPoint } from "./geometry";
import { openDeviceScreen } from "./features/device/contracts";
import { canvasToPngBlob } from "./screenshot-actions";
import { Skeleton, StatusDot, type StatusTone } from "./ui";
import "./styles/inspector.css";

type ScreenMode = "h264" | "screenshots";

export type PreviewSize = { width: number; height: number; ready: boolean };

type InputSize = { inputWidth: number; inputHeight: number };
type H264Packet = InputSize & {
  codec: "h264";
  width: number;
  height: number;
  pts: string;
  session?: boolean;
  config?: boolean;
  key?: boolean;
};
type ScreenHeader = H264Packet | (InputSize & { codec: "jpeg" });

function sameOriginSocket(path: string) {
  const scheme = window.location.protocol === "https:" ? "wss:" : "ws:";
  return scheme + "//" + window.location.host + path;
}

type nalUnit = { type: number; body: Uint8Array };

function nalUnits(data: Uint8Array): nalUnit[] {
  const units: nalUnit[] = [];
  let index = 0;
  const starts: number[] = [];
  while (index + 3 < data.length) {
    if (data[index] === 0 && data[index + 1] === 0 && data[index + 2] === 1) {
      starts.push(index);
      index += 3;
    } else if (
      index + 4 < data.length && data[index] === 0 && data[index + 1] === 0 &&
      data[index + 2] === 0 && data[index + 3] === 1
    ) {
      starts.push(index);
      index += 4;
    } else {
      index += 1;
    }
  }
  for (let position = 0; position < starts.length; position++) {
    const start = starts[position];
    const prefix = data[start + 2] === 1 ? 3 : 4;
    const end = position + 1 < starts.length ? starts[position + 1] : data.length;
    const body = data.subarray(start + prefix, end);
    if (body.length) units.push({ type: body[0] & 0x1f, body });
  }
  return units;
}

function sameH264Geometry(a: H264Packet, b: H264Packet) {
  return a.width === b.width && a.height === b.height &&
    a.inputWidth === b.inputWidth && a.inputHeight === b.inputHeight;
}

function bytesEqual(a: Uint8Array | undefined, b: Uint8Array | undefined) {
  if (a === b) return true;
  if (!a || !b || a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

// Build an ISO/IEC 14496-15 avcC configuration record so WebCodecs VideoDecoder
// works across both Chromium and Safari / Apple VideoToolbox.
function buildAvcC(sps: Uint8Array, pps: Uint8Array) {
  if (sps.length < 4 || pps.length === 0) return null;
  const profile = [sps[1], sps[2], sps[3]]
    .map(value => value.toString(16).padStart(2, "0")).join("");
  const description = new Uint8Array(11 + sps.length + pps.length);
  let offset = 0;
  description[offset++] = 1; // configurationVersion
  description[offset++] = sps[1];
  description[offset++] = sps[2];
  description[offset++] = sps[3];
  description[offset++] = 0xff; // 6 reserved bits + 4-byte NALU length size
  description[offset++] = 0xe1; // 3 reserved bits + 1 SPS
  description[offset++] = (sps.length >> 8) & 0xff;
  description[offset++] = sps.length & 0xff;
  description.set(sps, offset);
  offset += sps.length;
  description[offset++] = 1; // 1 PPS
  description[offset++] = (pps.length >> 8) & 0xff;
  description[offset++] = pps.length & 0xff;
  description.set(pps, offset);
  return { codec: "avc1." + profile, description };
}

function packAvcc(units: nalUnit[]) {
  const vcl = units.filter(unit => unit.type !== 7 && unit.type !== 8);
  if (!vcl.length) return null;
  let total = 0;
  for (const unit of vcl) total += 4 + unit.body.byteLength;
  const out = new Uint8Array(total);
  const view = new DataView(out.buffer);
  let offset = 0;
  for (const unit of vcl) {
    view.setUint32(offset, unit.body.byteLength, false);
    offset += 4;
    out.set(unit.body, offset);
    offset += unit.body.byteLength;
  }
  return out;
}

const MAX_DECODE_QUEUE_SIZE = 16;
const BACKGROUND_PAUSE_DELAY_MS = 60_000;

// Pick a bucketed long-edge budget matching the rendered preview box so
// JPEG streams do not encode or decode pixels the stage cannot display.
function preferredPreviewMaxSide(container: HTMLElement | null): number {
  if (!container) return 960;
  const rect = container.getBoundingClientRect();
  const longest = Math.max(rect.width, rect.height);
  if (!Number.isFinite(longest) || longest <= 0) return 960;
  const dpr = Math.min(window.devicePixelRatio || 1, 2);
  const pixels = longest * dpr;
  if (pixels <= 720) return 720;
  if (pixels <= 960) return 960;
  return 1280;
}

// Converts Annex-B NAL units into AVCC (avcC description + 4-byte length prefixes).
// A session/geometry/parameter-set change replaces the decode chain and invalidates
// pending output from the previous chain.
class H264Decoder {
  private decoder?: VideoDecoder;
  private configHeader?: H264Packet;
  private sps?: Uint8Array;
  private pps?: Uint8Array;
  private avcc?: { codec: string; description: Uint8Array };

  constructor(
    private readonly onFrame: (frame: VideoFrame, header: H264Packet) => void,
    private readonly invalidate: () => void,
  ) {}

  private absorbParameterSets(units: nalUnit[]) {
    let changed = false;
    for (const unit of units) {
      if (unit.type === 7 && unit.body.length >= 4 && !bytesEqual(this.sps, unit.body)) {
        this.sps = new Uint8Array(unit.body);
        changed = true;
      } else if (unit.type === 8 && !bytesEqual(this.pps, unit.body)) {
        this.pps = new Uint8Array(unit.body);
        changed = true;
      }
    }
    if (changed && this.sps && this.pps) {
      this.avcc = buildAvcC(this.sps, this.pps) ?? undefined;
    }
    return changed;
  }

  push(header: H264Packet, data: Uint8Array) {
    if (header.session) {
      this.close();
      return;
    }
    const units = nalUnits(data);
    if (header.config) {
      if (this.configHeader && !sameH264Geometry(this.configHeader, header)) {
        this.close();
      }
      this.absorbParameterSets(units);
      this.configHeader = header;
      this.reset();
      return;
    }

    if (!this.configHeader || !sameH264Geometry(this.configHeader, header)) {
      this.close();
      return;
    }
    if (this.absorbParameterSets(units)) {
      this.reset();
    }
    if (!this.avcc) return;
    const size = this.configHeader;

    if (this.decoder) {
      if (!header.key && this.decoder.decodeQueueSize > MAX_DECODE_QUEUE_SIZE) {
        this.reset();
        return;
      }
    } else {
      if (!header.key) return;
      const decoder = new VideoDecoder({
        output: frame => {
          if (this.decoder === decoder) this.onFrame(frame, size);
          else frame.close();
        },
        error: () => {
          if (this.decoder === decoder) this.reset();
        },
      });
      this.decoder = decoder;
      decoder.configure({
        codec: this.avcc.codec,
        description: this.avcc.description,
        optimizeForLatency: true,
      });
    }

    const payload = packAvcc(units);
    if (!payload) return;
    try {
      this.decoder.decode(new EncodedVideoChunk({
        type: header.key ? "key" : "delta",
        timestamp: Number(header.pts),
        data: payload,
      }));
    } catch {
      this.reset();
    }
  }

  private reset() {
    if (this.decoder && this.decoder.state !== "closed") this.decoder.close();
    this.decoder = undefined;
    this.invalidate();
  }

  close() {
    this.configHeader = undefined;
    this.sps = undefined;
    this.pps = undefined;
    this.avcc = undefined;
    this.reset();
  }
}

type DisconnectInfo = {
  status: string;
  title: string;
  detail?: string;
  canFallbackToScreenshots: boolean;
};

function localizePreviewError(raw: string): DisconnectInfo {
  const code = raw.trim();
  if (code.startsWith("IOS_PREVIEW_CAMERA_PERMISSION_REQUIRED")) {
    return {
      status: "未授予相机权限",
      title: "需要 macOS 相机权限",
      detail: "授权后可使用 USB 高帧率视频流，也可先切到兼容截图模式。",
      canFallbackToScreenshots: true,
    };
  }
  if (code.startsWith("IOS_PREVIEW_DEVICE_AMBIGUOUS")) {
    return {
      status: "USB 视频流匹配冲突",
      title: "检测到同名 iOS 设备",
      detail: "请修改其中一台设备名称，或先使用兼容截图模式。",
      canFallbackToScreenshots: true,
    };
  }
  if (code.startsWith("IOS_PREVIEW_")) {
    return {
      status: "USB 视频流连接失败",
      title: "USB 视频流暂不可用",
      detail: "可尝试重新连接，或切换兼容截图模式。",
      canFallbackToScreenshots: true,
    };
  }
  return {
    status: code ? "画面已断开：" + code : "画面已断开",
    title: "画面已断开",
    detail: code || undefined,
    canFallbackToScreenshots: false,
  };
}

export function Preview({
  workspace,
  deviceId,
  onStatus,
  onGeometry,
  onAction,
  captureRef,
}: {
  workspace: string;
  deviceId: string;
  onStatus?: (status: string, tone: StatusTone) => void;
  onGeometry: (size: PreviewSize | undefined) => void;
  onAction?: (action: Record<string, unknown>) => void;
  captureRef?: MutableRefObject<(() => Promise<Blob | null>) | undefined>;
}) {
  const [status, setStatus] = useState("正在连接画面...");
  const [resolution, setResolution] = useState("");
  const [disconnected, setDisconnected] = useState<DisconnectInfo | null>(null);
  const [modeOverride, setModeOverride] = useState<ScreenMode | undefined>(undefined);
  const [attempt, setAttempt] = useState(0);
  const [backgroundPaused, setBackgroundPaused] = useState(false);
  const containerRef = useRef<HTMLDivElement>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const tone: StatusTone = /失败|不可用|断开|不支持|拒绝|权限|冲突/.test(status)
    ? "err"
    : /正在|连接|暂停/.test(status)
      ? "info"
      : "ok";

  useEffect(() => {
    setModeOverride(undefined);
  }, [deviceId]);

  useEffect(() => {
    let timer: number | undefined;
    const syncVisibility = () => {
      if (timer !== undefined) {
        window.clearTimeout(timer);
        timer = undefined;
      }
      if (!document.hidden) {
        setBackgroundPaused(false);
        return;
      }
      // Keep the stream alive across brief tab/window switches; only release
      // capture when the tab stays continuously in the background.
      timer = window.setTimeout(() => {
        timer = undefined;
        if (document.hidden) setBackgroundPaused(true);
      }, BACKGROUND_PAUSE_DELAY_MS);
    };
    syncVisibility();
    document.addEventListener("visibilitychange", syncVisibility);
    return () => {
      if (timer !== undefined) window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", syncVisibility);
    };
  }, []);

  useEffect(() => {
    onStatus?.(status, tone);
  }, [status, tone, onStatus]);

  useEffect(() => {
    if (!captureRef) return;
    captureRef.current = async () => {
      const canvas = canvasRef.current;
      if (!canvas || !canvas.width || !canvas.height) return null;
      return await canvasToPngBlob(canvas);
    };
    return () => {
      captureRef.current = undefined;
    };
  }, [captureRef]);

  const input = useRef<InputSize | undefined>(undefined);
  const gesture = useRef<{
    pointerId: number;
    startX: number;
    startY: number;
    startedAt: number;
    point: { x: number; y: number };
  } | undefined>(undefined);

  function cancelGesture() {
    gesture.current = undefined;
  }

  function pointFromEvent(event: PointerEvent<HTMLDivElement>) {
    const canvas = canvasRef.current;
    const size = input.current;
    if (!canvas || !size) return null;
    return canvasPoint(event.clientX, event.clientY, canvas.getBoundingClientRect(),
      [canvas.width, canvas.height], [size.inputWidth, size.inputHeight]);
  }

  function pointerDown(event: PointerEvent<HTMLDivElement>) {
    if (event.button !== 0 || !event.isPrimary) return;
    const point = pointFromEvent(event);
    if (!point) return;
    event.preventDefault();
    event.currentTarget.setPointerCapture(event.pointerId);
    gesture.current = {
      pointerId: event.pointerId,
      startX: event.clientX,
      startY: event.clientY,
      startedAt: performance.now(),
      point,
    };
  }

  function pointerUp(event: PointerEvent<HTMLDivElement>) {
    const active = gesture.current;
    if (!active || active.pointerId !== event.pointerId) return;
    cancelGesture();
    event.preventDefault();
    const end = pointFromEvent(event);
    if (!end) return;
    const distance = Math.hypot(event.clientX - active.startX, event.clientY - active.startY);
    if (distance < 8) {
      const action = performance.now() - active.startedAt >= 550 ? "longPress" : "tap";
      onAction?.({ action, ...active.point });
    } else {
      onAction?.({ action: "swipe", ...active.point, to: `${end.x},${end.y}` });
    }
  }

  useLayoutEffect(() => {
    if (!onAction) cancelGesture();
  }, [onAction]);

  useLayoutEffect(() => {
    if (backgroundPaused) {
      setStatus("标签页在后台，已暂停画面");
      setDisconnected(null);
      input.current = undefined;
      cancelGesture();
      onGeometry(undefined);
      return;
    }

    let disposed = false;
    let socket: WebSocket | undefined;
    let decoder: H264Decoder | undefined;
    let mode: ScreenMode | "" = "";
    let jpegBusy = false;
    let jpegSize: InputSize | undefined;
    let pendingJPEG: { size: InputSize; data: Blob } | undefined;
    let pendingFrame: { frame: VideoFrame; size: H264Packet } | undefined;
    let rafId: number | undefined;

    setStatus("正在连接画面...");
    setResolution("");
    setDisconnected(null);

    function dropPendingFrame() {
      if (rafId !== undefined) {
        window.cancelAnimationFrame(rafId);
        rafId = undefined;
      }
      if (pendingFrame) {
        pendingFrame.frame.close();
        pendingFrame = undefined;
      }
    }

    function invalidate() {
      dropPendingFrame();
      const canvas = canvasRef.current;
      if (input.current && canvas) {
        onGeometry({ width: canvas.width, height: canvas.height, ready: false });
      }
      input.current = undefined;
      cancelGesture();
    }

    function draw(image: CanvasImageSource, width: number, height: number, size: InputSize) {
      const canvas = canvasRef.current;
      const context = canvas?.getContext("2d", { alpha: false });
      if (disposed || !canvas || !context) return;
      const resized = canvas.width !== width || canvas.height !== height;
      if (resized) {
        canvas.width = width;
        canvas.height = height;
      }
      context.drawImage(image, 0, 0);
      if (resized || input.current !== size) {
        cancelGesture();
        input.current = size;
        const ready = Number.isSafeInteger(size.inputWidth) && size.inputWidth > 0 &&
          Number.isSafeInteger(size.inputHeight) && size.inputHeight > 0 &&
          Math.sign(width - height) === Math.sign(size.inputWidth - size.inputHeight);
        onGeometry({ width, height, ready });
        setResolution(width + " × " + height);
        setStatus("实时画面");
      }
    }

    function scheduleVideoFrame(frame: VideoFrame, size: H264Packet) {
      if (disposed) {
        frame.close();
        return;
      }
      if (frame.displayWidth !== size.width || frame.displayHeight !== size.height) {
        frame.close();
        invalidate();
        return;
      }
      if (pendingFrame) pendingFrame.frame.close();
      pendingFrame = { frame, size };
      if (rafId !== undefined) return;
      rafId = window.requestAnimationFrame(() => {
        rafId = undefined;
        const next = pendingFrame;
        pendingFrame = undefined;
        if (!next) return;
        try {
          if (!disposed) {
            draw(next.frame, next.frame.displayWidth, next.frame.displayHeight, next.size);
          }
        } finally {
          next.frame.close();
        }
      });
    }

    async function pumpJPEG() {
      if (jpegBusy) return;
      jpegBusy = true;
      while (pendingJPEG && !disposed) {
        const { size, data } = pendingJPEG;
        pendingJPEG = undefined;
        try {
          const bitmap = await createImageBitmap(data);
          if (size === jpegSize) draw(bitmap, bitmap.width, bitmap.height, size);
          bitmap.close();
        } catch {
          if (size === jpegSize) invalidate();
        }
      }
      jpegBusy = false;
    }

    function receive(buffer: ArrayBuffer) {
      const length = new DataView(buffer).getUint32(0);
      const head = new Uint8Array(buffer, 4, length);
      const header: ScreenHeader = JSON.parse(new TextDecoder().decode(head));
      const body = new Uint8Array(buffer, 4 + length);
      if (mode === "h264" && header.codec === "h264") {
        decoder?.push(header, body);
      } else if (mode === "screenshots" && header.codec === "jpeg") {
        // Identity invalidates an in-flight decode even across A → B → A.
        if (!jpegSize || jpegSize.inputWidth !== header.inputWidth ||
            jpegSize.inputHeight !== header.inputHeight) {
          invalidate();
          jpegSize = header;
        }
        pendingJPEG = { size: jpegSize, data: new Blob([body], { type: "image/jpeg" }) };
        void pumpJPEG();
      } else {
        disconnect("画面格式不支持");
      }
    }

    function dispose() {
      disposed = true;
      pendingJPEG = undefined;
      jpegSize = undefined;
      dropPendingFrame();
      if (decoder) decoder.close();
      else invalidate();
      socket?.close();
    }

    function disconnect(info: string | DisconnectInfo = "画面已断开") {
      if (disposed) return;
      dispose();
      const next: DisconnectInfo = typeof info === "string"
        ? { status: info, title: info, canFallbackToScreenshots: false }
        : info;
      setStatus(next.status);
      setDisconnected({
        ...next,
        canFallbackToScreenshots: next.canFallbackToScreenshots && modeOverride !== "screenshots",
      });
    }

    const maxSide = preferredPreviewMaxSide(containerRef.current);
    void openDeviceScreen(workspace, deviceId, {
      maxSide,
      ...(modeOverride ? { mode: modeOverride } : {}),
    })
      .then(ticket => {
        if (disposed) return;
        const target = ticket.url.startsWith("/") ? sameOriginSocket(ticket.url) : ticket.url;
        socket = new WebSocket(target);
        socket.binaryType = "arraybuffer";
        socket.onmessage = event => {
          if (disposed) return;
          try {
            if (typeof event.data !== "string") {
              receive(event.data);
              return;
            }
            const message = JSON.parse(event.data);
            if (message.kind === "error") {
              disconnect(localizePreviewError(String(message.error ?? "")));
            } else if (message.kind === "mode") {
              mode = message.mode;
              if (mode === "h264") {
                if (typeof VideoDecoder === "undefined") {
                  const supportsScreenshots = deviceId.startsWith("ios:") || deviceId.startsWith("harmony:");
                  disconnect({
                    status: "当前环境不支持硬解码",
                    title: "当前浏览器不支持硬件解码",
                    detail: supportsScreenshots
                      ? "请使用桌面浏览器，或先切换兼容截图模式。"
                      : "请使用支持 WebCodecs 的桌面浏览器查看画面。",
                    canFallbackToScreenshots: supportsScreenshots,
                  });
                  return;
                }
                decoder = new H264Decoder(scheduleVideoFrame, invalidate);
              }
            }
          } catch {
            disconnect("画面数据无效");
          }
        };
        socket.onerror = socket.onclose = () => disconnect();
      })
      .catch(reason => disconnect(reason instanceof Error ? reason.message : "设备画面暂不可用"));

    return () => {
      dispose();
      onGeometry(undefined);
    };
  }, [workspace, deviceId, attempt, backgroundPaused, modeOverride, onGeometry]);

  return (
    <div className="live-preview" data-testid="device-live-preview" ref={containerRef}>
      <canvas className="preview-media" ref={canvasRef} />
      {onAction && !disconnected && (
        <div
          className="device-touch-surface"
          tabIndex={0}
          aria-label="设备操作画面,点击、滑动或长按"
          onPointerDown={pointerDown}
          onPointerUp={pointerUp}
          onPointerCancel={cancelGesture}
          onLostPointerCapture={cancelGesture}
        />
      )}
      {disconnected ? (
        <div className="device-live-reconnect">
          <div className="device-live-reconnect-card">
            <div className="device-live-reconnect-icon" aria-hidden="true">
              <MonitorOff size={20} strokeWidth={1.75} />
            </div>
            <strong>{disconnected.title}</strong>
            {disconnected.detail && (
              <p className="device-live-reconnect-detail">{disconnected.detail}</p>
            )}
            <div className="device-live-reconnect-actions">
              {disconnected.canFallbackToScreenshots && (
                <button
                  type="button"
                  className="device-live-action device-live-action--primary"
                  onClick={() => {
                    setModeOverride("screenshots");
                    setAttempt(value => value + 1);
                  }}
                >
                  <Image size={13} strokeWidth={1.75} />
                  改用兼容截图模式
                </button>
              )}
              <button
                type="button"
                className={
                  disconnected.canFallbackToScreenshots
                    ? "device-live-action"
                    : "device-live-action device-live-action--primary"
                }
                onClick={() => {
                  setModeOverride(undefined);
                  setAttempt(value => value + 1);
                }}
              >
                <RotateCw size={13} strokeWidth={1.75} />
                重新连接
              </button>
            </div>
          </div>
        </div>
      ) : !resolution ? (
        <Skeleton lines={4} />
      ) : null}
      {resolution && !disconnected && (
        <div className="live-preview-caption">
          <StatusDot tone={tone} label={status} />
          <span className="live-preview-meta">{resolution}</span>
        </div>
      )}
    </div>
  );
}
