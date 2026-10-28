<#
.SYNOPSIS
Formats and checks the Go project, or builds the Windows release executables.
.EXAMPLE
powershell -NoProfile -ExecutionPolicy RemoteSigned -File .\scripts\dev.ps1 check -ToolchainDirectory C:\Tools\w64devkit
.EXAMPLE
powershell -NoProfile -ExecutionPolicy RemoteSigned -File .\scripts\dev.ps1 build -GoExecutable C:\Go\bin\go.exe -ToolchainDirectory C:\Tools\w64devkit
#>
[CmdletBinding()]
param(
    [Parameter(Position = 0)]
    [ValidateSet('check', 'build', 'native-check', 'baseline-build')]
    [string]$Task = 'check',

    [string]$GoExecutable = 'go',

    [Parameter(Mandatory = $true)]
    [string]$ToolchainDirectory,

    [string]$MpvDLL
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$goCommand = Get-Command -Name $GoExecutable -CommandType Application -ErrorAction SilentlyContinue
if (-not $goCommand) {
    throw 'Go was not found. Install Go 1.27.3 or provide -GoExecutable with its executable path.'
}

$projectRoot = Split-Path -Parent $PSScriptRoot
$compilerDirectory = (Resolve-Path -LiteralPath (Join-Path $ToolchainDirectory 'bin')).Path
$toolchain = Get-Content -Raw -LiteralPath (Join-Path $PSScriptRoot 'toolchain-inputs.json') | ConvertFrom-Json
foreach ($compiler in $toolchain.executables) {
    $compilerPath = Join-Path $compilerDirectory $compiler.name
    if (-not (Test-Path -LiteralPath $compilerPath)) {
        throw "Missing portable compiler: $($compiler.name)"
    }
    if ((Get-FileHash -LiteralPath $compilerPath -Algorithm SHA256).Hash.ToLowerInvariant() -ne $compiler.sha256) { throw "Pinned compiler SHA256 mismatch: $compilerPath" }
}
& (Join-Path $PSScriptRoot 'native-deps.ps1') -WithMpv
$cacheRoot = Join-Path $projectRoot '.cache'
$configRoot = Join-Path $cacheRoot 'config'
$environment = @{
    APPDATA = $configRoot
    CGO_ENABLED = '1'
    CC = Join-Path $compilerDirectory 'gcc.exe'
    CXX = Join-Path $compilerDirectory 'g++.exe'
    PATH = "$compilerDirectory;$env:PATH"
    GOPROXY = 'off'
    GOSUMDB = 'off'
    GOARCH = 'amd64'
    GOCACHE = Join-Path $cacheRoot 'build'
    GOENV = 'off'
    GOMODCACHE = Join-Path $cacheRoot 'mod'
    GOOS = 'windows'
    GOPATH = Join-Path $cacheRoot 'gopath'
    GOROOT = $null
    GOTMPDIR = Join-Path $cacheRoot 'tmp'
    TEMP = Join-Path $cacheRoot 'tmp'
    TMP = Join-Path $cacheRoot 'tmp'
    GOTOOLCHAIN = 'local'
}
$previousEnvironment = @{}
foreach ($name in $environment.Keys) {
    $previousEnvironment[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
}

function Invoke-Go {
    param([string[]]$Arguments)

    & $goCommand.Source @Arguments
    if ($LASTEXITCODE -ne 0) {
        throw "go $($Arguments -join ' ') failed with exit code $LASTEXITCODE."
    }
}

Push-Location -LiteralPath $projectRoot
try {
    foreach ($name in $environment.Keys) {
        [Environment]::SetEnvironmentVariable($name, $environment[$name], 'Process')
    }
    New-Item -ItemType Directory -Force -Path $environment.GOTMPDIR | Out-Null

    $telemetryDirectory = Join-Path $configRoot 'go\telemetry'
    New-Item -ItemType Directory -Force -Path $telemetryDirectory | Out-Null
    [IO.File]::WriteAllText((Join-Path $telemetryDirectory 'mode'), 'off')

    Invoke-Go -Arguments @('version')
    if ($Task -eq 'native-check') {
        Invoke-Go -Arguments @('vet', '-mod=readonly', '-tags=native_smoke', './internal/desktop', './internal/playback')
        Invoke-Go -Arguments @('test', '-mod=readonly', '-tags=native_smoke', '-count=1', '-v', '-timeout=120s', './internal/desktop', './internal/playback')
    } elseif ($Task -eq 'baseline-build') {
        Invoke-Go -Arguments @('vet', '-mod=readonly', '-tags=native_smoke,preview_baseline', './internal/desktop', './internal/playback')
        Invoke-Go -Arguments @('test', '-mod=readonly', '-tags=native_smoke,preview_baseline', '-run=^TestBaselineDropCounterResets$', './internal/desktop')
        Invoke-Go -Arguments @('test', '-mod=readonly', '-tags=native_smoke,preview_baseline', '-c', '-trimpath', '-ldflags=-s -w -H=windowsgui', '-o', '.cache/preview-baseline.exe', './internal/desktop')
    } elseif ($Task -eq 'check') {
        Invoke-Go -Arguments @('mod', 'verify')
        Invoke-Go -Arguments @('fmt', './...')
        Invoke-Go -Arguments @('vet', '-mod=readonly', './...')
        Invoke-Go -Arguments @('test', '-mod=readonly', './...')
    } else {
        $outputDirectory = Join-Path $projectRoot 'bin'
        New-Item -ItemType Directory -Force -Path $outputDirectory | Out-Null
        $runtimePath = Join-Path $outputDirectory 'libmpv-2.dll'
        $runtimePin = Get-Content -Raw -LiteralPath (Join-Path $projectRoot 'internal/playback/runtime.json') | ConvertFrom-Json
        if ($MpvDLL) {
            $sourceDLL = (Resolve-Path -LiteralPath $MpvDLL).Path
            if ((Get-FileHash -LiteralPath $sourceDLL -Algorithm SHA256).Hash.ToLowerInvariant() -ne $runtimePin.sha256) { throw 'libmpv runtime SHA256 mismatch.' }
            if (-not (Test-Path -LiteralPath $runtimePath)) { Copy-Item -LiteralPath $sourceDLL -Destination $runtimePath }
        }
        if (-not (Test-Path -LiteralPath $runtimePath)) { throw 'Provide -MpvDLL with the pinned libmpv-2.dll path for the first build.' }
        if ((Get-FileHash -LiteralPath $runtimePath -Algorithm SHA256).Hash.ToLowerInvariant() -ne $runtimePin.sha256) { throw 'Existing bin/libmpv-2.dll differs from the pinned runtime; it was preserved.' }
        $outputPath = Join-Path $outputDirectory 'video-editor.exe'
        Invoke-Go -Arguments @(
            'build', '-mod=readonly', '-trimpath', '-ldflags=-s -w -H=windowsgui',
            '-o', $outputPath, './cmd/video-editor'
        )
        Write-Output "Built $outputPath"
        $diagnosticPath = Join-Path $outputDirectory 'media-tools.exe'
        Invoke-Go -Arguments @(
            'build', '-mod=readonly', '-trimpath', '-ldflags=-s -w',
            '-o', $diagnosticPath, './cmd/media-tools'
        )
        Write-Output "Built $diagnosticPath"
    }
} finally {
    foreach ($name in $previousEnvironment.Keys) {
        [Environment]::SetEnvironmentVariable($name, $previousEnvironment[$name], 'Process')
    }
    Pop-Location
}
