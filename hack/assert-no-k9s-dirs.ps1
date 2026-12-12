# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 ideyedi
#
# Windows counterpart of assert-no-k9s-dirs.sh. Pass the throwaway profile
# directory used as USERPROFILE/LOCALAPPDATA/APPDATA root.
param([Parameter(Mandatory = $true)][string]$UserProfileDir,
      [string]$LocalAppData = (Join-Path $UserProfileDir 'AppData\Local'),
      [string]$AppData = (Join-Path $UserProfileDir 'AppData\Roaming'))
$paths = @(
  (Join-Path $LocalAppData 'k9s'),
  (Join-Path $LocalAppData 'cache\k9s'),
  (Join-Path $AppData 'k9s'),
  (Join-Path $UserProfileDir '.config\k9s'),
  (Join-Path $UserProfileDir '.kube\cache')
)
$fail = $false
foreach ($p in $paths) {
  if (Test-Path -LiteralPath $p) { Write-Output "unexpected k9s directory: $p"; $fail = $true }
}
if ($fail) { exit 1 }
