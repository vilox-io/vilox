fn main() {
    tauri_build::try_build(tauri_build::Attributes::new().app_manifest(
        tauri_build::AppManifest::new().commands(&[
            "engine_call",
            "engine_file_read",
            "events_start",
            "events_stop",
            "engine_start",
            "studio_pick",
            "studio_reveal",
        ]),
    ))
    .expect("Tauri application manifest");
}
