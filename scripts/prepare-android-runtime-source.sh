#!/usr/bin/env bash
set -euo pipefail
source_dir=${1:?Firefox partial checkout}
build_dir=${2:-}
cd "$source_dir"
export PATH="$HOME/.cargo/bin:$PATH"
# cbindgen runs Cargo metadata for the root workspace, even for standalone JS.
# Add workspace member manifests and local patch dependencies to sparse checkout.
python3 - <<'PY' | git sparse-checkout add --stdin
import pathlib
import tomllib

root = tomllib.loads(pathlib.Path('Cargo.toml').read_text())
paths = set()
for pattern in root['workspace']['members']:
    path = pathlib.Path(pattern)
    if '*' in pattern:
        paths.add(pattern.split('*', 1)[0].rstrip('/'))
    else:
        paths.add(path.as_posix().rstrip('/'))
for entries in root.get('patch', {}).values():
    for setting in entries.values():
        if isinstance(setting, dict) and 'path' in setting:
            paths.add(setting['path'].rstrip('/'))
paths.discard('')
paths.discard('.')
paths.update({
    '.cargo', 'dom', 'gfx', 'image', 'layout', 'media', 'netwerk', 'nsprpub',
    'remote', 'security', 'servo', 'storage', 'testing', 'toolkit', 'tools',
    'widget', 'xpcom',
})
for path in sorted(paths):
    print(path)
PY

python3 - "$build_dir" <<'PY'
import pathlib
import re
import subprocess
import sys

root = pathlib.Path.cwd()
obj = pathlib.Path(sys.argv[1]).resolve() if sys.argv[1] else root
for _ in range(256):
    features = ["--all-features"] if sys.argv[1] else ["--no-deps", "--offline"]
    probe = subprocess.run(
        ["cargo", "metadata", *features, "--format-version", "1", "--manifest-path", str(root / "Cargo.toml")],
        cwd=obj, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, text=True,
    )
    if probe.returncode == 0:
        break
    missing = re.search(r"failed to read `([^`]+/Cargo\.toml)`", probe.stderr)
    location = re.search(r"location searched: (/[^\n]+)", probe.stderr)
    if not (missing or location):
        sys.exit(probe.stderr)
    manifest = pathlib.Path(missing[1]) if missing else pathlib.Path(location[1]) / "Cargo.toml"
    if not manifest.is_relative_to(root) or manifest.exists():
        sys.exit(probe.stderr)
    path = manifest.relative_to(root)
    if not subprocess.check_output(["git", "ls-tree", "HEAD", str(path)], text=True).strip():
        sys.exit(probe.stderr)
    print("Adding sparse checkout member:", path.parent, flush=True)
    subprocess.run(["git", "sparse-checkout", "add", str(path.parent)], check=True)
else:
    sys.exit("Cargo manifest dependency closure did not converge")
PY
