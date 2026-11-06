[CmdletBinding()]
param([Parameter(Mandatory=$true)][string]$Directory)
Set-StrictMode -Version Latest
$ErrorActionPreference='Stop'
$root=(Resolve-Path -LiteralPath $Directory).Path
$manifest=Get-Content -Raw -LiteralPath (Join-Path $root 'manifest.json') | ConvertFrom-Json
function Seconds($Value) { ([DateTimeOffset]$Value).ToUnixTimeMilliseconds()/1000.0 }
function Percentile($Values,[double]$Fraction) {
    $sorted=@($Values | Sort-Object)
    if ($sorted.Count -eq 0) { return $null }
    [double]$sorted[[math]::Max(0,[math]::Ceiling($sorted.Count*$Fraction)-1)]
}
$phases=@(); $seeks=@()
foreach ($run in Get-ChildItem -LiteralPath $root -Directory) {
    $eventPath=Join-Path $run.FullName 'events.json'
    if (-not (Test-Path -LiteralPath $eventPath)) { continue }
    $events=Get-Content -Raw -LiteralPath $eventPath | ConvertFrom-Json
    if ($events.Error -or $events.TraceTruncated) { throw "Invalid event trace: $eventPath" }
    $samples=@(Get-Content -LiteralPath (Join-Path $run.FullName 'resources.jsonl') | ForEach-Object { $_ | ConvertFrom-Json })
    $hasJobAccounting=$samples[0].PSObject.Properties.Name -contains 'jobCPUSeconds'
    foreach ($phase in $events.Phases) {
        $start=Seconds $phase.Start; $end=Seconds $phase.End
        $selected=@($samples | Where-Object { $at=Seconds $_.time; $at -ge $start -and $at -le $end })
        if (-not $selected.Count) { throw "No samples in $($run.Name)/$($phase.Name)" }
        $cpu=0.0; $jobCPU=0.0; $coverage=0.0; $maxGap=0.0; $wsIntegral=0.0
        for ($i=1;$i -lt $samples.Count;$i++) {
            $a=$samples[$i-1]; $b=$samples[$i]
            $ta=Seconds $a.time; $tb=Seconds $b.time
            $left=[math]::Max($ta,$start); $right=[math]::Min($tb,$end)
            if ($right -le $left -or $tb -le $ta) { continue }
            $gap=$tb-$ta; $span=$right-$left
            $cpu+=($b.cpuSeconds-$a.cpuSeconds)*$span/$gap
            if ($hasJobAccounting) { $jobCPU+=($b.jobCPUSeconds-$a.jobCPUSeconds)*$span/$gap }
            $wl=$a.workingSet+($b.workingSet-$a.workingSet)*($left-$ta)/$gap
            $wr=$a.workingSet+($b.workingSet-$a.workingSet)*($right-$ta)/$gap
            $wsIntegral+=($wl+$wr)/2*$span
            $coverage+=$span; $maxGap=[math]::Max($maxGap,$gap)
        }
        if ($coverage -le 0) { throw 'CPU sampling did not cover phase.' }
        $intervals=@()
        for ($i=1;$i -lt $events.Presents.Count;$i++) {
            $previous=$events.Presents[$i-1]; $current=$events.Presents[$i]
            if ($current.Count -gt $phase.HostStart.Presents -and $current.Count -le $phase.HostEnd.Presents) {
                if ($current.Count -ne $previous.Count+1) { throw 'Present trace has a missing record.' }
                $intervals+=($current.EndNS-$previous.EndNS)/1e6
            }
        }
        $first=$selected[0]; $last=$selected[-1]
        $gpuSamples=@($selected | Where-Object { $_.PSObject.Properties.Name -notcontains 'gpuCountersAvailable' -or $_.gpuCountersAvailable })
        $completeGPU=$gpuSamples.Count -eq $selected.Count
        $outputSeconds=if ($phase.Name -eq 'export-60fps-20mb' -and $events.PSObject.Properties.Name -contains 'ExportDuration') { $events.ExportDuration/1e9 }
        $reopens=@(if ($phase.Name -eq 'reopen-only' -and $events.PSObject.Properties.Name -contains 'Reopens') { $events.Reopens })
        $inputs=$phase.HostEnd.Inputs-$phase.HostStart.Inputs
        $focus=$phase.HostEnd.FocusLosses-$phase.HostStart.FocusLosses
        $resizes=$phase.HostEnd.Resizes-$phase.HostStart.Resizes
        $phases+=[pscustomobject][ordered]@{
            Run=$run.Name;Phase=$phase.Name;Seconds=$phase.Seconds
            CPUPercent=$cpu/$coverage/$manifest.logicalProcessors*100
            ProcessTreeCPUPercent=$(if($hasJobAccounting){$jobCPU/$coverage/$manifest.logicalProcessors*100}else{$null})
            ChildrenCPUPercent=$(if($hasJobAccounting){($jobCPU-$cpu)/$coverage/$manifest.logicalProcessors*100}else{$null})
            CPUCoveredSeconds=$coverage;MaxSampleGapSeconds=$maxGap
            WorkingSetMeanMiB=$wsIntegral/$coverage/1MB
            WorkingSetDeltaMiB=($last.workingSet-$first.workingSet)/1MB
            PrivateFinalMiB=$last.privateBytes/1MB
            PrivatePeakMiB=($selected.privateBytes | Measure-Object -Maximum).Maximum/1MB
            PrivateDeltaMiB=($last.privateBytes-$first.privateBytes)/1MB
            GPUCounterCoveragePercent=100*$gpuSamples.Count/$selected.Count
            DedicatedFinalMiB=$(if($completeGPU){$last.dedicatedGPU/1MB})
            DedicatedPeakMiB=$(if($completeGPU){($selected.dedicatedGPU | Measure-Object -Maximum).Maximum/1MB})
            DedicatedDeltaMiB=$(if($completeGPU){($last.dedicatedGPU-$first.dedicatedGPU)/1MB})
            SharedFinalMiB=$(if($completeGPU){$last.sharedGPU/1MB})
            SharedDeltaMiB=$(if($completeGPU){($last.sharedGPU-$first.sharedGPU)/1MB})
            HandlesFinal=$last.handles;HandlesDelta=$last.handles-$first.handles;HeapMiB=$phase.HeapBytes/1MB
            ExportMediaSeconds=$outputSeconds
            ExportRealtimeFactor=$(if($outputSeconds){$outputSeconds/$phase.Seconds})
            ReopenCount=$(if($reopens.Count){$reopens.Count})
            ReopenRetiredP50MS=(Percentile ($reopens | ForEach-Object RetiredMS) 0.5)
            ReopenRetiredP95MS=(Percentile ($reopens | ForEach-Object RetiredMS) 0.95)
            ReopenReadyP50MS=(Percentile ($reopens | ForEach-Object ReadyMS) 0.5)
            ReopenReadyP95MS=(Percentile ($reopens | ForEach-Object ReadyMS) 0.95)
            MixedCycles=$(if($phase.Name -eq 'mixed-audio'){$events.MixedCycles})
            ChildrenPrivatePeakMiB=$(if($hasJobAccounting){($selected.childPrivateBytes | Measure-Object -Maximum).Maximum/1MB}else{$null})
            ChildrenWorkingSetPeakMiB=$(if($hasJobAccounting){($selected.childWorkingSet | Measure-Object -Maximum).Maximum/1MB}else{$null})
            ChildrenDedicatedPeakMiB=$(if($hasJobAccounting){($selected.childDedicatedGPU | Measure-Object -Maximum).Maximum/1MB}else{$null})
            ChildrenSharedPeakMiB=$(if($hasJobAccounting){($selected.childSharedGPU | Measure-Object -Maximum).Maximum/1MB}else{$null})
            TotalProcesses=$(if($hasJobAccounting){($selected.totalProcesses | Measure-Object -Maximum).Maximum}else{$null})
            PresentsPerSecond=($phase.HostEnd.Presents-$phase.HostStart.Presents)/$phase.Seconds
            RendersPerSecond=($phase.VideoEnd.Renders-$phase.VideoStart.Renders)/$phase.Seconds
            PresentIntervalP50MS=(Percentile $intervals 0.5);PresentIntervalP95MS=(Percentile $intervals 0.95)
            PresentCallMS=($phase.HostEnd.PresentNS-$phase.HostStart.PresentNS)/1e6
            VideoDrops=$phase.VideoEnd.VideoDrops-$phase.VideoStart.VideoDrops
            DecoderDrops=$phase.VideoEnd.DecoderDrops-$phase.VideoStart.DecoderDrops
            VideoResets=$phase.VideoEnd.VideoResets-$phase.VideoStart.VideoResets
            DecoderResets=$phase.VideoEnd.DecoderResets-$phase.VideoStart.DecoderResets
            Decoder=$phase.State.Decoder
            InputEvents=$inputs;FocusLosses=$focus;Resizes=$resizes
            Contaminated=($inputs -gt 0 -or $focus -gt 0 -or ($resizes -gt 0 -and $phase.Name -ne 'resize-only'))
        }
    }
    $frameTimes=@($events.Seeks | Where-Object { $_.PSObject.Properties.Name -contains 'FramePresentMS' } | ForEach-Object { [double]$_.FramePresentMS })
    $restartTimes=@($events.Seeks | ForEach-Object { $_.RestartMS })
    $completionTimes=@($events.Seeks | ForEach-Object { $_.ObservedCompletionMS })
    $seeks+=[pscustomobject][ordered]@{
        Run=$run.Name;Count=$events.Seeks.Count
        RestartP50MS=(Percentile $restartTimes 0.5)
        RestartP95MS=(Percentile $restartTimes 0.95)
        ObservedCompletionP50MS=(Percentile $completionTimes 0.5)
        ObservedCompletionP95MS=(Percentile $completionTimes 0.95)
        MarkedFrameCount=$frameTimes.Count
        MarkedFrameP50MS=(Percentile $frameTimes 0.5)
        MarkedFrameP95MS=(Percentile $frameTimes 0.95)
        TotalReportedVideoDrops=$events.FinalVideo.VideoDrops
        TotalReportedDecoderDrops=$events.FinalVideo.DecoderDrops
        TotalVideoCounterResets=$events.FinalVideo.VideoResets
        TotalDecoderCounterResets=$events.FinalVideo.DecoderResets
    }
}
if (-not $phases.Count) { throw 'No baseline results found.' }
$summary=[ordered]@{schema=1;quick=$manifest.quick;logicalProcessors=$manifest.logicalProcessors;phases=$phases;seeks=$seeks}
$summary | ConvertTo-Json -Depth 8 | Set-Content -LiteralPath (Join-Path $root 'summary.json') -Encoding UTF8
$phases | Export-Csv -NoTypeInformation -LiteralPath (Join-Path $root 'phases.csv') -Encoding UTF8
$seeks | Export-Csv -NoTypeInformation -LiteralPath (Join-Path $root 'seeks.csv') -Encoding UTF8
$phases | Select-Object Run,Phase,CPUPercent,PrivateFinalMiB,DedicatedFinalMiB,PresentsPerSecond,VideoDrops,Contaminated | Format-Table -AutoSize
$seeks | Format-Table -AutoSize
