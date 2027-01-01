import { useEffect, useRef, useState } from "react";
import { Wifi, RefreshCw } from "lucide-react";
import type { WirelessCandidate } from "../generated/protocol";
import { call } from "../bridge";
import { deviceErrorMessage } from "../device-state";
import { useStudio } from "../StudioContext";
import { Badge, Banner, Button, toast } from "../ui";
import { connectDevice, type DeviceConnectResult } from "./device/contracts";
import "./WirelessConnectionIOS.css";

type CandidateReadiness =
  | "wireless-ready"
  | "usb"
  | "paired-unavailable"
  | "unpaired"
  | "unknown";

function readiness(candidate: WirelessCandidate): CandidateReadiness {
  const { pairingState, connectionState, transport } = candidate;
  if (pairingState === "unpaired") return "unpaired";
  if (connectionState === "connected" && transport === "usb") return "usb";
  if (pairingState === "paired") {
    if (connectionState === "connected" && transport === "network") return "wireless-ready";
    if (connectionState === "unavailable" || connectionState === "disconnected") return "paired-unavailable";
  }
  return "unknown";
}

const readinessOrder: Record<CandidateReadiness, number> = {
  "wireless-ready": 0,
  "paired-unavailable": 1,
  unpaired: 2,
  usb: 3,
  unknown: 4,
};

const readinessMeta: Record<CandidateReadiness, { label: string; tone: "ok" | "warn" | "err" | "info" | "muted"; guidance: string }> = {
  "wireless-ready": {
    label: "无线可用",
    tone: "ok",
    guidance: "",
  },
  unpaired: {
    label: "未配对",
    tone: "err",
    guidance: "先用数据线连接，在设备上信任这台电脑。",
  },
  usb: {
    label: "USB 连接",
    tone: "info",
    guidance: "让手机与 Mac 连接同一 Wi-Fi，拔线后刷新。",
  },
  "paired-unavailable": {
    label: "已配对 · 离线",
    tone: "warn",
    guidance: "Apple 暂未建立无线调试通道。解锁手机，检查同一 Wi-Fi 下的设备能否互访。",
  },
  unknown: {
    label: "状态未知",
    tone: "muted",
    guidance: "Apple 返回的连接或配对信息不完整，请在 Xcode 中确认设备状态。",
  },
};

function shortTarget(target: string) {
  return target.length > 6 ? "…" + target.slice(-6) : target;
}

export function WirelessConnectionIOS({
  onConnected,
  connecting,
  setConnecting,
}: {
  onConnected: (result: DeviceConnectResult) => void;
  connecting: boolean;
  setConnecting: (value: boolean) => void;
}) {
  const { workspace, online, refreshDevices } = useStudio();
  const [candidates, setCandidates] = useState<WirelessCandidate[]>();
  const [selected, setSelected] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const generation = useRef(0);

  function discover() {
    if (!online || !workspace) return;
    const current = ++generation.current;
    setLoading(true);
    setError("");
    call("device.discover", workspace, { platform: "ios" })
      .then(value => {
        if (generation.current !== current) return;
        const found = value.candidates
          .filter(candidate => candidate.kind === "device")
          .sort((left, right) => readinessOrder[readiness(left)] - readinessOrder[readiness(right)]);
        setCandidates(found);
        const ready = found.filter(candidate => readiness(candidate) === "wireless-ready");
        setSelected(previous => ready.some(candidate => candidate.target === previous)
          ? previous : ready.length === 1 ? ready[0].target : "");
      })
      .catch(reason => {
        if (generation.current !== current) return;
        setCandidates(undefined);
        setError(deviceErrorMessage(reason, undefined, "读取 iOS 设备失败。"));
      })
      .finally(() => {
        if (generation.current === current) setLoading(false);
      });
  }

  useEffect(() => {
    setConnecting(false);
    discover();
    return () => { generation.current++; };
  }, [workspace, online]);

  function connect() {
    if (!online || connecting || !selected) return;
    const current = generation.current;
    setConnecting(true);
    setError("");
    connectDevice(workspace, "ios", selected)
      .then(async result => {
        await refreshDevices();
        if (generation.current !== current) return;
        toast("无线设备已连接", "ok");
        onConnected(result);
      })
      .catch(reason => {
        if (generation.current !== current) return;
        setError(deviceErrorMessage(reason, undefined, "无线连接失败。"));
      })
      .finally(() => {
        if (generation.current === current) setConnecting(false);
      });
  }

  if (!online) return <p className="wireless-ios-note">等待 Engine 连接。</p>;
  if (!workspace) return <p className="wireless-ios-note">请先选择工作区。</p>;
  const list = candidates ?? [];
  const uniformState = list.length > 1 && list.every(item => readiness(item) === readiness(list[0]));
  const sharedGuidance = uniformState ? readinessMeta[readiness(list[0])].guidance : "";
  const selectedCandidate = list.find(candidate => candidate.target === selected);
  const selectedReady = selectedCandidate ? readiness(selectedCandidate) === "wireless-ready" : false;

  return (
    <div className="wireless-ios-discovery">
      <div className="wireless-ios-toolbar">
        <span className="wireless-ios-checked">
          {loading
            ? "正在读取设备…"
            : error && !candidates ? "读取设备失败" : list.length
              ? `发现 ${list.length} 台设备`
              : "没有发现 iOS 设备"}
        </span>
        <Button
          size="sm"
          icon={<RefreshCw size={14} strokeWidth={1.75} />}
          disabled={loading || connecting || !online}
          onClick={discover}
        >
          刷新
        </Button>
      </div>

      {!loading && !error && list.length === 0 && (
        <p className="wireless-ios-note">
          用数据线把 iPhone 或 iPad 连到这台 Mac，在设备上信任电脑并解锁，然后刷新。
        </p>
      )}

      {list.length > 0 && (
        <ul className="wireless-ios-list" aria-label="发现的 iOS 设备">
          {list.map(candidate => {
            const meta = readinessMeta[readiness(candidate)];
            const isSelected = selected === candidate.target;
            return (
              <li key={candidate.target}>
                <button
                  type="button"
                  className={"wireless-ios-row" + (isSelected ? " is-selected" : "")}
                  onClick={() => setSelected(isSelected ? "" : candidate.target)}
                  disabled={connecting || loading || readiness(candidate) !== "wireless-ready"}
                  aria-pressed={isSelected}
                >
                  <span className="wireless-ios-row-main">
                    <span className="wireless-ios-row-name">
                      {candidate.name || "未命名设备"}
                      <span className="wireless-ios-row-target">{shortTarget(candidate.target)}</span>
                    </span>
                    {!uniformState && meta.guidance && <span className="wireless-ios-row-guidance">{meta.guidance}</span>}
                  </span>
                  <Badge tone={meta.tone}>{meta.label}</Badge>
                </button>
              </li>
            );
          })}
        </ul>
      )}

      {sharedGuidance && <p className="wireless-ios-note">{sharedGuidance}</p>}

      <div className="wireless-ios-actions">
        <Button
          variant="primary"
          icon={<Wifi size={16} strokeWidth={1.75} />}
          disabled={connecting || loading || !selectedReady}
          disabledReason={
            !selected
              ? "先选择一台无线可用的设备"
              : !selectedReady
                ? "所选设备当前不能通过无线连接"
                : undefined
          }
          onClick={connect}
        >
          {connecting ? "连接中..." : "连接"}
        </Button>
      </div>

      {error && <Banner tone="err">{error}</Banner>}
    </div>
  );
}
