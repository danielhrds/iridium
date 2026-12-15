[CmdletBinding()]
param(
    [Parameter(Mandatory)]
    [string]$GoExecutable,

    [Parameter(Mandatory)]
    [ValidateSet('Quick', 'Standard', 'Full')]
    [string]$Mode
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$root = Split-Path -Parent $PSScriptRoot
$racePackages = @(
    'video-editor/internal/desktop'
    'video-editor/internal/exportqueue'
    'video-editor/internal/playback'
    'video-editor/internal/reencode'
)
$runtimePaths = @{
    VIDEO_EDITOR_FFMPEG_PATH = 'bin\ffmpeg.exe'
    VIDEO_EDITOR_FFPROBE_PATH = 'bin\ffprobe.exe'
    VIDEO_EDITOR_MPV_DLL = 'bin\libmpv-2.dll'
}
$recordings = @('VIDEO_EDITOR_CUT_OBS', 'VIDEO_EDITOR_JOIN_AUDIO', 'VIDEO_EDITOR_FRACTIONAL_VIDEO', 'VIDEO_EDITOR_PNG_OBS')
$optIns = @(
    [pscustomobject]@{ Package = 'cut'; Test = 'TestJoinRealAV1'; Setting = 'VIDEO_EDITOR_CUT_OBS'; Profile = $false }
    [pscustomobject]@{ Package = 'cut'; Test = 'TestJoinRealAV1Audio'; Setting = 'VIDEO_EDITOR_JOIN_AUDIO'; Profile = $false }
    [pscustomobject]@{ Package = 'frame'; Test = 'TestPNGOBS'; Setting = 'VIDEO_EDITOR_PNG_OBS'; Profile = $false }
    [pscustomobject]@{ Package = 'desktop'; Test = 'TestP0OBSWorkflow'; Setting = 'VIDEO_EDITOR_CUT_OBS'; Profile = $false }
    [pscustomobject]@{ Package = 'desktop'; Test = 'TestFractionalKeyframeChoicesPrepareAndExport'; Setting = 'VIDEO_EDITOR_FRACTIONAL_VIDEO'; Profile = $false }
    [pscustomobject]@{ Package = 'desktop'; Test = 'TestJoinNativeSourceEnd'; Setting = 'VIDEO_EDITOR_FRACTIONAL_VIDEO'; Profile = $false }
    [pscustomobject]@{ Package = 'desktop'; Test = 'TestHardwareEncodeNativeWorkflow'; Setting = ''; Profile = $false }
    [pscustomobject]@{ Package = 'exportqueue'; Test = 'TestHardwareProcessCancellationIntegration'; Setting = ''; Profile = $false }
    [pscustomobject]@{ Package = 'reencode'; Test = 'TestHardwareExportIntegration'; Setting = ''; Profile = $false }
    [pscustomobject]@{ Package = 'desktop'; Test = 'TestPreviewBaseline'; Setting = 'VIDEO_EDITOR_BASELINE_OUTPUT'; Profile = $true }
    [pscustomobject]@{ Package = 'desktop'; Test = 'TestPreviewCompositionProfile'; Setting = 'VIDEO_EDITOR_COMPOSITION_PROFILE'; Profile = $true }
    [pscustomobject]@{ Package = 'desktop'; Test = 'TestTimelineSeekProfile'; Setting = 'VIDEO_EDITOR_SEEK_PROFILE'; Profile = $true }
    [pscustomobject]@{ Package = 'desktop'; Test = 'TestImportedAudioClockBaseline'; Setting = 'VIDEO_EDITOR_AUDIO_DRIFT_OUTPUT'; Profile = $true }
    [pscustomobject]@{ Package = 'desktop'; Test = 'TestImportedAudioClockAlignment'; Setting = 'VIDEO_EDITOR_AUDIO_DRIFT_OUTPUT'; Profile = $true }
    [pscustomobject]@{ Package = 'desktop'; Test = 'TestViewerModeCapture'; Setting = 'VIDEO_EDITOR_VIEWER_CAPTURE'; Profile = $true }
    [pscustomobject]@{ Package = 'desktop'; Test = 'TestViewerSwitchLatency'; Setting = 'VIDEO_EDITOR_VIEWER_SWITCH_ROUNDS'; Profile = $true }
)

function New-TestPattern([string[]]$Names) {
    return '^(' + ($Names -join '|') + ')$'
}

function Set-ProcessSettings([hashtable]$Settings) {
    foreach ($key in $Settings.Keys) {
        if ($null -eq $Settings[$key]) {
            Remove-Item -LiteralPath ("Env:" + $key) -ErrorAction SilentlyContinue
        } else {
            [Environment]::SetEnvironmentVariable($key, $Settings[$key], 'Process')
        }
    }
}

function Resolve-CheckFile([string]$Setting, [string]$DefaultPath) {
    $path = [Environment]::GetEnvironmentVariable($Setting, 'Process')
    if (-not $path) { $path = $DefaultPath }
    if (-not $path -or -not (Test-Path -LiteralPath $path -PathType Leaf)) {
        throw "Required file '$path' was not found. Set $Setting to an existing file."
    }
    return (Resolve-Path -LiteralPath $path).Path
}

function Confirm-Fixtures {
    $fixtureDirectory = Join-Path $root '.cache\media-fixtures\fnd07-final\first'
    $recipes = Get-Content -Raw -Encoding UTF8 -LiteralPath (Join-Path $PSScriptRoot 'media-fixtures.json') | ConvertFrom-Json
    $missing = @(foreach ($recipe in $recipes) {
        $path = Join-Path $fixtureDirectory $recipe.file
        if (-not (Test-Path -LiteralPath $path -PathType Leaf)) { $path }
    })
    if ($missing.Count) {
        $generate = '.\scripts\media-fixtures.ps1 generate -OutputDirectory .cache\media-fixtures\fnd07-final -FFmpegExecutable .\bin\ffmpeg.exe -FFprobeExecutable .\bin\ffprobe.exe'
        throw "Missing required media fixtures: $($missing -join ', '). From the repository root run $generate when its output directory is absent. Restore missing files if that directory already exists."
    }
    return $fixtureDirectory
}

function Invoke-CheckVet([string[]]$Arguments) {
    & $GoExecutable vet -mod=readonly @Arguments
    if ($LASTEXITCODE -ne 0) { throw "go vet $($Arguments -join ' ') failed with exit code $LASTEXITCODE." }
}

function Invoke-TestSuite([string]$Label, [string[]]$Arguments, [switch]$RejectSkips) {
    Write-Output "[$Label]"
    $counts = @{}
    $logs = @{}
    $failedTests = @{}
    $skipped = New-Object 'System.Collections.Generic.List[string]'
    $failed = New-Object 'System.Collections.Generic.List[string]'
    & $GoExecutable test -mod=readonly -json -count=1 @Arguments | ForEach-Object {
        $event = ConvertFrom-Json -InputObject $_
        $action = $event.Action
        if ($action -eq 'build-output') {
            Write-Output $event.Output.TrimEnd()
            return
        }
        if (-not $event.PSObject.Properties['Package']) { return }
        $package = $event.Package
        if (-not $counts.ContainsKey($package)) {
            $counts[$package] = @{ pass = 0; fail = 0; skip = 0 }
            $logs[$package] = New-Object 'System.Collections.Generic.List[object]'
        }
        if ($action -eq 'output') {
            if ($event.Output -notmatch '^\s*(=== |--- (PASS|SKIP):)') {
                $logs[$package].Add($event)
            }
        } elseif ($event.PSObject.Properties['Test'] -and $counts[$package].ContainsKey($action)) {
            $counts[$package][$action]++
            if ($action -eq 'skip') { $skipped.Add("$package/$($event.Test)") }
            if ($action -eq 'fail') { $failedTests["$package/$($event.Test)"] = $true }
        } elseif ($action -eq 'fail') {
            $failed.Add($package)
        }
    }
    $exitCode = $LASTEXITCODE
    $total = 0
    foreach ($package in ($counts.Keys | Sort-Object)) {
        $result = $counts[$package]
        $total += $result.pass + $result.fail + $result.skip
        Write-Output ('{0}: {1} passed, {2} failed, {3} skipped' -f $package, $result.pass, $result.fail, $result.skip)
    }
    foreach ($package in $failed) {
        foreach ($event in $logs[$package]) {
            if (-not $event.PSObject.Properties['Test'] -or $failedTests.ContainsKey("$package/$($event.Test)")) {
                Write-Output $event.Output.TrimEnd()
            }
        }
    }
    foreach ($test in $skipped) {
        if ($RejectSkips) { Write-Output "Required test skipped: $test" }
    }
    if ($exitCode -ne 0) { throw "go test ($Label) failed with exit code $exitCode." }
    if ($RejectSkips -and $skipped.Count) { throw "$Label skipped $($skipped.Count) required tests." }
    if ($total -eq 0) { throw "go test ($Label) reported no tests." }
}

function Invoke-OptIns([string]$ProfileVideo) {
    foreach ($setting in $recordings) {
        if ([Environment]::GetEnvironmentVariable($setting, 'Process')) {
            [Environment]::SetEnvironmentVariable($setting, (Resolve-CheckFile $setting), 'Process')
        }
    }

    $selected = @($optIns | Where-Object {
        -not $_.Setting -or [Environment]::GetEnvironmentVariable($_.Setting, 'Process')
    })
    # These settings also enable extra work inside standard tests.
    if ($env:VIDEO_EDITOR_CUT_OBS) {
        $selected += @(
            [pscustomobject]@{ Package = 'cut'; Test = 'TestCutInspectionIntegration'; Profile = $false }
            [pscustomobject]@{ Package = 'cut'; Test = 'TestTrimExportIntegration'; Profile = $false }
        )
    }
    if ($env:VIDEO_EDITOR_SMOKE_BASELINE -eq '1') {
        $selected += [pscustomobject]@{ Package = 'desktop'; Test = 'TestMpvD3D11Smoke'; Profile = $false }
    }
    foreach ($group in ($selected | Where-Object { -not $_.Profile } | Group-Object Package)) {
        $run = New-TestPattern $group.Group.Test
        $testArgs = @('-timeout=12m', "-run=$run", "./internal/$($group.Name)")
        if ("video-editor/internal/$($group.Name)" -in $racePackages) { $testArgs += '-race' }
        if ($group.Name -eq 'desktop') { $testArgs += @('-p', '1', '-tags=native_smoke') }
        Invoke-TestSuite "Opt-in $($group.Name)" $testArgs
    }

    $profiles = @($selected | Where-Object {
        if (-not $_.Profile) { return $false }
        if ($_.Setting -eq 'VIDEO_EDITOR_AUDIO_DRIFT_OUTPUT') {
            return $env:VIDEO_EDITOR_AUDIO_DRIFT_MEDIA -and $env:VIDEO_EDITOR_AUDIO_DRIFT_SCENARIO -and
                ($env:VIDEO_EDITOR_AUDIO_DRIFT_SCENARIO -ne 'f' -or $env:VIDEO_EDITOR_CUT_OBS)
        }
        return [bool]$ProfileVideo
    })
    if ($profiles.Count -eq 0) { return }
    if ($profiles | Where-Object { $_.Setting -ne 'VIDEO_EDITOR_AUDIO_DRIFT_OUTPUT' }) {
        $env:VIDEO_EDITOR_SMOKE_VIDEO = $ProfileVideo
        $env:VIDEO_EDITOR_SMOKE_VIDEO = Resolve-CheckFile 'VIDEO_EDITOR_SMOKE_VIDEO'
    }
    $driftOutput = $env:VIDEO_EDITOR_AUDIO_DRIFT_OUTPUT
    $includeCounterCheck = $true
    foreach ($profile in $profiles) {
        $names = @($profile.Test)
        if ($includeCounterCheck) {
            $names += 'TestBaselineDropCounterResets'
            $includeCounterCheck = $false
        }
        if ($profile.Setting -eq 'VIDEO_EDITOR_AUDIO_DRIFT_OUTPUT') {
            $env:VIDEO_EDITOR_AUDIO_DRIFT_OUTPUT = Join-Path $driftOutput $profile.Test
        }
        $run = New-TestPattern $names
        Invoke-TestSuite "Opt-in $($profile.Test)" @('-p', '1', '-tags=native_smoke,preview_baseline', '-timeout=25m', "-run=$run", './internal/desktop')
    }
}

$optionalSettings = @($optIns.Setting | Where-Object { $_ }) + 'VIDEO_EDITOR_SMOKE_BASELINE'
$allSettings = @($runtimePaths.Keys) + $optionalSettings + @('VIDEO_EDITOR_SMOKE_VIDEO', 'VIDEO_EDITOR_REQUIRE_MEDIA')
$previous = @{}
foreach ($key in $allSettings) {
    $previous[$key] = [Environment]::GetEnvironmentVariable($key, 'Process')
}

try {
    $settings = @{}
    foreach ($key in $optionalSettings) { $settings[$key] = $null }
    if ($Mode -eq 'Quick') {
        foreach ($key in $runtimePaths.Keys) { $settings[$key] = $null }
        $settings.VIDEO_EDITOR_SMOKE_VIDEO = $null
        $settings.VIDEO_EDITOR_REQUIRE_MEDIA = $null
    } else {
        foreach ($key in ($runtimePaths.Keys | Sort-Object)) {
            $settings[$key] = Resolve-CheckFile $key (Join-Path $root $runtimePaths[$key])
        }
        $settings.VIDEO_EDITOR_SMOKE_VIDEO = Join-Path (Confirm-Fixtures) '1080p60.mp4'
        $settings.VIDEO_EDITOR_REQUIRE_MEDIA = '1'
    }
    Set-ProcessSettings $settings

    $gofmt = Join-Path (Split-Path -Parent $GoExecutable) 'gofmt.exe'
    $unformatted = @(& $gofmt -l . | Where-Object { $_ -notmatch '^(?:\.[\\/])?\.cache[\\/]' })
    if ($LASTEXITCODE -ne 0) { throw "gofmt failed with exit code $LASTEXITCODE." }
    if ($unformatted.Count) {
        $unformatted | Write-Output
        throw 'Run gofmt on the listed project files.'
    }
    Invoke-CheckVet @('./...')
    $skip = New-TestPattern $optIns.Test
    if ($Mode -eq 'Quick') {
        Invoke-TestSuite 'Unit tests' @('-timeout=5m', '-run=.', "-skip=$skip", './...')
        return
    }

    Invoke-CheckVet @('-tags=native_smoke', './...')
    $packages = @(& $GoExecutable list -mod=readonly ./...)
    if ($LASTEXITCODE -ne 0) { throw "go list failed with exit code $LASTEXITCODE." }
    $regular = @($packages | Where-Object { $_ -notin $racePackages })
    Invoke-TestSuite 'Standard tests' (@('-timeout=12m', '-run=.', "-skip=$skip") + $regular) -RejectSkips
    Invoke-TestSuite 'Standard tests with race detector' (@('-timeout=12m', '-race', '-p', '1', '-tags=native_smoke', '-run=.', "-skip=$skip") + $racePackages) -RejectSkips

    if ($Mode -eq 'Full') {
        $settings = @{ VIDEO_EDITOR_REQUIRE_MEDIA = $null }
        foreach ($key in $optionalSettings) { $settings[$key] = $previous[$key] }
        Set-ProcessSettings $settings
        Invoke-OptIns $previous.VIDEO_EDITOR_SMOKE_VIDEO
    }
} finally {
    Set-ProcessSettings $previous
}
