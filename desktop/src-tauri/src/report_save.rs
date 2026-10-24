//! A report is written one Engine-owned bounded chunk at a time. No archive
//! crosses the WebView as a Blob or accumulates in the Rust process.
use crate::{picker, request_fn, Bridge};
use base64::{engine::general_purpose::STANDARD, Engine};
use bytes::Bytes;
use http_body_util::BodyExt;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use sha2::{Digest, Sha256};
use std::{
    collections::{HashMap, HashSet},
    future::Future,
    path::{Path, PathBuf},
    sync::{Arc, Mutex},
    task::Poll,
};
use tauri::{Emitter, WebviewWindow};
use tauri_plugin_dialog::DialogExt;
use tokio::{io::AsyncWriteExt, sync::watch};
const CHUNK: u64 = 512 << 10;
const MAX_BYTES: u64 = 1 << 30;
const EVENT: &str = "vilox:report-save";

#[derive(Clone, Deserialize, Serialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct Archive {
    archive_id: String,
    run_id: String,
    file_name: String,
    byte_length: u64,
    chunk_bytes: u64,
    sha256: String,
    expires_at: String,
}
#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct SaveRequest {
    workspace: String,
    run_id: String,
    download_id: String,
    archive: Archive,
}
#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Saved {
    download_id: String,
    path: String,
    file_name: String,
    byte_length: u64,
}
#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Failure {
    code: String,
    archive_owned: bool,
}
impl Failure {
    fn new(code: impl Into<String>, archive_owned: bool) -> Self {
        Self {
            code: code.into(),
            archive_owned,
        }
    }
}
struct Pending {
    archive_id: String,
    cancel: watch::Sender<bool>,
}
#[derive(Default)]
struct Registry {
    pending: HashMap<String, Pending>,
    cancelled: HashSet<String>,
}
#[derive(Default)]
pub struct Saves(Mutex<Registry>);
struct Registration<'a> {
    saves: &'a Saves,
    id: String,
}
impl Drop for Registration<'_> {
    fn drop(&mut self) {
        if let Ok(mut registry) = self.saves.0.lock() {
            registry.pending.remove(&self.id);
        }
    }
}
impl Saves {
    fn register(
        &self,
        id: &str,
        archive: &str,
    ) -> Result<(Registration<'_>, watch::Receiver<bool>), String> {
        let mut registry = self.0.lock().map_err(|_| "REPORT_SAVE_UNAVAILABLE")?;
        if id.is_empty()
            || id.len() > 128
            || !id
                .chars()
                .all(|value| value.is_ascii_alphanumeric() || value == '-')
            || registry.pending.len() >= 4
            || registry.pending.contains_key(id)
            || registry
                .pending
                .values()
                .any(|value| value.archive_id == archive)
        {
            return Err("REPORT_SAVE_ALREADY_PENDING".into());
        }
        // Tauri executes independent async commands concurrently. A cancellation
        // arriving before registration must not be lost or affect another save.
        let (send, receive) = watch::channel(registry.cancelled.remove(id));
        registry.pending.insert(
            id.into(),
            Pending {
                archive_id: archive.into(),
                cancel: send,
            },
        );
        Ok((
            Registration {
                saves: self,
                id: id.into(),
            },
            receive,
        ))
    }
    fn cancel(&self, id: &str) -> Result<(), String> {
        let mut registry = self.0.lock().map_err(|_| "REPORT_SAVE_UNAVAILABLE")?;
        if id.is_empty()
            || id.len() > 128
            || !id
                .chars()
                .all(|value| value.is_ascii_alphanumeric() || value == '-')
        {
            return Err("REPORT_SAVE_REQUEST_INVALID".into());
        }
        if let Some(value) = registry.pending.get(id) {
            let _ = value.cancel.send(true);
        } else if registry.cancelled.len() < 256 || registry.cancelled.contains(id) {
            registry.cancelled.insert(id.into());
        } else {
            return Err("REPORT_CANCEL_UNCONFIRMED".into());
        }
        Ok(())
    }
}
impl Drop for Saves {
    fn drop(&mut self) {
        if let Ok(registry) = self.0.get_mut() {
            for value in registry.pending.values() {
                let _ = value.cancel.send(true);
            }
        }
    }
}
fn hash(value: &str) -> bool {
    value.len() == 64
        && value
            .bytes()
            .all(|value| value.is_ascii_digit() || (b'a'..=b'f').contains(&value))
}
fn valid_archive(archive: &Archive, run: &str) -> bool {
    archive.run_id == run
        && archive
            .archive_id
            .strip_prefix("archive_")
            .is_some_and(|value| {
                value.len() == 32
                    && value
                        .bytes()
                        .all(|value| value.is_ascii_digit() || (b'a'..=b'f').contains(&value))
            })
        && archive.file_name == format!("vilox-report-{}.zip", archive.archive_id)
        && (4..=MAX_BYTES).contains(&archive.byte_length)
        && archive.chunk_bytes == CHUNK
        && hash(&archive.sha256)
}
async fn rpc(
    bridge: &Bridge,
    workspace: &str,
    method: &str,
    params: Value,
) -> Result<Value, String> {
    let request_id = format!(
        "studio-report:{}:{method}",
        params["archiveId"].as_str().unwrap_or_default()
    );
    let body =
        json!({"method":method,"workspaceId":workspace,"requestId":request_id,"params":params});
    let mut response = request_fn(
        bridge,
        "/rpc",
        Bytes::from(serde_json::to_vec(&body).map_err(|_| "REPORT_REQUEST_INVALID")?),
    )
    .await?;
    let mut bytes = Vec::new();
    while let Some(frame) = response.body_mut().frame().await {
        if let Ok(data) = frame
            .map_err(|_| "REPORT_RESPONSE_INTERRUPTED")?
            .into_data()
        {
            if bytes.len() + data.len() > 1 << 20 {
                return Err("REPORT_RESPONSE_BUDGET_EXCEEDED".into());
            }
            bytes.extend_from_slice(&data);
        }
    }
    let response: Value = serde_json::from_slice(&bytes).map_err(|_| "REPORT_RESPONSE_INVALID")?;
    if response["error"]["code"].is_string() {
        return Err("REPORT_ENGINE_REQUEST_FAILED".into());
    }
    response
        .get("result")
        .cloned()
        .ok_or_else(|| "REPORT_RESPONSE_INVALID".into())
}
fn chunk(value: Value, archive: &Archive, offset: u64) -> Result<Vec<u8>, String> {
    let count = CHUNK.min(archive.byte_length - offset);
    let encoded = value["base64"].as_str().ok_or("REPORT_CHUNK_INVALID")?;
    if value["archiveId"] != archive.archive_id
        || value["offset"].as_u64() != Some(offset)
        || value["byteLength"].as_u64() != Some(archive.byte_length)
        || value["eof"].as_bool() != Some(offset + count == archive.byte_length)
        || encoded.len() as u64 != 4 * count.div_ceil(3)
    {
        return Err("REPORT_CHUNK_INVALID".into());
    }
    let data = STANDARD
        .decode(encoded)
        .map_err(|_| "REPORT_CHUNK_INVALID")?;
    if data.len() as u64 != count
        || STANDARD.encode(&data) != encoded
        || value["sha256"].as_str() != Some(format!("{:x}", Sha256::digest(&data)).as_str())
        || offset == 0 && data[..4] != *b"PK\x03\x04" && data[..4] != *b"PK\x05\x06"
    {
        return Err("REPORT_CHUNK_CONTENT_CHANGED".into());
    }
    Ok(data)
}
struct Stage(PathBuf);
impl Drop for Stage {
    fn drop(&mut self) {
        let _ = std::fs::remove_file(&self.0);
    }
}
fn destination(path: PathBuf) -> Result<PathBuf, String> {
    if !path.is_absolute() || path.file_name().is_none() {
        return Err("REPORT_SAVE_PATH_INVALID".into());
    }
    let parent = path
        .parent()
        .and_then(|value| value.canonicalize().ok())
        .filter(|value| value.is_dir())
        .ok_or("REPORT_SAVE_DIRECTORY_UNAVAILABLE")?;
    let target = parent.join(path.file_name().expect("checked filename"));
    match std::fs::symlink_metadata(&target) {
        Err(error) if error.kind() == std::io::ErrorKind::NotFound => Ok(target),
        Ok(_) => Err("REPORT_SAVE_FILE_EXISTS".into()),
        Err(_) => Err("REPORT_SAVE_PATH_UNAVAILABLE".into()),
    }
}
async fn cancellable<T>(
    operation: impl Future<Output = Result<T, String>>,
    cancel: &mut watch::Receiver<bool>,
) -> Result<T, String> {
    if *cancel.borrow() {
        return Err("REPORT_SAVE_CANCELLED".into());
    }
    let mut operation = std::pin::pin!(operation);
    let mut changed = std::pin::pin!(cancel.changed());
    std::future::poll_fn(|context| {
        if changed.as_mut().poll(context).is_ready() {
            return Poll::Ready(Err("REPORT_SAVE_CANCELLED".into()));
        }
        operation.as_mut().poll(context)
    })
    .await
}
async fn selected_path(
    window: &WebviewWindow,
    name: &str,
    cancel: &mut watch::Receiver<bool>,
    reservation: picker::Reservation,
) -> Result<Option<PathBuf>, String> {
    if *cancel.borrow() {
        return Err("REPORT_SAVE_CANCELLED".into());
    }
    let (send, receive) = tokio::sync::oneshot::channel();
    window
        .dialog()
        .file()
        .set_parent(window)
        .set_title("保存 Vilox 报告（选择新文件）")
        .set_file_name(name)
        .add_filter("ZIP 报告", &["zip"])
        .save_file(picker::completion(reservation, send));
    cancellable(
        async {
            receive
                .await
                .map_err(|_| "REPORT_SAVE_DIALOG_UNAVAILABLE".to_string())?
                .map(|path| {
                    path.into_path()
                        .map_err(|_| "REPORT_SAVE_PATH_INVALID".to_string())
                })
                .transpose()
        },
        cancel,
    )
    .await
}
async fn transfer(
    window: &WebviewWindow,
    bridge: &Bridge,
    request: &SaveRequest,
    target: &Path,
    cancel: &mut watch::Receiver<bool>,
) -> Result<Stage, String> {
    let stage_path = target
        .parent()
        .ok_or("REPORT_SAVE_PATH_INVALID")?
        .join(format!(".vilox-report-{}.part", request.download_id));
    let mut output = tokio::fs::OpenOptions::new()
        .write(true)
        .create_new(true)
        .mode(0o600)
        .open(&stage_path)
        .await
        .map_err(|_| "REPORT_SAVE_STAGE_UNAVAILABLE")?;
    let stage = Stage(stage_path);
    let mut digest = Sha256::new();
    let mut offset = 0;
    while offset < request.archive.byte_length {
        if *cancel.borrow() {
            return Err("REPORT_SAVE_CANCELLED".into());
        }
        let result = cancellable(
            rpc(
                bridge,
                &request.workspace,
                "report.exportRead",
                json!({"archiveId":request.archive.archive_id,"offset":offset}),
            ),
            cancel,
        )
        .await?;
        let bytes = chunk(result, &request.archive, offset)?;
        output
            .write_all(&bytes)
            .await
            .map_err(|_| "REPORT_SAVE_WRITE_FAILED")?;
        digest.update(&bytes);
        offset += bytes.len() as u64;
        let _ = window.emit(EVENT, json!({"downloadId":request.download_id,"received":offset,"byteLength":request.archive.byte_length,"fileName":request.archive.file_name}));
    }
    if format!("{:x}", digest.finalize()) != request.archive.sha256 {
        return Err("REPORT_ARCHIVE_CONTENT_CHANGED".into());
    }
    output
        .sync_all()
        .await
        .map_err(|_| "REPORT_SAVE_SYNC_FAILED")?;
    output
        .shutdown()
        .await
        .map_err(|_| "REPORT_SAVE_WRITE_FAILED")?;
    drop(output);
    if *cancel.borrow() {
        return Err("REPORT_SAVE_CANCELLED".into());
    }
    Ok(stage)
}
#[tauri::command]
pub async fn report_save(
    window: WebviewWindow,
    state: tauri::State<'_, Arc<Bridge>>,
    saves: tauri::State<'_, Saves>,
    pickers: tauri::State<'_, picker::Pickers>,
    request: SaveRequest,
) -> Result<Option<Saved>, Failure> {
    if !picker::trusted_page(
        window.label(),
        &window
            .url()
            .map_err(|_| Failure::new("REPORT_CALLER_REJECTED", false))?,
    ) || request.workspace.is_empty()
        || request.workspace.len() > 1024
        || !valid_archive(&request.archive, &request.run_id)
    {
        return Err(Failure::new("REPORT_SAVE_REQUEST_INVALID", false));
    }
    let (_registration, mut cancel) = saves
        .register(&request.download_id, &request.archive.archive_id)
        .map_err(|code| Failure::new(code, false))?;
    let result: Result<Option<Saved>, String> = async {
        let outcome: Result<Option<(PathBuf, Stage)>, String> = async {
            let target = {
                let reservation = pickers.reserve()?;
                selected_path(
                    &window,
                    &request.archive.file_name,
                    &mut cancel,
                    reservation,
                )
                .await?
            };
            let Some(target) = target else {
                return Ok(None);
            };
            let target = destination(target)?;
            let stage = transfer(&window, &state, &request, &target, &mut cancel).await?;
            Ok(Some((target, stage)))
        }
        .await;
        // Rust owns close for this RPC-chunk path, including picker cancellation
        // and read/write failure. The raw Web endpoint is a different single owner.
        let close = tokio::time::timeout(
            std::time::Duration::from_secs(5),
            rpc(
                &state,
                &request.workspace,
                "report.exportClose",
                json!({"archiveId":request.archive.archive_id}),
            ),
        )
        .await;
        if !matches!(close, Ok(Ok(ref value)) if value["closed"] == true) {
            return Err("REPORT_ARCHIVE_CLOSE_UNCONFIRMED".into());
        }
        let Some((target, stage)) = outcome? else {
            return Ok(None);
        };
        if *cancel.borrow() {
            return Err("REPORT_SAVE_CANCELLED".into());
        }
        // The temporary file is on the destination filesystem. Never replace a
        // pre-existing file or one created while the save dialog was open.
        tokio::fs::hard_link(&stage.0, &target)
            .await
            .map_err(|_| "REPORT_SAVE_PUBLISH_FAILED")?;
        tokio::fs::File::open(target.parent().ok_or("REPORT_SAVE_PATH_INVALID")?)
            .await
            .map_err(|_| "REPORT_SAVE_SYNC_FAILED")?
            .sync_all()
            .await
            .map_err(|_| "REPORT_SAVE_SYNC_FAILED")?;
        Ok(Some(Saved {
            download_id: request.download_id,
            path: target.to_string_lossy().into(),
            file_name: target
                .file_name()
                .ok_or("REPORT_SAVE_PATH_INVALID")?
                .to_string_lossy()
                .into(),
            byte_length: request.archive.byte_length,
        }))
    }
    .await;
    result.map_err(|code| Failure::new(code, true))
}
#[tauri::command]
pub async fn report_cancel(
    window: WebviewWindow,
    saves: tauri::State<'_, Saves>,
    download_id: String,
) -> Result<(), String> {
    if !picker::trusted_page(
        window.label(),
        &window.url().map_err(|_| "REPORT_CALLER_REJECTED")?,
    ) {
        return Err("REPORT_CALLER_REJECTED".into());
    }
    saves.cancel(&download_id)
}
#[cfg(test)]
mod tests {
    use super::*;
    fn archive() -> Archive {
        Archive {
            archive_id: format!("archive_{}", "a".repeat(32)),
            run_id: "run".into(),
            file_name: format!("vilox-report-archive_{}.zip", "a".repeat(32)),
            byte_length: 8,
            chunk_bytes: CHUNK,
            sha256: format!("{:x}", Sha256::digest(b"PK\x03\x04data")),
            expires_at: "2026-10-24T00:00:00Z".into(),
        }
    }
    fn value() -> Value {
        let archive = archive();
        json!({"archiveId":archive.archive_id,"offset":0,"byteLength":8,"eof":true,"base64":STANDARD.encode(b"PK\x03\x04data"),"sha256":archive.sha256})
    }
    #[test]
    fn bounded_chunk_requires_exact_owner_offset_length_eof_hash_and_zip() {
        assert_eq!(chunk(value(), &archive(), 0).unwrap(), b"PK\x03\x04data");
        for (field, invalid) in [
            ("archiveId", json!("other")),
            ("offset", json!(1)),
            ("byteLength", json!(9)),
            ("eof", json!(false)),
            ("sha256", json!("0".repeat(64))),
            ("base64", json!("!".repeat(12))),
        ] {
            let mut value = value();
            value[field] = invalid;
            assert!(chunk(value, &archive(), 0).is_err());
        }
        assert!(valid_archive(&archive(), "run"));
        assert!(!valid_archive(&archive(), "other"));
    }
    #[test]
    fn pending_ownership_and_cancel_are_exact_and_drop_releases_the_slot() {
        let saves = Saves::default();
        let (owned, receive) = saves.register("save-a", "archive-a").unwrap();
        assert!(saves.register("save-b", "archive-a").is_err());
        saves.cancel("save-other").unwrap();
        assert!(!*receive.borrow());
        saves.cancel("save-a").unwrap();
        assert!(*receive.borrow());
        drop(owned);
        assert!(saves.register("save-a", "archive-a").is_ok());
        let (_early, receive) = saves.register("save-other", "archive-other").unwrap();
        assert!(*receive.borrow());
    }
    #[test]
    fn cancellation_drops_the_pending_read_future_and_cannot_publish_success() {
        tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .unwrap()
            .block_on(async {
                let (send, mut receive) = watch::channel(false);
                let pending =
                    cancellable(std::future::pending::<Result<(), String>>(), &mut receive);
                let cancellation = tokio::spawn(async move {
                    tokio::task::yield_now().await;
                    send.send(true).unwrap();
                });
                assert_eq!(pending.await.unwrap_err(), "REPORT_SAVE_CANCELLED");
                cancellation.await.unwrap();
            });
    }
    #[test]
    fn publication_refuses_existing_or_racing_files_without_replacing_them() {
        let root = std::env::temp_dir().join(format!("vilox-report-save-{}", std::process::id()));
        std::fs::create_dir_all(&root).unwrap();
        let target = root.join("report.zip");
        let stage = Stage(root.join("owned.part"));
        std::fs::write(&stage.0, b"PK\x03\x04data").unwrap();
        let target = destination(target).unwrap();
        std::fs::write(&target, b"existing").unwrap();
        assert!(std::fs::hard_link(&stage.0, &target).is_err());
        assert_eq!(std::fs::read(&target).unwrap(), b"existing");
        assert!(destination(target.clone()).is_err());
        drop(stage);
        std::fs::remove_file(target).unwrap();
        std::fs::remove_dir(root).unwrap();
    }
}
