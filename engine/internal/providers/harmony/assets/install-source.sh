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
hash() { hs=$(tb sha256sum "$1") || fail SOURCE_HASH_UNAVAILABLE; printf '%s\n' "${hs%% *}"; }
[ -f "$root/source.sh" ] && [ ! -L "$root/source.sh" ] && [ "$(hash "$root/source.sh")" = "$script_hash" ] || fail SOURCE_SCRIPT_CHANGED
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
  ph=$(hash "$pd/$pn.tmp")
  tb mv -n -T "$pd/$pn.tmp" "$pd/$pn"
  [ ! -e "$pd/$pn.tmp" ] && [ ! -L "$pd/$pn" ] && [ "$(hash "$pd/$pn")" = "$ph" ] || fail SOURCE_PUBLISH_UNCONFIRMED
  [ "$(dir_identity "$pd")" = "$pi" ] || fail SOURCE_PUBLISH_OWNER_CHANGED
  tb fsync "$pd/$pn" "$pd" "$root"
}
job=$(small "$root/job")
[ "$(hash "$root/job")" = "$job_hash" ] || fail SOURCE_JOB_CHANGED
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
read_ready() { ready_text=$(small "$root/ready") || fail SOURCE_NOT_READY; ready_hash=$(hash "$root/ready"); }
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
  [ "$(small "$root/claim/decision")" = "$(printf 'decision-v1\n%s\n%s\n%s\n%s\n%s\n' "$nonce" "$selected" "$token" "$(hash "$root/claim/owner")" "$ci")" ] || fail SOURCE_DECISION_CHANGED
  printf '%s\n' "$selected"
}
phase() {
  number=$1; kind=$2
  now=$(tb date +%s)
  [ "$now" -lt "$deadline" ] || fail SOURCE_DEADLINE_ELAPSED
  printf 'intent-v1\n%s\n%s\n%s\n%s\n%s\n' "$nonce" "$ready_hash" "$decision_hash" "$number" "$kind" > "$root/phase$number.intent.tmp"
  publish "$root" "phase$number.intent" "$metadata"
  # bm owns the actual service transaction. Its timeout or a killed shell is
  # unknown; only captured original terminal records can settle the effect.
  code=0
  if [ "$kind" = install ]; then
    bm install -r -p "$root/artifact.hap" > "$root/phase$number.stdout.tmp" 2> "$root/phase$number.stderr.tmp" || code=$?
  else
    bm uninstall -n "$app" > "$root/phase$number.stdout.tmp" 2> "$root/phase$number.stderr.tmp" || code=$?
  fi
  publish "$root" "phase$number.stdout" "$metadata"
  publish "$root" "phase$number.stderr" "$metadata"
  printf 'result-v1\n%s\n%s\n%s\n%s\n%s\n%s\n' "$nonce" "$(hash "$root/phase$number.intent")" "$code" "$(hash "$root/phase$number.stdout")" "$(hash "$root/phase$number.stderr")" "$kind" > "$root/phase$number.result.tmp"
  publish "$root" "phase$number.result" "$metadata"
}
case "$mode" in
prepare)
  tb mkdir -m 700 "$root/prepare-owner" || fail SOURCE_PREPARE_ALREADY_CLAIMED
  tb fsync "$root"
  [ -f "$root/artifact.hap" ] && [ ! -L "$root/artifact.hap" ] && [ "$(hash "$root/artifact.hap")" = "$artifact_hash" ] && [ "$(tb wc -c < "$root/artifact.hap")" = "$artifact_size" ] || fail SOURCE_ARTIFACT_CHANGED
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
    if [ -f "$root/claim/retired" ]; then tb fsync "$root/claim/retired" "$root/claim" "$root"; decision_hash=$(hash "$root/claim/retired")
    else tb fsync "$root/claim/owner" "$root/claim/decision" "$root/claim" "$root"; decision_hash=$(hash "$root/claim/decision"); fi;; esac
  if [ "$selected" = dispatch ]; then
    [ "$(hash "$root/artifact.hap")" = "$artifact_hash" ] || fail SOURCE_ARTIFACT_CHANGED
    if [ "$operation" = reinstall ]; then
      phase 0 uninstall; phases=1
      # Exact durable uninstall success is required before the second effect.
      expected=$(printf 'uninstall bundle successfully.\n' | tb sha256sum); expected=${expected%% *}
      if [ "$code" = 0 ] && [ ! -s "$root/phase0.stderr" ] && [ "$(hash "$root/phase0.stdout")" = "$expected" ]; then phase 1 install; phases=2; fi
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
  printf 'decision-v1\n%s\n%s\n%s\n%s\n%s\n' "$nonce" "$choice" "$token" "$(hash "$root/claim/owner")" "$ci" > "$root/claim/decision.tmp"
  publish "$root/claim" decision "$ci"
  [ "$(state)" = "$choice" ] || fail SOURCE_DECISION_UNCONFIRMED
  ;;
inspect)
  for name in job prepared ready claim/owner claim/decision claim/retired phase0.intent phase0.result phase0.stdout phase0.stderr phase1.intent phase1.result phase1.stdout phase1.stderr done; do
    if [ -f "$root/$name" ] && [ ! -L "$root/$name" ]; then
      size=$(tb wc -c < "$root/$name"); [ "$size" -le 1048576 ] || fail SOURCE_CAPTURE_BUDGET
      printf 'record %s %s %s\n' "$name" "$size" "$(hash "$root/$name")"
      tb od -An -tx1 -v "$root/$name"; printf 'end\n'
    elif [ ! -e "$root/$name" ] && [ ! -L "$root/$name" ]; then printf 'missing %s\n' "$name"
    else fail SOURCE_RECORD_INVALID; fi
  done
  ;;
*) fail SOURCE_MODE_INVALID;;
esac
