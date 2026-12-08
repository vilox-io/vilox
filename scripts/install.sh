#!/bin/sh
# vilox 一键安装 — https://github.com/vilox-io/vilox
#
#   curl -fsSL https://raw.githubusercontent.com/vilox-io/vilox/main/scripts/install.sh | sh
#
# 本脚本只做首次 bootstrap:
#   1. 下载已签名的 release 归档并用 SHA256SUMS 校验
#   2. 调 `vilox update --runtime` 把 payload 发布进 vilox 自己的 runtime registry
#      (vilox 负责 manifest 校验、active.json 原子翻转、签名一致性,非本脚本)
#   3. 把自包含的 bin/vilox 放到 PATH——它内部读 registry active.json 定位当前 runtime
# 之后的版本升级由 `vilox update` 全权接管,本脚本不维护任何版本切换逻辑。
set -eu

REPO="vilox-io/vilox"
BIN_DIR="${VILOX_BIN:-$HOME/.local/bin}"

log()  { printf '%s\n' "==> $*"; }
warn() { printf '%s\n' "vilox: $*" >&2; }
die()  { printf '%s\n' "vilox: $*" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || die "缺少依赖: $1"; }
need curl; need tar; need shasum

# --- 平台探测(当前发布 darwin-arm64) ---
OS="$(uname -s)"; ARCH="$(uname -m)"
[ "$OS" = "Darwin" ] || die "当前仅支持 macOS(检测到: $OS)。其它平台请从源码构建: https://github.com/$REPO#install-from-source"
case "$ARCH" in
  arm64) PLATFORM="darwin-arm64" ;;
  *) die "当前仅发布 Apple silicon (arm64)。Intel Mac 请从源码构建: https://github.com/$REPO#install-from-source" ;;
esac

# --- 解析版本 ---
if [ -n "${VILOX_VERSION:-}" ]; then
  VERSION="$VILOX_VERSION"; TAG="v$VERSION"
else
  log "查询最新版本…"
  TAG="$(curl -fsSL -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest" | sed 's/.*\///')" \
    || die "无法获取最新版本,检查网络"
  VERSION="${TAG#v}"
fi
[ -n "$VERSION" ] || die "版本解析失败"
log "安装 vilox $VERSION ($PLATFORM)"

ARCHIVE="vilox-$VERSION-$PLATFORM.tar.gz"
BASE="https://github.com/$REPO/releases/download/$TAG"
TMP="$(mktemp -d)"; trap 'rm -rf "$TMP"' EXIT

# --- 下载 + SHA256 校验(用官方 SHA256SUMS 标准校验) ---
log "下载 $ARCHIVE"
curl -fsSL "$BASE/$ARCHIVE" -o "$TMP/$ARCHIVE" || die "下载失败(该版本可能无 $PLATFORM 产物): $BASE/$ARCHIVE"
curl -fsSL "$BASE/SHA256SUMS" -o "$TMP/SHA256SUMS" || die "下载 SHA256SUMS 失败,无法校验,中止"
grep -F "$ARCHIVE" "$TMP/SHA256SUMS" > "$TMP/check.sum" || die "SHA256SUMS 中未找到 $ARCHIVE"
( cd "$TMP" && shasum -a 256 -c check.sum >/dev/null 2>&1 ) || die "SHA256 校验失败,归档可能被篡改,不要安装"
log "SHA256 校验通过"

# --- 解压 ---
mkdir -p "$TMP/payload"
tar -xzf "$TMP/$ARCHIVE" -C "$TMP/payload"
VILOX_BIN="$TMP/payload/bin/vilox"
[ -x "$VILOX_BIN" ] || die "归档结构异常:缺少 bin/vilox"

# --- 交给 vilox 自己发布进 runtime registry ---
log "安装进 runtime registry"
"$VILOX_BIN" update --runtime "$TMP/payload" >/dev/null \
  || die "vilox update --runtime 安装失败"

# --- 放置自包含 CLI 到 PATH(它内部读 registry active.json,不依赖本临时目录) ---
mkdir -p "$BIN_DIR"
cp "$VILOX_BIN" "$BIN_DIR/vilox"
chmod +x "$BIN_DIR/vilox"

printf '\n'
log "vilox $VERSION 安装完成"
case ":$PATH:" in
  *":$BIN_DIR:"*) ;;
  *) warn "请将 $BIN_DIR 加入 PATH:  export PATH=\"$BIN_DIR:\$PATH\"" ;;
esac
log "下一步: vilox web open 启动 Studio;vilox update 升级"
log "HarmonyOS/iOS 真机需本地签名,见 https://github.com/$REPO/blob/main/packaging/upgrade.md"
