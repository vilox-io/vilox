import { useEffect, useRef, useState } from "react";
import { Monitor, RotateCw } from "lucide-react";
import { openDeviceScreen } from "./features/device/contracts";
import { Skeleton, StatusDot, type StatusTone } from "./ui";
import "./styles/inspector.css";

type ScreenMode = "h264" | "screenshots";

type H264Packet = {
  codec: string;
  width: number;
  height: number;
  config: boolean;
  key: boolean;
  pts: string;
};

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

// WebCodecs H264 decoder fed by scrcpy packets. Config packets carry SPS/PPS;
// the decoder is (re)created for each key frame so mid-stream size changes
// and late joins still produce output without any retry logic.
class H264Decoder {
  private decoder: VideoDecoder | null = null;
  private configured = false;
  private sps: Uint8Array | null = null;
  private pps: Uint8Array | null = null;
  width = 0;
  height = 0;

  constructor(private readonly paint: (frame: VideoFrame) => void) {}

  push(packet: H264Packet, data: Uint8Array) {
    for (const unit of nalUnits(data)) {
      if (unit.type === 7) this.sps = unit.body;
      if (unit.type === 8) this.pps = unit.body;
    }
    if (!this.decoder) {
      if (!packet.key || !this.sps || !this.pps) return;
      const decoder = new VideoDecoder({
        output: frame => this.paint(frame),
        error: () => this.reset(),
      });
      decoder.configure({
        codec: "avc1." + this.codecProfile(this.sps),
        optimizeForLatency: true,
      });
      this.decoder = decoder;
      this.configured = true;
    }
    if (!this.configured) return;
    const chunk = new EncodedVideoChunk({
      type: packet.key ? "key" : "delta",
      timestamp: Number(packet.pts),
      data,
    });
    try {
      this.decoder.decode(chunk);
    } catch {
      this.reset();
    }
  }

  private codecProfile(sps: Uint8Array) {
    if (sps.length < 4) return "42001f";
    return [sps[1], sps[2], sps[3]]
      .map(value => value.toString(16).padStart(2, "0"))
      .join("");
  }

  reset() {
    this.configured = false;
    try {
      this.decoder?.close();
    } catch {
      // The decoder may already be closed after its own error callback.
    }
    this.decoder = null;
  }

  close() {
    this.reset();
    this.sps = null;
    this.pps = null;
  }
}

export function Preview({
  workspace,
  deviceId,
  onStatus,
  onGeometry,
}: {
  workspace: string;
  deviceId: string;
  onStatus?: (status: string, tone: StatusTone) => void;
  onGeometry?: (width: number, height: number) => void;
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
    let disposed = false;
    let socket: WebSocket | undefined;
    let decoder: H264Decoder | undefined;
    let canvasContext: CanvasRenderingContext2D | null = null;
    let mode: ScreenMode | "" = "";
    let jpegBusy = false;
    const pendingJPEG: ArrayBuffer[] = [];

    setStatus("正在连接画面...");
    setResolution("");
    setDisconnected(false);

    function drawFrame(frame: VideoFrame) {
      const canvas = canvasRef.current;
      if (!canvas) {
        frame.close();
        return;
      }
      if (canvas.width !== frame.displayWidth || canvas.height !== frame.displayHeight) {
        canvas.width = frame.displayWidth;
        canvas.height = frame.displayHeight;
        setResolution(frame.displayWidth + " × " + frame.displayHeight);
        onGeometry?.(frame.displayWidth, frame.displayHeight);
      }
      canvasContext ??= canvas.getContext("2d");
      canvasContext?.drawImage(frame, 0, 0);
      frame.close();
    }

    function drawImage(image: CanvasImageSource, width: number, height: number) {
      const canvas = canvasRef.current;
      if (!canvas) return;
      if (canvas.width !== width || canvas.height !== height) {
        canvas.width = width;
        canvas.height = height;
        setResolution(width + " × " + height);
        onGeometry?.(width, height);
      }
      canvasContext ??= canvas.getContext("2d");
      canvasContext?.drawImage(image, 0, 0);
    }

    async function pumpJPEG() {
      if (jpegBusy) return;
      jpegBusy = true;
      while (pendingJPEG.length && !disposed) {
        const frame = pendingJPEG.shift();
        if (!frame) continue;
        try {
          const bitmap = await createImageBitmap(new Blob([frame], { type: "image/jpeg" }));
          if (!disposed) {
            drawImage(bitmap, bitmap.width, bitmap.height);
            setStatus("实时画面");
          }
          bitmap.close();
        } catch {
          // A truncated frame is dropped; the next capture is already coming.
        }
      }
      jpegBusy = false;
    }

    void openDeviceScreen(workspace, deviceId)
      .then(ticket => {
        if (disposed) return;
        const target = ticket.url.startsWith("/") ? sameOriginSocket(ticket.url) : ticket.url;
        socket = new WebSocket(target);
        socket.binaryType = "arraybuffer";
        socket.onmessage = event => {
          if (disposed) return;
          if (typeof event.data === "string") {
            let message: { kind?: string; mode?: ScreenMode; error?: string };
            try {
              message = JSON.parse(event.data);
            } catch {
              return;
            }
            if (message.kind === "mode" && message.mode) {
              mode = message.mode;
              if (mode === "h264" && typeof VideoDecoder === "undefined") {
                setStatus("当前环境不支持硬解码,请使用桌面应用。");
                socket?.close();
                return;
              }
              if (mode === "h264") decoder = new H264Decoder(drawFrame);
              setStatus("实时画面");
            }
            if (message.kind === "error") {
              setStatus("画面已断开:" + (message.error ?? "未知原因"));
              setDisconnected(true);
              socket?.close();
            }
            return;
          }
          const bytes = new Uint8Array(event.data as ArrayBuffer);
          if (mode === "h264") {
            if (bytes.length < 4) return;
            const headLength =
              ((bytes[0] << 24) | (bytes[1] << 16) | (bytes[2] << 8) | bytes[3]) >>> 0;
            if (4 + headLength >= bytes.length) return;
            const head = new Uint8Array(bytes.buffer, bytes.byteOffset + 4, headLength);
            const body = new Uint8Array(bytes.buffer, bytes.byteOffset + 4 + headLength);
            let packet: H264Packet;
            try {
              packet = JSON.parse(new TextDecoder().decode(head));
            } catch {
              return;
            }
            decoder?.push(packet, body);
          } else if (mode === "screenshots") {
            pendingJPEG.push(bytes.buffer as ArrayBuffer);
            if (pendingJPEG.length > 2) pendingJPEG.shift();
            void pumpJPEG();
          }
        };
        socket.onerror = () => {
          if (disposed) return;
          setStatus("画面已断开");
          setDisconnected(true);
        };
        socket.onclose = () => {
          if (disposed) return;
          setDisconnected(true);
          setStatus(current => /断开/.test(current) ? current : "画面已断开");
        };
      })
      .catch(reason => {
        if (disposed) return;
        setDisconnected(true);
        setStatus(reason instanceof Error ? reason.message : "设备画面暂不可用。");
      });

    return () => {
      disposed = true;
      decoder?.close();
      socket?.close();
    };
  }, [workspace, deviceId, attempt]);

  return (
    <div className="live-preview" data-testid="device-live-preview">
      <canvas className="preview-media" ref={canvasRef} />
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
