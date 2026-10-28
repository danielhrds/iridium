# Native preview baseline (Windows)

Run from the repository root with retained, pinned native inputs and libmpv beside the editor:

```powershell
.\scripts\preview-baseline.ps1 -MediaPath 'D:\Media\recording.mp4' `
  -FFmpeg 'C:\Tools\ffmpeg.exe' -FFprobe 'C:\Tools\ffprobe.exe' `
  -GoExecutable 'C:\Tools\go\bin\go.exe' -ToolchainDirectory 'C:\Tools\w64devkit'
```

The runner creates a new `.cache/preview-baseline/<timestamp>` directory. It hashes the original, remuxes its first video stream without audio, generates a silent 45-second H.264 2560×1440/60 fixture, and runs each source twice in separate processes. It never changes the original. Existing result directories are rejected.

Keep keyboard/mouse free while the windows run; avoid concurrent CPU/GPU work. Each run uses the actual `RunVideo` loop with a fixed preview/transport/selection and source panel. This is a preview baseline, not a full export workload. Phases: empty idle, loaded pause, three-second playback warmup, 30-second uninterrupted playback, pause, 32 serial exact seeks, then unload with the UI device alive. Each non-playback measurement lasts five seconds, after 750 ms of settling. Sources must last at least 35 seconds.

`-Quick -Repeats 1 -Cases obs` checks the runner with shorter phases/four seeks; it is not an accepted baseline. `-Cases 1440p` selects the synthetic source; `-OutputDirectory` sets a new destination. Reruns preserve earlier samples.

To repeat a contaminated run with identical media, add `-ReuseFixturesFrom <previous-results> -Cases 1440p -Repeats 1` and use a new output directory. Original/fixture hashes are checked before reuse; prior results are untouched.

Outputs:

- `manifest.json`: source/build/dependency hashes, source revision and file hashes, fixture arguments, hardware/driver and reported display mode.
- Per run: `events.json` (bounded Present trace, phases and raw seeks), `resources.jsonl`, stdout/stderr.
- `summary.json`, `phases.csv`, `seeks.csv`; regenerate with `analyze-preview-baseline.ps1 -Directory <results>`.

CPU uses differences in process CPU time divided by actual sampled wall time and logical processor count. Samples are requested every 500 ms; actual timestamps, coverage and gaps are retained. Phase edges interpolate adjacent cumulative CPU samples. Working set is time-weighted; private and GPU peaks/final samples are separate quantities. GPU dedicated/shared values sum this PID's reported adapter instances. Process accounting includes native libmpv/D3D11 but excludes separate ffprobe children. Go heap is recorded at phase ends. No forced GC, working-set trimming or device resets are used.

Present pacing counts successful swapchain `Present(1,0)` returns; render pacing counts successful non-skipped libmpv render calls. The bounded trace records Present return intervals. These are application submissions, not calibrated physical scanout. Extra counters exist only with `preview_baseline`; test builds also mute libmpv. No HTTP control endpoint or release telemetry is added.

Seek `RestartMS` is native command submission → first received `MPV_EVENT_PLAYBACK_RESTART`, correlated with the serial request ID. `ObservedCompletionMS` includes UI dispatch and up to five milliseconds of Go polling of the normal transport completion. Neither proves displayed-frame readiness. Percentiles use nearest rank. Drop increments are accumulated at every received property notification; decreases increment reset counts and subsequent positive values are retained. Counter-reset behavior has a native regression test.

Input, focus-loss and resize deltas flag contaminated phases; retain and investigate these runs before repeating. Short runs do not establish indefinite resource stability, A/V sync or physical presentation latency.
