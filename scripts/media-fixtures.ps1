<#
.SYNOPSIS
Generates and verifies synthetic fixtures; generated files remain in .cache by default.
.EXAMPLE
powershell -NoProfile -ExecutionPolicy RemoteSigned -File .\scripts\media-fixtures.ps1 -FFmpegExecutable C:\Tools\ffmpeg.exe -FFprobeExecutable C:\Tools\ffprobe.exe -CheckReproducibility
.EXAMPLE
powershell -NoProfile -ExecutionPolicy RemoteSigned -File .\scripts\media-fixtures.ps1 verify -OutputDirectory .cache\media-fixtures\RUN -FFmpegExecutable C:\Tools\ffmpeg.exe -FFprobeExecutable C:\Tools\ffprobe.exe
#>
[CmdletBinding()]
param(
    [Parameter(Position = 0)]
    [ValidateSet('generate', 'verify')]
    [string]$Task = 'generate',

    [string]$FFmpegExecutable = 'ffmpeg',
    [string]$FFprobeExecutable = 'ffprobe',
    [string]$OutputDirectory,
    [switch]$CheckReproducibility
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$invariantCulture = [Globalization.CultureInfo]::InvariantCulture

if ($Task -eq 'verify' -and $CheckReproducibility) {
    throw '-CheckReproducibility applies to generation; use generate to encode two matching sets.'
}

function Invoke-MediaTool {
    param([string]$Executable, [string[]]$Arguments)

    $ErrorActionPreference = 'Continue'
    $output = @(& $Executable @Arguments 2>&1)
    $exitCode = $LASTEXITCODE
    $text = ($output | ForEach-Object { $_.ToString() }) -join "`n"

    if ($exitCode -ne 0) {
        throw "$Executable failed with exit code ${exitCode}: $text"
    }

    return $text
}

function Resolve-MediaTool {
    param([string]$Name)

    $command = Get-Command -Name $Name -CommandType Application -ErrorAction SilentlyContinue
    if (-not $command) {
        throw "Media tool '$Name' was not found. Provide its executable path."
    }

    return [ordered]@{
        path = $command.Source
        sha256 = (Get-FileHash -Algorithm SHA256 -LiteralPath $command.Source).Hash
        version = (Invoke-MediaTool $command.Source @('-hide_banner', '-version'))
    }
}

function Get-FixtureArguments {
    param($Recipe)

    $arguments = @(
        '-hide_banner', '-v', 'error', '-nostdin', '-n', '-filter_threads', '1',
        '-f', 'lavfi', '-i', "testsrc2=size=$($Recipe.width)x$($Recipe.height):rate=$($Recipe.fps)"
    )

    foreach ($frequency in $Recipe.audio) {
        $arguments += @('-f', 'lavfi', '-i', "sine=frequency=${frequency}:sample_rate=48000")
    }

    $arguments += @('-map', '0:v:0')
    for ($index = 0; $index -lt $Recipe.audio.Count; $index++) {
        $arguments += @('-map', "$($index + 1):a:0")
    }

    $arguments += @(
        '-t', [string]$Recipe.seconds, '-map_metadata', '-1', '-fflags', '+bitexact',
        '-c:v', $Recipe.encoder, '-threads:v', '1', '-flags:v', '+bitexact',
        '-pix_fmt', 'yuv420p', '-g', [string]$Recipe.gop
    )

    if ($Recipe.encoder -eq 'libx264') {
        $arguments += @('-preset', 'ultrafast', '-crf', '28', '-bf', '2', '-sc_threshold', '0', '-x264-params', 'open-gop=0')
    } else {
        $arguments += @('-q:v', '5', '-bf', '0', '-sc_threshold', '0')
    }

    if ($Recipe.cadence -eq 'half_after_one_second') {
        $arguments += @('-vf', "select=lt(n\,$($Recipe.fps))+not(mod(n\,2))", '-fps_mode', 'vfr')
    } else {
        $arguments += @('-fps_mode', 'cfr')
    }

    if ($Recipe.audio.Count -gt 0) {
        $arguments += @('-c:a', 'aac', '-b:a', '96k', '-threads:a', '1', '-flags:a', '+bitexact')
        for ($index = 0; $index -lt $Recipe.audio.Count; $index++) {
            $title = if ($index -eq 0) { 'Game' } else { 'Microphone' }
            $arguments += @("-metadata:s:a:$index", "title=$title")
        }
    }

    return $arguments + @('-f', $Recipe.container)
}

function Assert-Fixture {
    param($Recipe, [string]$Path)

    $metadataEntries = 'format=format_name,duration:stream=index,codec_type,codec_name,width,height,time_base,sample_rate,channels:stream_tags=title'
    $metadata = Invoke-MediaTool $ffprobe.path @('-v', 'error', '-protocol_whitelist', 'file', '-show_entries', $metadataEntries, '-of', 'json', '-i', $Path) | ConvertFrom-Json
    $videos = @($metadata.streams | Where-Object { $_.codec_type -eq 'video' })
    $audio = @($metadata.streams | Where-Object { $_.codec_type -eq 'audio' })

    if ($videos.Count -ne 1 -or $audio.Count -ne $Recipe.audio.Count -or $metadata.streams.Count -ne (1 + $Recipe.audio.Count)) {
        throw "$($Recipe.file): unexpected stream layout."
    }

    $video = $videos[0]
    if ($video.index -ne 0 -or $video.codec_name -ne $Recipe.codec -or $video.width -ne $Recipe.width -or $video.height -ne $Recipe.height) {
        throw "$($Recipe.file): incorrect video codec, index or dimensions."
    }

    if ($Recipe.container -eq 'mp4' -and $metadata.format.format_name -notmatch '(^|,)mp4(,|$)') {
        throw "$($Recipe.file): not an MP4 container."
    }

    if ($Recipe.container -eq 'matroska' -and $metadata.format.format_name -notmatch '(^|,)matroska(,|$)') {
        throw "$($Recipe.file): not a Matroska container."
    }

    $duration = [double]::Parse($metadata.format.duration, $invariantCulture)
    if ([Math]::Abs($duration - $Recipe.seconds) -gt 0.06) {
        throw "$($Recipe.file): unexpected duration $duration."
    }

    for ($index = 0; $index -lt $audio.Count; $index++) {
        if ($audio[$index].index -ne ($index + 1) -or $audio[$index].codec_name -ne 'aac' -or $audio[$index].sample_rate -ne '48000' -or $audio[$index].channels -ne 1) {
            throw "$($Recipe.file): incorrect audio stream $index."
        }

        if ($Recipe.container -eq 'matroska') {
            $title = if ($index -eq 0) { 'Game' } else { 'Microphone' }
            if ($audio[$index].tags.title -ne $title) {
                throw "$($Recipe.file): lost audio stream title."
            }
        }
    }

    $frameData = Invoke-MediaTool $ffprobe.path @('-v', 'error', '-protocol_whitelist', 'file', '-select_streams', 'v:0', '-show_frames', '-show_entries', 'frame=best_effort_timestamp,key_frame', '-of', 'json', '-i', $Path) | ConvertFrom-Json
    $frames = @($frameData.frames)
    $expectedFrames = [int]($Recipe.fps * $Recipe.seconds)
    if ($Recipe.cadence -eq 'half_after_one_second') {
        $expectedFrames = [int]($Recipe.fps + ($expectedFrames - $Recipe.fps) / 2)
    }

    if ($frames.Count -ne $expectedFrames) {
        throw "$($Recipe.file): expected $expectedFrames decoded video frames, got $($frames.Count)."
    }

    $timeBase = $video.time_base.Split('/')
    $numerator, $denominator = [int64]$timeBase[0], [int64]$timeBase[1]
    $firstPTS = [int64]$frames[0].best_effort_timestamp
    $previousPTS = $firstPTS - 1
    $keyframes = @()

    for ($index = 0; $index -lt $frames.Count; $index++) {
        $pts = [int64]$frames[$index].best_effort_timestamp
        if ($pts -le $previousPTS) {
            throw "$($Recipe.file): video presentation timestamps are not increasing."
        }

        $sourceFrame = $index
        if ($Recipe.cadence -eq 'half_after_one_second' -and $index -ge $Recipe.fps) {
            $sourceFrame = $Recipe.fps + 2 * ($index - $Recipe.fps)
        }

        # Matroska quantizes the requested cadence to its stream time base.
        $errorTicks = [Math]::Abs(($pts - $firstPTS) * $numerator * $Recipe.fps - $sourceFrame * $denominator)
        if ($errorTicks -gt ($numerator * $Recipe.fps)) {
            throw "$($Recipe.file): incorrect presentation time at frame $index."
        }

        if ($frames[$index].key_frame -eq 1) {
            $keyframes += $index
        }

        $previousPTS = $pts
    }

    $expectedKeys = @(for ($index = 0; $index -lt $expectedFrames; $index += $Recipe.gop) { $index })
    if (($keyframes -join ',') -ne ($expectedKeys -join ',')) {
        throw "$($Recipe.file): keyframes [$($keyframes -join ',')] differ from expected [$($expectedKeys -join ',')]."
    }

    Invoke-MediaTool $ffmpeg.path @('-hide_banner', '-v', 'error', '-nostdin', '-xerror', '-protocol_whitelist', 'file', '-i', $Path, '-map', '0:v:0', '-map', '0:a?', '-f', 'null', '-') | Out-Null

    return [ordered]@{
        file = $Recipe.file
        bytes = (Get-Item -LiteralPath $Path).Length
        sha256 = (Get-FileHash -Algorithm SHA256 -LiteralPath $Path).Hash
        video_frames = $frames.Count
        keyframe_indices = $keyframes
        first_video_pts = $firstPTS
        last_video_pts = $previousPTS
        time_base = $video.time_base
        metadata = $metadata
    }
}

$previousReport = [Environment]::GetEnvironmentVariable('FFREPORT', 'Process')
try {
    [Environment]::SetEnvironmentVariable('FFREPORT', $null, 'Process')
    $ffmpeg = Resolve-MediaTool $FFmpegExecutable
    $ffprobe = Resolve-MediaTool $FFprobeExecutable

    $recipePath = Join-Path $PSScriptRoot 'media-fixtures.json'
    $recipes = Get-Content -Raw -Encoding UTF8 -LiteralPath $recipePath | ConvertFrom-Json
    $recipeHash = (Get-FileHash -Algorithm SHA256 -LiteralPath $recipePath).Hash
    $generatorHash = (Get-FileHash -Algorithm SHA256 -LiteralPath $PSCommandPath).Hash

    if (-not $OutputDirectory) {
        if ($Task -eq 'verify') {
            throw 'Verification requires -OutputDirectory pointing to an existing fixture run.'
        }

        $runID = [DateTime]::UtcNow.ToString('yyyyMMdd-HHmmss') + '-' + [Guid]::NewGuid().ToString('N').Substring(0, 8)
        $OutputDirectory = Join-Path (Split-Path -Parent $PSScriptRoot) ".cache\media-fixtures\$runID"
    }

    $OutputDirectory = [IO.Path]::GetFullPath($OutputDirectory)
    $manifestPath = Join-Path $OutputDirectory 'manifest.json'

    if ($Task -eq 'verify') {
        $manifest = Get-Content -Raw -Encoding UTF8 -LiteralPath $manifestPath | ConvertFrom-Json
        if ($manifest.generator_sha256 -ne $generatorHash -or $manifest.recipes_sha256 -ne $recipeHash -or $manifest.ffmpeg.sha256 -ne $ffmpeg.sha256 -or $manifest.ffprobe.sha256 -ne $ffprobe.sha256) {
            throw 'Fixture recipes or tool builds differ from the recorded manifest.'
        }

        if ($manifest.fixtures.Count -ne $recipes.Count) {
            throw 'Incomplete fixture manifest.'
        }

        for ($index = 0; $index -lt $recipes.Count; $index++) {
            $path = Join-Path $OutputDirectory ('first\' + $recipes[$index].file)
            if ($manifest.fixtures[$index].file -ne $recipes[$index].file -or (Get-FileHash -Algorithm SHA256 -LiteralPath $path).Hash -ne $manifest.fixtures[$index].sha256) {
                throw "Fixture hash mismatch: $($recipes[$index].file)."
            }

            Assert-Fixture $recipes[$index] $path | Out-Null
            Write-Output "Verified $($recipes[$index].file)"
        }

        return
    }

    if (Test-Path -LiteralPath $OutputDirectory) {
        throw 'Output directory already exists; select a new directory to preserve previous fixtures.'
    }

    [IO.Directory]::CreateDirectory((Join-Path $OutputDirectory 'first')) | Out-Null
    $fixtures = @()

    foreach ($recipe in $recipes) {
        $arguments = @(Get-FixtureArguments $recipe)
        $path = Join-Path $OutputDirectory ('first\' + $recipe.file)
        Invoke-MediaTool $ffmpeg.path ($arguments + @($path)) | Out-Null

        $verified = Assert-Fixture $recipe $path
        $verified['arguments'] = $arguments + @($recipe.file)
        $fixtures += $verified
        Write-Output "Generated and verified $($recipe.file)"
    }

    if ($CheckReproducibility) {
        [IO.Directory]::CreateDirectory((Join-Path $OutputDirectory 'repeat')) | Out-Null
        for ($index = 0; $index -lt $recipes.Count; $index++) {
            $recipe = $recipes[$index]
            $path = Join-Path $OutputDirectory ('repeat\' + $recipe.file)
            $arguments = @(Get-FixtureArguments $recipe)
            Invoke-MediaTool $ffmpeg.path ($arguments + @($path)) | Out-Null

            $repeated = Assert-Fixture $recipe $path
            if ($repeated.sha256 -ne $fixtures[$index].sha256) {
                throw "Fixture is not byte-reproducible with this build: $($recipe.file)."
            }

            Write-Output "Reproduced $($recipe.file) with identical SHA256"
        }
    }

    $manifest = [ordered]@{
        generator_sha256 = $generatorHash
        recipes_sha256 = $recipeHash
        ffmpeg = $ffmpeg
        ffprobe = $ffprobe
        byte_reproducibility_checked = [bool]$CheckReproducibility
        fixtures = $fixtures
    }

    [IO.File]::WriteAllText($manifestPath, ($manifest | ConvertTo-Json -Depth 12), (New-Object Text.UTF8Encoding($false)))
    Write-Output "Fixture manifest: $manifestPath"
} finally {
    [Environment]::SetEnvironmentVariable('FFREPORT', $previousReport, 'Process')
}
