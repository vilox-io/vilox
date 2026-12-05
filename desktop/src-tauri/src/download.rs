use crate::picker;
use serde::Serialize;
use std::{
    collections::{HashMap, HashSet},
    fs::{self, File, OpenOptions},
    io::{self, Read, Seek, SeekFrom},
    os::unix::fs::{DirBuilderExt, OpenOptionsExt, PermissionsExt},
    path::{Path, PathBuf},
    sync::Mutex,
};
use tauri::{Manager, Url, WebviewWindow};
use tauri_plugin_dialog::DialogExt;

pub const EVENT: &str = "vilox:download";
const MAX_PENDING: usize = 32;

#[derive(Clone, Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Feedback {
    download_id: String,
    status: &'static str,
    #[serde(skip_serializing_if = "Option::is_none")]
    file_name: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    path: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    code: Option<&'static str>,
}

struct Pending {
    id: String,
    stage: Stage,
    file_name: String,
    kind: DownloadKind,
}

struct Stage {
    directory: PathBuf,
    path: PathBuf,
}

impl Stage {
    fn create(root: &Path, id: &str, kind: DownloadKind) -> io::Result<Self> {
        for suffix in 0..100 {
            let directory = root.join(format!(".vilox-{id}-{suffix}"));
            match fs::DirBuilder::new().mode(0o700).create(&directory) {
                Ok(()) => {
                    return Ok(Self {
                        path: directory.join(kind.stage_name()),
                        directory,
                    })
                }
                Err(error) if error.kind() == io::ErrorKind::AlreadyExists => continue,
                Err(error) => return Err(error),
            }
        }
        Err(io::Error::other(
            "download staging collision budget exceeded",
        ))
    }
}

impl Drop for Stage {
    fn drop(&mut self) {
        // Only these two paths were created for this download. Never recursively remove a root.
        let _ = fs::remove_file(&self.path);
        let _ = fs::remove_dir(&self.directory);
    }
}

#[derive(Clone, Copy, PartialEq)]
enum DownloadKind {
    Archive,
    Binary,
    MetadataJson,
}

impl DownloadKind {
    fn from_name(name: &str) -> Option<Self> {
        if name.ends_with(".zip") {
            Some(Self::Archive)
        } else if name.ends_with(".bin") {
            Some(Self::Binary)
        } else if name.ends_with(".json") {
            Some(Self::MetadataJson)
        } else {
            None
        }
    }

    fn stage_name(self) -> &'static str {
        match self {
            Self::Archive => "archive.zip",
            Self::Binary => "content.bin",
            Self::MetadataJson => "metadata.json",
        }
    }
}

#[derive(Default)]
struct Registry {
    sequence: u64,
    pending: HashMap<String, Pending>,
    active: HashSet<String>,
}

pub struct Downloads {
    registry: Mutex<Registry>,
}

impl Downloads {
    pub fn new() -> Self {
        Self {
            registry: Mutex::new(Registry::default()),
        }
    }

    pub fn request(
        &self,
        page: &Url,
        url: &Url,
        suggested: &Path,
    ) -> Result<(PathBuf, Feedback), Feedback> {
        let mut registry = self.registry.lock().map_err(|_| Feedback {
            download_id: "download-unavailable".into(),
            status: "rejected",
            file_name: None,
            path: None,
            code: Some("DOWNLOAD_UNAVAILABLE"),
        })?;
        registry.sequence += 1;
        let id = format!("download-{}-{}", std::process::id(), registry.sequence);
        let rejected = |code| Feedback {
            download_id: id.clone(),
            status: "rejected",
            file_name: None,
            path: None,
            code: Some(code),
        };
        if !local_blob(page, url) {
            return Err(rejected("DOWNLOAD_SOURCE_REJECTED"));
        }
        let name = suggested
            .file_name()
            .and_then(|name| name.to_str())
            .filter(|name| valid_name(name))
            .ok_or_else(|| rejected("DOWNLOAD_NAME_REJECTED"))?;
        let kind =
            DownloadKind::from_name(name).ok_or_else(|| rejected("DOWNLOAD_NAME_REJECTED"))?;
        if registry.active.contains(url.as_str()) {
            return Err(rejected("DOWNLOAD_ALREADY_PENDING"));
        }
        if registry.active.len() >= MAX_PENDING {
            return Err(rejected("DOWNLOAD_BUDGET_EXCEEDED"));
        }
        registry.active.insert(url.as_str().into());
        drop(registry);
        // Requested must return WKDownload's destination synchronously. Only create a private
        // system-temp stage here; even inspecting Downloads can wait for a macOS permission prompt.
        let stage = match Stage::create(&std::env::temp_dir(), &id, kind) {
            Ok(stage) => stage,
            Err(_) => {
                if let Ok(mut registry) = self.registry.lock() {
                    registry.active.remove(url.as_str());
                }
                return Err(rejected("DOWNLOAD_STAGE_UNAVAILABLE"));
            }
        };
        let destination = stage.path.clone();
        let feedback = Feedback {
            download_id: id.clone(),
            status: "started",
            file_name: Some(name.into()),
            path: None,
            code: None,
        };
        let mut registry = self
            .registry
            .lock()
            .map_err(|_| rejected("DOWNLOAD_UNAVAILABLE"))?;
        registry.pending.insert(
            url.as_str().into(),
            Pending {
                id,
                stage,
                file_name: name.into(),
                kind,
            },
        );
        Ok((destination, feedback))
    }

    // The blocking owner retains Pending and the active budget through the dialog, I/O and cleanup.
    // Duplicate Finished events cannot claim the same operation; no filesystem work holds the lock.
    pub fn finish(
        &self,
        url: &Url,
        path: Option<&Path>,
        success: bool,
        select: impl FnOnce(&str) -> Result<Option<PathBuf>, &'static str>,
        notify: impl Fn(&Feedback),
    ) -> Option<Feedback> {
        let pending = {
            let mut registry = self.registry.lock().ok()?;
            registry.pending.remove(url.as_str())?
        };
        let mut feedback = Feedback {
            download_id: pending.id.clone(),
            status: "failed",
            file_name: Some(pending.file_name.clone()),
            path: None,
            code: Some("DOWNLOAD_FAILED"),
        };
        let result = (|| -> Result<Option<PathBuf>, &'static str> {
            // macOS reports no path. Any supplied path must be this operation's exact temp stage.
            if !success || path.is_some_and(|path| path != pending.stage.path) {
                return Err("DOWNLOAD_FAILED");
            }
            let mut file = pending
                .validated_file()
                .map_err(|_| "DOWNLOAD_CONTENT_INVALID")?;
            feedback.status = "choosing";
            feedback.code = None;
            notify(&feedback);
            let Some(selected) = select(&pending.file_name)? else {
                return Ok(None);
            };
            let name = selected
                .file_name()
                .and_then(|name| name.to_str())
                .filter(|name| {
                    valid_name(name) && DownloadKind::from_name(name) == Some(pending.kind)
                })
                .ok_or("DOWNLOAD_NAME_REJECTED")?;
            if !selected.is_absolute()
                || selected.as_os_str().len() > 4096
                || selected
                    .to_str()
                    .is_none_or(|path| path.chars().any(char::is_control))
            {
                return Err("DOWNLOAD_PATH_INVALID");
            }
            feedback.status = "saving";
            feedback.file_name = Some(name.into());
            notify(&feedback);
            // Only now may we access the destination selected in the system Save panel.
            // Do not inspect neighbouring names or silently change the selected filename.
            let root = selected
                .parent()
                .ok_or("DOWNLOAD_PATH_INVALID")?
                .canonicalize()
                .map_err(|_| "DOWNLOAD_SAVE_FAILED")?;
            let target = root.join(name);
            let publication = Stage::create(&root, &pending.id, pending.kind)
                .map_err(|_| "DOWNLOAD_SAVE_FAILED")?;
            let mut saved = OpenOptions::new()
                .write(true)
                .create_new(true)
                .mode(0o600)
                .open(&publication.path)
                .map_err(|_| "DOWNLOAD_SAVE_FAILED")?;
            io::copy(&mut file, &mut saved).map_err(|_| "DOWNLOAD_SAVE_FAILED")?;
            saved
                .set_permissions(fs::Permissions::from_mode(0o600))
                .map_err(|_| "DOWNLOAD_SAVE_FAILED")?;
            saved.sync_all().map_err(|_| "DOWNLOAD_SAVE_FAILED")?;
            // The destination-side stage supports cross-volume downloads while the final
            // publication is atomic and exclusive. An existing file (including a symlink) wins.
            fs::hard_link(&publication.path, &target).map_err(|error| {
                if error.kind() == io::ErrorKind::AlreadyExists {
                    "DOWNLOAD_FILE_EXISTS"
                } else {
                    "DOWNLOAD_SAVE_FAILED"
                }
            })?;
            Ok(Some(target))
        })();
        match result {
            Ok(Some(target)) => {
                feedback.status = "completed";
                feedback.file_name = target.file_name().map(|name| name.to_string_lossy().into());
                feedback.path = Some(target.to_string_lossy().into());
                feedback.code = None;
            }
            Ok(None) => {
                feedback.status = "cancelled";
                feedback.code = None;
            }
            Err(code) => {
                feedback.status = "failed";
                feedback.code = Some(code);
            }
        }
        drop(pending);
        if let Ok(mut registry) = self.registry.lock() {
            registry.active.remove(url.as_str());
        }
        Some(feedback)
    }

    fn take_pending(&mut self) -> Vec<Pending> {
        let registry = self
            .registry
            .get_mut()
            .unwrap_or_else(|error| error.into_inner());
        registry
            .pending
            .drain()
            .map(|(_, pending)| pending)
            .collect()
    }
}

impl Drop for Downloads {
    fn drop(&mut self) {
        let pending = self.take_pending();
        if !pending.is_empty() {
            // A window may release its last owner on the UI thread. Cleanup belongs to a worker too.
            tauri::async_runtime::spawn_blocking(move || drop(pending));
        }
    }
}

fn local_blob(page: &Url, url: &Url) -> bool {
    let page_is_local = match (page.scheme(), page.host_str(), page.port()) {
        ("tauri", Some("localhost"), None) | ("http" | "https", Some("tauri.localhost"), None) => {
            true
        }
        ("http", Some("127.0.0.1"), Some(5123)) => cfg!(debug_assertions),
        _ => false,
    };
    if !page_is_local
        || !page.username().is_empty()
        || page.password().is_some()
        || url.scheme() != "blob"
        || url.as_str().len() > 4096
        || url.query().is_some()
        || url.fragment().is_some()
    {
        return false;
    }
    let Ok(origin) = Url::parse(url.path()) else {
        return false;
    };
    origin.scheme() == page.scheme()
        && origin.host_str() == page.host_str()
        && origin.port() == page.port()
        && origin.username().is_empty()
        && origin.password().is_none()
        && origin.query().is_none()
        && origin.fragment().is_none()
        && origin.path().strip_prefix('/').is_some_and(|id| {
            !id.is_empty()
                && id
                    .bytes()
                    .all(|byte| byte.is_ascii_alphanumeric() || byte == b'-')
        })
}

fn valid_name(name: &str) -> bool {
    name.len() <= 200
        && name.trim() == name
        && !name.starts_with('.')
        && DownloadKind::from_name(name).is_some()
        && name.len() > 4
        && !name
            .chars()
            .any(|c| c.is_control() || matches!(c, '/' | '\\' | ':'))
}

impl Pending {
    fn validated_file(&self) -> io::Result<File> {
        if !fs::symlink_metadata(&self.stage.path)?
            .file_type()
            .is_file()
        {
            return Err(io::Error::other("download is not a regular file"));
        }
        let mut file = File::open(&self.stage.path)?;
        if matches!(self.kind, DownloadKind::Archive) {
            let mut signature = [0; 4];
            file.read_exact(&mut signature)?;
            if signature != *b"PK\x03\x04" && signature != *b"PK\x05\x06" {
                return Err(io::Error::other("download is not a ZIP"));
            }
            file.seek(SeekFrom::Start(0))?;
        }
        file.set_permissions(fs::Permissions::from_mode(0o600))?;
        Ok(file)
    }
}

// Called by the download's blocking owner. The existing dialog plugin schedules NSSavePanel
// on the main thread; its real callback owns the shared picker reservation until dismissal.
pub fn selected_path(window: &WebviewWindow, name: &str) -> Result<Option<PathBuf>, &'static str> {
    let reservation = window
        .state::<picker::Pickers>()
        .reserve()
        .map_err(|_| "DOWNLOAD_PICKER_BUSY")?;
    let (send, receive) = tokio::sync::oneshot::channel();
    let extension = name
        .rsplit('.')
        .next()
        .expect("validated download extension");
    window
        .dialog()
        .file()
        .set_parent(window)
        .set_title("保存导出文件（选择新文件）")
        .set_file_name(name)
        .add_filter("导出文件", &[extension])
        .save_file(picker::completion(reservation, send));
    tauri::async_runtime::block_on(receive)
        .map_err(|_| "DOWNLOAD_DIALOG_UNAVAILABLE")?
        .map(|path| path.into_path().map_err(|_| "DOWNLOAD_PATH_INVALID"))
        .transpose()
}
