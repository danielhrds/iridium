<#
.SYNOPSIS
Runs the standard Windows checks for iridium.
.PARAMETER Quick
Checks formatting, runs go vet, and runs tests without media or native smoke tests.
.PARAMETER Full
Runs the standard suite and the opt-in tests whose inputs are configured.
.PARAMETER GoExecutable
Path to Go. Falls back to VIDEO_EDITOR_GO_EXECUTABLE, then PATH.
.PARAMETER ToolchainDirectory
Root of the pinned w64devkit. Falls back to VIDEO_EDITOR_TOOLCHAIN_DIRECTORY, then PATH.
#>
[CmdletBinding(DefaultParameterSetName = 'Standard')]
param(
    [Parameter(ParameterSetName = 'Quick')]
    [switch]$Quick,

    [Parameter(ParameterSetName = 'Full')]
    [switch]$Full,

    [string]$GoExecutable,
    [string]$ToolchainDirectory
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$mode = if ($Quick) { 'Quick' } elseif ($Full) { 'Full' } else { 'Standard' }
& (Join-Path $PSScriptRoot 'dev.ps1') check-suites -CheckMode $mode -GoExecutable $GoExecutable -ToolchainDirectory $ToolchainDirectory
