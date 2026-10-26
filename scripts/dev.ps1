<#
.SYNOPSIS
Formats and checks the Go project, or builds the Windows release executables.
.EXAMPLE
powershell -NoProfile -ExecutionPolicy RemoteSigned -File .\scripts\dev.ps1 check
.EXAMPLE
powershell -NoProfile -ExecutionPolicy RemoteSigned -File .\scripts\dev.ps1 build -GoExecutable C:\Go\bin\go.exe
#>
[CmdletBinding()]
param(
    [Parameter(Position = 0)]
    [ValidateSet('check', 'build')]
    [string]$Task = 'check',

    [string]$GoExecutable = 'go'
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$goCommand = Get-Command -Name $GoExecutable -CommandType Application -ErrorAction SilentlyContinue
if (-not $goCommand) {
    throw 'Go was not found. Install Go 1.27.3 or provide -GoExecutable with its executable path.'
}

$projectRoot = Split-Path -Parent $PSScriptRoot
$cacheRoot = Join-Path $projectRoot '.cache'
$configRoot = Join-Path $cacheRoot 'config'
$environment = @{
    APPDATA = $configRoot
    CGO_ENABLED = '0'
    GOARCH = 'amd64'
    GOCACHE = Join-Path $cacheRoot 'build'
    GOENV = 'off'
    GOMODCACHE = Join-Path $cacheRoot 'mod'
    GOOS = 'windows'
    GOPATH = Join-Path $cacheRoot 'gopath'
    GOROOT = $null
    GOTMPDIR = Join-Path $cacheRoot 'tmp'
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
    if ($Task -eq 'check') {
        Invoke-Go -Arguments @('mod', 'verify')
        Invoke-Go -Arguments @('fmt', './...')
        Invoke-Go -Arguments @('vet', '-mod=readonly', './...')
        Invoke-Go -Arguments @('test', '-mod=readonly', './...')
    } else {
        $outputDirectory = Join-Path $projectRoot 'bin'
        New-Item -ItemType Directory -Force -Path $outputDirectory | Out-Null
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
