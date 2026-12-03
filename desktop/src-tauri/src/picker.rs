use serde::Deserialize;
use std::{
    collections::HashSet,
    path::{Path, PathBuf},
    sync::{
        atomic::{AtomicBool, Ordering},
        Arc,
    },
};
use tauri::{Url, WebviewWindow};
use tauri_plugin_dialog::DialogExt;

#[derive(Clone, Copy, Debug, Deserialize, PartialEq)]
#[serde(rename_all = "camelCase")]
enum Mode {
    Workspace,
    Document,
    Plugin,
    Author,
    Package,
    Repro,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
pub struct PickerRequest {
    mode: Mode,
    root: Option<String>,
}

#[derive(Default)]
pub struct Pickers(Arc<AtomicBool>);

pub(crate) struct Reservation(Arc<AtomicBool>);
impl Drop for Reservation {
    fn drop(&mut self) {
        self.0.store(false, Ordering::Release);
    }
}
impl Pickers {
    pub(crate) fn reserve(&self) -> Result<Reservation, String> {
        self.0
            .compare_exchange(false, true, Ordering::AcqRel, Ordering::Acquire)
            .map_err(|_| "PICKER_ALREADY_OPEN".to_string())?;
        Ok(Reservation(self.0.clone()))
    }
}

// The real dialog callback owns the slot, independently of the receiving UI
// future. Cancellation may drop the receiver while the system panel stays open.
pub(crate) fn completion<T: Send + 'static>(
    reservation: Reservation,
    send: tokio::sync::oneshot::Sender<T>,
) -> impl FnOnce(T) + Send + 'static {
    move |value| {
        let _reservation = reservation;
        let _ = send.send(value);
    }
}

struct Selection {
    mode: Mode,
    root: Option<PathBuf>,
}

impl Selection {
    fn new(request: PickerRequest) -> Result<Self, String> {
        let root = match (request.mode, request.root) {
            (Mode::Workspace | Mode::Package | Mode::Plugin | Mode::Repro, None) => None,
            (Mode::Workspace | Mode::Package | Mode::Plugin | Mode::Repro, Some(_)) => {
                return Err("PICKER_REQUEST_INVALID".into())
            }
            (_, Some(root)) if valid_path_text(&root) && Path::new(&root).is_absolute() => {
                let root = Path::new(&root)
                    .canonicalize()
                    .map_err(|_| "PICKER_ROOT_UNAVAILABLE".to_string())?;
                if !root.is_dir() {
                    return Err("PICKER_ROOT_UNAVAILABLE".into());
                }
                Some(root)
            }
            _ => return Err("PICKER_ROOT_REQUIRED".into()),
        };
        Ok(Self {
            mode: request.mode,
            root,
        })
    }

    fn finish(&self, paths: Option<Vec<PathBuf>>) -> Result<Option<Vec<String>>, String> {
        let Some(paths) = paths else {
            return Ok(None);
        };
        if paths.is_empty()
            || paths.len() > 256
            || matches!(
                self.mode,
                Mode::Workspace | Mode::Plugin | Mode::Package | Mode::Repro
            ) && paths.len() != 1
        {
            return Err("PICKER_SELECTION_INVALID".into());
        }
        let mut result = Vec::new();
        let mut seen = HashSet::new();
        for path in paths {
            if !path.is_absolute() {
                return Err("PICKER_SELECTION_INVALID".into());
            }
            let path = path
                .canonicalize()
                .map_err(|_| "PICKER_SELECTION_UNAVAILABLE".to_string())?;
            let metadata = path
                .metadata()
                .map_err(|_| "PICKER_SELECTION_UNAVAILABLE".to_string())?;
            let directory = self.mode == Mode::Workspace;
            if directory && !metadata.is_dir() || !directory && !metadata.is_file() {
                return Err("PICKER_SELECTION_TYPE_INVALID".into());
            }
            if self.mode == Mode::Package
                && !path
                    .extension()
                    .and_then(|value| value.to_str())
                    .is_some_and(|value| {
                        ["apk", "ipa", "hap"]
                            .iter()
                            .any(|extension| value.eq_ignore_ascii_case(extension))
                    })
            {
                return Err("PICKER_SELECTION_TYPE_INVALID".into());
            }
            if self.mode == Mode::Repro
                && !path
                    .extension()
                    .and_then(|value| value.to_str())
                    .is_some_and(|value| value.eq_ignore_ascii_case("zip"))
            {
                return Err("PICKER_SELECTION_TYPE_INVALID".into());
            }
            let selected = if let Some(root) = &self.root {
                // Component comparison rejects both sibling-prefix paths and
                // symlinks resolving outside the Engine's workspace root.
                path.strip_prefix(root)
                    .ok()
                    .filter(|relative| !relative.as_os_str().is_empty())
                    .ok_or_else(|| "PICKER_OUTSIDE_WORKSPACE".to_string())?
            } else {
                path.as_path()
            };
            let value = selected
                .to_str()
                .filter(|value| valid_path_text(value))
                .ok_or_else(|| "PICKER_SELECTION_INVALID".to_string())?
                .to_string();
            // The source/entry editors use trimmed lines. Do not return a
            // different filename after their normal form parsing.
            if self.root.is_some() && value.trim() != value {
                return Err("PICKER_SELECTION_UNREPRESENTABLE".into());
            }
            if seen.insert(value.clone()) {
                result.push(value);
            }
        }
        Ok(Some(result))
    }
}

fn valid_path_text(value: &str) -> bool {
    !value.is_empty() && value.len() <= 4096 && !value.chars().any(char::is_control)
}

pub(crate) fn trusted_page(label: &str, page: &Url) -> bool {
    label == "main"
        && page.username().is_empty()
        && page.password().is_none()
        && match (page.scheme(), page.host_str(), page.port()) {
            ("tauri", Some("localhost"), None)
            | ("http" | "https", Some("tauri.localhost"), None) => true,
            ("http", Some("127.0.0.1"), Some(5123)) => cfg!(debug_assertions),
            _ => false,
        }
}

#[tauri::command]
pub async fn studio_pick(
    window: WebviewWindow,
    state: tauri::State<'_, Pickers>,
    request: PickerRequest,
) -> Result<Option<Vec<String>>, String> {
    if !trusted_page(
        window.label(),
        &window.url().map_err(|_| "PICKER_CALLER_REJECTED")?,
    ) {
        return Err("PICKER_CALLER_REJECTED".into());
    }
    let selection = Selection::new(request)?;
    let reservation = state.reserve()?;
    let mut dialog = window
        .dialog()
        .file()
        .set_parent(&window)
        .set_can_create_directories(false);
    if let Some(root) = &selection.root {
        dialog = dialog.set_directory(root);
    }
    let (send, receive) = tokio::sync::oneshot::channel();
    let complete = completion(reservation, send);
    match selection.mode {
        Mode::Workspace => {
            dialog
                .set_title("选择测试项目目录")
                .pick_folder(move |value| {
                    complete(value.map(|value| vec![value]));
                });
        }
        Mode::Plugin => {
            dialog
                .set_title("选择测试插件包")
                .add_filter("Vilox plugin / ZIP", &["vilox-plugin", "zip"])
                .pick_file(move |value| {
                    complete(value.map(|value| vec![value]));
                });
        }
        Mode::Document | Mode::Author => {
            dialog = if selection.mode == Mode::Author {
                dialog.set_title("选择工作区内的测试作者文件").add_filter(
                    "TypeScript / JavaScript",
                    &["ts", "tsx", "js", "jsx", "mjs", "mts", "cts", "cjs"],
                )
            } else {
                dialog.set_title("选择项目内的需求文档").add_filter(
                    "需求与测试说明",
                    &[
                        "md", "markdown", "txt", "csv", "xlsx", "docx", "xmind", "json", "jsonl",
                        "yaml", "yml", "proto",
                    ],
                )
            };
            dialog.pick_files(complete);
        }
        Mode::Package => {
            dialog
                .set_title("选择 App 安装包")
                .add_filter("APK / IPA / HAP", &["apk", "ipa", "hap"])
                .pick_file(move |value| {
                    complete(value.map(|path| vec![path]));
                });
        }
        Mode::Repro => {
            dialog
                .set_title("选择复现包")
                .add_filter("Vilox 复现包", &["zip"])
                .pick_file(move |value| {
                    complete(value.map(|path| vec![path]));
                });
        }
    }
    let selected = receive
        .await
        .map_err(|_| "PICKER_RESPONSE_UNAVAILABLE".to_string())?;
    let paths = selected
        .map(|values| {
            values
                .into_iter()
                .map(|value| {
                    value
                        .into_path()
                        .map_err(|_| "PICKER_SELECTION_INVALID".to_string())
                })
                .collect::<Result<Vec<_>, _>>()
        })
        .transpose()?;
    selection.finish(paths)
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::symlink;

    struct Fixture(PathBuf);
    impl Fixture {
        fn new() -> Self {
            static NEXT: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(0);
            let path = std::env::temp_dir().join(format!(
                "vilox-picker-{}-{}",
                std::process::id(),
                NEXT.fetch_add(1, Ordering::Relaxed)
            ));
            std::fs::create_dir(&path).unwrap();
            Self(path)
        }
        fn selection(&self, mode: Mode) -> Selection {
            Selection::new(PickerRequest {
                mode,
                root: Some(self.0.to_str().unwrap().into()),
            })
            .unwrap()
        }
    }
    impl Drop for Fixture {
        fn drop(&mut self) {
            let _ = std::fs::remove_dir_all(&self.0);
        }
    }

    #[test]
    fn canonical_paths_remain_inside_the_workspace_and_preserve_unicode_and_spaces() {
        let fixture = Fixture::new();
        let path = fixture.0.join("搜索 requirement.md");
        std::fs::write(&path, "Search requirements").unwrap();
        let alias = fixture.0.join("alias.md");
        symlink(&path, &alias).unwrap();
        assert_eq!(
            fixture
                .selection(Mode::Document)
                .finish(Some(vec![path, alias]))
                .unwrap(),
            Some(vec!["搜索 requirement.md".into()])
        );
        let directory = fixture.0.join(".knowledge");
        std::fs::create_dir(&directory).unwrap();
        assert_eq!(
            fixture
                .selection(Mode::Document)
                .finish(Some(vec![directory])),
            Err("PICKER_SELECTION_TYPE_INVALID".into())
        );
    }

    #[test]
    fn external_paths_sibling_prefix_and_escaping_symlinks_are_rejected() {
        let fixture = Fixture::new();
        let sibling = Fixture::new();
        let external = sibling.0.join("outside.md");
        std::fs::write(&external, "External").unwrap();
        let escape = fixture.0.join("escape.md");
        symlink(&external, &escape).unwrap();
        for candidate in [external, escape] {
            assert_eq!(
                fixture
                    .selection(Mode::Document)
                    .finish(Some(vec![candidate])),
                Err("PICKER_OUTSIDE_WORKSPACE".into())
            );
        }
        assert_eq!(
            fixture
                .selection(Mode::Document)
                .finish(Some(vec![sibling.0.clone()])),
            Err("PICKER_SELECTION_TYPE_INVALID".into())
        );
        let prefix = fixture.0.with_file_name(format!(
            "{}-sibling",
            fixture.0.file_name().unwrap().to_str().unwrap()
        ));
        std::fs::create_dir(&prefix).unwrap();
        let result = fixture
            .selection(Mode::Document)
            .finish(Some(vec![prefix.clone()]));
        std::fs::remove_dir(prefix).unwrap();
        assert_eq!(result, Err("PICKER_SELECTION_TYPE_INVALID".into()));
    }

    #[test]
    fn only_existing_expected_types_and_supported_request_modes_are_accepted() {
        let fixture = Fixture::new();
        let file = fixture.0.join("test.vilox.ts");
        std::fs::write(&file, "export {}").unwrap();
        assert_eq!(
            fixture
                .selection(Mode::Document)
                .finish(Some(vec![fixture.0.clone()])),
            Err("PICKER_SELECTION_TYPE_INVALID".into())
        );
        assert_eq!(
            fixture
                .selection(Mode::Author)
                .finish(Some(vec![fixture.0.clone()])),
            Err("PICKER_SELECTION_TYPE_INVALID".into())
        );
        assert_eq!(
            fixture
                .selection(Mode::Document)
                .finish(Some(vec![fixture.0.clone()])),
            Err("PICKER_SELECTION_TYPE_INVALID".into())
        );
        assert_eq!(
            fixture
                .selection(Mode::Document)
                .finish(Some(vec![fixture.0.join("missing")])),
            Err("PICKER_SELECTION_UNAVAILABLE".into())
        );
        assert!(Selection::new(PickerRequest {
            mode: Mode::Document,
            root: None
        })
        .is_err());
        assert!(Selection::new(PickerRequest {
            mode: Mode::Document,
            root: Some("relative".into())
        })
        .is_err());
        for mode in ["source", "knowledge"] {
            assert!(serde_json::from_value::<PickerRequest>(
                serde_json::json!({"mode":mode,"root":"/tmp"})
            )
            .is_err());
        }
        assert!(
            serde_json::from_value::<PickerRequest>(serde_json::json!({"mode":"arbitrary"}))
                .is_err()
        );
        assert!(serde_json::from_value::<PickerRequest>(
            serde_json::json!({"mode":"workspace","command":"read"})
        )
        .is_err());
        let spaced = fixture.0.join(" leading-space.md");
        std::fs::write(&spaced, "Content").unwrap();
        assert_eq!(
            fixture.selection(Mode::Document).finish(Some(vec![spaced])),
            Err("PICKER_SELECTION_UNREPRESENTABLE".into())
        );
    }

    #[test]
    fn cancellation_returns_no_selection_and_workspace_mode_only_returns_absolute_directory() {
        let fixture = Fixture::new();
        let selection = Selection::new(PickerRequest {
            mode: Mode::Workspace,
            root: None,
        })
        .unwrap();
        assert_eq!(selection.finish(None).unwrap(), None);
        assert_eq!(
            fixture.selection(Mode::Document).finish(None).unwrap(),
            None
        );
        assert_eq!(
            selection.finish(Some(vec![fixture.0.clone()])).unwrap(),
            Some(vec![fixture
                .0
                .canonicalize()
                .unwrap()
                .to_str()
                .unwrap()
                .into()])
        );
        assert!(selection.finish(Some(vec![])).is_err());
        assert!(selection
            .finish(Some(vec![fixture.0.clone(), fixture.0.clone()]))
            .is_err());
    }

    #[test]
    fn package_mode_selects_one_absolute_package_without_a_workspace() {
        let fixture = Fixture::new();
        let package = fixture.0.join("Demo 汉字.APK");
        std::fs::write(&package, b"package fixture").unwrap();
        let selection = Selection::new(PickerRequest {
            mode: Mode::Package,
            root: None,
        })
        .unwrap();
        assert_eq!(
            selection.finish(Some(vec![package.clone()])).unwrap(),
            Some(vec![package
                .canonicalize()
                .unwrap()
                .to_str()
                .unwrap()
                .into()])
        );
        assert!(selection
            .finish(Some(vec![package.clone(), package]))
            .is_err());
        let other = fixture.0.join("notes.txt");
        std::fs::write(&other, b"notes").unwrap();
        assert!(selection.finish(Some(vec![other])).is_err());
        assert!(selection.finish(Some(vec![fixture.0.clone()])).is_err());
        assert!(Selection::new(PickerRequest {
            mode: Mode::Package,
            root: Some(fixture.0.to_str().unwrap().into())
        })
        .is_err());
    }

    #[test]
    fn repro_mode_selects_one_zip_without_a_workspace() {
        let fixture = Fixture::new();
        let archive = fixture.0.join("Demo 复现.ZIP");
        std::fs::write(&archive, b"repro fixture").unwrap();
        let selection = Selection::new(PickerRequest {
            mode: Mode::Repro,
            root: None,
        })
        .unwrap();
        assert_eq!(
            selection.finish(Some(vec![archive.clone()])).unwrap(),
            Some(vec![archive
                .canonicalize()
                .unwrap()
                .to_str()
                .unwrap()
                .into()])
        );
        assert!(selection
            .finish(Some(vec![archive.clone(), archive]))
            .is_err());
        let other = fixture.0.join("notes.txt");
        std::fs::write(&other, b"notes").unwrap();
        assert!(selection.finish(Some(vec![other])).is_err());
        assert!(Selection::new(PickerRequest {
            mode: Mode::Repro,
            root: Some(fixture.0.to_str().unwrap().into())
        })
        .is_err());
    }

    #[test]
    fn only_main_local_page_may_pick_and_pending_dialogs_cannot_overlap() {
        assert!(trusted_page(
            "main",
            &Url::parse("tauri://localhost/index.html").unwrap()
        ));
        for (label, page) in [
            ("other", "tauri://localhost"),
            ("main", "https://example.test"),
            ("main", "http://localhost:5123"),
            ("main", "http://127.0.0.1:5124"),
            ("main", "http://user@tauri.localhost"),
        ] {
            assert!(!trusted_page(label, &Url::parse(page).unwrap()));
        }
        let state = Pickers::default();
        let first = state.reserve().unwrap();
        assert!(state.reserve().is_err());
        drop(first);
        assert!(state.reserve().is_ok());
    }

    #[test]
    fn cancelled_receiver_cannot_release_a_slot_while_the_native_callback_is_pending() {
        let state = Pickers::default();
        let reservation = state.reserve().unwrap();
        let (send, receive) = tokio::sync::oneshot::channel::<Option<PathBuf>>();
        let callback = completion(reservation, send);
        drop(receive);
        assert!(
            state.reserve().is_err(),
            "cancelled UI still has an open native dialog"
        );
        // The real dialog completion also releases after send fails because the
        // receiving future has already gone away.
        callback(None);
        assert!(state.reserve().is_ok());
    }

    #[test]
    fn destroyed_native_callback_and_unopened_request_release_only_their_own_slot() {
        let state = Pickers::default();
        let reservation = state.reserve().unwrap();
        let (send, _receive) = tokio::sync::oneshot::channel::<Option<PathBuf>>();
        let callback = completion(reservation, send);
        assert!(state.reserve().is_err());
        drop(callback);
        let unopened = state.reserve().unwrap();
        assert!(state.reserve().is_err());
        drop(unopened);
        assert!(state.reserve().is_ok());
    }
}
