import { useEffect, useRef, useState } from "react";
import { Monitor, Square } from "lucide-react";
import { call } from "./bridge";
import { Button, EmptyState, StatusDot } from "./ui";
import "./styles/inspector.css";
interface Packet {
  sessionId?: string;
  codec?: string;
  width?: number;
  height?: number;
  pts?: string;
  config?: boolean;
  key?: boolean;
  session?: boolean;
  data?: string;
  receivedAt?: string;
}
function bytes(text: string) {
  return Uint8Array.from(atob(text), (c) => c.charCodeAt(0));
}
function codecName(config: Uint8Array): string {
  for (let i = 0; i + 7 < config.length; i++) {
    let offset = 0;
    if (config[i] === 0 && config[i + 1] === 0 && config[i + 2] === 1)
      offset = 3;
    else if (
      config[i] === 0 &&
      config[i + 1] === 0 &&
      config[i + 2] === 0 &&
      config[i + 3] === 1
    )
      offset = 4;
    if (offset && (config[i + offset] & 31) === 7) {
      return (
        "avc1." +
        Array.from(config.slice(i + offset + 1, i + offset + 4), (v) =>
          v.toString(16).padStart(2, "0"),
        ).join("")
      );
    }
  }
  throw new Error("H.264 SPS configuration unavailable");
}
export function Preview({
  workspace,
  deviceId,
  mode,
  close,
  deviceLabel,
}: {
  workspace: string;
  deviceId: string;
  mode: "h264" | "screenshots";
  close: () => void;
  deviceLabel?: string;
}) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const [image, setImage] = useState("");
  const [status, setStatus] = useState("正在连接预览…");
  const [resolution, setResolution] = useState("");
  useEffect(() => {
    let socket: WebSocket | undefined;
    let decoder: VideoDecoder | undefined;
    let session = "";
    let disposed = false;
    let config = new Uint8Array();
    let waitingKey = true;
    let configured = false;
    let serial = Promise.resolve();
    async function open() {
      try {
        const ticket = await call("media.open", workspace, {
          deviceId,
          mode,
        });
        if (disposed) return;
        socket = new WebSocket(ticket.url);
        socket.onmessage = (event) => {
          serial = serial
            .then(async () => {
              if (disposed) return;
              const packet = JSON.parse(event.data) as Packet;
              if (packet.sessionId) {
                session = packet.sessionId;
                return;
              }
              if (packet.codec === "png" && packet.data) {
                setImage("data:image/png;base64," + packet.data);
                setStatus(
                  "实时截图 · " +
                    new Date(packet.receivedAt ?? "").toLocaleTimeString(),
                );
                return;
              }
              if (packet.session) {
                decoder?.close();
                decoder = undefined;
                configured = false;
                waitingKey = true;
                config = new Uint8Array();
                if (canvas.current) {
                  canvas.current.width = packet.width ?? 0;
                  canvas.current.height = packet.height ?? 0;
                }
                if (packet.width && packet.height)
                  setResolution(`${packet.width} × ${packet.height}`);
                return;
              }
              if (packet.codec !== "h264" || !packet.data) return;
              const data = bytes(packet.data);
              if (packet.config) {
                config = data;
                configured = false;
                waitingKey = true;
                return;
              }
              if (!configured) {
                if (typeof VideoDecoder === "undefined")
                  throw new Error(
                    "此桌面引擎不支持 WebCodecs H.264；须完成 G5 或切换已验证的引擎。",
                  );
                const cfg = {
                  codec: codecName(config),
                  optimizeForLatency: true,
                };
                const support = await VideoDecoder.isConfigSupported(cfg);
                if (!support.supported)
                  throw new Error("当前引擎未通过 H.264 解码检查");
                decoder?.close();
                decoder = new VideoDecoder({
                  output: (frame) => {
                    try {
                      const c = canvas.current;
                      if (c) {
                        if (
                          c.width !== frame.displayWidth ||
                          c.height !== frame.displayHeight
                        ) {
                          c.width = frame.displayWidth;
                          c.height = frame.displayHeight;
                        }
                        c.getContext("2d")?.drawImage(
                          frame,
                          0,
                          0,
                          c.width,
                          c.height,
                        );
                      }
                    } finally {
                      frame.close();
                    }
                  },
                  error: () =>
                    setStatus("预览解码失败；输入和控制状态没有改变"),
                });
                decoder.configure(cfg);
                configured = true;
              }
              if (!decoder) return;
              if (decoder.decodeQueueSize > 3) {
                waitingKey = true;
                return;
              }
              if (waitingKey && !packet.key) return;
              const timestamp = Number(packet.pts);
              if (!Number.isSafeInteger(timestamp) || timestamp < 0)
                throw new Error("预览时间戳超出安全范围");
              let payload = data;
              if (packet.key && config.length) {
                payload = new Uint8Array(config.length + data.length);
                payload.set(config);
                payload.set(data, config.length);
              }
              decoder.decode(
                new EncodedVideoChunk({
                  type: packet.key ? "key" : "delta",
                  timestamp,
                  data: payload,
                }),
              );
              waitingKey = false;
              setStatus(
                "H.264 视频 · " +
                  new Date(packet.receivedAt ?? "").toLocaleTimeString(),
              );
            })
            .catch((e) => {
              setStatus(e instanceof Error ? e.message : "预览不可用");
              socket?.close();
            });
        };
        socket.onerror = () =>
          setStatus("预览连接不可用；请核对设备程序与预览能力");
        socket.onclose = () => {
          if (!disposed) setStatus("预览已断开；画面可能过期");
        };
      } catch (e) {
        setStatus(e instanceof Error ? e.message : "预览不可用");
      }
    }
    void open();
    return () => {
      disposed = true;
      socket?.close();
      decoder?.close();
      if (session)
        void call("media.close", workspace, { sessionId: session }).catch(
          () => {},
        );
    };
  }, [workspace, deviceId, mode]);
  const tone = /失败|不可用|断开|不支持|超出/.test(status)
    ? "err"
    : /正在/.test(status)
      ? "info"
      : "ok";
  return (
    <div className="live-preview">
      {mode === "screenshots" ? (
        image ? (
          <img
            className="preview-media"
            src={image}
            alt={"设备预览，" + status}
            onLoad={(event) =>
              setResolution(
                `${event.currentTarget.naturalWidth} × ${event.currentTarget.naturalHeight}`,
              )
            }
          />
        ) : (
          <EmptyState
            icon={<Monitor size={32} strokeWidth={1.75} />}
            title="正在取一张新画面"
          />
        )
      ) : (
        <canvas
          className="preview-media"
          ref={canvas}
          aria-label="H.264 实时设备预览，不能作为操作结果"
        />
      )}
      <div className="live-preview-caption">
        <StatusDot tone={tone} label={status} title={status} />
        {(deviceLabel || resolution) && (
          <span className="live-preview-meta">
            {[deviceLabel, resolution].filter(Boolean).join(" · ")}
          </span>
        )}
        <Button
          type="button"
          variant="ghost"
          size="sm"
          className="preview-stop"
          icon={<Square size={16} strokeWidth={1.75} />}
          onClick={(e) => {
            e.stopPropagation();
            close();
          }}
        >
          停止
        </Button>
      </div>
    </div>
  );
}
