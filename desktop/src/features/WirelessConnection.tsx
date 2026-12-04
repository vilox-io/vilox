import { useState } from "react";
import { Cable, Smartphone } from "lucide-react";
import { useStudio } from "../StudioContext";
import { localizeDeviceReason } from "../device-state";
import { connectDevice, type DeviceConnectResult } from "./device/contracts";
import { Badge, Banner, Button, Field, SegmentedControl, toast } from "../ui";

type Platform = "android" | "ios" | "harmony";
const names: Record<Platform, string> = {
  android: "Android",
  ios: "iOS",
  harmony: "HarmonyOS",
};

export function WirelessConnection({
  onConnected,
}: {
  onConnected: (result: DeviceConnectResult) => void;
}) {
  const { workspace, online, refreshDevices } = useStudio();
  const [platform, setPlatform] = useState<Platform>("android");
  const [address, setAddress] = useState("");
  const [pairingAddress, setPairingAddress] = useState("");
  const [pairingCode, setPairingCode] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [connected, setConnected] = useState<DeviceConnectResult>();
  const currentStep = connected ? 3 : platform === "ios" || address.trim() ? 2 : 1;

  async function connect() {
    if (!online || !workspace || busy) return;
    if (platform !== "ios" && !address.trim()) return;
    if (platform === "android" && pairingCode.trim() && !pairingAddress.trim()) return;
    setBusy(true);
    setError("");
    try {
      const result = await connectDevice(workspace, platform, address, pairingAddress, pairingCode);
      setConnected(result);
      await refreshDevices();
      toast("无线设备已连接", "ok");
      onConnected(result);
    } catch (reason) {
      setError(reason instanceof Error
        ? localizeDeviceReason(reason.message) || "无线连接失败。"
        : "无线连接失败。");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="devices-add-wireless">
      <SegmentedControl
        ariaLabel="设备平台"
        items={[
          { id: "android", label: "Android" },
          { id: "ios", label: "iOS" },
          { id: "harmony", label: "HarmonyOS" },
        ]}
        value={platform}
        onChange={id => {
          setPlatform(id as Platform);
          setAddress("");
          setPairingAddress("");
          setPairingCode("");
          setConnected(undefined);
          setError("");
        }}
      />

      <ol className="wireless-steps" aria-label="无线连接步骤">
        <li className={"wireless-step" + (currentStep === 1 ? " is-current" : "")}>
          <div className="wireless-step-head">
            <span className="wireless-step-number" aria-hidden="true">1</span>
            <strong>打开无线调试</strong>
            <span className="wireless-step-state">{currentStep > 1 ? "已完成" : "待完成"}</span>
          </div>
          {!connected && (
            <div className="wireless-step-body">
              <p>{platform === "ios"
                ? "确认设备已与这台 Mac 配对,开发者模式已打开,并保证两者在同一网络。"
                : "在设置里打开开发者选项和无线调试,电脑与手机连同一 Wi-Fi。"}</p>
              <p>{platform === "ios"
                ? "已配对设备通过 Wi-Fi 出现时即可直接连接。"
                : "在设备上查看无线调试地址，然后填写到下一步。"}</p>
            </div>
          )}
        </li>

        <li className={"wireless-step" + (currentStep === 2 ? " is-current" : "")}>
          <div className="wireless-step-head">
            <span className="wireless-step-number" aria-hidden="true">2</span>
            <strong>连接设备</strong>
            <span className="wireless-step-state">{connected ? "已完成" : "待完成"}</span>
          </div>
          {!connected && (
            <div className="wireless-step-body">
              <Field
                label={platform === "ios" ? "设备标识（可选）" : "调试地址"}
                hint={platform === "ios"
                  ? "留空时自动选择唯一已配对且已在网络上的设备；有多台时填写 devicectl 中的 identifier。"
                  : platform === "android"
                    ? "填设备无线调试页显示的 IP:端口；这不是配对端口。"
                    : "填 hdc 网络调试地址 IP:端口。"}
              >
                <input
                  className="devices-control"
                  value={address}
                  onChange={event => setAddress(event.target.value)}
                  placeholder={platform === "ios"
                    ? "00008030-001A2B3C4D5E6F70"
                    : platform === "harmony"
                      ? "192.168.1.20:8710"
                      : "192.168.1.20:37000"}
                  disabled={busy}
                />
              </Field>
              {platform === "android" && (
                <>
                  <Field label="配对地址（可选）" hint="填“使用配对码配对设备”页显示的 IP:端口。">
                    <input
                      className="devices-control"
                      value={pairingAddress}
                      onChange={event => setPairingAddress(event.target.value)}
                      placeholder="192.168.1.20:41000"
                      disabled={busy}
                    />
                  </Field>
                  <Field label="六位配对码" hint="仅这次连接需要,不会保存；填写时必须同时填配对地址。">
                    <input
                      className="devices-control"
                      value={pairingCode}
                      onChange={event => setPairingCode(event.target.value.replace(/\D/g, "").slice(0, 6))}
                      inputMode="numeric"
                      autoComplete="off"
                      placeholder="000000"
                      disabled={busy}
                    />
                  </Field>
                </>
              )}
              <div className="wireless-connect-actions">
                <Button
                  variant="primary"
                  icon={<Cable size={16} strokeWidth={1.75} />}
                  disabled={!online || busy || (platform !== "ios" && !address.trim()) || (platform === "android" && !!pairingCode.trim() && !pairingAddress.trim())}
                  disabledReason={!online ? "引擎未连接" : undefined}
                  onClick={() => void connect()}
                >
                  {busy ? "连接中..." : "连接"}
                </Button>
              </div>
            </div>
          )}
        </li>

        <li className={"wireless-step" + (currentStep === 3 ? " is-current" : "")}>
          <div className="wireless-step-head">
            <span className="wireless-step-number" aria-hidden="true">3</span>
            <strong>设备已就绪</strong>
            <span className="wireless-step-state">{connected ? "已完成" : "待完成"}</span>
          </div>
          {connected && (
            <div className="wireless-step-body">
              <p><Smartphone size={15} strokeWidth={1.75} /> {connected.name || connected.deviceId || names[platform]} 已连接。</p>
              <Badge tone="ok">无线连接</Badge>
            </div>
          )}
        </li>
      </ol>

      {error && <Banner tone="err">{error}</Banner>}
    </div>
  );
}
