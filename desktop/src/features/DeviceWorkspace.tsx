import DevicesPage from "./Devices";

export function DeviceWorkspace({
  deviceId = "",
  initialView = "control",
}: {
  deviceId?: string;
  initialView?: "control" | "inspector" | "recording";
}) {
  return (
    <DevicesPage
      initialDeviceId={deviceId}
      initialPanel="inspect"
    />
  );
}

export default DeviceWorkspace;
