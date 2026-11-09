#!/system/bin/sh
# The executor records admission before starting this command and persists the
# result after its final marker. A lost stream is queried, never run again.
exec 2>&1
set -eu
sequence=$1
mode=$2
shift 2
case "$sequence" in ''|*[!0-9]*) exit 64;; esac
case "$mode" in launch|resume|terminate) ;; *) exit 64;; esac
[ "$#" -gt 0 ] || exit 64
first=1
# The for-list is expanded before set -- rebuilds argv. Values stay literal;
# Runtime.exec(String) never has to interpret shell quoting or whitespace.
for encoded in "$@"; do
  case "$encoded" in x*) ;; *) exit 64;; esac
  value=$(printf '%s' "${encoded#x}" | base64 -d && printf .) || exit 64
  value=${value%.}
  if [ "$first" = 1 ]; then set --; first=0; fi
  set -- "$@" "$value"
done
case "$mode:$1:$2" in launch:am:start|resume:am:start|terminate:am:force-stop) ;; *) exit 64;; esac
if "$@" 2>&1; then result=0; else result=$?; fi
printf '\n__VILOX_APP_RESULT__%s:%s:%s\n' "$sequence" "$mode" "$result"
