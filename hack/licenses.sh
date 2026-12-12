#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 ideyedi
#
# Collects third-party licenses and NOTICE files into THIRD_PARTY_LICENSES/
# (spec 10.2, 11.6-11.7). The package graph depends on GOOS/GOARCH, so every
# step runs once per release target and the results are union-merged (same
# module path once); every archive gets the same union.
#
#   ./hack/licenses.sh               check + save + notices (used by goreleaser before.hooks)
#   ./hack/licenses.sh --check-only  only `go-licenses check` for the 6 targets (CI check job)
#
# A `go-licenses check` failure (forbidden/restricted license, or a license
# that cannot be classified) fails the script: report the dependency and ask
# (spec 11.7). Reciprocal licenses are allowed and listed in NOTICES.txt.
set -euo pipefail

cd "$(dirname "$0")/.."

check_only=0
case "${1:-}" in
  --check-only) check_only=1 ;;
  "") ;;
  *) echo "usage: $0 [--check-only]" >&2; exit 2 ;;
esac

TARGETS=(linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64)

# Explicit license allowlist (decided by the repository owner, spec 11.7).
# These modules are excluded from `go-licenses check/save/report` because the
# classifier cannot handle their license files; their license files are
# copied into THIRD_PARTY_LICENSES/ by this script instead. Each entry pins
# the exact version: a different version fails until it is reviewed again.
# All of them are linked only through k9s internal/vul (anchore grype/syft).
#
#   module|version|license used by dkctl|reason
ALLOWLIST=(
  "github.com/spdx/tools-golang|v0.6.0-rc4|Apache-2.0|LICENSE.code offers Apache-2.0 OR GPL-2.0-or-later; dkctl elects Apache-2.0"
  "github.com/deitch/magic|v1.0.0|Apache-2.0|LICENSE contains only the Apache-2.0 short notice (classifier: Unknown)"
  "github.com/in-toto/attestation|v1.2.0|Apache-2.0|LICENSE contains only the Apache-2.0 short notice (classifier: Unknown)"
  "github.com/xi2/xz|v0.0.0-20171230120015-48954b6210f8|public domain|LICENSE dedicates all files to the public domain; go-licenses check passes but save refuses the unknown type"
)
IGNORE_ARGS=()
for entry in "${ALLOWLIST[@]}"; do
  IFS='|' read -r mod ver _ _ <<<"$entry"
  have="$(go list -m -f '{{.Version}}' "$mod" 2>/dev/null || true)"
  if [[ -z $have ]]; then
    echo "license allowlist: $mod is no longer in the module graph; remove it from ALLOWLIST" >&2
    exit 1
  fi
  if [[ $have != "$ver" ]]; then
    echo "license allowlist: $mod is $have but $ver was reviewed; review the new version's license and update ALLOWLIST" >&2
    exit 1
  fi
  IGNORE_ARGS+=(--ignore "$mod")
done
PKG=./cmd/dkctl
OUT=THIRD_PARTY_LICENSES

command -v go-licenses >/dev/null || {
  echo "go-licenses not found; install: go install github.com/google/go-licenses/v2@\${GO_LICENSES_VERSION}" >&2
  exit 1
}

# go-licenses also loads packages with CGO disabled builds in mind.
export CGO_ENABLED=0

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

if [[ $check_only == 0 ]]; then
  # Build the helper for the host, not for the target being scanned.
  (unset GOOS GOARCH; go build -o "$tmp/collect-notices" ./hack/collect-notices)
fi

for t in "${TARGETS[@]}"; do
  os=${t%/*} arch=${t#*/}
  echo "== licenses: $os/$arch" >&2
  export GOOS=$os GOARCH=$arch
  if ! go-licenses check "$PKG" "${IGNORE_ARGS[@]}" --disallowed_types=forbidden,restricted 2>"$tmp/check-$os-$arch.log"; then
    cat "$tmp/check-$os-$arch.log" >&2
    echo "go-licenses check failed for $os/$arch (see above). Report the dependency and its path (spec 11.7)." >&2
    exit 1
  fi
  [[ $check_only == 1 ]] && continue
  go-licenses save "$PKG" "${IGNORE_ARGS[@]}" --save_path "$tmp/save/${os}_${arch}" --force 2>"$tmp/save-$os-$arch.log" || {
    cat "$tmp/save-$os-$arch.log" >&2
    exit 1
  }
  go-licenses report "$PKG" "${IGNORE_ARGS[@]}" >"$tmp/report-${os}_${arch}.csv" 2>>"$tmp/save-$os-$arch.log"
  "$tmp/collect-notices" collect -pkg "$PKG" -report "$tmp/report-${os}_${arch}.csv" -o "$tmp/notices-${os}_${arch}.json"
done
unset GOOS GOARCH

[[ $check_only == 1 ]] && { echo "go-licenses check: OK (${#TARGETS[@]} targets)" >&2; exit 0; }

# Union-merge: identical module paths overwrite each other with the same
# content (same module version in every target).
stage="$tmp/out"
mkdir -p "$stage"
# go-licenses writes read-only files and directories; later targets must be
# able to overwrite files copied from earlier ones.
chmod -R u+w "$tmp/save"
for d in "$tmp"/save/*/; do
  cp -R "$d". "$stage/"
done
# Allowlisted modules: copy their license/notice files and record why.
{
  echo "Modules excluded from automatic license classification (hack/licenses.sh ALLOWLIST)."
  echo "Their license files are included below this directory under the module path."
  echo
  for entry in "${ALLOWLIST[@]}"; do
    IFS='|' read -r mod ver lic why <<<"$entry"
    dir="$(go list -m -f '{{.Dir}}' "$mod")"
    mkdir -p "$stage/$mod"
    found=0
    for f in "$dir"/LICENSE* "$dir"/NOTICE* "$dir"/COPYING*; do
      [[ -f $f ]] || continue
      cp "$f" "$stage/$mod/"
      found=1
    done
    if [[ $found == 0 ]]; then
      echo "license allowlist: no license file found in $dir" >&2
      exit 1
    fi
    echo "$mod $ver: $lic - $why"
  done
} >"$stage/ALLOWLIST.txt"

"$tmp/collect-notices" render -o "$stage/NOTICES.txt" -reciprocal-out "$tmp/reciprocal.txt" "$tmp"/notices-*.json
chmod -R u+w "$stage"

rm -rf "$OUT"
mv "$stage" "$OUT"

echo "wrote $OUT/ ($(find "$OUT" -type f | wc -l | tr -d ' ') files)" >&2
if [[ -s "$tmp/reciprocal.txt" ]]; then
  echo "reciprocal-licensed modules:" >&2
  sed 's/^/  /' "$tmp/reciprocal.txt" >&2
fi
