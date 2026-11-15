#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]
mod capture_component;
mod download;
#[path = "engine_start.rs"]
mod engine_startup;
mod engine_status;
mod entry_state;
mod generated_limits;
mod picker;
mod report_save;
mod report_archive;
mod tray;
mod wireless_setup;
use bytes::Bytes;
use generated_limits::{RPC_REQUEST_BYTES, RPC_RESPONSE_BYTES};
use http_body_util::{BodyExt, Full};
use hyper::{client::conn::http1, Request};
use hyper_util::rt::TokioIo;
use serde::Deserialize;
use serde_json::{json, Value};
use sha2::{Digest, Sha256};
use std::{path::PathBuf, sync::Arc};
use tauri::{Emitter, Manager};
use tokio::{net::UnixStream, sync::Mutex};

struct Bridge {
    root: PathBuf,
    socket: PathBuf,
    events: Mutex<Option<Owned<tokio::task::JoinHandle<()>>>>,
}
struct Owned<T> {
    id: String,
    value: T,
}
fn take_owned<T>(active: &mut Option<Owned<T>>, id: &str) -> Option<T> {
    if active.as_ref().is_some_and(|owner| owner.id == id) {
        active.take().map(|owner| owner.value)
    } else {
        None
    }
}
#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
struct StudioRequest {
    method: String,
    workspace_id: Option<String>,
    request_id: Option<String>,
    params: Value,
}
fn root_id(root: &std::path::Path) -> String {
    format!("{:x}", Sha256::digest(root.to_string_lossy().as_bytes()))[..16].to_string()
}

fn allowed(method: &str) -> bool {
    let schema: Value = serde_json::from_str(include_str!("../../../contracts/schema.json"))
        .expect("compiled schema");
    method != "attempt.op" && schema["x-methods"].get(method).is_some()
}
async fn request(
    bridge: &Bridge,
    path: &str,
    method: &str,
    body: Bytes,
    last: Option<&str>,
) -> Result<hyper::Response<hyper::body::Incoming>, String> {
    let stream = UnixStream::connect(&bridge.socket)
        .await
        .map_err(|_| "STUDIO_UNREACHABLE".to_string())?;
    let (io_sender, connection) = http1::handshake(TokioIo::new(stream))
        .await
        .map_err(|_| "Engine handshake failed".to_string())?;
    tokio::spawn(async move {
        let _ = connection.await;
    });
    let mut sender = io_sender;
    let mut builder = Request::builder()
        .method(method)
        .uri(path)
        .header("Host", "vilox")
        .header("Content-Type", "application/json");
    if let Some(id) = last {
        builder = builder.header("Last-Event-ID", id)
    }
    let req = builder
        .body(Full::new(body))
        .map_err(|_| "Engine request invalid".to_string())?;
    sender
        .send_request(req)
        .await
        .map_err(|_| "Engine response unavailable".to_string())
}
#[tauri::command]
async fn engine_call(
    state: tauri::State<'_, Arc<Bridge>>,
    request: StudioRequest,
) -> Result<Value, String> {
    if !allowed(&request.method) || !request.params.is_object() {
        return Err("Method not permitted by bridge".into());
    }
    let raw=serde_json::to_vec(&json!({"method":request.method,"workspaceId":request.workspace_id.unwrap_or_default(),"requestId":request.request_id.unwrap_or_default(),"params":request.params})).map_err(|_|"Invalid request".to_string())?;
    if raw.len() > RPC_REQUEST_BYTES {
        return Err("Request budget exceeded".into());
    }
    let mut response = request_fn(&state, "/rpc", Bytes::from(raw)).await?;
    let mut buffer = Vec::new();
    while let Some(frame) = response.body_mut().frame().await {
        let frame = frame.map_err(|_| "Engine response interrupted".to_string())?;
        if let Ok(data) = frame.into_data() {
            if buffer.len() + data.len() > RPC_RESPONSE_BYTES {
                return Err("Response budget exceeded".into());
            }
            buffer.extend_from_slice(&data)
        }
    }
    serde_json::from_slice(&buffer).map_err(|_| "Invalid engine response".to_string())
}
async fn request_fn(
    b: &Bridge,
    path: &str,
    body: Bytes,
) -> Result<hyper::Response<hyper::body::Incoming>, String> {
    request(b, path, "POST", body, None).await
}
#[tauri::command]
async fn events_start(
    app: tauri::AppHandle,
    state: tauri::State<'_, Arc<Bridge>>,
    workspace_id: String,
    after: String,
    subscription_id: String,
) -> Result<(), String> {
    if !workspace_id
        .chars()
        .all(|c| c.is_ascii_alphanumeric() || c == '_' || c == '-')
        || after.is_empty()
        || !after.chars().all(|c| c.is_ascii_digit())
        || subscription_id.is_empty()
        || subscription_id.len() > 128
        || !subscription_id
            .chars()
            .all(|c| c.is_ascii_alphanumeric() || c == '-')
    {
        return Err("Invalid event cursor".into());
    }
    let bridge = state.inner().clone();
    let mut guard = state.events.lock().await;
    if let Some(old) = guard.take() {
        old.value.abort()
    }
    let owner_id = subscription_id.clone();
    let task = tokio::spawn(async move {
        let path = format!("/events?workspace={workspace_id}");
        let result = request(&bridge, &path, "GET", Bytes::new(), Some(&after)).await;
        let mut response = match result {
            Ok(r) if r.status().is_success() => r,
            _ => {
                let _ = app.emit(
                    "vilox:offline",
                    json!({"subscriptionId":subscription_id,"reason":"events unavailable"}),
                );
                return;
            }
        };
        let mut buffer = Vec::new();
        while let Some(frame) = response.body_mut().frame().await {
            let Ok(frame) = frame else { break };
            if let Ok(data) = frame.into_data() {
                let events = match decode_events(&mut buffer, &data) {
                    Ok(events) => events,
                    Err(_) => break,
                };
                for event in events {
                    let _ = app.emit(
                        "vilox:change",
                        json!({"subscriptionId":subscription_id,"event":event}),
                    );
                }
            }
        }

        let _ = app.emit(
            "vilox:offline",
            json!({"subscriptionId":subscription_id,"reason":"event stream ended"}),
        );
    });
    *guard = Some(Owned {
        id: owner_id,
        value: task,
    });
    Ok(())
}
#[tauri::command]
async fn events_stop(
    state: tauri::State<'_, Arc<Bridge>>,
    subscription_id: String,
) -> Result<(), String> {
    if let Some(task) = take_owned(&mut *state.events.lock().await, &subscription_id) {
        task.abort()
    }
    Ok(())
}
#[tauri::command]
async fn engine_start(
    app: tauri::AppHandle,
    state: tauri::State<'_, Arc<Bridge>>,
    explicit: bool,
) -> Result<(), engine_startup::Failure> {
    let runtime = app
        .path()
        .resource_dir()
        .map_err(|_| engine_startup::Failure::new("STUDIO_RUNTIME_UNAVAILABLE"))?
        .join("runtime");
    let binary = runtime.join("bin/vilox");
    if !binary.is_file() || !runtime.join("manifest.json").is_file() {
        return Err(engine_startup::Failure::new("STUDIO_RUNTIME_UNAVAILABLE"));
    }
    let mut command = tokio::process::Command::new(binary);
    command
        .arg("--state")
        .arg(&state.root)
        .args(["engine", "start", "--runtime"])
        .arg(&runtime);
    if !explicit {
        command.arg("--if-needed");
    }
    let manifest: Value =
        serde_json::from_str(include_str!("../../../contracts/generated/manifest.json"))
            .map_err(|_| engine_startup::Failure::new("STUDIO_RUNTIME_UNAVAILABLE"))?;
    engine_startup::start(
        command,
        engine_startup::Identity {
            state_root: state.root.clone(),
            operator_socket: state.socket.clone(),
            protocol_version: manifest["protocolVersion"]
                .as_str()
                .ok_or_else(|| engine_startup::Failure::new("STUDIO_RUNTIME_UNAVAILABLE"))?
                .into(),
            schema_hash: manifest["schemaHash"]
                .as_str()
                .ok_or_else(|| engine_startup::Failure::new("STUDIO_RUNTIME_UNAVAILABLE"))?
                .into(),
        },
        std::time::Duration::from_secs(30),
    )
    .await
}

#[tauri::command]
async fn engine_status(
    window: tauri::WebviewWindow,
    app: tauri::AppHandle,
    state: tauri::State<'_, Arc<Bridge>>,
) -> Result<Value, String> {
    if !picker::trusted_page(
        window.label(),
        &window.url().map_err(|_| "STUDIO_CALLER_REJECTED")?,
    ) {
        return Err("STUDIO_CALLER_REJECTED".into());
    }
    let binary = app
        .path()
        .resource_dir()
        .map_err(|_| "STUDIO_RUNTIME_UNAVAILABLE")?
        .join("runtime/bin/vilox");
    if !binary.is_file() {
        return Err("STUDIO_RUNTIME_UNAVAILABLE".into());
    }
    let manifest: Value =
        serde_json::from_str(include_str!("../../../contracts/generated/manifest.json"))
            .map_err(|_| "STUDIO_RUNTIME_UNAVAILABLE")?;
    let mut command = tokio::process::Command::new(binary);
    command
        .arg("--state")
        .arg(&state.root)
        .args(["engine", "status"]);
    engine_status::read(
        command,
        engine_startup::Identity {
            state_root: state.root.clone(),
            operator_socket: state.socket.clone(),
            protocol_version: manifest["protocolVersion"]
                .as_str()
                .ok_or("STUDIO_RUNTIME_UNAVAILABLE")?
                .into(),
            schema_hash: manifest["schemaHash"]
                .as_str()
                .ok_or("STUDIO_RUNTIME_UNAVAILABLE")?
                .into(),
        },
    )
    .await
}

fn main() {
    if let Some(code) = capture_component::dispatch() { std::process::exit(code); }
    tauri::Builder::default()
        .plugin(tauri_plugin_dialog::init())
        .manage(picker::Pickers::default())
        .manage(report_save::Saves::default())
        .manage(report_archive::Archives::default())
        .setup(|app| {
            let selected = entry_state::resolve(
                app.path().data_dir()?.join("dev.vilox.studio"),
                std::env::args_os().skip(1),
            )?;
            let root = selected.root;
            let title = selected
                .explicit
                .then(|| format!("Vilox Studio — {}", root.display()));
            let uid = unsafe { getuid() };
            let socket = PathBuf::from(format!(
                "/tmp/dev.vilox.runtime-{uid}/{}.sock.operator",
                root_id(&root)
            ));
            app.manage(Arc::new(Bridge {
                root,
                socket,
                events: Mutex::new(None),
            }));
            tray::install(app)?;
            let window = app
                .config()
                .app
                .windows
                .iter()
                .find(|window| window.label == "main")
                .ok_or_else(|| std::io::Error::other("main window configuration missing"))?;
            let downloads = Arc::new(download::Downloads::new());
            let mut builder = tauri::WebviewWindowBuilder::from_config(app, window)?;
            if let Some(title) = title {
                builder = builder.title(title);
            }
            builder
                .on_download(move |webview, event| match event {
                    tauri::webview::DownloadEvent::Requested { url, destination } => {
                        let Ok(page) = webview.url() else {
                            let _ = webview.emit_to("main", download::EVENT, json!({
                                "downloadId": "download-window-unavailable", "status": "rejected",
                                "code": "DOWNLOAD_SOURCE_REJECTED"
                            }));
                            return false;
                        };
                        match downloads.request(&page, &url, destination) {
                            Ok((stage, feedback)) => {
                                *destination = stage;
                                let _ = webview.emit_to("main", download::EVENT, feedback);
                                true
                            }
                            Err(feedback) => {
                                let _ = webview.emit_to("main", download::EVENT, feedback);
                                false
                            }
                        }
                    }
                    tauri::webview::DownloadEvent::Finished { url, path, success } => {
                        let downloads = Arc::clone(&downloads);
                        let app = webview.app_handle().clone();
                        tauri::async_runtime::spawn_blocking(move || {
                            if let Some(feedback) = downloads.finish(
                                &url,
                                path.as_deref(),
                                success,
                                |name| {
                                    let window = app
                                        .get_webview_window("main")
                                        .ok_or("DOWNLOAD_DIALOG_UNAVAILABLE")?;
                                    download::selected_path(&window, name)
                                },
                                |feedback| {
                                    let _ = app.emit_to("main", download::EVENT, feedback);
                                },
                            ) {
                                let _ = app.emit_to("main", download::EVENT, feedback);
                            }
                        });
                        true
                    }
                    _ => false,
                })
                .build()?;
            Ok(())
        })
        .on_window_event(|window, event| {
            if let tauri::WindowEvent::CloseRequested { api, .. } = event {
                if window.label() == "main" && window.hide().is_ok() {
                    api.prevent_close();
                }
            }
        })
        .invoke_handler(tauri::generate_handler![
            engine_call,
            events_start,
            events_stop,
            engine_start,
            engine_status,
            report_save::report_save,
            report_save::report_cancel,
            report_archive::report_archive_open,
            report_archive::report_archive_evidence,
            report_archive::report_archive_close,
            picker::studio_pick,
            tray::studio_tray_status,
            wireless_setup::wireless_open_device_hub
        ])
        .run(tauri::generate_context!())
        .expect("Vilox could not start")
}
extern "C" {
    fn getuid() -> u32;
}
#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn bridge_allowlist() {
        assert!(allowed("device.list"));
        assert!(allowed("case.freeze"));
        assert!(!allowed("attempt.op"));
        assert!(!allowed("shell.exec"));
        assert!(!allowed("read_file"));
    }
    #[test]
    fn stable_root_namespace() {
        assert_eq!(
            root_id(std::path::Path::new("/tmp/example")),
            format!("{:x}", Sha256::digest(b"/tmp/example"))[..16]
        );
    }
    #[test]
    fn stale_subscription_cleanup_preserves_current_stream() {
        let mut active = Some(Owned {
            id: "workspace-b".into(),
            value: 2,
        });
        assert_eq!(take_owned(&mut active, "workspace-a"), None);
        assert_eq!(active.as_ref().unwrap().value, 2);
        assert_eq!(take_owned(&mut active, "workspace-b"), Some(2));
        assert!(active.is_none());
    }
}

fn decode_events(buffer: &mut Vec<u8>, chunk: &[u8]) -> Result<Vec<Value>, String> {
    buffer.extend_from_slice(chunk);
    if buffer.len() > 1024 * 1024 {
        return Err("Event budget exceeded".into());
    }
    let mut events = Vec::new();
    while let Some(end) = buffer.windows(2).position(|pair| pair == b"\n\n") {
        let message = buffer.drain(..end + 2).collect::<Vec<u8>>();
        let text =
            std::str::from_utf8(&message).map_err(|_| "Invalid event encoding".to_string())?;
        let data = text
            .lines()
            .filter_map(|line| line.strip_prefix("data: "))
            .collect::<Vec<_>>()
            .join("\n");
        if !data.is_empty() {
            let event: Value =
                serde_json::from_str(&data).map_err(|_| "Invalid event envelope".to_string())?;
            if !event["seq"]
                .as_str()
                .unwrap_or("")
                .chars()
                .all(|c| c.is_ascii_digit())
            {
                return Err("Invalid event sequence".into());
            }
            events.push(event)
        }
    }
    Ok(events)
}
#[cfg(test)]
mod stream_tests {
    use super::*;
    #[test]
    fn utf8_chunks_are_reassembled_before_decode() {
        let source = "data: {\"seq\":\"1\",\"kind\":\"设备状态\"}\n\n".as_bytes();
        let mut buffer = Vec::new();
        let mut output = Vec::new();
        for byte in source {
            output.extend(decode_events(&mut buffer, &[*byte]).unwrap())
        }
        assert_eq!(output.len(), 1);
        assert_eq!(output[0]["kind"], "设备状态");
    }
    #[test]
    fn oversized_stream_is_rejected() {
        assert!(decode_events(&mut Vec::new(), &vec![b'x'; 1024 * 1024 + 1]).is_err());
    }
}
