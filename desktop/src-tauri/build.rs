fn main() {
    println!("cargo:rerun-if-changed=src/capture_component.rs");
    tauri_build::try_build(tauri_build::Attributes::new().app_manifest(
        tauri_build::AppManifest::new().commands(&[
            "engine_call",
            "events_start",
            "events_stop",
            "engine_start",
            "engine_status",
            "report_save",
            "report_cancel",
            "report_archive_open",
            "report_archive_evidence",
            "report_archive_close",
            "studio_pick",
            "studio_tray_status",
            "wireless_open_device_hub",
        ]),
    ))
    .expect("Tauri application manifest");
}
