import { useEffect, useState } from "react";
import { Monitor } from "lucide-react";
import { openDeviceScreen } from "./features/device/contracts";
import { Skeleton, StatusDot, type StatusTone } from "./ui";
import "./styles/inspector.css";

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
  const [url, setUrl] = useState("");
  const [status, setStatus] = useState("正在连接画面...");
  const [resolution, setResolution] = useState("");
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
    setUrl("");
    setResolution("");
    setStatus("正在连接画面...");
    void openDeviceScreen(workspace, deviceId)
      .then(ticket => {
        if (!disposed) setUrl(ticket.url);
      })
      .catch(reason => {
        if (!disposed) setStatus(reason instanceof Error ? reason.message : "设备画面暂不可用。");
      });
    return () => { disposed = true; };
  }, [workspace, deviceId]);

  return (
    <div className="live-preview" data-testid="device-live-preview">
      {url ? (
        <img
          className="preview-media"
          src={url}
          alt="设备实时画面"
          draggable={false}
          onLoad={event => {
            const image = event.currentTarget;
            setStatus("实时画面");
            setResolution(`${image.naturalWidth} × ${image.naturalHeight}`);
            onGeometry?.(image.naturalWidth, image.naturalHeight);
          }}
          onError={() => setStatus("画面已断开,请重新连接设备。")}
        />
      ) : status.startsWith("正在") ? (
        <Skeleton lines={4} />
      ) : (
        <div className="device-live-empty">
          <Monitor size={32} strokeWidth={1.75} />
          <strong>画面不可用</strong>
          <span>{status}</span>
        </div>
      )}
      {url && (
        <div className="live-preview-caption">
          <StatusDot tone={tone} label={status} />
          <span className="live-preview-meta">{resolution}</span>
        </div>
      )}
    </div>
  );
}
