use serde::{Deserialize, Serialize};
use std::{
    path::PathBuf,
    process::Stdio,
    sync::{
        atomic::{AtomicBool, Ordering},
        Arc,
    },
    time::Duration,
};
use tokio::{
    io::{AsyncRead, AsyncReadExt},
    net::UnixStream,
    process::Command,
    sync::{watch, Mutex},
    time::{timeout_at, Instant},
};

const LINE_BYTES: usize = 4096;
const DIAGNOSTIC_BYTES: usize = 8192;
const EXIT_DRAIN_BUDGET: Duration = Duration::from_millis(100);
const RECONNECT_BUDGET: Duration = Duration::from_millis(200);

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Identity {
    pub socket: PathBuf,
    pub web_url: String,
    pub protocol_version: String,
}

#[derive(Clone, Debug, Serialize, PartialEq, Eq)]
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
    fn snapshot(code: &'static str, state: &Snapshot) -> Self {
        Self {
            diagnostic_truncated: state.truncated,
            ..Self::new(code)
        }
    }
    fn exited(state: &Snapshot) -> Self {
        let exit = state.exit.as_ref().expect("observed child exit");
        Self {
            code: if state.unsupported_state {
                "STUDIO_UNSUPPORTED_STATE_FORMAT"
            } else {
                "STUDIO_ENGINE_EXITED"
            },
            exit_code: exit.code,
            signal: exit.signal,
            diagnostic_truncated: state.truncated,
        }
    }
}

#[derive(Clone, Debug)]
struct Exit {
    code: Option<i32>,
    signal: Option<i32>,
}
#[derive(Clone, Debug, Default)]
struct Snapshot {
    ready: Option<Identity>,
    invalid_ready: bool,
    unsupported_state: bool,
    truncated: bool,
    stderr_closed: bool,
    monitor_failed: bool,
    exit: Option<Exit>,
}
#[derive(Deserialize)]
#[serde(rename_all = "camelCase", deny_unknown_fields)]
struct ReadyRecord {
    status: String,
    socket: PathBuf,
    #[serde(rename = "webURL")]
    web_url: String,
    protocol_version: String,
}

struct Flight {
    identity: Identity,
    deadline: Instant,
    updates: watch::Receiver<Snapshot>,
    terminal_reported: AtomicBool,
}

// Each invocation takes its flight before waiting. Concurrent invocations and
// later checks of a still-live timed-out child therefore cannot spawn another.
#[derive(Default)]
pub struct Starter {
    active: Mutex<Option<Arc<Flight>>>,
}
impl Starter {
    pub async fn start(
        &self,
        command: Command,
        identity: Identity,
        budget: Duration,
    ) -> Result<(), Failure> {
        let flight = {
            let mut active = self.active.lock().await;
            let reusable = active.as_ref().filter(|flight| {
                flight.updates.borrow().exit.is_none()
                    || !flight.terminal_reported.load(Ordering::Acquire)
            });
            if let Some(flight) = reusable {
                if flight.identity != identity {
                    return Err(Failure::new("STUDIO_ENGINE_READY_INVALID"));
                }
                flight.clone()
            } else {
                let flight = Arc::new(Flight::spawn(command, identity, budget)?);
                *active = Some(flight.clone());
                flight
            }
        };
        flight.wait().await
    }
}
impl Flight {
    fn spawn(mut command: Command, identity: Identity, budget: Duration) -> Result<Self, Failure> {
        let deadline = Instant::now() + budget;
        let mut child = command
            .stdin(Stdio::null())
            .stdout(Stdio::piped())
            .stderr(Stdio::piped())
            .kill_on_drop(false)
            .spawn()
            .map_err(|_| Failure::new("STUDIO_ENGINE_START_FAILED"))?;
        let stdout = child.stdout.take().expect("piped child stdout");
        let stderr = child.stderr.take().expect("piped child stderr");
        let (sender, updates) = watch::channel(Snapshot::default());
        tokio::spawn(drain(stdout, true, sender.clone()));
        tokio::spawn(drain(stderr, false, sender.clone()));
        // This task retains and reaps only our Child, even when a caller times
        // out or drops its future. It never sends signals or restarts anything.
        tokio::spawn(async move {
            match child.wait().await {
                Ok(status) => {
                    use std::os::unix::process::ExitStatusExt;
                    sender.send_modify(|state| {
                        state.exit = Some(Exit {
                            code: status.code(),
                            signal: status.signal(),
                        })
                    });
                }
                Err(_) => {
                    sender.send_modify(|state| state.monitor_failed = true);
                }
            }
        });
        Ok(Self {
            identity,
            deadline,
            updates,
            terminal_reported: AtomicBool::new(false),
        })
    }

    async fn wait(&self) -> Result<(), Failure> {
        let mut updates = self.updates.clone();
        // A later explicit invocation may confirm a ready record that arrived
        // after the original deadline. It does not create a new startup budget.
        let late_check = Instant::now() >= self.deadline;
        let mut initial = true;
        loop {
            let state = updates.borrow_and_update().clone();
            if state.exit.is_some() {
                let drain_end = self.deadline.min(Instant::now() + EXIT_DRAIN_BUDGET);
                let mut state = state;
                while !state.stderr_closed && !state.unsupported_state && Instant::now() < drain_end
                {
                    if !matches!(timeout_at(drain_end, updates.changed()).await, Ok(Ok(()))) {
                        break;
                    }
                    state = updates.borrow_and_update().clone();
                }
                self.terminal_reported.store(true, Ordering::Release);
                return Err(Failure::exited(&state));
            }
            if state.monitor_failed {
                return Err(Failure::snapshot("STUDIO_ENGINE_MONITOR_FAILED", &state));
            }
            if state.invalid_ready {
                return Err(Failure::snapshot("STUDIO_ENGINE_READY_INVALID", &state));
            }
            if let Some(identity) = &state.ready {
                if identity != &self.identity {
                    return Err(Failure::snapshot("STUDIO_ENGINE_READY_INVALID", &state));
                }
                if !initial && Instant::now() >= self.deadline {
                    return Err(Failure::snapshot("STUDIO_ENGINE_START_TIMEOUT", &state));
                }
                let probe_end = if initial && late_check {
                    Instant::now() + RECONNECT_BUDGET
                } else {
                    self.deadline
                };
                let connected =
                    timeout_at(probe_end, UnixStream::connect(&self.identity.socket)).await;
                let current = updates.borrow().clone();
                if current.exit.is_some() {
                    continue;
                }
                if current.monitor_failed || current.invalid_ready {
                    continue;
                }
                return match connected {
                    Ok(Ok(stream)) if Instant::now() < probe_end => {
                        drop(stream);
                        Ok(())
                    }
                    Err(_) => Err(Failure::snapshot("STUDIO_ENGINE_START_TIMEOUT", &current)),
                    _ => Err(Failure::snapshot("STUDIO_ENGINE_READY_INVALID", &current)),
                };
            }
            initial = false;
            if !matches!(
                timeout_at(self.deadline, updates.changed()).await,
                Ok(Ok(()))
            ) {
                let current = updates.borrow().clone();
                if current.exit.is_some() {
                    continue;
                }
                return Err(Failure::snapshot("STUDIO_ENGINE_START_TIMEOUT", &current));
            }
        }
    }
}

async fn drain<R: AsyncRead + Unpin>(mut stream: R, stdout: bool, sender: watch::Sender<Snapshot>) {
    let mut buffer = [0; 1024];
    let mut line = Vec::with_capacity(LINE_BYTES);
    let mut overlong = false;
    let mut total = 0usize;
    loop {
        let count = match stream.read(&mut buffer).await {
            Ok(0) => break,
            Ok(count) => count,
            Err(_) => {
                sender.send_modify(|state| state.monitor_failed = true);
                break;
            }
        };
        total = total.saturating_add(count);
        if total > DIAGNOSTIC_BYTES && !sender.borrow().truncated {
            sender.send_modify(|state| state.truncated = true);
        }
        for &byte in &buffer[..count] {
            if byte == b'\n' {
                if !overlong {
                    accept_line(&line, stdout, &sender);
                }
                line.clear();
                overlong = false;
            } else if !overlong {
                if line.len() < LINE_BYTES {
                    line.push(byte);
                } else {
                    line.clear();
                    overlong = true;
                    sender.send_modify(|state| {
                        state.truncated = true;
                        if stdout {
                            state.invalid_ready = true;
                        }
                    });
                }
            }
        }
    }
    if !overlong && !line.is_empty() {
        accept_line(&line, stdout, &sender);
    }
    if !stdout {
        sender.send_modify(|state| state.stderr_closed = true);
    }
}
fn accept_line(line: &[u8], stdout: bool, sender: &watch::Sender<Snapshot>) {
    let line = line.strip_suffix(b"\r").unwrap_or(line);
    if line.is_empty() {
        return;
    }
    if stdout {
        let ready = serde_json::from_slice::<ReadyRecord>(line)
            .ok()
            .filter(|ready| ready.status == "ready");
        sender.send_modify(|state| {
            if let Some(ready) = ready {
                if state.ready.is_some() {
                    state.invalid_ready = true;
                } else {
                    state.ready = Some(Identity {
                        socket: ready.socket,
                        web_url: ready.web_url,
                        protocol_version: ready.protocol_version,
                    });
                }
            } else {
                state.invalid_ready = true;
            }
        });
    } else if line == b"viloxd: UNSUPPORTED_STATE_FORMAT" {
        sender.send_modify(|state| state.unsupported_state = true);
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::{future::Future, sync::atomic::AtomicU64};
    use tokio::net::UnixListener;

    static NEXT: AtomicU64 = AtomicU64::new(0);
    struct Fixture {
        root: PathBuf,
    }
    impl Fixture {
        fn new() -> Self {
            let root = PathBuf::from("/tmp").join(format!(
                "vilox-start-{}-{}",
                std::process::id(),
                NEXT.fetch_add(1, Ordering::Relaxed)
            ));
            std::fs::create_dir(&root).unwrap();
            Self { root }
        }
        fn identity(&self) -> Identity {
            let schema: serde_json::Value =
                serde_json::from_str(include_str!("../../../contracts/schema.json")).unwrap();
            Identity {
                socket: self.root.join("s"),
                web_url: "http://127.0.0.1:5123".into(),
                protocol_version: schema["protocolVersion"].as_str().unwrap().into(),
            }
        }
        fn record(&self, identity: &Identity) -> String {
            serde_json::json!({"status":"ready","socket":identity.socket,"webURL":identity.web_url,"protocolVersion":identity.protocol_version}).to_string()
        }
        fn command(&self, script: &str, record: &str) -> Command {
            let mut command = Command::new("/bin/sh");
            command
                .arg("-c")
                .arg(script)
                .arg("vilox-start-test")
                .arg(&self.root)
                .arg(record);
            command
        }
        fn touch(&self, file: &str) {
            std::fs::write(self.root.join(file), "x").unwrap();
        }
        fn count(&self) -> usize {
            std::fs::read(self.root.join("count"))
                .unwrap_or_default()
                .len()
        }
    }
    impl Drop for Fixture {
        fn drop(&mut self) {
            let _ = std::fs::write(self.root.join("gate"), "x");
            let _ = std::fs::write(self.root.join("stop"), "x");
            let _ = std::fs::remove_dir_all(&self.root);
        }
    }
    fn run(future: impl Future<Output = ()>) {
        tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .unwrap()
            .block_on(future);
    }
    async fn state_when(starter: &Starter, predicate: impl Fn(&Snapshot) -> bool) -> Snapshot {
        let flight = starter.active.lock().await.as_ref().unwrap().clone();
        let mut updates = flight.updates.clone();
        let end = Instant::now() + Duration::from_secs(3);
        loop {
            let state = updates.borrow_and_update().clone();
            if predicate(&state) {
                return state;
            }
            timeout_at(end, updates.changed())
                .await
                .expect("fixture process state timed out")
                .unwrap();
        }
    }
    // Every test process has a finite self-exit even if its caller panics; only
    // these owned fixtures read these files. No production Engine is launched.
    const HOLD: &str = "printf x >> \"$1/count\"; printf '%s\\n' \"$2\"; i=0; while [ ! -f \"$1/stop\" ] && [ \"$i\" -lt 200 ]; do sleep 0.01; i=$((i+1)); done";

    #[test]
    fn unsupported_state_preserves_real_exit_and_exact_safe_reason() {
        run(async {
            let fixture = Fixture::new();
            let starter = Starter::default();
            let started = Instant::now();
            let error = starter
                .start(
                    fixture.command(
                        "printf 'viloxd: UNSUPPORTED_STATE_FORMAT\\n' >&2; exit 70",
                        "",
                    ),
                    fixture.identity(),
                    Duration::from_secs(3),
                )
                .await
                .unwrap_err();
            assert_eq!(error.code, "STUDIO_UNSUPPORTED_STATE_FORMAT");
            assert_eq!(error.exit_code, Some(70));
            assert_eq!(error.signal, None);
            assert!(started.elapsed() < Duration::from_secs(1));
        });
    }

    #[test]
    fn unknown_large_diagnostics_are_drained_and_never_serialized() {
        run(async {
            let fixture = Fixture::new();
            let starter = Starter::default();
            let script = "i=0; while [ \"$i\" -lt 32 ]; do printf '%8192s' 'Bearer secret /Users/private/customer.key' >&2; i=$((i+1)); done; printf '\\nnot-viloxd: UNSUPPORTED_STATE_FORMAT\\n' >&2; exit 7";
            let error = starter
                .start(
                    fixture.command(script, ""),
                    fixture.identity(),
                    Duration::from_secs(3),
                )
                .await
                .unwrap_err();
            assert_eq!(error.code, "STUDIO_ENGINE_EXITED");
            assert_eq!(error.exit_code, Some(7));
            assert!(error.diagnostic_truncated);
            let encoded = serde_json::to_string(&error).unwrap();
            assert!(encoded.len() < 256);
            assert!(!encoded.contains("Bearer"));
            assert!(!encoded.contains("/Users/"));
        });
    }

    #[test]
    fn zero_exit_and_signal_before_ready_are_not_success() {
        run(async {
            for (script, code, signal) in
                [("exit 0", Some(0), None), ("kill -TERM $$", None, Some(15))]
            {
                let fixture = Fixture::new();
                let starter = Starter::default();
                let error = starter
                    .start(
                        fixture.command(script, ""),
                        fixture.identity(),
                        Duration::from_secs(2),
                    )
                    .await
                    .unwrap_err();
                assert_eq!(error.code, "STUDIO_ENGINE_EXITED");
                assert_eq!(error.exit_code, code);
                assert_eq!(error.signal, signal);
            }
        });
    }

    #[test]
    fn own_ready_record_and_matching_listener_are_both_required() {
        run(async {
            let fixture = Fixture::new();
            let starter = Starter::default();
            let identity = fixture.identity();
            let _listener = UnixListener::bind(&identity.socket).unwrap();
            starter
                .start(
                    fixture.command(HOLD, &fixture.record(&identity)),
                    identity.clone(),
                    Duration::from_secs(2),
                )
                .await
                .unwrap();
            assert_eq!(fixture.count(), 1);
            fixture.touch("stop");
            state_when(&starter, |s| s.exit.is_some()).await;
            // A later explicit call first reports that exact child's exit.
            let error = starter
                .start(
                    fixture.command(HOLD, &fixture.record(&identity)),
                    identity,
                    Duration::from_secs(2),
                )
                .await
                .unwrap_err();
            assert_eq!(error.code, "STUDIO_ENGINE_EXITED");
            assert_eq!(fixture.count(), 1);
        });
    }

    #[test]
    fn another_listener_without_owned_ready_never_passes() {
        run(async {
            let fixture = Fixture::new();
            let starter = Starter::default();
            let identity = fixture.identity();
            let _listener = UnixListener::bind(&identity.socket).unwrap();
            let script = "printf x >> \"$1/count\"; i=0; while [ ! -f \"$1/stop\" ] && [ \"$i\" -lt 200 ]; do sleep 0.01; i=$((i+1)); done";
            let error = starter
                .start(
                    fixture.command(script, ""),
                    identity,
                    Duration::from_millis(80),
                )
                .await
                .unwrap_err();
            assert_eq!(error.code, "STUDIO_ENGINE_START_TIMEOUT");
            assert_eq!(error.exit_code, None);
            assert_eq!(fixture.count(), 1);
            fixture.touch("stop");
            state_when(&starter, |s| s.exit.is_some()).await;
        });
    }

    #[test]
    fn wrong_identity_malformed_and_overlong_ready_fail_closed() {
        run(async {
            for variant in 0..6 {
                let fixture = Fixture::new();
                let starter = Starter::default();
                let identity = fixture.identity();
                let _listener = UnixListener::bind(&identity.socket).unwrap();
                let mut wrong = identity.clone();
                match variant {
                    0 => wrong.socket = fixture.root.join("foreign"),
                    1 => wrong.protocol_version = "999".into(),
                    2 => wrong.web_url = "http://127.0.0.1:9999".into(),
                    _ => {}
                }
                let record = match variant { 3 => "not-json Bearer sensitive".into(), 4 => "x".repeat(LINE_BYTES+1), 5 => serde_json::json!({"status":"ready","socket":identity.socket,"webURL":identity.web_url,"protocolVersion":identity.protocol_version,"extra":"sensitive"}).to_string(), _ => fixture.record(&wrong) };
                let error = starter
                    .start(
                        fixture.command(HOLD, &record),
                        identity,
                        Duration::from_secs(2),
                    )
                    .await
                    .unwrap_err();
                assert_eq!(
                    error.code, "STUDIO_ENGINE_READY_INVALID",
                    "variant {variant}"
                );
                assert!(!serde_json::to_string(&error).unwrap().contains("sensitive"));
                fixture.touch("stop");
                state_when(&starter, |s| s.exit.is_some()).await;
            }
        });
    }

    #[test]
    fn concurrent_and_timed_out_calls_share_one_child_and_original_deadline() {
        run(async {
            let fixture = Fixture::new();
            let starter = Arc::new(Starter::default());
            let identity = fixture.identity();
            let _listener = UnixListener::bind(&identity.socket).unwrap();
            let script = "printf x >> \"$1/count\"; i=0; while [ ! -f \"$1/gate\" ] && [ \"$i\" -lt 200 ]; do sleep 0.01; i=$((i+1)); done; printf '%s\\n' \"$2\"; i=0; while [ \"$i\" -lt 32 ]; do printf '%8192s' x >&2; i=$((i+1)); done; printf x > \"$1/drained\"; i=0; while [ ! -f \"$1/stop\" ] && [ \"$i\" -lt 200 ]; do sleep 0.01; i=$((i+1)); done";
            let mut tasks = Vec::new();
            for _ in 0..2 {
                let starter = starter.clone();
                let identity = identity.clone();
                let command = fixture.command(script, &fixture.record(&identity));
                tasks.push(tokio::spawn(async move {
                    starter
                        .start(command, identity, Duration::from_millis(100))
                        .await
                }));
            }
            for task in tasks {
                assert_eq!(
                    task.await.unwrap().unwrap_err().code,
                    "STUDIO_ENGINE_START_TIMEOUT"
                );
            }
            assert_eq!(fixture.count(), 1);
            let error = starter
                .start(
                    fixture.command(script, &fixture.record(&identity)),
                    identity.clone(),
                    Duration::from_secs(9),
                )
                .await
                .unwrap_err();
            assert_eq!(error.code, "STUDIO_ENGINE_START_TIMEOUT");
            assert_eq!(fixture.count(), 1);
            fixture.touch("gate");
            state_when(&starter, |s| s.ready.is_some()).await;
            // An explicit later check may confirm late readiness, without a new
            // spawn or extending the expired first attempt's waiting budget.
            starter
                .start(
                    fixture.command(script, &fixture.record(&identity)),
                    identity.clone(),
                    Duration::from_secs(9),
                )
                .await
                .unwrap();
            assert_eq!(fixture.count(), 1);
            let end = Instant::now() + Duration::from_secs(2);
            while !fixture.root.join("drained").exists() {
                assert!(
                    Instant::now() < end,
                    "stderr stopped draining after timeout/readiness"
                );
                tokio::time::sleep(Duration::from_millis(5)).await;
            }
            fixture.touch("stop");
            state_when(&starter, |s| s.exit.is_some()).await;
            let error = starter
                .start(
                    fixture.command("printf x >> \"$1/count\"; exit 7", ""),
                    identity.clone(),
                    Duration::from_secs(2),
                )
                .await
                .unwrap_err();
            assert_eq!(error.code, "STUDIO_ENGINE_EXITED");
            assert_eq!(fixture.count(), 1);
            // Only another explicit invocation after the terminal fact was
            // reported is a new start; the failed call itself never retries.
            let error = starter
                .start(
                    fixture.command("printf x >> \"$1/count\"; exit 7", ""),
                    identity,
                    Duration::from_secs(2),
                )
                .await
                .unwrap_err();
            assert_eq!(error.exit_code, Some(7));
            assert_eq!(fixture.count(), 2);
        });
    }

    #[test]
    fn dropped_waiter_keeps_ownership_and_reaps_the_same_child() {
        run(async {
            let fixture = Fixture::new();
            let starter = Arc::new(Starter::default());
            let identity = fixture.identity();
            let _listener = UnixListener::bind(&identity.socket).unwrap();
            let script = "printf x >> \"$1/count\"; i=0; while [ ! -f \"$1/gate\" ] && [ \"$i\" -lt 200 ]; do sleep 0.01; i=$((i+1)); done; printf '%s\\n' \"$2\"; i=0; while [ ! -f \"$1/stop\" ] && [ \"$i\" -lt 200 ]; do sleep 0.01; i=$((i+1)); done";
            let task_starter = starter.clone();
            let task_identity = identity.clone();
            let command = fixture.command(script, &fixture.record(&identity));
            let task = tokio::spawn(async move {
                task_starter
                    .start(command, task_identity, Duration::from_secs(2))
                    .await
            });
            let end = Instant::now() + Duration::from_secs(1);
            while fixture.count() != 1 {
                assert!(Instant::now() < end);
                tokio::time::sleep(Duration::from_millis(5)).await;
            }
            task.abort();
            assert!(task.await.unwrap_err().is_cancelled());
            fixture.touch("gate");
            state_when(&starter, |s| s.ready.is_some()).await;
            starter
                .start(
                    fixture.command(script, &fixture.record(&identity)),
                    identity,
                    Duration::from_secs(2),
                )
                .await
                .unwrap();
            assert_eq!(fixture.count(), 1);
            fixture.touch("stop");
            state_when(&starter, |s| s.exit.is_some()).await;
        });
    }
}
