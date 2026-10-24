//! Read the existing Go runtime owner, including its verified stopped record.
//! This path never calls startup, install, recovery or a domain mutation.
use crate::engine_startup::Identity;
use serde_json::Value;
use std::{
    future::Future,
    process::{ExitStatus, Stdio},
    task::Poll,
    time::Duration,
};
use tokio::{
    io::{AsyncRead, AsyncReadExt},
    process::{Child, Command},
};

async fn bounded(
    mut reader: impl AsyncRead + Unpin,
    limit: usize,
) -> std::io::Result<(Vec<u8>, bool)> {
    let mut kept = Vec::new();
    let mut buffer = [0; 4096];
    let mut truncated = false;
    loop {
        let size = reader.read(&mut buffer).await?;
        if size == 0 {
            return Ok((kept, truncated));
        }
        let count = size.min(limit.saturating_sub(kept.len()));
        kept.extend_from_slice(&buffer[..count]);
        truncated |= count < size;
    }
}
fn validate(mut value: Value, expected: &Identity) -> Result<Value, String> {
    if !value.is_object()
        || value["runtimeId"].as_str().is_none_or(str::is_empty)
        || value["storeId"].as_str().is_none_or(str::is_empty)
        || value["stateRoot"].as_str() != expected.state_root.to_str()
        || value["operatorSocket"].as_str() != expected.operator_socket.to_str()
        || value["protocolVersion"].as_str() != Some(expected.protocol_version.as_str())
        || value["schemaHash"].as_str() != Some(expected.schema_hash.as_str())
        || !matches!(
            value["phase"].as_str(),
            Some("ready" | "closing" | "needs_attention" | "stopped")
        )
        || value["inFlight"].as_u64().is_none()
    {
        return Err("STUDIO_ENGINE_STATUS_INVALID".into());
    }
    // Go ReadStatus supplies nil live resources only after checking the exact
    // persisted stopped receipt and acquiring/releasing the Engine lock.
    if value["phase"] == "stopped" && value["resources"].is_null() {
        value["resources"] = Value::Array(vec![]);
    }
    if !value["resources"].is_array() {
        return Err("STUDIO_ENGINE_STATUS_INVALID".into());
    }
    Ok(value)
}
// These futures own their pipes and are polled in this one scope. Dropping
// the operation closes both readers; no spawned task can outlive its owner.
async fn collect(
    child: &mut Child,
    output: impl AsyncRead + Unpin,
    diagnostic: impl AsyncRead + Unpin,
) -> Result<(Vec<u8>, bool, ExitStatus), String> {
    let mut output = std::pin::pin!(bounded(output, 1 << 20));
    let mut diagnostic = std::pin::pin!(bounded(diagnostic, 8192));
    let mut exit = std::pin::pin!(child.wait());
    let (mut output_result, mut diagnostic_result, mut exit_result) = (None, None, None);
    std::future::poll_fn(|context| {
        if output_result.is_none() {
            if let Poll::Ready(value) = output.as_mut().poll(context) {
                output_result = Some(value);
            }
        }
        if diagnostic_result.is_none() {
            if let Poll::Ready(value) = diagnostic.as_mut().poll(context) {
                diagnostic_result = Some(value);
            }
        }
        if exit_result.is_none() {
            if let Poll::Ready(value) = exit.as_mut().poll(context) {
                exit_result = Some(value);
            }
        }
        if output_result.is_some() && diagnostic_result.is_some() && exit_result.is_some() {
            let result = (|| {
                let (raw, large) = output_result
                    .take()
                    .expect("completed output")
                    .map_err(|_| "STUDIO_ENGINE_STATUS_UNAVAILABLE")?;
                diagnostic_result
                    .take()
                    .expect("completed diagnostic")
                    .map_err(|_| "STUDIO_ENGINE_STATUS_UNAVAILABLE")?;
                let exit = exit_result
                    .take()
                    .expect("completed exit")
                    .map_err(|_| "STUDIO_ENGINE_STATUS_UNAVAILABLE")?;
                Ok((raw, large, exit))
            })();
            return Poll::Ready(result);
        }
        Poll::Pending
    })
    .await
}

pub async fn read(command: Command, expected: Identity) -> Result<Value, String> {
    read_with_budget(command, expected, Duration::from_secs(35)).await
}
async fn read_with_budget(
    mut command: Command,
    expected: Identity,
    budget: Duration,
) -> Result<Value, String> {
    let mut child = command
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .kill_on_drop(true)
        .spawn()
        .map_err(|_| "STUDIO_ENGINE_STATUS_UNAVAILABLE")?;
    let output = child.stdout.take().expect("piped stdout");
    let diagnostic = child.stderr.take().expect("piped stderr");
    let (raw, large, exit) =
        match tokio::time::timeout(budget, collect(&mut child, output, diagnostic)).await {
            Ok(result) => result?,
            Err(_) => {
                // timeout has dropped collect and closed both pipes. Only this
                // read-only CLI is killed/reaped; it never owns Engine lifetime.
                if child
                    .try_wait()
                    .map_err(|_| "STUDIO_ENGINE_STATUS_UNCONFIRMED")?
                    .is_none()
                {
                    child
                        .start_kill()
                        .map_err(|_| "STUDIO_ENGINE_STATUS_UNCONFIRMED")?;
                }
                child
                    .wait()
                    .await
                    .map_err(|_| "STUDIO_ENGINE_STATUS_UNCONFIRMED")?;
                return Err("STUDIO_ENGINE_STATUS_UNCONFIRMED".into());
            }
        };
    if !exit.success() {
        return Err("STUDIO_ENGINE_STATUS_UNCONFIRMED".into());
    }
    if large {
        return Err("STUDIO_ENGINE_STATUS_INVALID".into());
    }
    validate(
        serde_json::from_slice(&raw).map_err(|_| "STUDIO_ENGINE_STATUS_INVALID")?,
        &expected,
    )
}
#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;
    fn expected() -> Identity {
        Identity {
            state_root: "/state".into(),
            operator_socket: "/operator".into(),
            protocol_version: "p".into(),
            schema_hash: "s".into(),
        }
    }
    fn receipt() -> Value {
        json!({"runtimeId":"runtime","storeId":"store","stateRoot":"/state","operatorSocket":"/operator","protocolVersion":"p","schemaHash":"s","phase":"stopped","resources":null,"inFlight":0})
    }
    #[test]
    fn verified_stopped_receipt_is_readable_without_live_resources() {
        assert_eq!(
            validate(receipt(), &expected()).unwrap()["resources"],
            json!([])
        );
        for field in [
            "stateRoot",
            "operatorSocket",
            "protocolVersion",
            "schemaHash",
            "runtimeId",
        ] {
            let mut bad = receipt();
            bad[field] = json!("");
            assert!(validate(bad, &expected()).is_err());
        }
        let mut live = receipt();
        live["phase"] = json!("ready");
        assert!(validate(live, &expected()).is_err());
    }
    #[test]
    fn cli_failure_or_disconnect_never_becomes_stopped() {
        tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .unwrap()
            .block_on(async {
                let mut command = Command::new("/bin/sh");
                command.args(["-c", "exit 69"]);
                assert_eq!(
                    read(command, expected()).await.unwrap_err(),
                    "STUDIO_ENGINE_STATUS_UNCONFIRMED"
                );
            });
    }
    struct Pipes(std::path::PathBuf);
    impl Pipes {
        fn new() -> Self {
            static NEXT: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(0);
            let root = std::env::temp_dir().join(format!(
                "vilox-status-pipes-{}-{}",
                std::process::id(),
                NEXT.fetch_add(1, std::sync::atomic::Ordering::Relaxed)
            ));
            std::fs::create_dir(&root).unwrap();
            Self(root)
        }
        fn command(&self, stay_alive: bool) -> Command {
            let mut command = Command::new("/bin/sh");
            command
                .args([
                    "-c",
                    r#"
                (
                    while [ ! -e "$VILOX_TEST_RELEASE" ]; do /bin/sleep 0.01; done
                    if /bin/echo late; then
                        printf open > "$VILOX_TEST_RESULT"
                    else
                        printf closed > "$VILOX_TEST_RESULT"
                    fi
                ) &
                printf '%s' "$!" > "$VILOX_TEST_CHILD"
                printf '%s' "$$" > "$VILOX_TEST_PID"
                printf '%s' "$VILOX_TEST_RECEIPT"
                if [ "$VILOX_TEST_STAY" = 1 ]; then wait; fi
            "#,
                ])
                .env("VILOX_TEST_RESULT", self.0.join("result"))
                .env("VILOX_TEST_RELEASE", self.0.join("release"))
                .env("VILOX_TEST_CHILD", self.0.join("child"))
                .env("VILOX_TEST_PID", self.0.join("pid"))
                .env("VILOX_TEST_RECEIPT", receipt().to_string())
                .env("VILOX_TEST_STAY", if stay_alive { "1" } else { "0" });
            command
        }
        async fn file(&self, name: &str) -> String {
            let deadline = std::time::Instant::now() + Duration::from_secs(3);
            loop {
                if let Ok(value) = std::fs::read_to_string(self.0.join(name)) {
                    if !value.is_empty() {
                        return value;
                    }
                }
                assert!(
                    std::time::Instant::now() < deadline,
                    "owned child did not publish {name}"
                );
                tokio::time::sleep(Duration::from_millis(5)).await;
            }
        }
        async fn exited(&self, pid: i32) {
            extern "C" {
                fn kill(pid: i32, signal: i32) -> i32;
            }
            let deadline = std::time::Instant::now() + Duration::from_secs(3);
            while unsafe { kill(pid, 0) } == 0 {
                assert!(
                    std::time::Instant::now() < deadline,
                    "owned read-only CLI did not exit"
                );
                tokio::time::sleep(Duration::from_millis(5)).await;
            }
        }
        async fn closed(&self) {
            std::fs::write(self.0.join("release"), b"release").unwrap();
            assert_eq!(
                self.file("result").await,
                "closed",
                "a surviving reader consumed the inherited stdout"
            );
        }
    }
    impl Drop for Pipes {
        fn drop(&mut self) {
            // A failing test must also let its own descriptor-holder finish.
            let _ = std::fs::write(self.0.join("release"), b"release");
            if self.0.join("result").exists() {
                let _ = std::fs::remove_dir_all(&self.0);
            }
        }
    }
    #[test]
    fn deadline_closes_inherited_pipes_and_reaps_the_original_cli() {
        tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .unwrap()
            .block_on(async {
                let pipes = Pipes::new();
                assert_eq!(
                    read_with_budget(pipes.command(false), expected(), Duration::from_millis(75))
                        .await
                        .unwrap_err(),
                    "STUDIO_ENGINE_STATUS_UNCONFIRMED"
                );
                let pid = pipes.file("pid").await.parse().unwrap();
                pipes.exited(pid).await;
                pipes.closed().await;
            });
    }
    #[test]
    fn cancelling_the_read_future_closes_its_pipes_and_tokio_reaps_its_cli() {
        tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .unwrap()
            .block_on(async {
                let pipes = Pipes::new();
                let operation = tokio::spawn(read_with_budget(
                    pipes.command(true),
                    expected(),
                    Duration::from_secs(10),
                ));
                let pid = pipes.file("pid").await.parse().unwrap();
                pipes.file("child").await;
                operation.abort();
                assert!(operation.await.unwrap_err().is_cancelled());
                pipes.exited(pid).await;
                pipes.closed().await;
            });
    }
}
