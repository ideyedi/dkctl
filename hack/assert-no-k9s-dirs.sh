#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 ideyedi
#
# Fails if any default k9s directory exists under the given HOME (used by the
# M2 checks with a throwaway HOME). Paths follow adrg/xdg v0.5.3 as used by
# k9s v0.60.0. Windows: see assert-no-k9s-dirs.ps1.
set -euo pipefail
h="${1:?usage: $0 <home>}"
paths=(
  "$h/.config/k9s"
  "$h/.local/share/k9s"
  "$h/.local/state/k9s"
  "$h/.cache/k9s"
)
if [[ "$(uname -s)" == "Darwin" ]]; then
  paths+=(
    "$h/Library/Application Support/k9s"
    "$h/Library/Caches/k9s"
  )
fi
fail=0
for p in "${paths[@]}"; do
  if [[ -e "$p" ]]; then
    echo "unexpected k9s directory: $p"
    fail=1
  fi
done
# Embedded kubectl/k9s must not create the kube cache under the user's home.
if [[ -e "$h/.kube/cache" ]]; then
  echo "unexpected kube cache directory: $h/.kube/cache"
  fail=1
fi
exit $fail
