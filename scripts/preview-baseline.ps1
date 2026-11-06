[CmdletBinding()]
param(
    [Parameter(Mandatory=$true)][string]$MediaPath,
    [Parameter(Mandatory=$true)][string]$FFmpeg,
    [Parameter(Mandatory=$true)][string]$FFprobe,
    [Parameter(Mandatory=$true)][string]$ToolchainDirectory,
    [string]$GoExecutable='go',
    [string]$MpvDLL,
    [string]$OutputDirectory,
    [string]$ReuseFixturesFrom,
    [ValidateRange(1,4)][int]$Repeats=2,
    [switch]$Quick,
    [switch]$P0,
    [switch]$Mixed,
    [switch]$SkipExport,
    [ValidateRange(0,128)][int]$ReopenCycles=0,
    [ValidateSet('obs','1440p','all')][string]$Cases='all'
)
Set-StrictMode -Version Latest
$ErrorActionPreference='Stop'
if ($Mixed) { $P0=$true }
. (Join-Path $PSScriptRoot 'sample-benchmark.ps1')
$root=Split-Path -Parent $PSScriptRoot
$inputPath=(Resolve-Path -LiteralPath $MediaPath).Path
$ffmpegPath=(Resolve-Path -LiteralPath $FFmpeg).Path
$ffprobePath=(Resolve-Path -LiteralPath $FFprobe).Path
if (-not $MpvDLL) { $MpvDLL=Join-Path $root 'bin/libmpv-2.dll' }
$dll=(Resolve-Path -LiteralPath $MpvDLL).Path
if (-not $OutputDirectory) { $OutputDirectory=Join-Path $root ('.cache/preview-baseline/'+(Get-Date -Format 'yyyyMMdd-HHmmss')) }
if (Test-Path -LiteralPath $OutputDirectory) { throw 'OutputDirectory must be new; existing results were preserved.' }
$out=(New-Item -ItemType Directory -Path $OutputDirectory).FullName
function Hash([string]$Path) { (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant() }
function MediaInfo([string]$Path) {
    $json=& $ffprobePath -v error -show_format -show_streams -of json -i $Path
    if ($LASTEXITCODE -ne 0) { throw "ffprobe failed: $Path" }
    $json | ConvertFrom-Json
}
function Invoke-FFmpeg([string[]]$Arguments) {
    & $ffmpegPath @Arguments
    if ($LASTEXITCODE -ne 0) { throw 'Fixture generation failed.' }
}
$originalHash=Hash $inputPath
& (Join-Path $PSScriptRoot 'dev.ps1') baseline-build -GoExecutable $GoExecutable -ToolchainDirectory $ToolchainDirectory *> (Join-Path $out 'build.log')
if ($LASTEXITCODE -ne 0) { throw 'Baseline build failed; see build.log.' }
$binary=Join-Path $out 'preview-baseline.exe'
Copy-Item -LiteralPath (Join-Path $root '.cache/preview-baseline.exe') -Destination $binary
& git -C $root diff --binary HEAD | Set-Content -LiteralPath (Join-Path $out 'source.patch') -Encoding UTF8
foreach ($path in (& git -C $root ls-files --others --exclude-standard -- internal/desktop internal/playback scripts)) {
    $destination=Join-Path (Join-Path $out 'untracked-source') $path
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $destination) | Out-Null
    Copy-Item -LiteralPath (Join-Path $root $path) -Destination $destination
}
if ($ReuseFixturesFrom) {
    $retained=Get-Content -Raw -LiteralPath (Join-Path $ReuseFixturesFrom 'manifest.json') | ConvertFrom-Json
    if ($retained.original.sha256 -ne $originalHash) { throw 'Retained fixtures have a different original source.' }
    $retainedMixed=($retained.PSObject.Properties.Name -contains 'mixed') -and $retained.mixed
    if ($retainedMixed -ne [bool]$Mixed) { throw 'Retained fixtures use a different audio workload.' }
    $sources=@($retained.sources)
    foreach ($source in $sources) {
        if ((Hash $source.path) -ne $source.sha256) { throw 'Retained fixture hash mismatch.' }
    }
    $fixtureArguments=$retained.fixtureArguments
} else {
    $synthetic=Join-Path $out 'synthetic-1440p60.mkv'
    $fixtureArguments=@('-v','error','-nostdin','-f','lavfi','-i','testsrc2=size=2560x1440:rate=60')
    if ($Mixed) {
        $obs=$inputPath
        $boxes=@('drawbox=x=0:y=0:w=192:h=32:color=black:t=fill')
        for ($bit=0;$bit -lt 6;$bit++) {
            $x=32*$bit; $mask=1 -shl $bit
            $boxes+="drawbox=x=${x}:y=0:w=32:h=32:color=white:t=fill:enable='bitand(floor(t),$mask)'"
        }
        $fixtureArguments+=@('-f','lavfi','-i','sine=frequency=440:sample_rate=48000','-vf',($boxes -join ','),'-c:a','aac','-af','volume=0.1')
    } else {
        $obs=Join-Path $out 'obs-video-only.mkv'
        Invoke-FFmpeg @('-v','error','-nostdin','-i',$inputPath,'-map','0:v:0','-an','-c:v','copy',$obs)
        $fixtureArguments+='-an'
    }
    $fixtureArguments+=@('-t','45','-c:v','libx264','-preset','ultrafast','-crf','23','-g','120','-keyint_min','120','-sc_threshold','0','-threads','4','-pix_fmt','yuv420p','-color_primaries','bt709','-color_trc','bt709','-colorspace','bt709',$synthetic)
    Invoke-FFmpeg $fixtureArguments
    $sources=@([ordered]@{name='obs';path=$obs;sha256=(Hash $obs);metadata=(MediaInfo $obs)},[ordered]@{name='1440p';path=$synthetic;sha256=(Hash $synthetic);metadata=(MediaInfo $synthetic)})
}
foreach ($source in $sources) {
    if ($Cases -ne 'all' -and $Cases -ne $source.name) { continue }
    $hasAudio=@($source.metadata.streams | Where-Object codec_type -eq 'audio').Count -gt 0
    if ($hasAudio -ne [bool]$Mixed) { throw "Unexpected audio streams in $($source.name)." }
}
$logical=[Environment]::ProcessorCount
$manifest=[ordered]@{
    schema=3;quick=[bool]$Quick;p0=[bool]$P0;mixed=[bool]$Mixed;skipExport=[bool]$SkipExport;reopenCycles=$ReopenCycles;repeats=$Repeats;logicalProcessors=$logical
    original=[ordered]@{path=$inputPath;sha256=$originalHash}
    diagnostic=[ordered]@{path=$binary;sha256=(Hash $binary);tags=@('native_smoke','preview_baseline');optimized=$true}
    release=if(Test-Path -LiteralPath (Join-Path $root 'bin/video-editor.exe')){[ordered]@{path='bin/video-editor.exe';sha256=(Hash (Join-Path $root 'bin/video-editor.exe'))}}else{$null}
    dependencies=@(@('mpv',$dll),@('ffmpeg',$ffmpegPath),@('ffprobe',$ffprobePath)) | ForEach-Object { [ordered]@{name=$_[0];path=$_[1];sha256=(Hash $_[1])} }
    fixtureArguments=$fixtureArguments;sources=$sources
    os=(Get-CimInstance Win32_OperatingSystem | Select-Object Caption,Version,BuildNumber)
    cpu=@(Get-CimInstance Win32_Processor | Select-Object Name,NumberOfLogicalProcessors)
    gpu=@(Get-CimInstance Win32_VideoController | Select-Object Name,DriverVersion,CurrentRefreshRate,CurrentHorizontalResolution,CurrentVerticalResolution)
    sourceRevision=(& git -C $root rev-parse HEAD)
    sourceChanges=(& git -C $root status --short)
    sourceFiles=@((& git -C $root ls-files -co --exclude-standard) | Sort-Object -Unique | ForEach-Object { [ordered]@{path=$_;sha256=(Hash (Join-Path $root $_))} })
}
$manifest | ConvertTo-Json -Depth 15 | Set-Content -LiteralPath (Join-Path $out 'manifest.json') -Encoding UTF8
$names=@('VIDEO_EDITOR_BASELINE_OUTPUT','VIDEO_EDITOR_BASELINE_QUICK','VIDEO_EDITOR_BASELINE_P0','VIDEO_EDITOR_BASELINE_MIXED','VIDEO_EDITOR_BASELINE_SUSTAINED','VIDEO_EDITOR_BASELINE_MARKED','VIDEO_EDITOR_BASELINE_SKIP_EXPORT','VIDEO_EDITOR_BASELINE_REOPEN_CYCLES','VIDEO_EDITOR_MPV_DLL','VIDEO_EDITOR_FFMPEG_PATH','VIDEO_EDITOR_FFPROBE_PATH','VIDEO_EDITOR_SMOKE_VIDEO','TEMP','TMP')
$previous=@{}
foreach ($name in $names) { $previous[$name]=[Environment]::GetEnvironmentVariable($name,'Process') }
try {
    $env:VIDEO_EDITOR_BASELINE_QUICK=if($Quick){'1'}else{'0'}
    $env:VIDEO_EDITOR_BASELINE_P0=if($P0){'1'}else{'0'}
    $env:VIDEO_EDITOR_BASELINE_MIXED=if($Mixed){'1'}else{'0'}
    $env:VIDEO_EDITOR_BASELINE_SKIP_EXPORT=if($SkipExport){'1'}else{'0'}
    $env:VIDEO_EDITOR_BASELINE_REOPEN_CYCLES=if($ReopenCycles){[string]$ReopenCycles}else{''}
    $env:VIDEO_EDITOR_MPV_DLL=$dll
    $env:VIDEO_EDITOR_FFMPEG_PATH=$ffmpegPath
    $env:VIDEO_EDITOR_FFPROBE_PATH=$ffprobePath
    $env:TEMP=Join-Path $root '.cache/tmp'; $env:TMP=$env:TEMP
    $workloads=@('baseline')
    if ($Mixed) { $workloads+='mixed' }
    foreach ($source in $sources) {
        if ($Cases -ne 'all' -and $Cases -ne $source.name) { continue }
        for ($repeat=1;$repeat -le $Repeats;$repeat++) {
            foreach ($workload in $workloads) {
                $sustained=$workload -eq 'mixed'
                $suffix=if($sustained){'-mixed'}else{''}
                $run=(New-Item -ItemType Directory -Path (Join-Path $out "$($source.name)-$repeat$suffix")).FullName
                $env:VIDEO_EDITOR_SMOKE_VIDEO=$source.path
                $env:VIDEO_EDITOR_BASELINE_OUTPUT=Join-Path $run 'events.json'
                $env:VIDEO_EDITOR_BASELINE_SUSTAINED=if($sustained){'1'}else{'0'}
                $env:VIDEO_EDITOR_BASELINE_MARKED=if($Mixed -and -not $sustained -and $source.name -eq '1440p'){'1'}else{'0'}
                Write-Output "Starting $($source.name) repetition $repeat ($workload)."
                $timeout=if($sustained -and -not $Quick){'18m'}else{'6m'}
                $job=Start-Process -FilePath $binary -ArgumentList @('-test.run=^TestPreviewBaseline$','-test.v',"-test.timeout=$timeout") -WorkingDirectory (Join-Path $root 'internal/desktop') -RedirectStandardOutput (Join-Path $run 'stdout.log') -RedirectStandardError (Join-Path $run 'stderr.log') -WindowStyle Hidden -PassThru
                $group=$null
                try {
                    $group=[EditorBenchmarkJob]::new($job.Handle)
                    while (-not $job.HasExited) {
                        $sample=Read-BenchmarkResources $job $group
                        if ($null -ne $sample) {
                            $sample | ConvertTo-Json -Depth 5 -Compress | Add-Content -LiteralPath (Join-Path $run 'resources.jsonl') -Encoding UTF8
                        }
                        Start-Sleep -Milliseconds 500
                    }
                    $job.WaitForExit()
                    $job.ExitCode | Set-Content -LiteralPath (Join-Path $run 'exit-code.txt')
                    if ($job.ExitCode -ne 0) { throw "Baseline failed: $run (exit $($job.ExitCode))." }
                } finally {
                    if (-not $job.HasExited) {
                        if ($null -ne $group) { $group.Terminate() } else { $job.Kill() }
                        $job.WaitForExit()
                    }
                    if ($null -ne $group) { $group.Dispose() }
                    $job.Dispose()
                }
                Write-Output "Completed $run"
            }
        }
    }
} finally {
    foreach ($name in $names) { [Environment]::SetEnvironmentVariable($name,$previous[$name],'Process') }
    if ((Hash $inputPath) -ne $originalHash) { throw 'Original media hash changed during validation.' }
}
& (Join-Path $PSScriptRoot 'analyze-preview-baseline.ps1') -Directory $out
Write-Output "Baseline results: $out"
