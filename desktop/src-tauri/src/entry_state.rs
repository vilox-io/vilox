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
