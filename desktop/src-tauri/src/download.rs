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

#[cfg(test)]
mod tests {
    use super::*;
    use std::sync::atomic::{AtomicU64, Ordering};

    static COUNTER: AtomicU64 = AtomicU64::new(0);
    struct Fixture {
        root: PathBuf,
        downloads: Downloads,
    }
    impl Fixture {
        fn new() -> Self {
            let root = std::env::temp_dir().join(format!(
                "vilox-download-test-{}-{}",
                std::process::id(),
                COUNTER.fetch_add(1, Ordering::Relaxed)
            ));
            fs::create_dir(&root).unwrap();
            let root = root.canonicalize().unwrap();
            Self {
                downloads: Downloads::new(),
                root,
            }
        }
        fn request(&self, id: &str, name: &str) -> (Url, PathBuf, Feedback) {
            let page = Url::parse("tauri://localhost/index.html").unwrap();
            let url = Url::parse(&format!("blob:tauri://localhost/{id}")).unwrap();
            let (path, feedback) = self
                .downloads
                .request(&page, &url, &self.root.join(name))
                .unwrap();
            (url, path, feedback)
        }
        fn finish(&self, url: &Url, path: Option<&Path>, success: bool) -> Option<Feedback> {
            self.downloads.finish(
                url,
                path,
                success,
                |name| Ok(Some(self.root.join(name))),
                |_| {},
            )
        }
    }
    impl Drop for Fixture {
        fn drop(&mut self) {
            fs::remove_dir_all(&self.root).unwrap();
        }
    }

    #[test]
    fn mac_finished_without_path_publishes_exact_zip_and_cleans_owned_stage() {
        let fixture = Fixture::new();
        let (url, stage, started) = fixture.request("first", "flow.zip");
        assert_eq!(started.status, "started");
        assert!(!fixture.root.join("flow.zip").exists());
        let bytes = b"PK\x03\x04exact archive bytes";
        fs::write(&stage, bytes).unwrap();
        let done = fixture.finish(&url, None, true).unwrap();
        assert_eq!(done.status, "completed");
        assert_eq!(
            done.path,
            Some(fixture.root.join("flow.zip").to_string_lossy().into())
        );
        assert_eq!(fs::read(fixture.root.join("flow.zip")).unwrap(), bytes);
        assert!(!stage.parent().unwrap().exists());
        assert!(fixture.finish(&url, None, true).is_none());
        assert!(!serde_json::to_string(&done).unwrap().contains("blob:"));
    }

    #[test]
    fn selected_existing_files_are_not_overwritten_or_automatically_renamed() {
        let fixture = Fixture::new();
        fs::write(fixture.root.join("flow.zip"), b"existing").unwrap();
        std::os::unix::fs::symlink("missing", fixture.root.join("flow (1).zip")).unwrap();
        let (first, stage_a, start_a) = fixture.request("first", "flow.zip");
        let (second, stage_b, start_b) = fixture.request("second", "flow.zip");
        assert_eq!(start_a.file_name.as_deref(), Some("flow.zip"));
        assert_eq!(start_b.file_name.as_deref(), Some("flow.zip"));
        fs::write(fixture.root.join("flow (2).zip"), b"racing file").unwrap();
        fs::write(&stage_a, b"PK\x03\x04first").unwrap();
        fs::write(&stage_b, b"PK\x03\x04second").unwrap();
        let done_a = fixture.finish(&first, None, true).unwrap();
        let done_b = fixture.finish(&second, None, true).unwrap();
        assert_eq!(done_a.code, Some("DOWNLOAD_FILE_EXISTS"));
        assert_eq!(done_b.code, Some("DOWNLOAD_FILE_EXISTS"));
        assert!(!fixture.root.join("flow (3).zip").exists());
        assert!(!fixture.root.join("flow (4).zip").exists());
        assert_eq!(
            fs::read(fixture.root.join("flow.zip")).unwrap(),
            b"existing"
        );
        assert_eq!(
            fs::read(fixture.root.join("flow (2).zip")).unwrap(),
            b"racing file"
        );
        assert!(fs::symlink_metadata(fixture.root.join("flow (1).zip"))
            .unwrap()
            .file_type()
            .is_symlink());
    }

    #[test]
    fn failed_unknown_wrong_path_and_non_zip_downloads_never_publish_success() {
        let fixture = Fixture::new();
        for (id, bytes, path, success) in [
            ("failed", &b"PK\x03\x04partial"[..], None, false),
            (
                "wrong-path",
                &b"PK\x03\x04valid"[..],
                Some(Path::new("/unowned")),
                true,
            ),
            ("not-zip", &b"not a zip"[..], None, true),
        ] {
            let (url, stage, _) = fixture.request(id, &format!("{id}.zip"));
            fs::write(&stage, bytes).unwrap();
            let failed = fixture.finish(&url, path, success).unwrap();
            assert_eq!(failed.status, "failed");
            assert!(failed.path.is_none());
            assert!(!fixture.root.join(format!("{id}.zip")).exists());
            assert!(!stage.parent().unwrap().exists());
        }
        assert!(fixture
            .finish(
                &Url::parse("blob:tauri://localhost/unowned").unwrap(),
                None,
                true
            )
            .is_none());
    }

    #[test]
    fn only_local_same_origin_blob_and_safe_download_names_are_accepted() {
        let fixture = Fixture::new();
        let page = Url::parse("tauri://localhost/index.html").unwrap();
        for url in [
            "https://example.test/archive.zip",
            "blob:https://example.test/id",
            "blob:null/id",
            "blob:tauri://localhost/id?secret=value",
            "blob:tauri://localhost/path/id",
        ] {
            let rejected = fixture
                .downloads
                .request(&page, &Url::parse(url).unwrap(), Path::new("flow.zip"))
                .unwrap_err();
            assert_eq!(rejected.code, Some("DOWNLOAD_SOURCE_REJECTED"));
            assert!(!serde_json::to_string(&rejected).unwrap().contains(url));
        }
        for name in [
            ".zip",
            ".bin",
            ".json",
            ".hidden.zip",
            ".hidden.json",
            "a\\b.zip",
            "bad:name.zip",
            "bad\nname.zip",
            "space.zip ",
            "source.ts",
            "capture.bin.sh",
            "capture.exe",
            "metadata.json.sh",
        ] {
            assert!(!valid_name(name));
        }
        let remote = Url::parse("https://example.test/").unwrap();
        assert!(!local_blob(
            &remote,
            &Url::parse("blob:https://example.test/id").unwrap()
        ));
    }

    #[test]
    fn saved_metadata_json_publishes_exact_bytes_without_execution_permissions() {
        let fixture = Fixture::new();
        let name = "flow_123-saved-metadata.json";
        let (url, stage, started) = fixture.request("metadata", name);
        assert_eq!(started.status, "started");
        assert_eq!(stage.file_name().unwrap(), "metadata.json");
        let metadata = format!(
            "{{\n  \"url\": \"https://example.test/搜索\",\n  \"header\": \"{}\"\n}}\n",
            "x".repeat(32 * 1024)
        );
        fs::write(&stage, metadata.as_bytes()).unwrap();
        fs::set_permissions(&stage, fs::Permissions::from_mode(0o777)).unwrap();
        let done = fixture.finish(&url, None, true).unwrap();
        let published = fixture.root.join(name);
        assert_eq!(done.status, "completed");
        assert_eq!(done.file_name.as_deref(), Some(name));
        assert_eq!(done.path, Some(published.to_string_lossy().into()));
        assert_eq!(fs::read(&published).unwrap(), metadata.as_bytes());
        assert_eq!(
            fs::metadata(&published).unwrap().permissions().mode() & 0o777,
            0o600
        );
        assert!(!stage.parent().unwrap().exists());
    }

    #[test]
    fn metadata_json_existing_selection_never_overwrites_or_renames() {
        let fixture = Fixture::new();
        let name = "flow-saved-metadata.json";
        fs::write(fixture.root.join(name), b"existing").unwrap();
        std::os::unix::fs::symlink("missing", fixture.root.join("flow-saved-metadata (1).json"))
            .unwrap();
        let (first, first_stage, first_start) = fixture.request("metadata-first", name);
        let (second, second_stage, second_start) = fixture.request("metadata-second", name);
        assert_eq!(
            first_start.file_name.as_deref(),
            Some("flow-saved-metadata.json")
        );
        assert_eq!(
            second_start.file_name.as_deref(),
            Some("flow-saved-metadata.json")
        );
        let racing = fixture.root.join("flow-saved-metadata (2).json");
        fs::write(&racing, b"racing").unwrap();
        fs::write(&first_stage, b"{\"first\":true}\n").unwrap();
        fs::write(&second_stage, b"{\"second\":true}\n").unwrap();
        let first_done = fixture.finish(&first, None, true).unwrap();
        let second_done = fixture.finish(&second, None, true).unwrap();
        assert_eq!(first_done.status, "failed");
        assert_eq!(second_done.status, "failed");
        assert_eq!(first_done.code, Some("DOWNLOAD_FILE_EXISTS"));
        assert_eq!(second_done.code, Some("DOWNLOAD_FILE_EXISTS"));
        assert_eq!(fs::read(fixture.root.join(name)).unwrap(), b"existing");
        assert_eq!(fs::read(racing).unwrap(), b"racing");
        assert!(!fixture.root.join("flow-saved-metadata (3).json").exists());
        assert!(!fixture.root.join("flow-saved-metadata (4).json").exists());
        assert!(
            fs::symlink_metadata(fixture.root.join("flow-saved-metadata (1).json"))
                .unwrap()
                .file_type()
                .is_symlink()
        );
        assert!(!first_stage.parent().unwrap().exists());
        assert!(!second_stage.parent().unwrap().exists());
    }

    #[test]
    fn raw_binary_empty_and_partial_bodies_publish_exact_bytes_without_execution_permissions() {
        let fixture = Fixture::new();
        let complete: Vec<u8> = (0..=255).cycle().take(8197).collect();
        for (index, name, bytes) in [
            (0, "response.bin", complete.as_slice()),
            (1, "empty.bin", &b""[..]),
            (2, "request.partial.bin", &b"\0\xff\x80partial\r\n"[..]),
        ] {
            let (url, stage, _) = fixture.request(&format!("raw-{index}"), name);
            fs::write(&stage, bytes).unwrap();
            fs::set_permissions(&stage, fs::Permissions::from_mode(0o777)).unwrap();
            let done = fixture.finish(&url, None, true).unwrap();
            assert_eq!(done.status, "completed");
            let published = fixture.root.join(name);
            assert_eq!(fs::read(&published).unwrap(), bytes);
            assert_eq!(
                fs::metadata(&published).unwrap().permissions().mode() & 0o777,
                0o600
            );
            assert!(!stage.parent().unwrap().exists());
        }
    }

    #[test]
    fn partial_binary_selected_symlink_is_not_overwritten_or_renamed() {
        let fixture = Fixture::new();
        let other = fixture.root.join("keep.bin");
        fs::write(&other, b"unrelated").unwrap();
        std::os::unix::fs::symlink(&other, fixture.root.join("flow.partial.bin")).unwrap();
        let (url, stage, started) = fixture.request("raw-collision", "flow.partial.bin");
        assert_eq!(started.file_name.as_deref(), Some("flow.partial.bin"));
        fs::write(fixture.root.join("flow (1).partial.bin"), b"racing").unwrap();
        let bytes = b"\0\xff\x80raw";
        fs::write(&stage, bytes).unwrap();
        let done = fixture.finish(&url, Some(&stage), true).unwrap();
        assert_eq!(done.status, "failed");
        assert_eq!(done.code, Some("DOWNLOAD_FILE_EXISTS"));
        assert!(!fixture.root.join("flow (2).partial.bin").exists());
        assert_eq!(fs::read(other).unwrap(), b"unrelated");
        assert_eq!(
            fs::read(fixture.root.join("flow (1).partial.bin")).unwrap(),
            b"racing"
        );
        assert!(fs::symlink_metadata(fixture.root.join("flow.partial.bin"))
            .unwrap()
            .file_type()
            .is_symlink());
    }

    #[test]
    fn duplicate_pending_blob_is_rejected_without_losing_original_ownership() {
        let fixture = Fixture::new();
        let (url, stage, _) = fixture.request("first", "flow.zip");
        let rejected = fixture
            .downloads
            .request(
                &Url::parse("tauri://localhost/").unwrap(),
                &url,
                Path::new("other.zip"),
            )
            .unwrap_err();
        assert_eq!(rejected.code, Some("DOWNLOAD_ALREADY_PENDING"));
        fs::write(stage, b"PK\x03\x04original").unwrap();
        assert_eq!(
            fixture.finish(&url, None, true).unwrap().status,
            "completed"
        );
    }

    #[test]
    fn pending_budget_and_detached_owner_cleanup_keep_downloads_outside_owned_stage_untouched() {
        let fixture = Fixture::new();
        fs::write(fixture.root.join("keep.txt"), b"unrelated").unwrap();
        let mut downloads = Downloads::new();
        let page = Url::parse("tauri://localhost/").unwrap();
        let mut stages = Vec::new();
        for index in 0..MAX_PENDING {
            let url = Url::parse(&format!("blob:tauri://localhost/pending-{index}")).unwrap();
            let (stage, _) = downloads
                .request(&page, &url, Path::new("flow.zip"))
                .unwrap();
            fs::write(&stage, b"PK\x03\x04partial").unwrap();
            stages.push(stage);
        }
        let overflow = Url::parse("blob:tauri://localhost/overflow").unwrap();
        assert_eq!(
            downloads
                .request(&page, &overflow, Path::new("flow.zip"))
                .unwrap_err()
                .code,
            Some("DOWNLOAD_BUDGET_EXCEEDED")
        );
        let pending = downloads.take_pending();
        drop(downloads);
        // This is the cleanup ownership moved to the worker, performed directly without a runtime.
        drop(pending);
        assert!(stages.iter().all(|stage| !stage.parent().unwrap().exists()));
        assert_eq!(
            fs::read(fixture.root.join("keep.txt")).unwrap(),
            b"unrelated"
        );
        assert_eq!(fs::read_dir(&fixture.root).unwrap().count(), 1);
    }
}
