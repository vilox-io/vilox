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
RELEASE_PUBLIC_KEY='+2bGwBmJeSPWDor2SuIfO+Rc4fcGHVG+ShNNXBWc6Rc='

log() { printf '%s\n' "==> $*"; }
die() { printf '%s\n' "vilox: $*" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || die "Missing required command: $1"; }
fetch() { curl -fsSL --proto '=https' --proto-redir '=https' "$@"; }

os="$(uname -s)"
arch="$(uname -m)"
case "$os/$arch" in
  Darwin/arm64) platform=darwin-arm64 ;;
  *) die "No Vilox release for $os/$arch. See https://github.com/$REPO#install-from-source" ;;
esac

need curl
need tar
need shasum
need openssl
openssl pkeyutl -help 2>&1 | grep -q -- '-rawin' ||
  die "Ed25519 verification requires OpenSSL 3 or newer on PATH. See https://github.com/$REPO/blob/main/packaging/upgrade.md"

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
stage="$(mktemp -d "${TMPDIR:-/tmp}/vilox-install.XXXXXXXX")"
trap 'find "$stage" -depth -delete' EXIT
trap 'exit 1' HUP INT TERM

log "Verifying the release signature for Vilox $version"
fetch "$base/SHA256SUMS" -o "$stage/SHA256SUMS"
fetch "$base/SHA256SUMS.sig" -o "$stage/SHA256SUMS.sig"

# The fixed base64 prefix encodes the Ed25519 SubjectPublicKeyInfo header.
printf '%s\n' '-----BEGIN PUBLIC KEY-----' \
  "MCowBQYDK2VwAyEA$RELEASE_PUBLIC_KEY" '-----END PUBLIC KEY-----' > "$stage/release.pem"
{ printf 'vilox release %s\n' "$version"; cat "$stage/SHA256SUMS"; } > "$stage/message"
openssl pkeyutl -verify -pubin -inkey "$stage/release.pem" -rawin -in "$stage/message" \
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

log "Installing the Vilox runtime"
install_log="$stage/install.log"
if ! "$cli" engine install --runtime "$payload" >"$install_log" 2>&1; then
  cat "$install_log" >&2
  if grep -q 'RUNTIME_SIGNING_IDENTITY_CHANGED' "$install_log"; then
    runtime_root="${VILOX_RUNTIME_ROOT:-$HOME/Library/Application Support/dev.vilox.runtime}"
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
mkdir -p "$BIN_DIR"
install -m 0755 "$cli" "$BIN_DIR/vilox"

printf '\n'
log "Vilox $version installed at $BIN_DIR/vilox"
case ":$PATH:" in
  *":$BIN_DIR:"*) ;;
  *) printf 'Add the CLI to your PATH: export PATH="%s:$PATH"\n' "$BIN_DIR" ;;
esac
log "Run 'vilox web open' to open Studio or 'vilox update' to update the runtime."
