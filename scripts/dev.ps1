<#
.SYNOPSIS
Formats and checks the Go project, or builds the Windows release executables.
.EXAMPLE
powershell -NoProfile -ExecutionPolicy RemoteSigned -File .\scripts\dev.ps1 check -ToolchainDirectory C:\Tools\w64devkit
.EXAMPLE
powershell -NoProfile -ExecutionPolicy RemoteSigned -File .\scripts\dev.ps1 build -GoExecutable C:\Go\bin\go.exe -ToolchainDirectory C:\Tools\w64devkit
.EXAMPLE
powershell -NoProfile -ExecutionPolicy RemoteSigned -File .\scripts\dev.ps1 cut-check -ToolchainDirectory C:\Tools\w64devkit -FFmpegExecutable C:\Tools\ffmpeg.exe -FFprobeExecutable C:\Tools\ffprobe.exe
#>
[CmdletBinding()]
param(
    [Parameter(Position = 0)]
    [ValidateSet('check', 'cut-check', 'reencode-check', 'build', 'native-check', 'baseline-build', 'check-suites')]
    [string]$Task = 'check',

    [string]$GoExecutable,

    [string]$ToolchainDirectory,

    [string]$MpvDLL,

    [string]$FFmpegExecutable,
    [string]$FFprobeExecutable,

    # Release version built into iridium.exe (major.minor.patch); development builds report "dev".
    [ValidatePattern('^\d+\.\d+\.\d+$')]
    [string]$Version,

    [ValidateSet('Quick', 'Standard', 'Full')]
    [string]$CheckMode = 'Standard'
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

if (-not $GoExecutable) { $GoExecutable = $env:VIDEO_EDITOR_GO_EXECUTABLE }
if (-not $GoExecutable) { $GoExecutable = 'go' }
$goCommand = Get-Command -Name $GoExecutable -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
if (-not $goCommand) {
    throw 'Go was not found. Install Go 1.27.3 or provide -GoExecutable with its executable path.'
}

$projectRoot = Split-Path -Parent $PSScriptRoot
if (-not $ToolchainDirectory) { $ToolchainDirectory = $env:VIDEO_EDITOR_TOOLCHAIN_DIRECTORY }
if ($ToolchainDirectory) {
    $compilerDirectory = (Resolve-Path -LiteralPath (Join-Path $ToolchainDirectory 'bin')).Path
} else {
    $compilerCommand = Get-Command -Name 'gcc.exe' -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if (-not $compilerCommand) {
        throw 'w64devkit was not found. Provide its root with -ToolchainDirectory or VIDEO_EDITOR_TOOLCHAIN_DIRECTORY, or put its bin directory on PATH.'
    }
    $compilerDirectory = Split-Path -Parent $compilerCommand.Source
}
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

function Resolve-TestMediaTool {
    param([string]$Name, [string]$Explicit)

    if (-not $Explicit) {
        $Explicit = [Environment]::GetEnvironmentVariable("VIDEO_EDITOR_$($Name.ToUpperInvariant())_PATH", 'Process')
    }
    if (-not $Explicit) {
        $localTool = Join-Path $projectRoot "bin\$Name.exe"
        $Explicit = if (Test-Path -LiteralPath $localTool -PathType Leaf) { $localTool } else { $Name }
    }
    $command = @(Get-Command -Name $Explicit -CommandType Application -ErrorAction SilentlyContinue)
    if ($command.Count -ne 1) {
        throw "Required $Name executable '$Explicit' was not found. Provide its path with -FFmpegExecutable/-FFprobeExecutable, or place $Name.exe in bin or PATH."
    }
    return $command[0].Source
}

if ($Task -in @('cut-check', 'reencode-check') -or $FFmpegExecutable) {
    $environment.VIDEO_EDITOR_FFMPEG_PATH = Resolve-TestMediaTool 'ffmpeg' $FFmpegExecutable
}
if ($Task -in @('cut-check', 'reencode-check') -or $FFprobeExecutable) {
    $environment.VIDEO_EDITOR_FFPROBE_PATH = Resolve-TestMediaTool 'ffprobe' $FFprobeExecutable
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
    if ($Task -eq 'check-suites') {
        & (Join-Path $PSScriptRoot 'check-suites.ps1') -Mode $CheckMode -GoExecutable $goCommand.Source
    } elseif ($Task -eq 'native-check') {
        Invoke-Go -Arguments @('vet', '-mod=readonly', '-tags=native_smoke', './internal/desktop', './internal/playback')
        Invoke-Go -Arguments @('test', '-mod=readonly', '-tags=native_smoke', '-count=1', '-v', '-timeout=120s', './internal/desktop', './internal/playback')
    } elseif ($Task -eq 'baseline-build') {
        Invoke-Go -Arguments @('vet', '-mod=readonly', '-tags=native_smoke,preview_baseline', './internal/desktop', './internal/playback')
        Invoke-Go -Arguments @('test', '-mod=readonly', '-tags=native_smoke,preview_baseline', '-run=^TestBaselineDropCounterResets$', './internal/desktop')
        Invoke-Go -Arguments @('test', '-mod=readonly', '-tags=native_smoke,preview_baseline', '-c', '-trimpath', '-ldflags=-s -w -H=windowsgui', '-o', '.cache/preview-baseline.exe', './internal/desktop')
    } elseif ($Task -in @('cut-check', 'reencode-check')) {
        Write-Output "FFmpeg: $env:VIDEO_EDITOR_FFMPEG_PATH"
        Write-Output "ffprobe: $env:VIDEO_EDITOR_FFPROBE_PATH"
        if ($Task -eq 'cut-check') {
            foreach ($fixture in @('VIDEO_EDITOR_CUT_OBS', 'VIDEO_EDITOR_JOIN_AUDIO')) {
                if (-not [Environment]::GetEnvironmentVariable($fixture, 'Process')) {
                    Write-Output "Optional recording checks not configured: $fixture. Synthetic media tests remain required."
                }
            }
            $testPackages = @('./internal/cut')
        } else {
            $testPackages = @('./internal/reencode', './internal/exportqueue', './internal/encodercaps', './internal/ffmpeg')
        }
        Invoke-Go -Arguments (@('vet', '-mod=readonly') + $testPackages)
        Invoke-Go -Arguments (@('test', '-mod=readonly', '-count=1', '-v', '-timeout=5m') + $testPackages)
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
        $windres = Join-Path $compilerDirectory 'windres.exe'
        if (-not (Test-Path -LiteralPath $windres)) { throw 'Missing portable resource compiler: windres.exe' }
        $rcPath = Join-Path $projectRoot 'cmd\video-editor\iridium.rc'
        $sysoPath = Join-Path $projectRoot 'cmd\video-editor\iridium_windows_amd64.syso'
        & $windres -O coff -i $rcPath -o $sysoPath
        if ($LASTEXITCODE -ne 0) { throw "windres failed with exit code $LASTEXITCODE." }
        $versionFlag = if ($Version) { " -X video-editor/internal/update.version=$Version" } else { '' }
        $outputPath = Join-Path $outputDirectory 'iridium.exe'
        Invoke-Go -Arguments @(
            'build', '-mod=readonly', '-trimpath', "-ldflags=-s -w -H=windowsgui$versionFlag",
            '-o', $outputPath, './cmd/video-editor'
        )
        Write-Output "Built $outputPath"
        $diagnosticPath = Join-Path $outputDirectory 'media-tools.exe'
        Invoke-Go -Arguments @(
            'build', '-mod=readonly', '-trimpath', '-ldflags=-s -w',
            '-o', $diagnosticPath, './cmd/media-tools'
        )
        Write-Output "Built $diagnosticPath"
        # Maintainer tool for the release key; not part of the release package.
        $releaseKeyPath = Join-Path $outputDirectory 'release-key.exe'
        Invoke-Go -Arguments @('build', '-mod=readonly', '-trimpath', '-ldflags=-s -w', '-o', $releaseKeyPath, './cmd/release-key')
        Write-Output "Built $releaseKeyPath"
    }
} finally {
    foreach ($name in $previousEnvironment.Keys) {
        [Environment]::SetEnvironmentVariable($name, $previousEnvironment[$name], 'Process')
    }
    Pop-Location
}
