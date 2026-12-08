#!/usr/bin/env bash
set -euo pipefail

# AIS Companion ST 服务端插件一键安装脚本（Termux / Linux / macOS）
# 可选环境变量: ST_DIR（指定酒馆目录）、GH_PROXY（GitHub 镜像前缀）、LOCAL_ZIP（离线包路径）

if [ -d "/data/data/com.termux/files/usr/bin" ]; then
  export PREFIX="${PREFIX:-/data/data/com.termux/files/usr}"
  export HOME="${HOME:-/data/data/com.termux/files/home}"
  export TMPDIR="${TMPDIR:-$PREFIX/tmp}"
  mkdir -p "$TMPDIR" 2>/dev/null || true
  case ":$PATH:" in *":$PREFIX/bin:"*) ;; *) export PATH="$PREFIX/bin:$PATH" ;; esac
fi

VERSION="${AIS_VERSION:-1.1.0}"
REPO="wthora597-creator/ais-companion"
BASE_URL="${GH_PROXY:+${GH_PROXY%/}/}https://github.com/${REPO}/releases/download/v${VERSION}"
TMP_DIR=""
trap '[ -n "$TMP_DIR" ] && rm -rf "$TMP_DIR"' EXIT

die() { printf '[ais-install] 错误: %s\n' "$*" >&2; exit 1; }
is_st() {
  [ -f "$1/package.json" ] && { [ -f "$1/server.js" ] || [ -f "$1/start.sh" ]; } &&
    grep -qi '"name"[[:space:]]*:[[:space:]]*"sillytavern"' "$1/package.json" 2>/dev/null
}

# 1. 查找 SillyTavern 目录
ST_DIR="${ST_DIR:-}"
if [ -n "$ST_DIR" ]; then
  is_st "$ST_DIR" || die "无效的 SillyTavern 目录: $ST_DIR"
else
  for d in "$PWD" "$HOME/SillyTavern" "$HOME/sillytavern" "$HOME/ST" "$HOME/SillyTavern-release" "$HOME/SillyTavern-staging"; do
    if is_st "$d"; then ST_DIR="$d"; break; fi
  done
  if [ -z "$ST_DIR" ] && [ -d "$HOME" ]; then
    while IFS= read -r pkg; do
      d="$(dirname "$pkg")"
      if is_st "$d"; then ST_DIR="$d"; break; fi
    done < <(find "$HOME" -maxdepth 3 \( -name node_modules -o -name .git -o -name storage -o -name .cache \) -prune -o -type f -name package.json -print 2>/dev/null || true)
  fi
  [ -n "$ST_DIR" ] || die "未找到酒馆目录，请用 ST_DIR=\"\$HOME/SillyTavern\" 重新运行"
fi
echo "[ais-install] 酒馆目录: $ST_DIR"
case "$ST_DIR" in /sdcard*|/storage/emulated*) echo "[ais-install] 警告: 外部存储通常为 noexec，原生引擎可能无法运行，建议放 \$HOME 下" >&2 ;; esac

# 2. 下载并校验安装包
TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/ais-install.XXXXXX")"
ZIP_PATH="${LOCAL_ZIP:-}"
if [ -z "$ZIP_PATH" ]; then
  ARCH="$(uname -m 2>/dev/null || true)"
  if { [ -n "${TERMUX_VERSION:-}" ] || [ -d "/data/data/com.termux/files/usr" ]; } && { [ "$ARCH" = "aarch64" ] || [ "$ARCH" = "arm64" ]; }; then
    ASSET="ais-companion-st-server-plugin-android-arm64-${VERSION}.zip"
  else
    ASSET="ais-companion-st-server-plugin-${VERSION}.zip"
  fi
  ZIP_PATH="${TMP_DIR}/${ASSET}"
  echo "[ais-install] 正在下载 ${ASSET} ..."
  curl -fSL --retry 3 -o "$ZIP_PATH" "${BASE_URL}/${ASSET}"
  curl -fsSL --retry 3 -o "${TMP_DIR}/SHA256SUMS" "${BASE_URL}/SHA256SUMS-${VERSION}"
  EXPECTED="$(tr -d '\r' < "${TMP_DIR}/SHA256SUMS" | awk -v f="$ASSET" '$2==f || $2=="*"f {print tolower($1); exit}')"
  if command -v sha256sum >/dev/null 2>&1; then
    ACTUAL="$(sha256sum "$ZIP_PATH" | awk '{print tolower($1)}')"
  elif command -v shasum >/dev/null 2>&1; then
    ACTUAL="$(shasum -a 256 "$ZIP_PATH" | awk '{print tolower($1)}')"
  else
    die "缺少 sha256sum / shasum，无法校验安装包"
  fi
  [ -n "$EXPECTED" ] && [ "$ACTUAL" = "$EXPECTED" ] || die "SHA-256 校验失败（期望 ${EXPECTED:-未知}，实际 ${ACTUAL:-空}）"
else
  [ -f "$ZIP_PATH" ] || die "找不到本地文件: $ZIP_PATH"
fi

# 3. 解压安装（覆盖升级时保留 .data/ 加密凭据）
STAGE="${TMP_DIR}/extract"
mkdir -p "$STAGE" "${ST_DIR}/plugins"
if command -v unzip >/dev/null 2>&1; then
  unzip -qo "$ZIP_PATH" -d "$STAGE"
elif command -v python3 >/dev/null 2>&1; then
  python3 -c 'import sys,zipfile; zipfile.ZipFile(sys.argv[1]).extractall(sys.argv[2])' "$ZIP_PATH" "$STAGE"
elif command -v pkg >/dev/null 2>&1; then
  pkg install -y unzip >/dev/null && unzip -qo "$ZIP_PATH" -d "$STAGE"
else
  die "缺少 unzip，请先安装后再试"
fi

SRC="${STAGE}/ais-companion"
[ -f "${SRC}/index.mjs" ] || SRC="$STAGE"
[ -f "${SRC}/index.mjs" ] || die "安装包结构异常，未找到 index.mjs"

TARGET="${ST_DIR}/plugins/ais-companion"
if [ -d "${TARGET}/.data" ]; then cp -a "${TARGET}/.data" "${TMP_DIR}/data-bak"; fi
rm -rf "$TARGET"
mv "$SRC" "$TARGET"
if [ -d "${TMP_DIR}/data-bak" ]; then rm -rf "${TARGET}/.data" && mv "${TMP_DIR}/data-bak" "${TARGET}/.data"; fi
if [ -d "${TARGET}/bin" ]; then chmod 755 "${TARGET}/bin"/* 2>/dev/null || true; fi

# 4. 在 config.yaml 中开启 enableServerPlugins: true
CFG="${ST_DIR}/config.yaml"
if [ ! -f "$CFG" ]; then
  if [ -f "${ST_DIR}/default/config.yaml" ]; then cp "${ST_DIR}/default/config.yaml" "$CFG"; else : > "$CFG"; fi
fi
if ! grep -Eq '^[[:space:]]*enableServerPlugins[[:space:]]*:[[:space:]]*true([[:space:]]*(#.*)?)?$' "$CFG"; then
  cp "$CFG" "${CFG}.ais-bak-$(date +%Y%m%d%H%M%S)"
  awk '
    /^[[:space:]]*#?[[:space:]]*enableServerPlugins[[:space:]]*:/ && !done { print "enableServerPlugins: true"; done=1; next }
    { print }
    END { if (!done) print "enableServerPlugins: true" }
  ' "$CFG" > "${TMP_DIR}/config.yaml" && mv "${TMP_DIR}/config.yaml" "$CFG"
  echo "[ais-install] 已开启 config.yaml -> enableServerPlugins: true"
fi

echo "[ais-install] 安装完成！请重启 Termux / 酒馆，然后访问 http://127.0.0.1:8000/api/plugins/ais-companion/ui"
