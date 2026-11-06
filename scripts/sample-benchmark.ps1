if (-not ('EditorBenchmarkJob' -as [type])) {
    Add-Type -Path (Join-Path $PSScriptRoot 'benchmark-job.cs')
}

function Read-BenchmarkResources {
    param([Diagnostics.Process]$Process, [EditorBenchmarkJob]$Group)

    try {
        $gpuRows = @(Get-CimInstance Win32_PerfFormattedData_GPUPerformanceCounters_GPUProcessMemory -ErrorAction Stop)
    } catch [Microsoft.Management.Infrastructure.CimException] {
        $gpuRows = @()
    }
    $Process.Refresh()
    if ($Process.HasExited) { return $null }
    $accounting = $Group.Read()
    $gpu = @{}
    foreach ($row in $gpuRows) {
        if ($row.Name -match '^pid_(\d+)_') {
            $identifier = [int]$Matches[1]
            if (-not $gpu.ContainsKey($identifier)) { $gpu[$identifier] = @(0L, 0L) }
            $gpu[$identifier][0] += $row.DedicatedUsage
            $gpu[$identifier][1] += $row.SharedUsage
        }
    }
    $children = @(
        foreach ($identifier in $accounting.ProcessIds) {
            if ($identifier -eq $Process.Id) { continue }
            $child = $null
            try {
                $child = [Diagnostics.Process]::GetProcessById($identifier)
                $child.Refresh()
                if ($child.HasExited) { continue }
                [ordered]@{pid=$identifier;name=$child.ProcessName;privateBytes=$child.PrivateMemorySize64;workingSet=$child.WorkingSet64;handles=$child.HandleCount;dedicatedGPU=$(if($gpu.ContainsKey($identifier)){$gpu[$identifier][0]}else{0L});sharedGPU=$(if($gpu.ContainsKey($identifier)){$gpu[$identifier][1]}else{0L})}
            } catch [ArgumentException] {
                continue
            } catch [InvalidOperationException] {
                continue
            } finally {
                if ($null -ne $child) { $child.Dispose() }
            }
        }
    )
    $Process.Refresh()
    if ($Process.HasExited) { return $null }
    $childPrivateBytes=0L; $childWorkingSet=0L; $childDedicatedGPU=0L; $childSharedGPU=0L
    foreach ($child in $children) {
        $childPrivateBytes += $child.privateBytes; $childWorkingSet += $child.workingSet
        $childDedicatedGPU += $child.dedicatedGPU; $childSharedGPU += $child.sharedGPU
    }
    [ordered]@{
        time=[DateTime]::UtcNow.ToString('o');pid=$Process.Id;cpuSeconds=$Process.TotalProcessorTime.TotalSeconds;jobCPUSeconds=$accounting.CPUSeconds
        privateBytes=$Process.PrivateMemorySize64;workingSet=$Process.WorkingSet64;handles=$Process.HandleCount
        dedicatedGPU=$(if($gpu.ContainsKey($Process.Id)){$gpu[$Process.Id][0]}else{0L});sharedGPU=$(if($gpu.ContainsKey($Process.Id)){$gpu[$Process.Id][1]}else{0L})
        childPrivateBytes=$childPrivateBytes;childWorkingSet=$childWorkingSet
        childDedicatedGPU=$childDedicatedGPU;childSharedGPU=$childSharedGPU
        totalProcesses=$accounting.TotalProcesses;activeProcesses=$accounting.ProcessIds;children=$children;gpuCountersAvailable=($gpuRows.Count -gt 0)
    }
}

function Watch-BenchmarkProcess {
    param([int]$AppProcessId, [string]$Directory, [int]$Seconds=1200)

    if (Test-Path -LiteralPath $Directory) { throw 'Choose a new resource sampling directory.' }
    $out = (New-Item -ItemType Directory -Path $Directory).FullName
    $process = [Diagnostics.Process]::GetProcessById($AppProcessId)
    $group = [EditorBenchmarkJob]::new($process.Handle)
    $watch = [Diagnostics.Stopwatch]::StartNew()
    try {
        $executable = $process.MainModule.FileName
        [ordered]@{schema=1;pid=$AppProcessId;executable=$executable;sha256=(Get-FileHash -LiteralPath $executable -Algorithm SHA256).Hash.ToLowerInvariant();logicalProcessors=[Environment]::ProcessorCount;start=[DateTime]::UtcNow.ToString('o');requestedIntervalMS=500} | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $out 'manifest.json') -Encoding UTF8
        while (-not $process.HasExited -and $watch.Elapsed.TotalSeconds -lt $Seconds) {
            $sample = Read-BenchmarkResources $process $group
            if ($null -ne $sample) {
                $phasePath = Join-Path $out 'phase.txt'
                $sample.phase = if(Test-Path -LiteralPath $phasePath){[IO.File]::ReadAllText($phasePath).Trim()}else{'unlabelled'}
                $sample | ConvertTo-Json -Depth 5 -Compress | Add-Content -LiteralPath (Join-Path $out 'resources.jsonl') -Encoding UTF8
            }
            Start-Sleep -Milliseconds 500
        }
    } finally { $group.Dispose(); $process.Dispose() }
}
