#!/bin/sh
# Install a signed Vilox release on Apple silicon.
#
#   curl -fsSL https://raw.githubusercontent.com/vilox-io/vilox/main/scripts/install.sh | sh
#
# The bootstrap script is the trust anchor for the first install. Its public
# key must match the key embedded in engine/internal/selfupdate/signed.go.
set -eu

REPO="vilox-io/vilox"
BIN_DIR="${VILOX_BIN:-$HOME/.local/bin}"
runtime_root="${VILOX_RUNTIME_ROOT:-$HOME/Library/Application Support/dev.vilox.runtime}"
RELEASE_PUBLIC_KEY='+2bGwBmJeSPWDor2SuIfO+Rc4fcGHVG+ShNNXBWc6Rc='

log() { printf '%s\n' "==> $*"; }
die() { printf '%s\n' "vilox: $*" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || die "Missing required command: $1"; }
fetch() { curl -fsSL --proto '=https' --proto-redir '=https' "$@"; }

# Ed25519 verification needs OpenSSL 3: the system openssl on macOS is
# LibreSSL, whose pkeyutl has no -rawin. Prefer OpenSSL on PATH, then the
# Homebrew openssl@3 installation that brew intentionally keeps off PATH.
select_openssl() {
  on_path="$(command -v openssl 2>/dev/null || true)"
  for candidate in "$on_path" /opt/homebrew/opt/openssl@3/bin/openssl /usr/local/opt/openssl@3/bin/openssl; do
    [ -n "$candidate" ] && [ -x "$candidate" ] || continue
    if "$candidate" pkeyutl -help 2>&1 | grep -q -- '-rawin'; then
      printf '%s\n' "$candidate"
      return 0
    fi
  done
  return 1
}

os="$(uname -s)"
arch="$(uname -m)"
case "$os/$arch" in
  Darwin/arm64) platform=darwin-arm64 ;;
  *) die "No Vilox release for $os/$arch. See https://github.com/$REPO#install-from-source" ;;
esac

need curl
need tar
need shasum
need /usr/bin/plutil
OPENSSL="$(select_openssl)" ||
  die "Ed25519 verification requires OpenSSL 3: install it with 'brew install openssl@3' or put OpenSSL 3 on PATH. See https://github.com/$REPO/blob/main/packaging/upgrade.md"

case "$BIN_DIR" in /*) ;; *) BIN_DIR="$PWD/$BIN_DIR" ;; esac
case "$runtime_root" in /*) ;; *) runtime_root="$PWD/$runtime_root" ;; esac
case "$BIN_DIR/" in
  "${runtime_root%/}/"*) die "Choose a VILOX_BIN directory outside the managed runtime" ;;
esac
if [ -d "$runtime_root" ]; then
  registry="$(CDPATH='' cd -P -- "$runtime_root" && pwd -P)"
  ancestor="$BIN_DIR"
  while [ ! -d "$ancestor" ]; do
    ancestor="$(dirname "$ancestor")"
  done
  destination="$(CDPATH='' cd -P -- "$ancestor" && pwd -P)"
  case "$destination/" in
    "$registry/"*) die "Choose a VILOX_BIN directory outside the managed runtime" ;;
  esac
fi

entry="$BIN_DIR/vilox"
stage="$(mktemp -d "${TMPDIR:-/tmp}/vilox-install.XXXXXXXX")"
pending=""
cleanup() {
  if [ -n "$pending" ]; then
    if [ ! -L "$entry" ] && [ "$entry" -ef "$pending" ]; then
      unlink "$entry"
    fi
    unlink "$pending"
  fi
  find "$stage" -depth -delete
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

cat >"$stage/launcher" <<'LAUNCHER'
#!/bin/sh
set -eu
invalid() {
  printf '%s\n' '{"error":{"code":"RUNTIME_INSTALLED_IDENTITY_INVALID","message":"Check the Vilox runtime directory and active.json, then run the release installer if the selected CLI is missing."}}' >&2
  exit 69
}
root="${VILOX_RUNTIME_ROOT:-$HOME/Library/Application Support/dev.vilox.runtime}"
root="$(CDPATH='' cd -L -- "$root" 2>/dev/null && pwd -L)" || invalid
active="$root/active.json"
[ ! -L "$root" ] && [ -O "$root" ] && [ "$(/usr/bin/stat -f %Lp "$root")" = 700 ] || invalid
[ ! -L "$active" ] && [ -f "$active" ] && [ -O "$active" ] && [ "$(/usr/bin/stat -f %Lp "$active")" = 600 ] || invalid
manifest="$(/usr/bin/plutil -extract manifest raw -expect string -o - "$active" 2>/dev/null)" || invalid
runtime="${manifest%/manifest.json}"
selection="${runtime##*/}"
case "$selection" in
  *[!a-zA-Z0-9.+_-]*|'') invalid ;;
  *-install_?*) ;;
  *) invalid ;;
esac
[ "$manifest" = "$root/versions/$selection/manifest.json" ] || invalid
for part in "$root/versions" "$runtime" "$manifest" "$runtime/bin" "$runtime/bin/vilox"; do
  [ ! -L "$part" ] || invalid
done
[ -f "$manifest" ] && [ -f "$runtime/bin/vilox" ] && [ -x "$runtime/bin/vilox" ] || invalid
export VILOX_RUNTIME_ROOT="$root"
exec "$runtime/bin/vilox" "$@"
LAUNCHER

same_launcher() {
  [ ! -L "$entry" ] && [ -f "$entry" ] && [ -x "$entry" ] && cmp -s "$stage/launcher" "$entry"
}
if [ -e "$entry" ] || [ -L "$entry" ]; then
  same_launcher ||
    die "$entry is occupied. For a legacy Vilox CLI, move it aside after checking its origin or choose an empty VILOX_BIN directory. See packaging/upgrade.md."
fi

if [ -n "${VILOX_VERSION:-}" ]; then
  version="$VILOX_VERSION"
else
  log "Finding the latest release"
  release_url="$(fetch -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest")" ||
    die "Could not resolve the latest Vilox release"
  case "$release_url" in
    "https://github.com/$REPO/releases/tag/v"*)
      version="${release_url#"https://github.com/$REPO/releases/tag/v"}" ;;
    *) die "Unexpected release URL: $release_url" ;;
  esac
fi

printf '%s\n' "$version" | LC_ALL=C grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$' ||
  die "Invalid release version: $version"

archive="vilox-$version-$platform.tar.gz"
base="https://github.com/$REPO/releases/download/v$version"

log "Verifying the release signature for Vilox $version"
fetch "$base/SHA256SUMS" -o "$stage/SHA256SUMS"
fetch "$base/SHA256SUMS.sig" -o "$stage/SHA256SUMS.sig"

# The fixed base64 prefix encodes the Ed25519 SubjectPublicKeyInfo header.
printf '%s\n' '-----BEGIN PUBLIC KEY-----' \
  "MCowBQYDK2VwAyEA$RELEASE_PUBLIC_KEY" '-----END PUBLIC KEY-----' > "$stage/release.pem"
{ printf 'vilox release %s\n' "$version"; cat "$stage/SHA256SUMS"; } > "$stage/message"
"$OPENSSL" pkeyutl -verify -pubin -inkey "$stage/release.pem" -rawin -in "$stage/message" \
  -sigfile "$stage/SHA256SUMS.sig" >/dev/null ||
  die "Release signature verification failed"

expected="$(awk -v name="$archive" 'NF == 2 && $2 == name { print tolower($1) }' "$stage/SHA256SUMS")"
[ -n "$expected" ] || die "The signed SHA256SUMS does not list $archive"
log "Downloading $archive"
fetch "$base/$archive" -o "$stage/$archive"
actual="$(shasum -a 256 "$stage/$archive")"
[ "${actual%% *}" = "$expected" ] || die "Archive SHA-256 verification failed"

payload="$stage/payload"
mkdir "$payload"
tar -xzf "$stage/$archive" -C "$payload"
cli="$payload/bin/vilox"
[ -x "$cli" ] || die "The release archive is missing bin/vilox"
build_id="$(/usr/bin/plutil -extract buildId raw -expect string -o - "$payload/manifest.json")" ||
  die "The release archive is missing its build ID"

mkdir -p "$BIN_DIR"
if [ ! -e "$entry" ] && [ ! -L "$entry" ]; then
  pending="$(mktemp "$BIN_DIR/.vilox.XXXXXXXX")"
  cat "$stage/launcher" >"$pending"
  chmod 0755 "$pending"
  ln -h "$pending" "$entry" || die "Cannot create $entry without replacing an existing file"
fi
same_launcher || die "CLI destination changed during installation"

log "Installing the Vilox runtime"
install_log="$stage/install.log"
if ! VILOX_RUNTIME_ROOT="$runtime_root" "$cli" engine install --runtime "$payload" >"$install_log" 2>&1; then
  cat "$install_log" >&2
  if grep -q 'RUNTIME_SIGNING_IDENTITY_CHANGED' "$install_log"; then
    backup="${runtime_root}.backup-$(date +%Y%m%d-%H%M%S)"
    printf '%s\n' \
      "The existing Vilox runtime was not replaced because its macOS code-signing identity differs." \
      "If it is an older development build, stop Vilox, then back it up and move it aside:" \
      "  mv \"$runtime_root\" \"$backup\"" \
      "Then rerun this installer. Do not remove ~/Library/Application Support/dev.vilox.studio;" \
      "it contains workspace, session, and model data. macOS privacy permissions are tied to the" \
      "code identity and must be approved again after the migration." >&2
  fi
  die "Vilox runtime installation failed"
fi
same_launcher || die "Runtime published, but the CLI destination changed during installation"
"$entry" version >"$stage/version.json" || die "Runtime published, but the launcher failed to start the CLI"
[ "$(/usr/bin/plutil -extract version raw -o - "$stage/version.json")" = "$version" ] &&
  [ "$(/usr/bin/plutil -extract runtime.buildId raw -o - "$stage/version.json")" = "$build_id" ] ||
  die "The selected CLI or runtime differs from the verified release"
if [ -n "$pending" ]; then
  unlink "$pending"
  pending=""
fi

printf '\n'
log "Vilox $version installed with the managed launcher at $entry"
case ":$PATH:" in
  *":$BIN_DIR:"*) ;;
  *) printf 'Add the CLI to your PATH: export PATH="%s:$PATH"\n' "$BIN_DIR" ;;
esac
log "Run 'vilox web open' to open Studio or 'vilox update' to update the runtime."
