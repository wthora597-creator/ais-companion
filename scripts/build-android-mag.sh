#!/usr/bin/env bash
set -euo pipefail
repo=$(realpath "$(dirname "$0")/..")
ndk=${1:?Linux Android NDK r30 directory}
deps=${2:?Go/libwebp output from prepare-android-mag-deps.sh}
moz=${3:?Configured and built SpiderMonkey object directory}
result=${4:?Output path for libais.so}
arch=${5:-aarch64}
case "$arch" in
    aarch64) go_arch=arm64; webp_dir=webp-android ;;
    x86_64) go_arch=amd64; webp_dir=webp-android-x86_64 ;;
    *) exit 2 ;;
esac
ndk=$(realpath "$ndk")
deps=$(realpath "$deps")
moz=$(realpath "$moz")
result=$(realpath -m "$result")
mag="$repo/.work/mag"
expected=3a85bded75697e23025a9ac7875b27005d7732e2
if [[ $(git -C "$mag" rev-parse HEAD) != "$expected" ]]; then
    echo 'Unexpected Mag source revision' >&2
    exit 1
fi
cp "$repo/native/mag/companion_offline.go.txt" "$mag/internal/aistudio/companion_offline.go"
cp "$repo/native/mag/companion_online.go.txt" "$mag/internal/aistudio/companion_online.go"
output="$repo/.work/android-mag"
mkdir -p "$output" "$(dirname "$result")"
python3 - "$mag" "$output" "$go_arch" <<'PY'
import json
import os
from pathlib import Path
import sys
mag, work = map(Path, sys.argv[1:3])
arch = sys.argv[3]
source = mag / 'internal/waa/mozjs/mozjs.go'
patched = work / 'mozjs-android.go'
data = source.read_text()
data = data.replace(f'#cgo linux,{arch} ', f'#cgo linux,!android,{arch} ')
data = data.replace('#include <stdlib.h>', f'''#cgo android,{arch} CXXFLAGS: -DXP_UNIX -DXP_LINUX
#cgo android,{arch} LDFLAGS: -ljs_static -ljsrust -lc++_static -lc++abi -lm -ldl -llog -landroid
#include <stdlib.h>''', 1)
patched.write_text(data)
auth_src = mag / 'internal/aistudio/auth.go'
auth_patched = work / 'auth-companion.go'
auth_text = auth_src.read_text()
load_sig = 'func LoadStorageState(filePath string) (StorageState, error) {'
write_sig = 'func WriteStorageState(filePath string, state StorageState) error {'
assert load_sig in auth_text and write_sig in auth_text, 'Unexpected Mag auth.go structure'
auth_text = auth_text.replace(
    load_sig,
    load_sig + '\n\tif state, ok := companionLoadMemoryStorage(filePath); ok {\n\t\treturn state, nil\n\t}',
    1,
).replace(
    write_sig,
    write_sig + '\n\tif err := state.Validate(); err != nil {\n\t\treturn err\n\t}\n\tif companionWriteMemoryStorage(filePath, state) {\n\t\treturn nil\n\t}',
    1,
)
auth_patched.write_text(auth_text)
overlay = {str(source): str(patched), str(auth_src): str(auth_patched)}
if os.environ.get('AIS_ANDROID_VM_PROBE') == 'trace':
    original = source.with_name('mozjs.cpp')
    traced = work / 'mozjs-android-probe.cpp'
    data = original.read_text()
    def log(label):
        return f'  __android_log_write(ANDROID_LOG_INFO, "AISNativeProbe", "{label}");\n'
    init = '  return JS_InitWithFailureDiagnostic();'
    data = '#include <android/log.h>\n' + data.replace(init,
        log('before JS_Init') + '  const char* failure = JS_InitWithFailureDiagnostic();\n' +
        log('after JS_Init') + '  return failure;', 1)
    for target, label in [('  JSContext* cx = JS_NewContext', 'before JS_NewContext'),
                          ('  if (!JS::InitSelfHostedCode(cx))', 'before self-hosted code'),
                          ('  mz->jobQueue = new HostJobQueue(mz);', 'after self-hosted code'),
                          ('  JS::RealmOptions options;', 'creating realm')]:
        data = data.replace(target, log(label) + target, 1)
    traced.write_text(data)
    overlay[str(original)] = str(traced)
(work / 'overlay.json').write_text(json.dumps({'Replace': overlay}))
PY
cat > "$output/companion.mod" <<'MOD'
module github.com/Mag1cFall/AIStudio2API/companion

go 1.27.4

require github.com/Mag1cFall/AIStudio2API v0.0.0
replace github.com/Mag1cFall/AIStudio2API => ./.work/mag
MOD
cp "$mag/go.sum" "$output/companion.sum"
llvm="$ndk/toolchains/llvm/prebuilt/linux-x86_64/bin"
export GOOS=android GOARCH="$go_arch" CGO_ENABLED=1 GOTOOLCHAIN=local
export CC="$llvm/$arch-linux-android26-clang" CXX="$llvm/$arch-linux-android26-clang++"
export CGO_CPPFLAGS="-I$moz/dist/include -I$deps/$webp_dir/include -I$deps/webp-src/src"
if [[ -n "${AIS_ANDROID_VM_PROBE:-}" ]]; then
    export CGO_CPPFLAGS="$CGO_CPPFLAGS -DAIS_ANDROID_TRACE"
fi
export CGO_LDFLAGS="-L$moz/dist/lib -L$moz/js/src/build -L$moz/$arch-linux-android/release -L$deps/$webp_dir/lib"
cd "$repo"
"$deps/go/bin/go" build -modfile="$output/companion.mod" -mod=mod -overlay="$output/overlay.json" \
    -tags=mag -buildmode=c-shared -trimpath -ldflags="-s -w -extldflags '-static-libstdc++ -Wl,-z,max-page-size=16384'" \
    -o "$result" ./cmd/android
"$llvm/llvm-readelf" -lWd "$result"
