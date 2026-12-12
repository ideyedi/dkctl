#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 ideyedi
#
# Verifies that every k8s.io staging module in the build graph is pinned to
# the same version (K8S_STAGING_VERSION from hack/versions.env).
# CHECK_K8S_REQUIRED=1 additionally requires all 11 staging modules to be
# present (from M1 on).
set -euo pipefail
cd "$(dirname "$0")/.."
# shellcheck disable=SC1091
. hack/versions.env
want="${K8S_STAGING_VERSION}"
required="${CHECK_K8S_REQUIRED:-0}"
modules=(api apimachinery client-go cli-runtime component-base component-helpers kubectl metrics streaming apiextensions-apiserver apiserver)

all="$(go list -m all)"
fail=0
found=0
for m in "${modules[@]}"; do
  line="$(printf '%s\n' "$all" | awk -v m="k8s.io/$m" '$1==m {print $2; exit}')"
  if [[ -z "$line" ]]; then
    if [[ "$required" == "1" ]]; then
      echo "MISSING k8s.io/$m (expected $want)"
      fail=1
    fi
    continue
  fi
  found=$((found+1))
  if [[ "$line" != "$want" ]]; then
    echo "MISMATCH k8s.io/$m $line (expected $want)"
    fail=1
  fi
done
# replace directives for k8s.io modules are not allowed (MVS via require only).
if go mod edit -json | jq -e '[.Replace[]? | select(.Old.Path|startswith("k8s.io/"))] | length > 0' >/dev/null; then
  echo "k8s.io modules must not be pinned with replace"
  fail=1
fi
if [[ $fail -ne 0 ]]; then
  exit 1
fi
echo "k8s.io staging modules OK ($found found, $want)"
