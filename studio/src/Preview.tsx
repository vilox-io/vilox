import { useEffect, useLayoutEffect, useRef, useState, type MutableRefObject, type PointerEvent } from "react";
import { Monitor, RotateCw } from "lucide-react";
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

function nalUnits(data: Uint8Array) {
  const units: { type: number; body: Uint8Array }[] = [];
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

// Annex B needs SPS/PPS in the first key chunk. A configuration replaces
// the entire decode chain, including any output still pending on the old one.
class H264Decoder {
  private decoder?: VideoDecoder;
  private config?: { header: H264Packet; bytes: Uint8Array; codec: string };

  constructor(
    private readonly paint: (frame: VideoFrame, header: H264Packet) => void,
    private readonly invalidate: () => void,
  ) {}

  push(header: H264Packet, data: Uint8Array) {
    if (header.config || header.session) {
      this.close();
      if (header.session) return;
      const units = nalUnits(data);
      const sps = units.find(unit => unit.type === 7)?.body;
      if (!sps || sps.length < 4 || !units.some(unit => unit.type === 8)) return;
      const profile = [sps[1], sps[2], sps[3]]
        .map(value => value.toString(16).padStart(2, "0")).join("");
      this.config = { header, bytes: data, codec: "avc1." + profile };
      return;
    }

    if (!this.config) return;
    const { header: size, bytes, codec } = this.config;
    if (size.width !== header.width || size.height !== header.height ||
        size.inputWidth !== header.inputWidth || size.inputHeight !== header.inputHeight) {
      this.close();
      return;
    }
    if (!this.decoder) {
      if (!header.key) return;
      const decoder = new VideoDecoder({
        output: frame => {
          try {
            if (this.decoder === decoder) this.paint(frame, size);
          } finally {
            frame.close();
          }
        },
        error: () => {
          if (this.decoder === decoder) this.reset();
        },
      });
      this.decoder = decoder;
      decoder.configure({ codec, optimizeForLatency: true });
      const key = new Uint8Array(bytes.length + data.length);
      key.set(bytes);
      key.set(data, bytes.length);
      data = key;
    }
    this.decoder.decode(new EncodedVideoChunk({
      type: header.key ? "key" : "delta",
      timestamp: Number(header.pts),
      data,
    }));
  }

  private reset() {
    if (this.decoder && this.decoder.state !== "closed") this.decoder.close();
    this.decoder = undefined;
    this.invalidate();
  }

  close() {
    this.config = undefined;
    this.reset();
  }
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
  const [disconnected, setDisconnected] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const tone: StatusTone = /失败|不可用|断开|不支持|拒绝/.test(status)
    ? "err"
    : /正在|连接/.test(status)
      ? "info"
      : "ok";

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
    let disposed = false;
    let socket: WebSocket | undefined;
    let decoder: H264Decoder | undefined;
    let mode: ScreenMode | "" = "";
    let jpegBusy = false;
    let jpegSize: InputSize | undefined;
    let pendingJPEG: { size: InputSize; data: Blob } | undefined;

    setStatus("正在连接画面...");
    setResolution("");
    setDisconnected(false);

    function invalidate() {
      const canvas = canvasRef.current;
      if (input.current && canvas) {
        onGeometry({ width: canvas.width, height: canvas.height, ready: false });
      }
      input.current = undefined;
      cancelGesture();
    }

    function draw(image: CanvasImageSource, width: number, height: number, size: InputSize) {
      const canvas = canvasRef.current;
      const context = canvas?.getContext("2d");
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
      if (decoder) decoder.close();
      else invalidate();
      socket?.close();
    }

    function disconnect(message = "画面已断开") {
      if (disposed) return;
      dispose();
      setStatus(message);
      setDisconnected(true);
    }

    void openDeviceScreen(workspace, deviceId)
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
              disconnect("画面已断开：" + (message.error ?? "未知原因"));
            } else if (message.kind === "mode") {
              mode = message.mode;
              if (mode === "h264") {
                if (typeof VideoDecoder === "undefined") {
                  disconnect("当前环境不支持硬解码,请使用桌面应用。");
                  return;
                }
                decoder = new H264Decoder((frame, size) => {
                  if (frame.displayWidth !== size.width || frame.displayHeight !== size.height) {
                    invalidate();
                    return;
                  }
                  draw(frame, frame.displayWidth, frame.displayHeight, size);
                }, invalidate);
              }
            }
          } catch {
            disconnect("画面数据无效");
          }
        };
        socket.onerror = socket.onclose = () => disconnect();
      })
      .catch(reason => disconnect(reason instanceof Error ? reason.message : "设备画面暂不可用。"));

    return () => {
      dispose();
      onGeometry(undefined);
    };
  }, [workspace, deviceId, attempt, onGeometry]);

  return (
    <div className="live-preview" data-testid="device-live-preview">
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
        <button
          type="button"
          className="device-live-empty device-live-reconnect"
          onClick={() => {
            setAttempt(value => value + 1);
          }}
        >
          <Monitor size={32} strokeWidth={1.75} />
          <strong>画面已断开</strong>
          <span><RotateCw size={13} strokeWidth={1.75} /> 点击重新连接</span>
        </button>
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
