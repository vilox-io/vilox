#!/bin/sh
# Immutable one-task BMS source. Only successful mkdir owners publish records.
set -eu
set -f
set -C
umask 077
fail() { printf '%s\n' "$1" >&2; exit 1; }
tb() { /bin/toybox "$@"; }
hex() { [ "${#1}" = 64 ] || fail SOURCE_HASH_INVALID; case "$1" in *[!0-9a-f]*) fail SOURCE_HASH_INVALID;; esac; }
mode=${1-}; root=${2-}; nonce=${3-}; script_hash=${4-}; job_hash=${5-}; choice=${6-}; expected_ready=${7-}
hex "$nonce"; hex "$script_hash"; hex "$job_hash"
[ "$root" = "/data/local/tmp/vilox-install-source-$nonce" ] || fail SOURCE_ROOT_INVALID
uid=$(tb id -u)
[ -d "$root" ] && [ ! -L "$root" ] || fail SOURCE_ROOT_UNAVAILABLE
metadata=$(tb stat -c '%d:%i:%u:%g:%a' "$root")
dev=${metadata%%:*}
[ "$(tb stat -c '%u:%a' "$root")" = "$uid:700" ] || fail SOURCE_ROOT_OWNER_INVALID
source_digest() { hs=$(tb sha256sum "$1") || fail SOURCE_HASH_UNAVAILABLE; printf '%s\n' "${hs%% *}"; }
[ -f "$root/source.sh" ] && [ ! -L "$root/source.sh" ] && [ "$(source_digest "$root/source.sh")" = "$script_hash" ] || fail SOURCE_SCRIPT_CHANGED
small() { [ -f "$1" ] && [ ! -L "$1" ] || fail SOURCE_RECORD_UNAVAILABLE; [ "$(tb wc -c < "$1")" -le 4096 ] || fail SOURCE_RECORD_BUDGET; tb cat "$1"; }
verify_root() { [ ! -L "$root" ] && [ "$(tb stat -c '%d:%i:%u:%g:%a' "$root")" = "$metadata" ] || fail SOURCE_ROOT_CHANGED; }
dir_identity() { [ -d "$1" ] && [ ! -L "$1" ] && [ "$(tb stat -c '%d:%u:%a' "$1")" = "$dev:$uid:700" ] || fail SOURCE_DIRECTORY_CHANGED; tb stat -c '%d:%i:%u:%g:%a' "$1"; }
publish() {
  pd=$1; pn=$2; pi=$3
  case "$pd" in "$root"|"$root/claim") ;; *) fail SOURCE_PUBLISH_PATH_INVALID;; esac
  verify_root
  [ "$(dir_identity "$pd")" = "$pi" ] || fail SOURCE_PUBLISH_OWNER_CHANGED
  [ -f "$pd/$pn.tmp" ] && [ ! -L "$pd/$pn.tmp" ] && [ ! -e "$pd/$pn" ] && [ ! -L "$pd/$pn" ] || fail SOURCE_RECORD_ALREADY_EXISTS
  tb fsync "$pd/$pn.tmp"
  ph=$(source_digest "$pd/$pn.tmp")
  tb mv -n -T "$pd/$pn.tmp" "$pd/$pn"
  [ ! -e "$pd/$pn.tmp" ] && [ ! -L "$pd/$pn" ] && [ "$(source_digest "$pd/$pn")" = "$ph" ] || fail SOURCE_PUBLISH_UNCONFIRMED
  [ "$(dir_identity "$pd")" = "$pi" ] || fail SOURCE_PUBLISH_OWNER_CHANGED
  tb fsync "$pd/$pn" "$pd" "$root"
}
job=$(small "$root/job")
[ "$(source_digest "$root/job")" = "$job_hash" ] || fail SOURCE_JOB_CHANGED
oldifs=$IFS; IFS='
'; set -- $job; IFS=$oldifs
[ "$#" = 9 ] && [ "$1" = vilox-install-v1 ] && [ "$2" = "$nonce" ] && [ "$9" = "$script_hash" ] || fail SOURCE_JOB_INVALID
base_hash=$3; artifact_hash=$4; artifact_size=$5; operation=$6; app=$7; deadline=$8
hex "$base_hash"; hex "$artifact_hash"
case "$artifact_size:$deadline" in *[!0-9:]*) fail SOURCE_JOB_INVALID;; esac
case "$app" in ''|*[!A-Za-z0-9_.-]*) fail SOURCE_APP_INVALID;; esac
case "$operation" in install|reinstall) ;; *) fail SOURCE_OPERATION_INVALID;; esac
check_prepared() { [ "$(small "$root/prepared")" = "$(printf 'prepared-v1\n%s\n%s\n%s\n' "$nonce" "$job_hash" "$metadata")" ] || fail SOURCE_PREPARED_CHANGED; }
ready_hash=''
read_ready() { ready_text=$(small "$root/ready") || fail SOURCE_NOT_READY; ready_hash=$(source_digest "$root/ready"); }
state() {
  verify_root
  if [ ! -e "$root/claim" ] && [ ! -L "$root/claim" ]; then printf 'unclaimed\n'; return; fi
  ci=$(dir_identity "$root/claim")
  if [ -f "$root/claim/retired" ]; then
    [ "$(small "$root/claim/retired")" = "$(printf 'retired-v1\n%s\n%s\n%s\n%s\n' "$nonce" "$base_hash" "$metadata" "$ci")" ] || fail SOURCE_RETIREMENT_CHANGED
    printf 'retire\n'; return
  fi
  if [ ! -f "$root/claim/owner" ] || [ ! -f "$root/claim/decision" ]; then printf 'unknown_claim\n'; return; fi
  owner=$(small "$root/claim/owner"); oldifs=$IFS; IFS='
'; set -- $owner; IFS=$oldifs
  [ "$#" = 8 ] || fail SOURCE_CLAIM_INVALID
  selected=$3; token=$4; claimant=$5
  case "$selected" in dispatch) [ "$token" = "$ready_hash" ] && [ -n "$ready_hash" ] || fail SOURCE_DISPATCH_BINDING_CHANGED;; retire) [ "$token" = "$job_hash" ] || fail SOURCE_RETIRE_BINDING_CHANGED;; *) fail SOURCE_CLAIM_INVALID;; esac
  case "$claimant" in ''|*[!0-9]*) fail SOURCE_CLAIM_INVALID;; esac
  [ "$owner" = "$(printf 'owner-v1\n%s\n%s\n%s\n%s\n%s\n%s\n%s\n' "$nonce" "$selected" "$token" "$claimant" "$job_hash" "$metadata" "$ci")" ] || fail SOURCE_CLAIM_CHANGED
  [ "$(small "$root/claim/decision")" = "$(printf 'decision-v1\n%s\n%s\n%s\n%s\n%s\n' "$nonce" "$selected" "$token" "$(source_digest "$root/claim/owner")" "$ci")" ] || fail SOURCE_DECISION_CHANGED
  printf '%s\n' "$selected"
}
phase_kind() {
  case "$operation:$1" in
    install:0|reinstall:1) printf 'install\n' ;;
    reinstall:0) printf 'uninstall\n' ;;
    *) fail SOURCE_COMMAND_PHASE_INVALID ;;
  esac
}
valid_not_dispatched_reason() {
  case "$1" in
    deadline_elapsed_before_dispatch|source_preflight_failed) ;;
    *) fail SOURCE_COMMAND_NOT_DISPATCHED_REASON_INVALID ;;
  esac
}
record_not_dispatched() {
  number=$1; kind=$2; reason=$3
  valid_not_dispatched_reason "$reason"
  expected_kind=$(phase_kind "$number")
  [ "$kind" = "$expected_kind" ] || fail SOURCE_COMMAND_PHASE_INVALID
  intent_path="$root/phase$number.intent"
  intent=$(small "$intent_path")
  [ "$intent" = "$(printf 'intent-v1\n%s\n%s\n%s\n%s\n%s' "$nonce" "$ready_hash" "$decision_hash" "$number" "$kind")" ] || fail SOURCE_COMMAND_INTENT_INVALID
  intent_hash=$(source_digest "$intent_path")
  at=$(tb date +%s)
  case "$at" in ''|*[!0-9]*) fail SOURCE_COMMAND_TIME_INVALID;; esac
  printf 'not-dispatched-v1\n%s\n%s\n%s\n%s\n%s\n%s\n' "$nonce" "$intent_hash" "$number" "$kind" "$reason" "$at" > "$root/phase$number.not-dispatched.tmp"
  publish "$root" "phase$number.not-dispatched" "$metadata"
  printf 'not-dispatched-v1\n%s\n%s\n' "$nonce" "$intent_hash"
}
read_not_dispatched() {
  number=$1; kind=$2
  record=$(small "$root/phase$number.not-dispatched")
  oldifs=$IFS; IFS='
'; set -- $record; IFS=$oldifs
  [ "$#" = 7 ] && [ "$1" = not-dispatched-v1 ] && [ "$2" = "$nonce" ] && [ "$3" = "$(source_digest "$root/phase$number.intent")" ] && [ "$4" = "$number" ] && [ "$5" = "$kind" ] || fail SOURCE_COMMAND_NOT_DISPATCHED_INVALID
  valid_not_dispatched_reason "$6"
  case "$7" in ''|*[!0-9]*) fail SOURCE_COMMAND_TIME_INVALID;; esac
  phase_reason=$6
  phase_state=not_dispatched
  code=-1
}
phase() {
  number=$1; kind=$2
  expected_kind=$(phase_kind "$number")
  [ "$kind" = "$expected_kind" ] || fail SOURCE_COMMAND_PHASE_INVALID
  printf 'intent-v1\n%s\n%s\n%s\n%s\n%s\n' "$nonce" "$ready_hash" "$decision_hash" "$number" "$kind" > "$root/phase$number.intent.tmp"
  publish "$root" "phase$number.intent" "$metadata"
  # The original HDC install command owns the system transaction. This source
  # reserves it once, then records its unmodified captured result. Never run bm
  # with file-redirection: some platform builds quick_exit before flushing it.
  phase_state=captured
  phase_reason=''
  result_deadline=$((deadline+3))
  while :; do
    if [ -f "$root/phase$number.not-dispatched" ]; then
      read_not_dispatched "$number" "$kind"
      return
    fi
    if [ -f "$root/phase$number.capture" ]; then
      break
    fi
    now=$(tb date +%s)
    if [ "$now" -ge "$deadline" ]; then
      if tb mkdir -m 700 "$root/phase$number.command-owner" 2>/dev/null; then
        tb fsync "$root"
        record_not_dispatched "$number" "$kind" deadline_elapsed_before_dispatch >/dev/null
        read_not_dispatched "$number" "$kind"
        return
      fi
      # A host or this worker already owns the one-command gate. Wait only for
      # that owner's bounded result-publication grace; never take over its work.
      [ "$now" -lt "$result_deadline" ] || fail SOURCE_COMMAND_RESULT_UNAVAILABLE
    fi
    tb sleep 0.05
  done
  capture=$(small "$root/phase$number.capture")
  oldifs=$IFS; IFS='
'; set -- $capture; IFS=$oldifs
  [ "$#" = 6 ] && [ "$1" = capture-v1 ] && [ "$2" = "$nonce" ] && [ "$3" = "$(source_digest "$root/phase$number.intent")" ] || fail SOURCE_COMMAND_CAPTURE_INVALID
  code=$4; case "$code" in ''|*[!0-9]*) fail SOURCE_COMMAND_EXIT_INVALID;; esac
  [ "$code" -le 255 ] && [ "$5" = "$(source_digest "$root/phase$number.stdout.tmp")" ] && [ "$6" = "$(source_digest "$root/phase$number.stderr.tmp")" ] || fail SOURCE_COMMAND_CAPTURE_CHANGED
  publish "$root" "phase$number.stdout" "$metadata"
  publish "$root" "phase$number.stderr" "$metadata"
  printf 'result-v1\n%s\n%s\n%s\n%s\n%s\n%s\n' "$nonce" "$(source_digest "$root/phase$number.intent")" "$code" "$(source_digest "$root/phase$number.stdout")" "$(source_digest "$root/phase$number.stderr")" "$kind" > "$root/phase$number.result.tmp"
  publish "$root" "phase$number.result" "$metadata"
  phase_state=captured
}
case "$mode" in
prepare)
  tb mkdir -m 700 "$root/prepare-owner" || fail SOURCE_PREPARE_ALREADY_CLAIMED
  tb fsync "$root"
  [ -f "$root/artifact.hap" ] && [ ! -L "$root/artifact.hap" ] && [ "$(source_digest "$root/artifact.hap")" = "$artifact_hash" ] && [ "$(tb wc -c < "$root/artifact.hap")" = "$artifact_size" ] || fail SOURCE_ARTIFACT_CHANGED
  tb fsync "$root/artifact.hap" "$root/job" "$root/source.sh" "$root"
  printf 'prepared-v1\n%s\n%s\n%s\n' "$nonce" "$job_hash" "$metadata" > "$root/prepared.tmp"
  publish "$root" prepared "$metadata"
  ;;
start)
  check_prepared
  tb mkdir -m 700 "$root/launch-owner" || fail SOURCE_LAUNCH_ALREADY_CLAIMED
  tb fsync "$root"
  remaining=$((deadline-$(tb date +%s)))
  [ "$remaining" -gt 0 ] && [ "$remaining" -le 600 ] || fail SOURCE_DEADLINE_INVALID
  /bin/toybox nohup /bin/setsid /bin/toybox timeout -k 2 -s TERM "$((remaining+3))" /bin/sh "$root/source.sh" worker "$root" "$nonce" "$script_hash" "$job_hash" </dev/null > "$root/launcher.stdout" 2> "$root/launcher.stderr" &
  ;;
worker)
  check_prepared
  tb mkdir -m 700 "$root/worker-owner" || fail SOURCE_WORKER_ALREADY_CLAIMED
  tb fsync "$root"
  wi=$(dir_identity "$root/worker-owner")
  raw=$(tb cat "/proc/$$/stat"); case "$raw" in "$$ ("*) ;; *) fail SOURCE_PID_UNCONFIRMED;; esac
  rest=${raw##*) }; set -- $rest; [ "$#" -ge 20 ] || fail SOURCE_BIRTH_UNCONFIRMED; birth=${20}
  printf 'ready-v1\n%s\n%s\n%s\n%s\n%s\n%s\n%s\n' "$nonce" "$job_hash" "$$" "$birth" "$uid" "$metadata" "$wi" > "$root/ready.tmp"
  publish "$root" ready "$metadata"
  read_ready
  selected=unclaimed
  while [ "$(tb date +%s)" -lt "$deadline" ]; do selected=$(state); case "$selected" in dispatch|retire) break;; esac; tb sleep 1; done
  # Expiry uses the same exclusive decision gate; a missing claimant is not a
  # retirement proof, and a claim-only crash is never taken over.
  if [ "$selected" = unclaimed ]; then
    /bin/sh "$root/source.sh" claim "$root" "$nonce" "$script_hash" "$job_hash" retire || :
    selected=$(state)
  fi
  phases=0; decision_hash=none
  case "$selected" in dispatch|retire)
    if [ -f "$root/claim/retired" ]; then tb fsync "$root/claim/retired" "$root/claim" "$root"; decision_hash=$(source_digest "$root/claim/retired")
    else tb fsync "$root/claim/owner" "$root/claim/decision" "$root/claim" "$root"; decision_hash=$(source_digest "$root/claim/decision"); fi;; esac
  if [ "$selected" = dispatch ]; then
    [ "$(source_digest "$root/artifact.hap")" = "$artifact_hash" ] || fail SOURCE_ARTIFACT_CHANGED
    if [ "$operation" = reinstall ]; then
      phase 0 uninstall; phases=1
      # Exact durable uninstall success is required before the second effect.
      if [ "$code" = 0 ] && [ ! -s "$root/phase0.stderr" ] && [ -f "$root/phase0.accepted" ] && [ "$(small "$root/phase0.accepted")" = "$(source_digest "$root/phase0.stdout")" ]; then phase 1 install; phases=2; fi
    else phase 0 install; phases=1; fi
  fi
  printf 'done-v1\n%s\n%s\n%s\n%s\n%s\n%s\n' "$nonce" "$ready_hash" "$selected" "$decision_hash" "$phases" "$(tb date +%s)" > "$root/done.tmp"
  publish "$root" done "$metadata"
  ;;
claim)
  case "$choice" in dispatch) [ "$(tb date +%s)" -lt "$deadline" ] || fail SOURCE_DEADLINE_ELAPSED; check_prepared; read_ready; [ "$ready_hash" = "$expected_ready" ] || fail SOURCE_READY_CHANGED; token=$ready_hash;; retire) token=$job_hash; if [ -f "$root/ready" ]; then read_ready; fi;; *) fail SOURCE_CHOICE_INVALID;; esac
  if ! tb mkdir -m 700 "$root/claim"; then selected=$(state); printf 'existing %s\n' "$selected"; exit 10; fi
  ci=$(dir_identity "$root/claim"); tb fsync "$root"
  printf 'owner-v1\n%s\n%s\n%s\n%s\n%s\n%s\n%s\n' "$nonce" "$choice" "$token" "$$" "$job_hash" "$metadata" "$ci" > "$root/claim/owner.tmp"
  publish "$root/claim" owner "$ci"
  printf 'decision-v1\n%s\n%s\n%s\n%s\n%s\n' "$nonce" "$choice" "$token" "$(source_digest "$root/claim/owner")" "$ci" > "$root/claim/decision.tmp"
  publish "$root/claim" decision "$ci"
  [ "$(state)" = "$choice" ] || fail SOURCE_DECISION_UNCONFIRMED
  ;;
command-ready)
  case "$choice" in 0|1) ;; *) fail SOURCE_COMMAND_PHASE_INVALID;; esac
  read_ready; [ "$(state)" = dispatch ] || fail SOURCE_COMMAND_NOT_DISPATCHED
  if [ ! -f "$root/phase$choice.intent" ]; then printf 'waiting\n'; exit 0; fi
  printf 'command-v1\n%s\n%s\n' "$nonce" "$(source_digest "$root/phase$choice.intent")"
  ;;
reserve-command)
  case "$choice" in 0|1) ;; *) fail SOURCE_COMMAND_PHASE_INVALID;; esac
  read_ready; [ "$(state)" = dispatch ] || fail SOURCE_COMMAND_NOT_DISPATCHED
  if [ ! -f "$root/phase$choice.intent" ]; then printf 'waiting\n'; exit 0; fi
  [ "$(tb date +%s)" -lt "$deadline" ] || fail SOURCE_DEADLINE_ELAPSED
  tb mkdir -m 700 "$root/phase$choice.command-owner" || fail SOURCE_COMMAND_ALREADY_RESERVED
  tb fsync "$root"
  printf 'command-v1\n%s\n%s\n' "$nonce" "$(source_digest "$root/phase$choice.intent")"
  ;;
skip-command)
  case "$choice" in 0|1) ;; *) fail SOURCE_COMMAND_PHASE_INVALID;; esac
  reason=$expected_ready
  valid_not_dispatched_reason "$reason"
  read_ready; [ "$(state)" = dispatch ] || fail SOURCE_COMMAND_NOT_DISPATCHED
  expected_kind=$(phase_kind "$choice")
  [ -f "$root/claim/decision" ] || fail SOURCE_COMMAND_DECISION_MISSING
  decision_hash=$(source_digest "$root/claim/decision")
  intent=$(small "$root/phase$choice.intent")
  [ "$intent" = "$(printf 'intent-v1\n%s\n%s\n%s\n%s\n%s' "$nonce" "$ready_hash" "$decision_hash" "$choice" "$expected_kind")" ] || fail SOURCE_COMMAND_INTENT_INVALID
  tb mkdir -m 700 "$root/phase$choice.command-owner" || fail SOURCE_COMMAND_ALREADY_RESERVED
  tb fsync "$root"
  record_not_dispatched "$choice" "$expected_kind" "$reason"
  ;;
complete-command)
  case "$choice" in 0|1) ;; *) fail SOURCE_COMMAND_PHASE_INVALID;; esac
  [ -d "$root/phase$choice.command-owner" ] && [ ! -L "$root/phase$choice.command-owner" ] || fail SOURCE_COMMAND_OWNER_MISSING
  # Files were transferred under this exact owned root by the original command
  # recorder. Publication is no-clobber, and the worker checks each digest.
  publish "$root" "phase$choice.capture" "$metadata"
  ;;
inspect)
  for name in job prepared ready claim/owner claim/decision claim/retired phase0.intent phase0.not-dispatched phase0.result phase0.stdout phase0.stderr phase1.intent phase1.not-dispatched phase1.result phase1.stdout phase1.stderr done; do
    if [ -f "$root/$name" ] && [ ! -L "$root/$name" ]; then
      size=$(tb wc -c < "$root/$name"); [ "$size" -le 1048576 ] || fail SOURCE_CAPTURE_BUDGET
      printf 'record %s %s %s\n' "$name" "$size" "$(source_digest "$root/$name")"
      tb od -An -tx1 -v "$root/$name"; printf 'end\n'
    elif [ ! -e "$root/$name" ] && [ ! -L "$root/$name" ]; then printf 'missing %s\n' "$name"
    else fail SOURCE_RECORD_INVALID; fi
  done
  ;;
*) fail SOURCE_MODE_INVALID;;
esac
