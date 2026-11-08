//! The Go runtime client owns singleton discovery, installation and startup.
//! This bridge only waits for that CLI operation and validates its receipt.
use serde::{Deserialize, Serialize};
use std::{path::PathBuf, process::Stdio, time::Duration};
use tokio::{
    io::{AsyncRead, AsyncReadExt},
    process::Command,
    time::timeout,
};

const RECEIPT_BYTES: usize = 65536;
const DIAGNOSTIC_BYTES: usize = 8192;
#[derive(Clone)]
pub struct Identity {
    pub state_root: PathBuf,
    pub operator_socket: PathBuf,
    pub protocol_version: String,
    pub schema_hash: String,
}
#[derive(Debug, Serialize, PartialEq, Eq)]
#[serde(rename_all = "camelCase")]
pub struct Failure {
    pub code: &'static str,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub exit_code: Option<i32>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub signal: Option<i32>,
    pub diagnostic_truncated: bool,
}
impl Failure {
    pub fn new(code: &'static str) -> Self {
        Self {
            code,
            exit_code: None,
            signal: None,
            diagnostic_truncated: false,
        }
    }
}
#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Ready {
    runtime_id: String,
    store_id: String,
    state_root: PathBuf,
    operator_socket: PathBuf,
    protocol_version: String,
    schema_hash: String,
    phase: String,
    pid: u32,
}
async fn drain(
    mut source: impl AsyncRead + Unpin,
    budget: usize,
) -> std::io::Result<(Vec<u8>, bool)> {
    let mut kept = Vec::new();
    let mut buffer = [0u8; 4096];
    let mut truncated = false;
    loop {
        let n = source.read(&mut buffer).await?;
        if n == 0 {
            return Ok((kept, truncated));
        }
        let take = n.min(budget.saturating_sub(kept.len()));
        kept.extend_from_slice(&buffer[..take]);
        truncated |= take < n;
    }
}
pub async fn start(
    mut command: Command,
    expected: Identity,
    budget: Duration,
) -> Result<(), Failure> {
    let mut child = command
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .kill_on_drop(false)
        .spawn()
        .map_err(|_| Failure::new("STUDIO_ENGINE_START_FAILED"))?;
    let stdout = child.stdout.take().expect("piped stdout");
    let stderr = child.stderr.take().expect("piped stderr");
    // Own and reap the CLI even if the UI caller disappears or times out. The
    // The Go runtime client submits the independent launchd job; this task
    // sends no signals and does not own the Engine's lifetime.
    let operation = tokio::spawn(async move {
        let out = tokio::spawn(drain(stdout, RECEIPT_BYTES));
        let diagnostics = tokio::spawn(drain(stderr, DIAGNOSTIC_BYTES));
        let exit = child
            .wait()
            .await
            .map_err(|_| Failure::new("STUDIO_ENGINE_MONITOR_FAILED"))?;
        let (raw, large) = out
            .await
            .map_err(|_| Failure::new("STUDIO_ENGINE_MONITOR_FAILED"))?
            .map_err(|_| Failure::new("STUDIO_ENGINE_MONITOR_FAILED"))?;
        let (diagnostic, truncated) = diagnostics
            .await
            .map_err(|_| Failure::new("STUDIO_ENGINE_MONITOR_FAILED"))?
            .map_err(|_| Failure::new("STUDIO_ENGINE_MONITOR_FAILED"))?;
        if !exit.success() {
            use std::os::unix::process::ExitStatusExt;
            let unsupported = diagnostic
                .split(|v| *v == b'\n')
                .any(|line| line == b"UNSUPPORTED_STATE_FORMAT");
            let stopped = diagnostic
                .split(|v| *v == b'\n')
                .any(|line| line == b"ENGINE_STOPPED");
            return Err(Failure {
                code: if unsupported {
                    "STUDIO_UNSUPPORTED_STATE_FORMAT"
                } else if stopped {
                    "STUDIO_ENGINE_STOPPED"
                } else {
                    "STUDIO_ENGINE_START_FAILED"
                },
                exit_code: if unsupported { exit.code() } else { None },
                signal: if unsupported { exit.signal() } else { None },
                diagnostic_truncated: truncated,
            });
        }
        let ready: Ready = serde_json::from_slice(&raw)
            .map_err(|_| Failure::new("STUDIO_ENGINE_READY_INVALID"))?;
        if large
            || ready.phase != "ready"
            || ready.pid == 0
            || ready.runtime_id.is_empty()
            || ready.store_id.is_empty()
            || ready.state_root != expected.state_root
            || ready.operator_socket != expected.operator_socket
            || ready.protocol_version != expected.protocol_version
            || ready.schema_hash != expected.schema_hash
        {
            return Err(Failure::new("STUDIO_ENGINE_READY_INVALID"));
        }
        Ok(())
    });
    timeout(budget, operation)
        .await
        .map_err(|_| Failure::new("STUDIO_ENGINE_START_TIMEOUT"))?
        .map_err(|_| Failure::new("STUDIO_ENGINE_MONITOR_FAILED"))?
}
#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;
    fn identity() -> Identity {
        Identity {
            state_root: "/one-state".into(),
            operator_socket: "/private.operator".into(),
            protocol_version: "p".into(),
            schema_hash: "s".into(),
        }
    }
    fn command(record: serde_json::Value) -> Command {
        let mut c = Command::new("/bin/sh");
        c.args(["-c", "printf '%s' \"$VILOX_TEST_READY\""])
            .env("VILOX_TEST_READY", record.to_string());
        c
    }
    fn receipt() -> serde_json::Value {
        json!({"runtimeId":"one","storeId":"store","stateRoot":"/one-state","operatorSocket":"/private.operator","protocolVersion":"p","schemaHash":"s","phase":"ready","pid":1,"extraStatusField":true})
    }
    #[test]
    fn successful_cli_exit_is_a_receipt_not_engine_exit() {
        tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .unwrap()
            .block_on(async {
                assert_eq!(
                    start(command(receipt()), identity(), Duration::from_secs(3)).await,
                    Ok(())
                );
                for key in [
                    "stateRoot",
                    "operatorSocket",
                    "protocolVersion",
                    "schemaHash",
                    "phase",
                ] {
                    let mut bad = receipt();
                    bad[key] = json!("foreign");
                    assert_eq!(
                        start(command(bad), identity(), Duration::from_secs(3))
                            .await
                            .unwrap_err()
                            .code,
                        "STUDIO_ENGINE_READY_INVALID"
                    );
                }
            });
    }
    #[test]
    fn failure_does_not_forward_child_diagnostics() {
        tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .unwrap()
            .block_on(async {
                let mut c = Command::new("/bin/sh");
                c.args(["-c", "printf 'private-token' >&2; exit 69"]);
                let failure = start(c, identity(), Duration::from_secs(3))
                    .await
                    .unwrap_err();
                assert_eq!(failure.code, "STUDIO_ENGINE_START_FAILED");
                assert!(!serde_json::to_string(&failure)
                    .unwrap()
                    .contains("private-token"));
            });
    }
}
