use serde::Serialize;
use std::{
    collections::HashMap,
    fs::{self, File},
    io::{self, Read},
    os::unix::fs::{DirBuilderExt, PermissionsExt},
    path::{Path, PathBuf},
    sync::Mutex,
};
use tauri::Url;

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
    root: PathBuf,
    directory: PathBuf,
    stage: PathBuf,
    target: PathBuf,
    file_name: String,
    kind: DownloadKind,
}

#[derive(Clone, Copy)]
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

impl Drop for Pending {
    fn drop(&mut self) {
        // Only these two paths were created for this download. Never recursively remove Downloads.
        let _ = fs::remove_file(&self.stage);
        let _ = fs::remove_dir(&self.directory);
    }
}

#[derive(Default)]
struct Registry {
    sequence: u64,
    pending: HashMap<String, Pending>,
}

pub struct Downloads {
    root: Option<PathBuf>,
    registry: Mutex<Registry>,
}

impl Downloads {
    pub fn new(root: Option<PathBuf>) -> Self {
        Self {
            root,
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
        if registry.pending.contains_key(url.as_str()) {
            return Err(rejected("DOWNLOAD_ALREADY_PENDING"));
        }
        if registry.pending.len() >= MAX_PENDING {
            return Err(rejected("DOWNLOAD_BUDGET_EXCEEDED"));
        }
        let root = self
            .root
            .as_ref()
            .and_then(|root| root.canonicalize().ok())
            .filter(|root| root.is_dir())
            .ok_or_else(|| rejected("DOWNLOAD_DIRECTORY_UNAVAILABLE"))?;
        let target = available_target(&root, name, &registry)
            .map_err(|_| rejected("DOWNLOAD_DIRECTORY_UNAVAILABLE"))?;
        // WKDownload chooses its destination before writing. A private staging directory plus
        // atomic hard-link publication prevents overwriting a file created after this callback.
        let mut directory = None;
        for suffix in 0..100 {
            let candidate = root.join(format!(".vilox-{id}-{suffix}"));
            match fs::DirBuilder::new().mode(0o700).create(&candidate) {
                Ok(()) => {
                    directory = Some(candidate);
                    break;
                }
                Err(error) if error.kind() == io::ErrorKind::AlreadyExists => continue,
                Err(_) => return Err(rejected("DOWNLOAD_DIRECTORY_UNAVAILABLE")),
            }
        }
        let directory = directory.ok_or_else(|| rejected("DOWNLOAD_DIRECTORY_UNAVAILABLE"))?;
        let stage = directory.join(kind.stage_name());
        let feedback = Feedback {
            download_id: id.clone(),
            status: "started",
            file_name: target.file_name().map(|name| name.to_string_lossy().into()),
            path: None,
            code: None,
        };
        registry.pending.insert(
            url.as_str().into(),
            Pending {
                id,
                root,
                directory,
                stage: stage.clone(),
                target,
                file_name: name.into(),
                kind,
            },
        );
        Ok((stage, feedback))
    }

    pub fn finish(&self, url: &Url, path: Option<&Path>, success: bool) -> Option<Feedback> {
        let mut registry = self.registry.lock().ok()?;
        let mut pending = registry.pending.remove(url.as_str())?;
        let mut feedback = Feedback {
            download_id: pending.id.clone(),
            status: "failed",
            file_name: Some(pending.file_name.clone()),
            path: None,
            code: Some("DOWNLOAD_FAILED"),
        };
        // macOS reports no path. When a platform supplies one it must be our exact destination.
        if !success || path.is_some_and(|path| path != pending.stage) {
            return Some(feedback);
        }
        let result = (|| -> io::Result<PathBuf> {
            if !fs::symlink_metadata(&pending.stage)?.file_type().is_file() {
                return Err(io::Error::other("download is not a regular file"));
            }
            let mut file = File::open(&pending.stage)?;
            if matches!(pending.kind, DownloadKind::Archive) {
                let mut signature = [0; 4];
                file.read_exact(&mut signature)?;
                if signature != *b"PK\x03\x04" && signature != *b"PK\x05\x06" {
                    return Err(io::Error::other("download is not a ZIP"));
                }
            }
            // Preserve metadata and raw captures exactly, including empty bodies.
            // No archive, metadata or raw byte download gains executable permissions.
            file.set_permissions(fs::Permissions::from_mode(0o600))?;
            file.sync_all()?;
            for _ in 0..10_000 {
                match fs::hard_link(&pending.stage, &pending.target) {
                    Ok(()) => return Ok(pending.target.clone()),
                    Err(error) if error.kind() == io::ErrorKind::AlreadyExists => {
                        pending.target =
                            available_target(&pending.root, &pending.file_name, &registry)?;
                    }
                    Err(error) => return Err(error),
                }
            }
            Err(io::Error::other("download collision budget exceeded"))
        })();
        if let Ok(target) = result {
            feedback.status = "completed";
            feedback.file_name = target.file_name().map(|name| name.to_string_lossy().into());
            feedback.path = Some(target.to_string_lossy().into());
            feedback.code = None;
        } else {
            feedback.code = Some("DOWNLOAD_SAVE_FAILED");
        }
        Some(feedback)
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

fn available_target(root: &Path, name: &str, registry: &Registry) -> io::Result<PathBuf> {
    let extension = if name.ends_with(".partial.bin") {
        ".partial.bin"
    } else if name.ends_with(".bin") {
        ".bin"
    } else if name.ends_with(".json") {
        ".json"
    } else {
        ".zip"
    };
    for suffix in 0..10_000 {
        let name = if suffix == 0 {
            name.to_string()
        } else {
            format!(
                "{} ({suffix}){extension}",
                &name[..name.len() - extension.len()]
            )
        };
        let target = root.join(name);
        let occupied = match fs::symlink_metadata(&target) {
            Ok(_) => true,
            Err(error) if error.kind() == io::ErrorKind::NotFound => false,
            Err(error) => return Err(error),
        };
        if !occupied
            && !registry
                .pending
                .values()
                .any(|pending| pending.target == target)
        {
            return Ok(target);
        }
    }
    Err(io::Error::other("download collision budget exceeded"))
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
                downloads: Downloads::new(Some(root.clone())),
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
        let done = fixture.downloads.finish(&url, None, true).unwrap();
        assert_eq!(done.status, "completed");
        assert_eq!(
            done.path,
            Some(fixture.root.join("flow.zip").to_string_lossy().into())
        );
        assert_eq!(fs::read(fixture.root.join("flow.zip")).unwrap(), bytes);
        assert!(!stage.parent().unwrap().exists());
        assert!(fixture.downloads.finish(&url, None, true).is_none());
        assert!(!serde_json::to_string(&done).unwrap().contains("blob:"));
    }

    #[test]
    fn existing_pending_dangling_symlink_and_racing_files_are_not_overwritten() {
        let fixture = Fixture::new();
        fs::write(fixture.root.join("flow.zip"), b"existing").unwrap();
        std::os::unix::fs::symlink("missing", fixture.root.join("flow (1).zip")).unwrap();
        let (first, stage_a, start_a) = fixture.request("first", "flow.zip");
        let (second, stage_b, start_b) = fixture.request("second", "flow.zip");
        assert_eq!(start_a.file_name.as_deref(), Some("flow (2).zip"));
        assert_eq!(start_b.file_name.as_deref(), Some("flow (3).zip"));
        fs::write(fixture.root.join("flow (2).zip"), b"racing file").unwrap();
        fs::write(&stage_a, b"PK\x03\x04first").unwrap();
        fs::write(&stage_b, b"PK\x03\x04second").unwrap();
        let done_a = fixture.downloads.finish(&first, None, true).unwrap();
        let done_b = fixture.downloads.finish(&second, None, true).unwrap();
        assert_eq!(done_a.file_name.as_deref(), Some("flow (4).zip"));
        assert_eq!(done_b.file_name.as_deref(), Some("flow (3).zip"));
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
            let failed = fixture.downloads.finish(&url, path, success).unwrap();
            assert_eq!(failed.status, "failed");
            assert!(failed.path.is_none());
            assert!(!fixture.root.join(format!("{id}.zip")).exists());
            assert!(!stage.parent().unwrap().exists());
        }
        assert!(fixture
            .downloads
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
        let missing = Downloads::new(None);
        assert_eq!(
            missing
                .request(
                    &page,
                    &Url::parse("blob:tauri://localhost/id").unwrap(),
                    Path::new("flow.zip")
                )
                .unwrap_err()
                .code,
            Some("DOWNLOAD_DIRECTORY_UNAVAILABLE")
        );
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
        let done = fixture.downloads.finish(&url, None, true).unwrap();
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
    fn metadata_json_collisions_preserve_extension_and_never_overwrite_other_files() {
        let fixture = Fixture::new();
        let name = "flow-saved-metadata.json";
        fs::write(fixture.root.join(name), b"existing").unwrap();
        std::os::unix::fs::symlink("missing", fixture.root.join("flow-saved-metadata (1).json"))
            .unwrap();
        let (first, first_stage, first_start) = fixture.request("metadata-first", name);
        let (second, second_stage, second_start) = fixture.request("metadata-second", name);
        assert_eq!(
            first_start.file_name.as_deref(),
            Some("flow-saved-metadata (2).json")
        );
        assert_eq!(
            second_start.file_name.as_deref(),
            Some("flow-saved-metadata (3).json")
        );
        let racing = fixture.root.join("flow-saved-metadata (2).json");
        fs::write(&racing, b"racing").unwrap();
        fs::write(&first_stage, b"{\"first\":true}\n").unwrap();
        fs::write(&second_stage, b"{\"second\":true}\n").unwrap();
        let first_done = fixture.downloads.finish(&first, None, true).unwrap();
        let second_done = fixture.downloads.finish(&second, None, true).unwrap();
        assert_eq!(first_done.status, "completed");
        assert_eq!(second_done.status, "completed");
        assert_eq!(
            first_done.file_name.as_deref(),
            Some("flow-saved-metadata (4).json")
        );
        assert_eq!(
            second_done.file_name.as_deref(),
            Some("flow-saved-metadata (3).json")
        );
        assert_eq!(fs::read(fixture.root.join(name)).unwrap(), b"existing");
        assert_eq!(fs::read(racing).unwrap(), b"racing");
        assert_eq!(
            fs::read(fixture.root.join("flow-saved-metadata (4).json")).unwrap(),
            b"{\"first\":true}\n"
        );
        assert_eq!(
            fs::read(fixture.root.join("flow-saved-metadata (3).json")).unwrap(),
            b"{\"second\":true}\n"
        );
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
            let done = fixture.downloads.finish(&url, None, true).unwrap();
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
    fn partial_binary_collisions_preserve_suffix_and_never_overwrite_or_escape_downloads() {
        let fixture = Fixture::new();
        let other = fixture.root.join("keep.bin");
        fs::write(&other, b"unrelated").unwrap();
        std::os::unix::fs::symlink(&other, fixture.root.join("flow.partial.bin")).unwrap();
        let (url, stage, started) = fixture.request("raw-collision", "flow.partial.bin");
        assert_eq!(started.file_name.as_deref(), Some("flow (1).partial.bin"));
        fs::write(fixture.root.join("flow (1).partial.bin"), b"racing").unwrap();
        let bytes = b"\0\xff\x80raw";
        fs::write(&stage, bytes).unwrap();
        let done = fixture.downloads.finish(&url, Some(&stage), true).unwrap();
        assert_eq!(done.status, "completed");
        assert_eq!(done.file_name.as_deref(), Some("flow (2).partial.bin"));
        assert_eq!(
            fs::read(fixture.root.join("flow (2).partial.bin")).unwrap(),
            bytes
        );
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
            fixture.downloads.finish(&url, None, true).unwrap().status,
            "completed"
        );
    }

    #[test]
    fn pending_budget_and_owner_drop_keep_downloads_outside_owned_stage_untouched() {
        let fixture = Fixture::new();
        fs::write(fixture.root.join("keep.txt"), b"unrelated").unwrap();
        let downloads = Downloads::new(Some(fixture.root.clone()));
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
        drop(downloads);
        assert!(stages.iter().all(|stage| !stage.parent().unwrap().exists()));
        assert_eq!(
            fs::read(fixture.root.join("keep.txt")).unwrap(),
            b"unrelated"
        );
        assert_eq!(fs::read_dir(&fixture.root).unwrap().count(), 1);
    }
}
