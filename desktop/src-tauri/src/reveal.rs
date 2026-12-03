use std::process::Command;
use tauri::WebviewWindow;

#[tauri::command]
pub fn studio_reveal(window: WebviewWindow, path: String) -> Result<(), String> {
    if !crate::picker::trusted_page(
        window.label(),
        &window.url().map_err(|_| "REVEAL_CALLER_REJECTED")?,
    ) {
        return Err("REVEAL_CALLER_REJECTED".into());
    }
    if path.is_empty() || path.len() > 4096 || path.chars().any(char::is_control) {
        return Err("REVEAL_PATH_INVALID".into());
    }
    let status = Command::new("open")
        .arg("-R")
        .arg(path)
        .status()
        .map_err(|_| "REVEAL_FAILED".to_string())?;
    if !status.success() {
        return Err("REVEAL_FAILED".into());
    }
    Ok(())
}
