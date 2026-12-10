#!/bin/sh
# Build the pinned adapter without changing the locked module files or touching
# unrelated duplicate files sometimes present in a synchronized checkout.
set -eu

seedbridge_root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
adapter_root="$seedbridge_root/adapters/medusa"
source_root="$(go env GOMODCACHE)/github.com/crytic/medusa@v1.5.1"
temp_base=${TMPDIR:-/tmp}
temp_base=${temp_base%/}
build_root=$(mktemp -d "$temp_base/seedbridge-adapter.XXXXXX")
patched_root="$build_root/medusa-v1.5.1"
modfile="$build_root/medusa.mod"

if [ ! -f "$source_root/fuzzing/fuzzer_worker_sequence_generator.go" ]; then
    (cd "$adapter_root" && GOTOOLCHAIN=local go mod download github.com/crytic/medusa@v1.5.1)
fi
cp -R "$source_root" "$patched_root"
chmod -R u+w "$patched_root"
patch -s -p1 -d "$patched_root" < "$adapter_root/patches/medusa-v1.5.1-lineage.patch"
cp "$adapter_root/.patched/medusa-v1.5.1/compilation/platforms/prebuilt.go" \
   "$patched_root/compilation/platforms/prebuilt.go"
cp "$adapter_root/.patched/medusa-v1.5.1/compilation/supported_platforms.go" \
   "$patched_root/compilation/supported_platforms.go"
cp "$adapter_root/go.mod" "$modfile"
cp "$adapter_root/go.sum" "$build_root/medusa.sum"
python3 - "$modfile" "$patched_root" <<'PY'
from pathlib import Path
import sys
path = Path(sys.argv[1])
original = 'replace github.com/crytic/medusa => ./.patched/medusa-v1.5.1'
text = path.read_text()
if text.count(original) != 1:
    raise SystemExit('pinned Medusa replacement is missing or ambiguous')
path.write_text(text.replace(original, 'replace github.com/crytic/medusa => ' + sys.argv[2]))
PY

cd "$adapter_root"
# The module's Go files are selected explicitly, so an unrelated "main 2.go"
# backup cannot become a second main package member.
find . -maxdepth 1 -type f -name '*.go' ! -name '* [0-9].go' ! -name '*_test.go' \
    -exec sh -c 'modfile=$1; output=$2; shift 2; CGO_ENABLED=0 GOTOOLCHAIN=local go build -mod=mod -modfile="$modfile" -o "$output" "$@"' \
    _ "$modfile" "$seedbridge_root/.bin/medusa-adapter" {} +
printf 'Built %s\n' "$seedbridge_root/.bin/medusa-adapter"
printf 'Build inputs retained at %s\n' "$build_root"
