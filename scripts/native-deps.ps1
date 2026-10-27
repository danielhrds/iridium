[CmdletBinding()]
param([string]$BindingSource, [switch]$WithMpv, [string]$MpvHeaderSource)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$manifest = Get-Content -Raw -LiteralPath (Join-Path $PSScriptRoot 'native-inputs.json') | ConvertFrom-Json
foreach ($entry in $manifest.files) {
    $target = Join-Path $root ".cache/native/cimgui-go/$($entry.path)"
    if (-not (Test-Path -LiteralPath $target)) {
        if (-not $BindingSource) { throw "Missing pinned input $($entry.path). Run scripts/native-deps.ps1 -BindingSource <retained-upstream-snapshot>." }
        $source = Join-Path $BindingSource $entry.path
        if ((Get-FileHash -LiteralPath $source -Algorithm SHA256).Hash.ToLowerInvariant() -ne $entry.sha256) { throw "Source SHA256 mismatch: $source" }
        New-Item -ItemType Directory -Force -Path (Split-Path -Parent $target) | Out-Null
        Copy-Item -LiteralPath $source -Destination $target
    }
    if ((Get-FileHash -LiteralPath $target -Algorithm SHA256).Hash.ToLowerInvariant() -ne $entry.sha256) { throw "Pinned input SHA256 mismatch: $target" }
}
Write-Output "Verified $($manifest.files.Count) unchanged cimgui-go inputs at $($manifest.revision)."
if ($WithMpv) {
    $headers = Get-Content -Raw -LiteralPath (Join-Path $PSScriptRoot 'mpv-inputs.json') | ConvertFrom-Json
    foreach ($entry in $headers) {
        $target = Join-Path $root ".cache/native/mpv/include/mpv/$($entry.path)"
        if (-not (Test-Path -LiteralPath $target)) {
            if (-not $MpvHeaderSource) { throw "Missing mpv header $($entry.path). Supply -MpvHeaderSource <matching-include/mpv>." }
            $source = Join-Path $MpvHeaderSource $entry.path
            if ((Get-FileHash -LiteralPath $source -Algorithm SHA256).Hash.ToLowerInvariant() -ne $entry.sha256) { throw "mpv source header mismatch: $source" }
            New-Item -ItemType Directory -Force -Path (Split-Path -Parent $target) | Out-Null
            Copy-Item -LiteralPath $source -Destination $target
        }
        if ((Get-FileHash -LiteralPath $target -Algorithm SHA256).Hash.ToLowerInvariant() -ne $entry.sha256) { throw "mpv header mismatch: $target" }
    }
}
