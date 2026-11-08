use base64::{engine::general_purpose::STANDARD, Engine};
use serde::{
    de::{self, MapAccess, SeqAccess, Visitor},
    Deserialize, Deserializer, Serialize,
};
use serde_json::{Map, Value};
use sha2::{Digest, Sha256};
use std::{
    collections::HashMap,
    fmt,
    fs::File,
    io::Read,
    sync::{
        atomic::{AtomicBool, Ordering},
        Arc, Mutex, OnceLock,
    },
};
use tauri::WebviewWindow;
use tauri_plugin_dialog::DialogExt;
use zip::ZipArchive;

// Only a native selection creates a reader. The frontend gets an opaque owner,
// never an arbitrary-file read command; closing one owner cannot close another.
#[derive(Default)]
pub struct Archives(Mutex<HashMap<String, Arc<Reader>>>);
#[derive(Default)]
struct Reader {
    closed: AtomicBool,
    archive: Mutex<Option<Archive>>,
}
struct Archive {
    zip: ZipArchive<File>,
    objects: HashMap<String, String>,
    evidence: HashMap<String, Value>,
}
#[derive(Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Opened {
    reader_id: String,
    file_name: String,
    report: Value,
    supplement: Option<Value>,
    object_count: usize,
}
#[derive(Serialize)]
pub struct Evidence {
    item: Value,
    base64: String,
}
fn check_window(window: &WebviewWindow) -> Result<(), String> {
    if crate::picker::trusted_page(
        window.label(),
        &window.url().map_err(|_| "REPORT_ARCHIVE_CALLER_REJECTED")?,
    ) {
        Ok(())
    } else {
        Err("REPORT_ARCHIVE_CALLER_REJECTED".into())
    }
}
fn live(reader: &Reader) -> Result<(), String> {
    if reader.closed.load(Ordering::Acquire) {
        Err("REPORT_ARCHIVE_CLOSED".into())
    } else {
        Ok(())
    }
}
fn path_valid(name: &str) -> bool {
    !name.is_empty()
        && !name.contains(['\\', ':'])
        && !name.chars().any(char::is_control)
        && name
            .split('/')
            .all(|part| !part.is_empty() && part != "." && part != "..")
}
fn hash_valid(hash: &str) -> bool {
    hash.len() == 64
        && hash
            .bytes()
            .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
}
fn field<'a>(value: &'a Value, key: &str) -> Result<&'a str, String> {
    value
        .get(key)
        .and_then(Value::as_str)
        .filter(|v| !v.is_empty())
        .ok_or_else(|| "REPORT_ARCHIVE_IDENTITY_INVALID".into())
}

// serde_json::Value normally accepts duplicate object keys. Archives are an
// untrusted boundary: reject ambiguity in the manifest and both sealed layers.
struct Unique(Value);
impl<'de> Deserialize<'de> for Unique {
    fn deserialize<D: Deserializer<'de>>(d: D) -> Result<Self, D::Error> {
        struct Json;
        impl<'de> Visitor<'de> for Json {
            type Value = Unique;
            fn expecting(&self, f: &mut fmt::Formatter) -> fmt::Result {
                f.write_str("unambiguous JSON")
            }
            fn visit_map<M: MapAccess<'de>>(self, mut access: M) -> Result<Unique, M::Error> {
                let mut values = Map::new();
                while let Some((key, Unique(value))) = access.next_entry::<String, Unique>()? {
                    if values.insert(key, value).is_some() {
                        return Err(de::Error::custom("duplicate object key"));
                    }
                }
                Ok(Unique(Value::Object(values)))
            }
            fn visit_seq<S: SeqAccess<'de>>(self, mut access: S) -> Result<Unique, S::Error> {
                let mut values = Vec::new();
                while let Some(Unique(value)) = access.next_element()? {
                    values.push(value);
                }
                Ok(Unique(Value::Array(values)))
            }
            fn visit_bool<E: de::Error>(self, v: bool) -> Result<Unique, E> {
                Ok(Unique(v.into()))
            }
            fn visit_i64<E: de::Error>(self, v: i64) -> Result<Unique, E> {
                Ok(Unique(v.into()))
            }
            fn visit_u64<E: de::Error>(self, v: u64) -> Result<Unique, E> {
                Ok(Unique(v.into()))
            }
            fn visit_f64<E: de::Error>(self, v: f64) -> Result<Unique, E> {
                serde_json::Number::from_f64(v)
                    .map(|n| Unique(Value::Number(n)))
                    .ok_or_else(|| E::custom("invalid number"))
            }
            fn visit_str<E: de::Error>(self, v: &str) -> Result<Unique, E> {
                Ok(Unique(v.into()))
            }
            fn visit_string<E: de::Error>(self, v: String) -> Result<Unique, E> {
                Ok(Unique(v.into()))
            }
            fn visit_unit<E: de::Error>(self) -> Result<Unique, E> {
                Ok(Unique(Value::Null))
            }
            fn visit_none<E: de::Error>(self) -> Result<Unique, E> {
                Ok(Unique(Value::Null))
            }
        }
        d.deserialize_any(Json)
    }
}
fn json(reader: impl Read) -> Result<Value, String> {
    serde_json::from_reader::<_, Unique>(reader)
        .map(|v| v.0)
        .map_err(|_| "REPORT_ARCHIVE_JSON_INVALID".into())
}
fn sealed(envelope: &Value, hash_key: &str, payload_key: &str) -> Result<Value, String> {
    let expected = field(envelope, hash_key)?;
    let raw = STANDARD
        .decode(field(envelope, payload_key)?)
        .map_err(|_| "REPORT_ARCHIVE_SEAL_INVALID")?;
    if !hash_valid(expected) || format!("{:x}", Sha256::digest(&raw)) != expected {
        return Err("REPORT_ARCHIVE_SEAL_MISMATCH".into());
    }
    json(raw.as_slice())
}
fn read_json(
    zip: &mut ZipArchive<File>,
    name: &str,
    expected: Option<&str>,
) -> Result<Value, String> {
    struct Hashed<R> {
        source: R,
        hash: Sha256,
    }
    impl<R: Read> Read for Hashed<R> {
        fn read(&mut self, buffer: &mut [u8]) -> std::io::Result<usize> {
            let count = self.source.read(buffer)?;
            self.hash.update(&buffer[..count]);
            Ok(count)
        }
    }
    let mut source = Hashed {
        source: zip
            .by_name(name)
            .map_err(|_| "REPORT_ARCHIVE_OBJECT_MISSING")?,
        hash: Sha256::new(),
    };
    let value = json(&mut source)?;
    if expected.is_some_and(|hash| format!("{:x}", source.hash.finalize()) != hash) {
        return Err("REPORT_ARCHIVE_OBJECT_HASH_MISMATCH".into());
    }
    Ok(value)
}
fn validate_contract(value: &Value, definition: &str) -> Result<(), String> {
    struct Validators {
        report: jsonschema::Validator,
        supplement: jsonschema::Validator,
    }
    static VALIDATORS: OnceLock<Result<Validators, String>> = OnceLock::new();
    let validators = VALIDATORS.get_or_init(|| {
        // Generated by contracts/generate.py from the authoritative schemas.
        // All refs are bundled; HTTP/file retrieval features are disabled.
        let schema: Value =
            serde_json::from_str(include_str!("../../../contracts/generated/schema.json"))
                .map_err(|_| "REPORT_ARCHIVE_COMPILED_SCHEMA_INVALID".to_string())?;
        let compile = |definition: &str| {
            let mut selected = schema.clone();
            selected
                .as_object_mut()
                .ok_or("REPORT_ARCHIVE_COMPILED_SCHEMA_INVALID")?
                .insert("$ref".into(), format!("#/$defs/{definition}").into());
            jsonschema::validator_for(&selected)
                .map_err(|_| "REPORT_ARCHIVE_COMPILED_SCHEMA_INVALID".to_string())
        };
        Ok(Validators {
            report: compile("RunReport")?,
            supplement: compile("NativeReconciliationSupplement")?,
        })
    });
    let validators = validators.as_ref().map_err(Clone::clone)?;
    let validator = if definition == "RunReport" {
        &validators.report
    } else {
        &validators.supplement
    };
    if validator.is_valid(value) {
        Ok(())
    } else {
        Err("REPORT_ARCHIVE_CONTRACT_INVALID".into())
    }
}
fn collect_evidence(
    report: &Value,
    workspace: &str,
    entries: &mut HashMap<String, Value>,
) -> Result<(), String> {
    let items = report
        .get("evidenceManifest")
        .and_then(Value::as_array)
        .ok_or("REPORT_ARCHIVE_EVIDENCE_MANIFEST_INVALID")?;
    for item in items {
        let id = field(item, "evidenceId")?;
        let name = format!("evidence/{id}");
        if !id.starts_with("ev_")
            || id.contains('/')
            || !path_valid(&name)
            || field(item, "workspaceId")? != workspace
            || !hash_valid(field(item, "hash")?)
            || field(item, "size")?.parse::<u64>().is_err()
            || !matches!(
                field(item, "availability")?,
                "available" | "expired" | "missing"
            )
        {
            return Err("REPORT_ARCHIVE_EVIDENCE_IDENTITY_INVALID".into());
        }
        if let Some(old) = entries.insert(id.into(), item.clone()) {
            if old != *item {
                return Err("REPORT_ARCHIVE_EVIDENCE_IDENTITY_INVALID".into());
            }
        }
    }
    Ok(())
}
fn validate(file: File, reader: &Reader) -> Result<(Archive, Value, Option<Value>), String> {
    let mut zip = ZipArchive::new(file).map_err(|_| "REPORT_ARCHIVE_ZIP_INVALID")?;
    if zip.has_duplicate_names() {
        return Err("REPORT_ARCHIVE_DUPLICATE_ENTRY".into());
    }
    let mut names = HashMap::new();
    for index in 0..zip.len() {
        live(reader)?;
        let entry = zip
            .by_index(index)
            .map_err(|_| "REPORT_ARCHIVE_ZIP_INVALID")?;
        let name =
            std::str::from_utf8(entry.name_raw()).map_err(|_| "REPORT_ARCHIVE_PATH_INVALID")?;
        let mode = entry.unix_mode().unwrap_or(0) & 0o170000;
        if !path_valid(name)
            || entry.encrypted()
            || entry.is_dir()
            || mode != 0 && mode != 0o100000
            || !matches!(
                entry.compression(),
                zip::CompressionMethod::Stored | zip::CompressionMethod::Deflated
            )
            || names.insert(name.to_string(), index).is_some()
        {
            return Err("REPORT_ARCHIVE_PATH_OR_ENTRY_INVALID".into());
        }
    }
    let manifest = read_json(&mut zip, "manifest.json", None)?;
    let declared = manifest
        .get("objects")
        .and_then(Value::as_object)
        .ok_or("REPORT_ARCHIVE_MANIFEST_INVALID")?;
    if declared.len() + 1 != names.len()
        || !declared.contains_key("report.json")
        || !declared.contains_key("index.html")
        || declared.contains_key("manifest.json")
        || field(&manifest, "sealedAt").is_err()
    {
        return Err("REPORT_ARCHIVE_MANIFEST_INVALID".into());
    }
    let mut objects = HashMap::new();
    let mut sizes = HashMap::new();
    let mut buffer = [0u8; 65536];
    for (name, expected) in declared {
        live(reader)?;
        let expected = expected
            .as_str()
            .filter(|v| hash_valid(v))
            .ok_or("REPORT_ARCHIVE_MANIFEST_INVALID")?;
        if !path_valid(name) || !names.contains_key(name) {
            return Err("REPORT_ARCHIVE_OBJECT_MISSING".into());
        }
        let mut entry = zip
            .by_name(name)
            .map_err(|_| "REPORT_ARCHIVE_OBJECT_MISSING")?;
        let mut hash = Sha256::new();
        let mut size = 0u64;
        loop {
            live(reader)?;
            let count = entry
                .read(&mut buffer)
                .map_err(|_| "REPORT_ARCHIVE_OBJECT_READ_FAILED")?;
            if count == 0 {
                break;
            }
            hash.update(&buffer[..count]);
            size += count as u64;
        }
        if size != entry.size() || format!("{:x}", hash.finalize()) != expected {
            return Err("REPORT_ARCHIVE_OBJECT_HASH_MISMATCH".into());
        }
        objects.insert(name.clone(), expected.into());
        sizes.insert(name.clone(), size);
    }
    let envelope = read_json(
        &mut zip,
        "report.json",
        objects.get("report.json").map(String::as_str),
    )?;
    validate_contract(&envelope, "RunReport")?;
    let report = sealed(&envelope, "manifestHash", "sealedPayloadBase64")?;
    let workspace = field(&report, "workspaceId")?;
    let run = report.get("run").ok_or("REPORT_ARCHIVE_IDENTITY_INVALID")?;
    let run_id = field(run, "runId")?;
    let scope = report
        .get("nativeScope")
        .ok_or("REPORT_ARCHIVE_IDENTITY_INVALID")?;
    if field(&manifest, "runId")? != run_id
        || field(run, "workspaceId")? != workspace
        || field(&report, "sealedAt")? != field(run, "sealedAt")?
        || field(scope, "runId")? != run_id
        || field(scope, "workspaceId")? != workspace
        || scope.get("holds").and_then(Value::as_array).is_none()
    {
        return Err("REPORT_ARCHIVE_IDENTITY_MISMATCH".into());
    }
    let mut original = envelope
        .as_object()
        .ok_or("REPORT_ARCHIVE_IDENTITY_INVALID")?
        .clone();
    original.remove("manifestHash");
    original.remove("sealedPayloadBase64");
    let supplement = original.remove("nativeReconciliationSupplement");
    if Value::Object(original) != report {
        return Err("REPORT_ARCHIVE_ENVELOPE_MISMATCH".into());
    }
    if let Some(value) = &supplement {
        validate_contract(value, "NativeReconciliationSupplement")?;
        let payload = sealed(value, "supplementHash", "supplementPayloadBase64")?;
        let mut original = value
            .as_object()
            .ok_or("REPORT_ARCHIVE_SUPPLEMENT_INVALID")?
            .clone();
        original.remove("supplementHash");
        original.remove("supplementPayloadBase64");
        if payload != Value::Object(original)
            || field(value, "workspaceId")? != workspace
            || field(value, "runId")? != run_id
            || field(value, "originalManifestHash")? != field(&envelope, "manifestHash")?
            || read_json(
                &mut zip,
                "native-reconciliation.json",
                objects
                    .get("native-reconciliation.json")
                    .map(String::as_str),
            )? != *value
        {
            return Err("REPORT_ARCHIVE_SUPPLEMENT_MISMATCH".into());
        }
    } else if objects.contains_key("native-reconciliation.json") {
        return Err("REPORT_ARCHIVE_SUPPLEMENT_MISMATCH".into());
    }
    let mut evidence = HashMap::new();
    collect_evidence(&report, workspace, &mut evidence)?;
    if let Some(value) = &supplement {
        collect_evidence(value, workspace, &mut evidence)?;
    }
    for (name, hash) in &objects {
        if let Some(id) = name.strip_prefix("evidence/") {
            let item = evidence
                .get(id)
                .ok_or("REPORT_ARCHIVE_EVIDENCE_UNDECLARED")?;
            if field(item, "hash")? != hash
                || field(item, "size")?.parse::<u64>().ok() != sizes.get(name).copied()
                || field(item, "availability")? != "available"
            {
                return Err("REPORT_ARCHIVE_EVIDENCE_HASH_MISMATCH".into());
            }
        }
    }
    live(reader)?;
    Ok((
        Archive {
            zip,
            objects,
            evidence,
        },
        envelope,
        supplement,
    ))
}
fn owner(state: &Archives, id: &str) -> Result<Arc<Reader>, String> {
    state
        .0
        .lock()
        .map_err(|_| "REPORT_ARCHIVE_STATE_UNAVAILABLE")?
        .get(id)
        .cloned()
        .ok_or_else(|| "REPORT_ARCHIVE_CLOSED".into())
}
fn remove(state: &Archives, id: &str) -> Result<(), String> {
    if let Some(reader) = state
        .0
        .lock()
        .map_err(|_| "REPORT_ARCHIVE_STATE_UNAVAILABLE")?
        .remove(id)
    {
        reader.closed.store(true, Ordering::Release);
        reader
            .archive
            .lock()
            .map_err(|_| "REPORT_ARCHIVE_STATE_UNAVAILABLE")?
            .take();
    }
    Ok(())
}
#[tauri::command]
pub async fn report_archive_open(
    window: WebviewWindow,
    state: tauri::State<'_, Archives>,
    pickers: tauri::State<'_, crate::picker::Pickers>,
    reader_id: String,
) -> Result<Option<Opened>, String> {
    check_window(&window)?;
    if !reader_id.starts_with("report-reader-")
        || reader_id.len() != 50
        || !reader_id[14..]
            .bytes()
            .all(|b| b.is_ascii_hexdigit() || b == b'-')
    {
        return Err("REPORT_ARCHIVE_OWNER_INVALID".into());
    }
    let reservation = pickers.reserve()?;
    let reader = Arc::new(Reader::default());
    {
        let mut readers = state
            .0
            .lock()
            .map_err(|_| "REPORT_ARCHIVE_STATE_UNAVAILABLE")?;
        if readers.contains_key(&reader_id) {
            return Err("REPORT_ARCHIVE_OWNER_EXISTS".into());
        }
        readers.insert(reader_id.clone(), reader.clone());
    }
    let (send, receive) = tokio::sync::oneshot::channel();
    window
        .dialog()
        .file()
        .set_parent(&window)
        .set_can_create_directories(false)
        .set_title("打开封存报告 ZIP")
        .add_filter("Vilox report ZIP", &["zip"])
        .pick_file(crate::picker::completion(reservation, send));
    let result = async {
        let selected = receive
            .await
            .map_err(|_| "REPORT_ARCHIVE_SELECTION_UNAVAILABLE")?;
        live(&reader)?;
        let Some(path) = selected else {
            return Ok(None);
        };
        let path = path
            .into_path()
            .map_err(|_| "REPORT_ARCHIVE_SELECTION_INVALID")?;
        let file = File::open(&path).map_err(|_| "REPORT_ARCHIVE_OPEN_FAILED")?;
        if !file
            .metadata()
            .map_err(|_| "REPORT_ARCHIVE_OPEN_FAILED")?
            .is_file()
        {
            return Err("REPORT_ARCHIVE_SELECTION_INVALID".into());
        }
        let file_name = path
            .file_name()
            .and_then(|v| v.to_str())
            .ok_or("REPORT_ARCHIVE_SELECTION_INVALID")?
            .to_string();
        let validating = reader.clone();
        let (archive, report, supplement) =
            tauri::async_runtime::spawn_blocking(move || validate(file, &validating))
                .await
                .map_err(|_| "REPORT_ARCHIVE_READER_FAILED")??;
        let object_count = archive.objects.len();
        let mut slot = reader
            .archive
            .lock()
            .map_err(|_| "REPORT_ARCHIVE_STATE_UNAVAILABLE")?;
        live(&reader)?;
        *slot = Some(archive);
        Ok(Some(Opened {
            reader_id: reader_id.clone(),
            file_name,
            report,
            supplement,
            object_count,
        }))
    }
    .await;
    if !matches!(result, Ok(Some(_))) {
        remove(&state, &reader_id)?;
    }
    result
}
#[tauri::command]
pub async fn report_archive_evidence(
    window: WebviewWindow,
    state: tauri::State<'_, Archives>,
    reader_id: String,
    evidence_id: String,
) -> Result<Evidence, String> {
    check_window(&window)?;
    let reader = owner(&state, &reader_id)?;
    tauri::async_runtime::spawn_blocking(move || {
        live(&reader)?;
        let mut slot = reader
            .archive
            .lock()
            .map_err(|_| "REPORT_ARCHIVE_STATE_UNAVAILABLE")?;
        let archive = slot.as_mut().ok_or("REPORT_ARCHIVE_CLOSED")?;
        let item = archive
            .evidence
            .get(&evidence_id)
            .ok_or("REPORT_ARCHIVE_EVIDENCE_UNDECLARED")?
            .clone();
        let name = format!("evidence/{evidence_id}");
        let expected = archive
            .objects
            .get(&name)
            .ok_or("REPORT_ARCHIVE_EVIDENCE_NOT_EXPORTED")?;
        let mut entry = archive
            .zip
            .by_name(&name)
            .map_err(|_| "REPORT_ARCHIVE_OBJECT_MISSING")?;
        let mut data = Vec::new();
        let mut buffer = [0u8; 65536];
        let mut hash = Sha256::new();
        loop {
            live(&reader)?;
            let count = entry
                .read(&mut buffer)
                .map_err(|_| "REPORT_ARCHIVE_OBJECT_READ_FAILED")?;
            if count == 0 {
                break;
            }
            data.extend_from_slice(&buffer[..count]);
            hash.update(&buffer[..count]);
        }
        if format!("{:x}", hash.finalize()) != *expected || data.len() as u64 != entry.size() {
            return Err("REPORT_ARCHIVE_OBJECT_HASH_MISMATCH".into());
        }
        live(&reader)?;
        Ok(Evidence {
            item,
            base64: STANDARD.encode(data),
        })
    })
    .await
    .map_err(|_| "REPORT_ARCHIVE_READER_FAILED".to_string())?
}
#[tauri::command]
pub async fn report_archive_close(
    window: WebviewWindow,
    state: tauri::State<'_, Archives>,
    reader_id: String,
) -> Result<(), String> {
    check_window(&window)?;
    // Remove first, so any queued read fails admission; its in-flight reader
    // observes cancellation at the next streamed chunk before publishing.
    remove(&state, &reader_id)
}
