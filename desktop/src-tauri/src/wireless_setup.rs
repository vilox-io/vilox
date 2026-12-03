use std::{path::Path, time::Duration};
use tokio::{process::Command, time::timeout};

// This opens only the device manager bundled with the active Xcode. Apple owns
// its pairing dialogs; opening it is never a wireless connection receipt.
#[tauri::command]
pub async fn wireless_open_device_hub() -> Result<(), String> {
    let lookup = timeout(
        Duration::from_secs(8),
        Command::new("/usr/bin/xcrun")
            .args(["--find", "devicectl"])
            .kill_on_drop(true)
            .output(),
    )
    .await
    .map_err(|_| "DEVICE_HUB_XCODE_UNAVAILABLE")?
    .map_err(|_| "DEVICE_HUB_XCODE_UNAVAILABLE")?;
    if !lookup.status.success() {
        return Err("DEVICE_HUB_XCODE_UNAVAILABLE".into());
    }
    let tool = std::str::from_utf8(&lookup.stdout)
        .map_err(|_| "DEVICE_HUB_XCODE_UNAVAILABLE")?
        .trim();
    let tool = Path::new(tool);
    if !tool.is_absolute() || !tool.ends_with("usr/bin/devicectl") {
        return Err("DEVICE_HUB_XCODE_UNAVAILABLE".into());
    }
    let developer = tool
        .ancestors()
        .nth(3)
        .ok_or("DEVICE_HUB_XCODE_UNAVAILABLE")?;
    let app = developer
        .parent()
        .ok_or("DEVICE_HUB_XCODE_UNAVAILABLE")?
        .join("Applications/DeviceHub.app");
    if !app.is_dir() {
        return Err("DEVICE_HUB_UNAVAILABLE".into());
    }
    let opened = timeout(
        Duration::from_secs(8),
        Command::new("/usr/bin/open")
            .arg(&app)
            .kill_on_drop(true)
            .output(),
    )
    .await
    .map_err(|_| "DEVICE_HUB_OPEN_FAILED")?
    .map_err(|_| "DEVICE_HUB_OPEN_FAILED")?;
    if !opened.status.success() {
        return Err("DEVICE_HUB_OPEN_FAILED".into());
    }
    Ok(())
}
