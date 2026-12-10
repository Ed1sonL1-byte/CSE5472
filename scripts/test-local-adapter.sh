#!/bin/sh
# Vet and test the pinned adapter against the same patched Medusa tree that
# build-local-adapter.sh uses, without changing the locked module files.
# The module's Go files are selected explicitly, so "name 2.go" backups in a
# synchronized checkout cannot become package members.

set -eu

seedbridge_root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
adapter_root="$seedbridge_root/adapters/medusa"
source_root="$(go env GOMODCACHE)/github.com/crytic/medusa@v1.5.1"
temp_base=${TMPDIR:-/tmp}
temp_base=${temp_base%/}
build_root=$(mktemp -d "$temp_base/seedbridge-adapter-test.XXXXXX")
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
# shellcheck disable=SC2012
sources=$(find . -maxdepth 1 -type f -name '*.go' ! -name '* [0-9].go' | sort)
GOTOOLCHAIN=local go vet -modfile="$modfile" $sources
if [ "${1:-}" = "--vet-only" ]; then
    printf 'Vet passed. Build inputs retained at %s\n' "$build_root"
    exit 0
fi
CGO_ENABLED=0 GOTOOLCHAIN=local go test -modfile="$modfile" -count=1 ${GO_TEST_FLAGS:-} $sources
printf 'Build inputs retained at %s\n' "$build_root"
