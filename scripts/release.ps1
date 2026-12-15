#Requires -Version 5.1
<#
.SYNOPSIS
Builds, packages and signs an Iridium release; prints the commands that publish it.

.DESCRIPTION
1. Refuses a working tree with changes: the release must match a commit.
2. Refuses a build without a release public key (run "release-key generate" once first).
3. Runs scripts\check.ps1 (skip with -SkipCheck).
4. Builds iridium.exe with -Version built in, and the release-key tool.
5. Stages the package folder (iridium\ with the app, its runtime and licenses), zips it, and
   copies each file as a flat release asset ("folder/file" becomes "folder__file"), which is what
   the app's updater downloads.
6. Writes SHA256SUMS.txt for every file and the zip, signs it with the release key's working copy
   (SHA256SUMS.txt.sig) and checks the signature against the key built into this build.
Prints the git tag and gh release commands; it does not tag, push or publish anything.
Keep this file ASCII-only (Windows PowerShell 5.1 reads BOM-less files with the ANSI code page).

.EXAMPLE
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\release.ps1 -Version 1.1.0 -GoExecutable C:\Go\bin\go.exe -ToolchainDirectory C:\Tools\w64devkit
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [ValidatePattern('^\d+\.\d+\.\d+$')]
    [string]$Version,

    [Parameter(Mandatory = $true)]
    [string]$GoExecutable,

    [Parameter(Mandatory = $true)]
    [string]$ToolchainDirectory,

    [switch]$SkipCheck
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
Push-Location $root
try {
    if (git status --porcelain --untracked-files=no) { throw 'The working tree has changes: commit them first.' }
    $commit = (git rev-parse --short HEAD).Trim()
    $publicKey = (Get-Content -Raw -LiteralPath (Join-Path $root 'internal\update\release_key.txt')).Trim()
    if (-not $publicKey) { throw 'This build has no release public key. Run "bin\release-key.exe generate" once and commit internal\update\release_key.txt.' }
    "iridium $Version at $commit"

    if (-not $SkipCheck) {
        & (Join-Path $PSScriptRoot 'check.ps1') -GoExecutable $GoExecutable -ToolchainDirectory $ToolchainDirectory
        if ($LASTEXITCODE -ne 0) { throw "check.ps1 failed ($LASTEXITCODE)" }
    }
    & (Join-Path $PSScriptRoot 'dev.ps1') build -GoExecutable $GoExecutable -ToolchainDirectory $ToolchainDirectory -Version $Version
    if ($LASTEXITCODE -ne 0) { throw "dev.ps1 build failed ($LASTEXITCODE)" }
    $bin = Join-Path $root 'bin'

    $dist = Join-Path $root ".cache\release\iridium-$Version"
    if (Test-Path -LiteralPath $dist) { Remove-Item -LiteralPath $dist -Recurse -Force }
    $package = Join-Path $dist 'package\iridium'
    $assets = Join-Path $dist 'assets'
    New-Item -ItemType Directory -Force -Path $package, $assets | Out-Null
    foreach ($name in 'iridium.exe', 'libmpv-2.dll', 'ffmpeg.exe', 'ffprobe.exe') {
        $source = Join-Path $bin $name
        if (-not (Test-Path -LiteralPath $source)) { throw "Missing $source" }
        Copy-Item -LiteralPath $source -Destination $package
    }
    Copy-Item -LiteralPath (Join-Path $root 'LICENSE') -Destination $package
    $licenses = Join-Path $package 'third_party\licenses'
    New-Item -ItemType Directory -Force -Path $licenses | Out-Null
    Copy-Item -Path (Join-Path $root 'third_party\licenses\*') -Destination $licenses -Recurse

    $zipName = 'iridium-windows-x64.zip'
    $zip = Join-Path $assets $zipName
    # Compress-Archive in Windows PowerShell 5.1 stores "\" in entry names; zip entries use "/".
    Add-Type -AssemblyName System.IO.Compression, System.IO.Compression.FileSystem
    $packageParent = (Resolve-Path -LiteralPath (Split-Path -Parent $package)).Path.TrimEnd('\') + '\'
    $archive = [System.IO.Compression.ZipFile]::Open($zip, [System.IO.Compression.ZipArchiveMode]::Create)
    try {
        foreach ($file in Get-ChildItem -LiteralPath $package -Recurse -File | Sort-Object FullName) {
            $entry = $file.FullName.Substring($packageParent.Length).Replace('\', '/')
            [void][System.IO.Compression.ZipFileExtensions]::CreateEntryFromFile($archive, $file.FullName, $entry, [System.IO.Compression.CompressionLevel]::Optimal)
        }
    } finally {
        $archive.Dispose()
    }

    $lines = New-Object System.Collections.Generic.List[string]
    $packageRoot = (Resolve-Path -LiteralPath $package).Path.TrimEnd('\') + '\'
    foreach ($file in Get-ChildItem -LiteralPath $package -Recurse -File | Sort-Object FullName) {
        $relative = $file.FullName.Substring($packageRoot.Length).Replace('\', '/')
        $hash = (Get-FileHash -LiteralPath $file.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
        $lines.Add("$hash  $relative")
        Copy-Item -LiteralPath $file.FullName -Destination (Join-Path $assets ($relative.Replace('/', '__')))
    }
    $zipHash = (Get-FileHash -LiteralPath $zip -Algorithm SHA256).Hash.ToLowerInvariant()
    $lines.Add("$zipHash  $zipName")
    $sums = Join-Path $assets 'SHA256SUMS.txt'
    [IO.File]::WriteAllText($sums, (($lines -join "`n") + "`n"))

    $tool = Join-Path $bin 'release-key.exe'
    & $tool sign $sums
    if ($LASTEXITCODE -ne 0) { throw "signing failed ($LASTEXITCODE)" }
    & $tool verify $sums
    if ($LASTEXITCODE -ne 0) { throw 'the signature does not match the key built into this build' }

    $size = [Math]::Round((Get-Item -LiteralPath $zip).Length / 1MB, 1)
    "package: $zip ($size MB)"
    "assets:  $assets ($((Get-ChildItem -LiteralPath $assets -File).Count) files)"
    ''
    'Publish with:'
    "  git tag -a v$Version -m `"iridium $Version`" $commit"
    "  git push origin v$Version"
    "  gh release create v$Version --title `"Iridium $Version`" --notes-file NOTES.md `"$assets\*`""
} finally {
    Pop-Location
}
