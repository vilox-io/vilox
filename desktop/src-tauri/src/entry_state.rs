use std::{
    ffi::{OsStr, OsString},
    fmt,
    path::PathBuf,
};

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Selection {
    pub root: PathBuf,
    pub explicit: bool,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Error {
    UnknownArgument,
    MissingStatePath,
    DuplicateState,
    EmptyStatePath,
    NonUtf8StatePath,
    RelativeStatePath,
    RootStatePath,
    NonCanonicalStatePath,
}

impl fmt::Display for Error {
    fn fmt(&self, formatter: &mut fmt::Formatter<'_>) -> fmt::Result {
        formatter.write_str(match self {
            Self::UnknownArgument => "Unknown launch argument; only --state PATH is supported.",
            Self::MissingStatePath => "--state requires a path.",
            Self::DuplicateState => "--state may be supplied only once.",
            Self::EmptyStatePath => "--state path must not be empty.",
            Self::NonUtf8StatePath => "--state path must be valid UTF-8.",
            Self::RelativeStatePath => "--state path must be absolute.",
            Self::RootStatePath => "--state path must not be the filesystem root.",
            Self::NonCanonicalStatePath => {
                "--state path must not contain NUL bytes, . or .. components, repeated slashes, or a trailing slash."
            }
        })
    }
}

impl std::error::Error for Error {}

// Arguments exclude the executable. Explicit roots are already in the lexical
// form used by Go filepath.Abs on macOS. Inspect raw segments: Path::components
// removes interior `.` segments before callers can reject them. Never resolve
// symlinks or access the selected path while choosing the Engine identity.
pub fn resolve(
    default_root: PathBuf,
    args: impl IntoIterator<Item = OsString>,
) -> Result<Selection, Error> {
    let mut args = args.into_iter();
    let mut selected = None;
    while let Some(argument) = args.next() {
        if argument != OsStr::new("--state") {
            return Err(Error::UnknownArgument);
        }
        if selected.is_some() {
            return Err(Error::DuplicateState);
        }
        let value = args.next().ok_or(Error::MissingStatePath)?;
        if value == OsStr::new("--state") {
            return Err(Error::DuplicateState);
        }
        let text = value.to_str().ok_or(Error::NonUtf8StatePath)?;
        if text.is_empty() {
            return Err(Error::EmptyStatePath);
        }
        if text.contains('\0') {
            return Err(Error::NonCanonicalStatePath);
        }
        let root = PathBuf::from(&value);
        if !root.is_absolute() {
            return Err(Error::RelativeStatePath);
        }
        if text == "/" {
            return Err(Error::RootStatePath);
        }
        if text
            .split('/')
            .skip(1)
            .any(|segment| matches!(segment, "" | "." | ".."))
        {
            return Err(Error::NonCanonicalStatePath);
        }
        selected = Some(root);
    }
    Ok(match selected {
        Some(root) => Selection {
            root,
            explicit: true,
        },
        None => Selection {
            root: default_root,
            explicit: false,
        },
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    fn select(args: &[&str]) -> Result<Selection, Error> {
        resolve(
            PathBuf::from("/Users/example/Library/Application Support/dev.vilox.studio"),
            args.iter().map(|argument| OsString::from(*argument)),
        )
    }

    #[test]
    fn no_arguments_preserve_the_original_default() {
        let default = PathBuf::from("/Users/example/Library/Application Support/dev.vilox.studio");
        assert_eq!(
            resolve(default.clone(), Vec::new()),
            Ok(Selection {
                root: default,
                explicit: false
            })
        );
    }

    #[test]
    fn explicit_absolute_path_preserves_spaces_unicode_and_identity() {
        let path = "/Users/example/Vilox Cases/验证/current-state";
        assert_eq!(
            select(&["--state", path]),
            Ok(Selection {
                root: PathBuf::from(path),
                explicit: true
            })
        );
    }

    #[test]
    fn selection_does_not_require_the_path_to_exist_or_resolve_it() {
        let path = "/vilox-uncreated-state/possible-symlink/.state";
        assert_eq!(
            select(&["--state", path]).unwrap().root,
            PathBuf::from(path)
        );
    }

    #[test]
    fn missing_and_empty_paths_are_explicit_errors() {
        assert_eq!(select(&["--state"]), Err(Error::MissingStatePath));
        assert_eq!(select(&["--state", ""]), Err(Error::EmptyStatePath));
    }

    #[test]
    fn repeated_state_flag_is_rejected() {
        for args in [
            vec!["--state", "/tmp/one", "--state", "/tmp/two"],
            vec!["--state", "/tmp/one", "--state"],
            vec!["--state", "--state"],
        ] {
            assert_eq!(select(&args), Err(Error::DuplicateState));
        }
    }

    #[test]
    fn relative_paths_and_filesystem_root_are_rejected() {
        for path in ["state", "./state", "../state", ".", "..", "~/state"] {
            assert_eq!(select(&["--state", path]), Err(Error::RelativeStatePath));
        }
        assert_eq!(select(&["--state", "/"]), Err(Error::RootStatePath));
    }

    #[test]
    fn raw_dot_and_parent_components_cannot_be_normalized_away() {
        for path in [
            "/tmp/./state",
            "/tmp/one/../state",
            "/./state",
            "/../state",
            "/tmp/.",
            "/tmp/..",
        ] {
            assert_eq!(
                select(&["--state", path]),
                Err(Error::NonCanonicalStatePath)
            );
        }
    }

    #[test]
    fn redundant_separators_are_rejected_to_match_go_root_hashing() {
        for path in ["//tmp/state", "/tmp//state", "/tmp/state/", "///"] {
            assert_eq!(
                select(&["--state", path]),
                Err(Error::NonCanonicalStatePath)
            );
        }
    }

    #[test]
    fn nul_bytes_are_rejected_before_os_path_access() {
        for path in ["/tmp/state\0", "/tmp/state\0/other", "\0/tmp/state"] {
            assert_eq!(
                select(&["--state", path]),
                Err(Error::NonCanonicalStatePath)
            );
        }
    }

    #[test]
    fn unknown_or_extra_arguments_never_fall_back_to_the_default() {
        for args in [
            vec!["--other"],
            vec!["unexpected"],
            vec!["--state=/tmp/state"],
            vec!["--state", "/tmp/state", "--other"],
            vec!["--state", "/tmp/state", "extra"],
        ] {
            assert_eq!(select(&args), Err(Error::UnknownArgument));
        }
    }

    #[cfg(unix)]
    #[test]
    fn non_utf8_explicit_path_is_rejected_before_lossy_root_hashing() {
        use std::os::unix::ffi::OsStringExt;

        let path = OsString::from_vec(b"/tmp/vilox-\xff".to_vec());
        assert_eq!(
            resolve(PathBuf::from("/default"), [OsString::from("--state"), path]),
            Err(Error::NonUtf8StatePath)
        );
    }
}
