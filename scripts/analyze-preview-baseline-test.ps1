$ErrorActionPreference='Stop'
$root=Join-Path (Split-Path -Parent $PSScriptRoot) ('.cache/baseline-analysis-test/'+[guid]::NewGuid().ToString())
$run=(New-Item -ItemType Directory -Path (Join-Path $root 'fixture-1')).FullName
@{quick=$false;logicalProcessors=2} | ConvertTo-Json | Set-Content (Join-Path $root 'manifest.json')
$hostStart=@{Presents=1;PresentNS=0;Inputs=0;FocusLosses=0;Resizes=0}
$hostEnd=@{Presents=3;PresentNS=1000000;Inputs=0;FocusLosses=0;Resizes=0}
$videoStart=@{Renders=1;VideoDrops=9;DecoderDrops=0;VideoResets=0;DecoderResets=0}
$videoEnd=@{Renders=3;VideoDrops=15;DecoderDrops=0;VideoResets=2;DecoderResets=0}
$events=@{
    Error='';TraceTruncated=$false
    Phases=@(@{Name='playback';Start='2026-01-01T00:00:00.500Z';End='2026-01-01T00:00:01.500Z';Seconds=1;HostStart=$hostStart;HostEnd=$hostEnd;VideoStart=$videoStart;VideoEnd=$videoEnd;State=@{Decoder='test'};HeapBytes=1048576})
    Presents=@(@{Count=1;EndNS=0},@{Count=2;EndNS=50000000},@{Count=3;EndNS=100000000})
    Seeks=@(1,2,3,100 | ForEach-Object { @{RestartMS=$_;ObservedCompletionMS=$_+5} })
    FinalVideo=@{VideoDrops=15;DecoderDrops=0;VideoResets=2;DecoderResets=0}
}
$events.Seeks[0].FramePresentMS=30
$events.Seeks[2].FramePresentMS=40
$events | ConvertTo-Json -Depth 8 | Set-Content (Join-Path $run 'events.json')
for($i=0;$i -lt 3;$i++) {
    @{time="2026-01-01T00:00:0$i.000Z";cpuSeconds=$i*0.5;jobCPUSeconds=$i*0.75;workingSet=(100+$i*100)*1MB;privateBytes=64MB;dedicatedGPU=16MB;sharedGPU=4MB;handles=100;childPrivateBytes=32MB;childWorkingSet=16MB;childDedicatedGPU=0;childSharedGPU=0;totalProcesses=3} | ConvertTo-Json -Compress | Add-Content (Join-Path $run 'resources.jsonl')
}
& (Join-Path $PSScriptRoot 'analyze-preview-baseline.ps1') -Directory $root | Out-Null
$summary=Get-Content -Raw (Join-Path $root 'summary.json') | ConvertFrom-Json
$phase=$summary.phases[0]; $seek=$summary.seeks[0]
if ([math]::Abs($phase.CPUPercent-25) -gt 0.001 -or [math]::Abs($phase.WorkingSetMeanMiB-200) -gt 0.001 -or $phase.CPUCoveredSeconds -ne 1) { throw 'Incorrect phase-edge CPU/memory integration.' }
if ($phase.ProcessTreeCPUPercent -ne 37.5 -or $phase.ChildrenCPUPercent -ne 12.5 -or $phase.ChildrenPrivatePeakMiB -ne 32 -or $phase.ChildrenWorkingSetPeakMiB -ne 16) { throw 'Incorrect child-process accounting.' }
if ($phase.PresentsPerSecond -ne 2 -or $phase.PresentIntervalP95MS -ne 50 -or $phase.VideoDrops -ne 6 -or $phase.VideoResets -ne 2 -or $phase.Contaminated) { throw 'Incorrect pacing/drop/contamination summary.' }
if ($seek.RestartP50MS -ne 2 -or $seek.RestartP95MS -ne 100 -or $seek.ObservedCompletionP50MS -ne 7) { throw 'Incorrect nearest-rank seek percentiles.' }
if ($seek.MarkedFrameCount -ne 2 -or $seek.MarkedFrameP50MS -ne 30 -or $seek.MarkedFrameP95MS -ne 40) { throw 'Incorrect marked-frame coverage or percentiles.' }
$hostEnd.Inputs=1
$events | ConvertTo-Json -Depth 8 | Set-Content (Join-Path $run 'events.json')
& (Join-Path $PSScriptRoot 'analyze-preview-baseline.ps1') -Directory $root | Out-Null
$summary=Get-Content -Raw (Join-Path $root 'summary.json') | ConvertFrom-Json
if (-not $summary.phases[0].Contaminated) { throw 'Input contamination was lost.' }
$hostEnd.Inputs=0
$hostEnd.Resizes=2
$events.Phases[0].Name='resize-only'
$events | ConvertTo-Json -Depth 8 | Set-Content (Join-Path $run 'events.json')
& (Join-Path $PSScriptRoot 'analyze-preview-baseline.ps1') -Directory $root | Out-Null
$summary=Get-Content -Raw (Join-Path $root 'summary.json') | ConvertFrom-Json
if ($summary.phases[0].Contaminated -or $summary.phases[0].Resizes -ne 2) { throw 'Expected resize activity was misclassified.' }
$hostEnd.Resizes=0
$events.Phases[0].Name='reopen-only'
$events.Reopens=@(@{RetiredMS=10;ReadyMS=80},@{RetiredMS=30;ReadyMS=120})
$events | ConvertTo-Json -Depth 8 | Set-Content (Join-Path $run 'events.json')
& (Join-Path $PSScriptRoot 'analyze-preview-baseline.ps1') -Directory $root | Out-Null
$summary=Get-Content -Raw (Join-Path $root 'summary.json') | ConvertFrom-Json
$phase=$summary.phases[0]
if ($phase.ReopenCount -ne 2 -or $phase.ReopenRetiredP50MS -ne 10 -or $phase.ReopenRetiredP95MS -ne 30 -or $phase.ReopenReadyP50MS -ne 80 -or $phase.ReopenReadyP95MS -ne 120) {
    throw 'Incorrect reopen latency summary.'
}
Write-Output 'Baseline analysis regression passed.'
