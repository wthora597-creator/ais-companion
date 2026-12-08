#!/usr/bin/env bash
set -euo pipefail

resolve_path() {
    python3 -c 'import os, sys; print(os.path.realpath(sys.argv[1]))' "$1"
}

resolve_abs() {
    python3 -c 'import os, sys; print(os.path.abspath(sys.argv[1]))' "$1"
}

verify_sha256() {
    python3 - "$1" "$2" <<'PY'
import hashlib
from pathlib import Path
import sys

expected = sys.argv[1].lower()
path = Path(sys.argv[2])
h = hashlib.sha256()
with path.open("rb") as f:
    for chunk in iter(lambda: f.read(1048576), b""):
        h.update(chunk)
actual = h.hexdigest().lower()
if actual != expected:
    raise SystemExit(f"SHA-256 mismatch for {path.name}: expected {expected}, got {actual}")
print(f"{path.name}: OK ({actual})")
PY
}

repo=$(resolve_path "$(dirname "$0")/..")
go_dir=${1:?Go installation directory (GOROOT or bin directory)}
work=${2:?Working directory for downloaded libraries and build staging}
result=${3:?Output path for ais-service-darwin binary}
arch=${4:-arm64}

if [[ -x "$go_dir/bin/go" ]]; then
    go_bin=$(resolve_path "$go_dir/bin/go")
elif [[ -x "$go_dir/go" ]]; then
    go_bin=$(resolve_path "$go_dir/go")
else
    echo "Go executable not found under: $go_dir" >&2
    exit 1
fi

SPIDERMONKEY_TAG=v158.0.1-aistudio2api.2
LIBWEBP_TAG=v1.6.0-aistudio2api.1
MAG_COMMIT=3a85bded75697e23025a9ac7875b27005d7732e2

case "$arch" in
    arm64)
        target="darwin-arm64"
        expected_macho_arch="arm64"
        moz_sha="cf7ca569e9042ba9420525592bbefe738ee11f6b51a8b3b341cf4eaca14564d8"
        webp_sha="66394cee457fe48408718c2dafd34808077f446a25678d54b4c504f711e579a6"
        ;;
    amd64)
        target="darwin-amd64"
        expected_macho_arch="x86_64"
        moz_sha="12694d2f293bb49222cf46b7c5f6f2b03d736ae3e9b516f43920f0efdac4cd61"
        webp_sha="d526ba604c0d2937122587eee4d13a01edd7c6c3e7e6bfdc72ab453ab18ae89f"
        ;;
    *)
        echo "Unsupported macOS arch: $arch (expected arm64 or amd64)" >&2
        exit 2
        ;;
esac

mkdir -p "$work"
work=$(resolve_path "$work")
result=$(resolve_abs "$result")

downloads="$work/downloads"
mkdir -p "$downloads" "$(dirname "$result")"

fetch_and_extract() {
    local gh_repo=$1
    local tag=$2
    local name=$3
    local expected_sha=$4
    local dest=$5

    local basename="${name}-${tag}-${target}.tar.gz"
    local archive="$downloads/$basename"
    local url="https://github.com/Mag1cFall/${gh_repo}/releases/download/${tag}/${basename}"

    if [[ ! -f "$archive" ]]; then
        curl --fail --show-error --location --retry 3 \
            --output "$archive.pending" "$url"
        mv "$archive.pending" "$archive"
    fi
    verify_sha256 "$expected_sha" "$archive"

    local marker="$dest/.verified-$expected_sha"
    if [[ ! -f "$marker" ]]; then
        rm -rf "$dest"
        mkdir -p "$dest"
        tar -xzf "$archive" -C "$dest"
        touch "$marker"
    fi
}

moz_dir="$work/spidermonkey-$target"
webp_dir="$work/libwebp-$target"
fetch_and_extract "firefox" "$SPIDERMONKEY_TAG" "spidermonkey" "$moz_sha" "$moz_dir"
fetch_and_extract "libwebp" "$LIBWEBP_TAG" "libwebp" "$webp_sha" "$webp_dir"

mag="$repo/.work/mag"
if [[ ! -d "$mag/.git" ]]; then
    mkdir -p "$repo/.work"
    git -c advice.detachedHead=false clone --depth 1 --branch v0.3.16 \
        https://github.com/Mag1cFall/AIStudio2API.git "$mag"
fi
if [[ $(git -C "$mag" rev-parse HEAD) != "$MAG_COMMIT" ]]; then
    echo 'Unexpected Mag source revision' >&2
    exit 1
fi
if [[ -n $(git -C "$mag" status --porcelain --untracked-files=no) ]]; then
    echo 'Dirty tracked files detected in .work/mag' >&2
    exit 1
fi

cp "$repo/native/mag/companion_offline.go.txt" "$mag/internal/aistudio/companion_offline.go"
cp "$repo/native/mag/companion_online.go.txt" "$mag/internal/aistudio/companion_online.go"

output="$work/macos-service-mag-$target"
mkdir -p "$output"

PYTHONPATH="$repo/scripts" python3 - "$mag" "$output" <<'PY'
import json
from pathlib import Path
import sys
from mag_overlay import build_generation_overlays, replace_once

mag, work = map(Path, sys.argv[1:3])

auth_src = mag / 'internal/aistudio/auth.go'
auth_patched = work / 'auth-companion.go'
auth_text = auth_src.read_text(encoding='utf-8')
load_sig = 'func LoadStorageState(filePath string) (StorageState, error) {'
write_sig = 'func WriteStorageState(filePath string, state StorageState) error {'
auth_text = replace_once(
    auth_text,
    load_sig,
    load_sig + '\n\tif state, ok := companionLoadMemoryStorage(filePath); ok {\n\t\treturn state, nil\n\t}',
)
auth_text = replace_once(
    auth_text,
    write_sig,
    write_sig + '\n\tif err := state.Validate(); err != nil {\n\t\treturn err\n\t}\n\tif companionWriteMemoryStorage(filePath, state) {\n\t\treturn nil\n\t}',
)
auth_patched.write_text(auth_text, encoding='utf-8')

overlay = build_generation_overlays(mag, work)
overlay[str(auth_src)] = str(auth_patched)
(work / 'overlay.json').write_text(json.dumps({'Replace': overlay}), encoding='utf-8')
PY

cat > "$output/companion.mod" <<MOD
module github.com/Mag1cFall/AIStudio2API/companion

go 1.27.4

require github.com/Mag1cFall/AIStudio2API v0.0.0
replace github.com/Mag1cFall/AIStudio2API => $mag
MOD
cp "$mag/go.sum" "$output/companion.sum"

export GOOS=darwin GOARCH="$arch" CGO_ENABLED=1 GOTOOLCHAIN=local
export MACOSX_DEPLOYMENT_TARGET="${MACOSX_DEPLOYMENT_TARGET:-13.0}"
export CGO_CPPFLAGS="-mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET -I$moz_dir/include -I$webp_dir/include"
export CGO_LDFLAGS="-mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET -L$moz_dir/lib -L$webp_dir/lib"

cd "$repo"
"$go_bin" build -modfile="$output/companion.mod" -mod=mod -overlay="$output/overlay.json" \
    -tags=mag -trimpath -ldflags="-s -w -extldflags '-Wl,-dead_strip'" \
    -o "$result" ./cmd/service

chmod +x "$result"

if command -v codesign >/dev/null 2>&1; then
    codesign --force --sign - "$result"
fi

if command -v lipo >/dev/null 2>&1 && command -v otool >/dev/null 2>&1; then
    python3 - "$expected_macho_arch" "$result" <<'PY'
import subprocess
import sys

expected_arch, binary = sys.argv[1:]
archs = subprocess.check_output(["lipo", "-archs", binary], text=True).split()
if archs != [expected_arch]:
    raise SystemExit(f"Mach-O arch mismatch: expected [{expected_arch}], got {archs}")

otool_out = subprocess.check_output(["otool", "-L", binary], text=True)
print(otool_out, end="")
deps = []
for line in otool_out.splitlines()[1:]:
    parts = line.strip().split(" ", 1)
    if parts and parts[0]:
        deps.append(parts[0])
non_system = [d for d in deps if not (d.startswith("/usr/lib/") or d.startswith("/System/Library/"))]
if non_system:
    raise SystemExit(f"Unexpected non-system dynamic dependencies in macOS binary: {non_system}")
print(f"macOS Mach-O verification PASSED: arch={expected_arch} deps={deps}")
PY
fi
