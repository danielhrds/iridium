# Native preview baseline (Windows)

## Editor diagnostics

Open **View → Diagnostics** or press **Ctrl+Shift+D**, then enable **Record diagnostics**. The panel shows p50 and p95 for the latest 512 samples per stage. Collection continues when the panel is closed until you turn it off. Use **Export JSON…** to save timings in nanoseconds, mpv drop deltas observed by the host, and the latest 128 export events. The report includes the total event counts for each bounded window.

Set `VIDEO_EDITOR_DIAGNOSTICS=1` when launching the editor to record host startup and the first Present after opening media from the command line. The seek measurement ends at a successful Present after the host observes the completed move and a rendered frame. Use the ETW presentation workflow for display timing. Recording sits idle when no frames or export stages run.

For an A/B of collection cost, run the composition profile with `VIDEO_EDITOR_COMPOSITION_PLAYBACK_ONLY=1` and alternate `VIDEO_EDITOR_DIAGNOSTICS=0` and `1`. `DiagnosticNS` records the time to collect a frame in the instrumented playback run.

Run from the repository root with retained, pinned native inputs and libmpv beside the editor:

```powershell
.\scripts\preview-baseline.ps1 -MediaPath 'D:\Media\recording.mp4' `
  -FFmpeg 'C:\Tools\ffmpeg.exe' -FFprobe 'C:\Tools\ffprobe.exe' `
  -GoExecutable 'C:\Tools\go\bin\go.exe' -ToolchainDirectory 'C:\Tools\w64devkit'
```

The runner creates a new `.cache/preview-baseline/<timestamp>` directory. It hashes the original, remuxes its first video stream without audio, generates a silent 45-second H.264 2560×1440/60 fixture, and runs each source twice in separate processes. It never changes the original. Existing result directories are rejected.

Keep keyboard/mouse free while the windows run; avoid concurrent CPU/GPU work. Each run uses the actual `RunVideo` loop with a fixed preview/transport/selection and source panel. This is a preview baseline, not a full export workload. Phases: empty idle, loaded pause, three-second playback warmup, 30-second uninterrupted playback, pause, 32 serial exact seeks, then unload with the UI device alive. Each non-playback measurement lasts five seconds, after 750 ms of settling. Sources must last at least 35 seconds.

Add `-P0` for source/segments/export panels, 12 reopen cycles, 48 alternating window resizes, settled samples before/after each operation, and a whole-source 60 FPS/20 MB software export. The export includes preparation and output verification. This remains an optimized diagnostic test build with muted playback, not the normal release executable. Retained outputs include `export.mp4` in each run directory.

For retention isolation, `-P0 -Quick -SkipExport -ReopenCycles 48` increases only the reopen loop. Isolation/quick runs are not complete P0 baselines.

For each reopen, `events.json` records the request time in UTC and elapsed time until the old player is observed to shut down and the new preview becomes available. The `reopen-only` row reports the sample count and p50/p95 for both intervals. These timings include the benchmark driver's polling interval.

Use `-Mixed -Cases 1440p -Repeats 1` for the full editor layout and audio output. The runner measures the P0 phases in one process and at least 15 minutes of mixed work on the same loaded media in a fresh process. Each mixed cycle seeks, toggles an asymmetric crop, plays for five seconds and pauses. The synthetic source has a quiet AAC tone and one visual time marker per second. With `-Cases obs`, the runner uses the original audio-bearing source in place. A `-Mixed -Quick` run uses at least 12 seconds of mixed work to check the runner.

The mixed phase confirms that libmpv opened a real audio output and samples the editor and child processes throughout. The summary reports first-to-last changes in working set, private commit, GPU memory and handles, along with a separate settled sample before unload. GPU values require counter coverage for the phase. Export throughput is output media seconds per elapsed second, including preparation and verification.

`-Quick -Repeats 1 -Cases obs` checks the runner with shorter phases/four seeks; it is not an accepted baseline. `-Cases 1440p` selects the synthetic source; `-OutputDirectory` sets a new destination. Reruns preserve earlier samples.

To repeat a contaminated run with identical media, add `-ReuseFixturesFrom <previous-results> -Cases 1440p -Repeats 1` and use a new output directory. Original/fixture hashes are checked before reuse; prior results are untouched.

Outputs:

- `manifest.json`: source/build/dependency hashes, source revision and file hashes, fixture arguments, hardware/driver and reported display mode.
- `preview-baseline.exe`, `source.patch`, `untracked-source/`: retained diagnostic binary and working source changes.
- Per run: `events.json` (bounded Present trace, phases and raw seeks), `resources.jsonl`, stdout/stderr.
- `summary.json`, `phases.csv`, `seeks.csv`; regenerate with `analyze-preview-baseline.ps1 -Directory <results>`.

CPU uses differences in process CPU time divided by actual sampled wall time and logical processor count. Samples are requested every 500 ms; actual timestamps, coverage and gaps are retained. Phase edges interpolate adjacent cumulative CPU samples. Working set is time-weighted; private and GPU sampled peaks/final values are separate quantities. GPU dedicated/shared values sum each PID's reported adapter instances. An unrestricted Windows job accounts for cumulative CPU of the editor and descendants, including terminated FFmpeg/ffprobe processes. Live child memory/GPU samples are recorded separately; processes shorter than the sample interval can escape memory sampling. Go heap is recorded at phase ends. No forced GC, working-set trimming, priority changes or device resets are used.

For a normal release-window cross-check, dot-source `scripts/sample-benchmark.ps1` and call `Watch-BenchmarkProcess -AppProcessId <PID> -Directory <new-directory>`. It observes an existing editor, preserves raw `resources.jsonl`, and stops on exit or after 1,200 seconds. Set `<directory>/phase.txt` to label manual idle, pause, playback, seek and export intervals. Record the executable/media hashes, phase times and whether audio was enabled; this external sampler has no Go-heap, Present or mpv-event instrumentation.

Present pacing counts successful swapchain `Present(1,0)` returns; render pacing counts successful non-skipped libmpv render calls. The bounded trace records Present return intervals. These are application submissions, not calibrated physical scanout. Extra counters exist only with `preview_baseline`; test builds also mute libmpv. No HTTP control endpoint or release telemetry is added.

To profile preview composition, build with `scripts/dev.ps1 baseline-build` and set `VIDEO_EDITOR_COMPOSITION_PROFILE` to a JSON output path, `VIDEO_EDITOR_SMOKE_VIDEO` to a source of at least 25 seconds, and `VIDEO_EDITOR_MPV_DLL`, `VIDEO_EDITOR_FFMPEG_PATH` and `VIDEO_EDITOR_FFPROBE_PATH` to the pinned binaries. Set `VIDEO_EDITOR_BASELINE_MIXED=1` for normal audio output. Run `.\.cache\preview-baseline.exe '-test.run=^TestPreviewCompositionProfile$' -test.v`.

The profile uses the full editor and three five-second phases with crop guides visible. It compares uninterrupted playback, a paused crop drag and a crop drag during playback. The drag schedules ImGui mouse moves at 30 Hz. The log reports p50/p95 by stage and Present pacing. JSON retains bounded per-frame samples in nanoseconds, with video render time nested in the preview update and crop time nested in widget construction. Timings cover calls on the render thread. The video call can include libmpv pacing and the Present call can include swapchain waits.

Seek `RestartMS` is native command submission → first received `MPV_EVENT_PLAYBACK_RESTART`, correlated with the serial request ID. `ObservedCompletionMS` includes UI dispatch and up to five milliseconds of Go polling of the normal transport completion. Neither proves displayed-frame readiness. Percentiles use nearest rank. Drop increments are accumulated at every received property notification; decreases increment reset counts and subsequent positive values are retained. Counter-reset behavior has a native regression test.

For the marked synthetic source, `FramePresentMS` measures native seek submission through the successful Present of a new texture with the requested time marker. The runner checks the texture in the render iteration that submits it and reports the number of matched seeks alongside p50 and p95. The time includes the test's D3D11 readback. The marker identifies a one-second region, and the exact seek also checks the reported position. Physical scanout requires separate measurement. Readback runs only during the marked seeks. During sustained mixed work the runner keeps render and Present counters and omits the per-frame trace.

To profile the timeline ruler, run the diagnostic executable from `dev.ps1 baseline-build` with `-test.run=^TestTimelineSeekProfile$` and `-test.v`. Set `VIDEO_EDITOR_SEEK_PROFILE` to a JSON output path, `VIDEO_EDITOR_SMOKE_VIDEO` to a local video of at least 39 seconds, and set the libmpv, FFmpeg and ffprobe paths as in the runner. Set `VIDEO_EDITOR_SEEK_MARKERS=1` for the marked synthetic fixture from a `-Mixed` run. The test measures isolated exact seeks and exact seeks after automated timeline drags, with separate intervals for dispatch, libmpv seek and restart events, and marked Present returns.

Input, focus-loss and unexpected resize deltas flag contaminated phases; resizes are expected only in `resize-only`. Retain and investigate affected runs before repeating. Short runs do not establish indefinite resource stability, A/V sync or physical presentation latency.

## P0 measurements — 29 October 2026

Windows 11, Ryzen 7 5800XT (16 logical processors), Radeon RX 7600, driver 32.0.31021.5001, 1080p/320 Hz display. CPU below is normalized across all 16 logical processors. Memory values are MiB; working set, private commit and GPU allocations are separate measurements.

Two full P0 runs per silent fixture were retained under `.cache/mvp-04/fixed-baseline`, including source/binary hashes and raw samples. OBS is AV1 1920×1082/60, 58.633 seconds; the synthetic source is H.264 2560×1440/60, 45 seconds.

| Measurement | OBS | Synthetic 1440p |
| --- | --- | --- |
| Empty idle CPU / final private commit | 0.04–0.09% / 74.5–75.4 | 0.03–0.05% / 74.2–74.3 |
| Playback CPU | 0.48%; clean repeat 0.41% | 0.80–0.83% |
| Playback mean working set | 205.9 | 211.0–211.3 |
| Playback final private commit | 289.0 | 378.7–379.4 |
| Playback final dedicated / shared GPU | 116.9 / 41.5 | 184.9–190.1 / 54.2 |
| Present returns per second | 60.27; clean repeat 60.23 | 60.33–60.57 |
| Observed seek completion p95 | 245.9–247.5 ms; repeat 264.2 ms | 363.1–447.9 ms |
| Settled private commit after 12 reopens and 48 resizes | 287.5–288.1 | 376.5–377.1 |
| 60 FPS / 20 MB export, including preparation and validation | 77.6–82.1 s | 36.8–37.2 s |
| Export child CPU | 63.3–65.1% | 54.7–55.1% |
| Export peak sampled child private commit / working set | 997.8 / 758.6 | 1744.1 / 1317.4 |

Exports use software H.264, `medium`, two passes and the whole silent source. Parent export CPU was 0.14–0.17%. These measurements establish costs; this task does not optimize encoding speed.

The second OBS playback phase recorded 192 input events and nine mpv video-drop increments. It remains in the results, flagged as contaminated and excluded from clean playback figures above. Its seek phase was clean. A separate full-duration OBS repeat with 128 reopens recorded no input contamination or reported drops: settled private commit was 298.6 MiB after resize and 273.0 MiB after unload; dedicated GPU was 115.0 and 81.1 MiB respectively. An earlier pre-fix 1440p paused phase also retained its 149 input events.

Repeated unloading/reloading of the pinned libmpv DLL caused private commit to accumulate. Matching 48-reopen quick isolation runs ended after resize at 1342.6 MiB before the fix and 386.8 MiB with an application-owned DLL lifetime. The full P0 runs settled near 288 MiB (OBS) / 377 MiB (1440p), versus approximately 560 / 647 MiB before the fix. Players, render contexts and video textures still close per media; the shared DLL closes after the last player and its owner. Quick runs have shorter settling and are not interchangeable with full runs. Finite repetition does not establish indefinite leak freedom.

Before-fix, isolation, corrected and contaminated runs remain in separate directories under `.cache/mvp-04`. The earlier `.cache/mvp-04/release` desktop session was interrupted before saving and is excluded from export results.

The normal executable was also exercised through the desktop UI, with raw samples in `.cache/mvp-04/release-final`. Its SHA-256 was `fc4768f776415f5d4b28ca11ae679e6bb7926a41a0c22542305afab2e0a079a9`. This was one mixed session after an audio-bearing Replay export, followed by silent playback; its retained allocations are not directly comparable to the fresh-process diagnostic runs.

| Release phase | Sampled seconds | CPU | Mean working set | Final private commit | Final dedicated / shared GPU |
| --- | --- | --- | --- | --- | --- |
| Empty idle | 16.4 | 0.07% | 51.0 | 75.2 | 14.3 / 2.8 |
| OBS playback | 15.9 | 0.53% | 245.7 | 302.7 | 116.9 / 41.5 |
| OBS paused | 9.6 | 0.10% | 245.9 | 302.8 | 116.9 / 41.5 |
| 1440p playback | 21.2 | 0.33% | 300.2 | 456.6 | 252.6 / 54.2 |
| 1440p paused | 15.9 | 0.06% | 297.0 | 456.5 | 252.6 / 54.2 |

The UI loaded both sources, advanced playback, paused and sought back to the start. The whole Replay export used source resolution, 60 FPS, H.264 `medium`, AAC stereo and a 20,000,000-byte maximum: 19,906,379 bytes, 1700 video frames, 28.333333 seconds, 1920×1082, AAC 48 kHz stereo. ffprobe frame counting and full FFmpeg decoding passed. Both original recordings retained their SHA-256 hashes. Closing the window ended the editor and its media subprocesses. This cross-check does not measure physical scanout or calibrated A/V synchronization.
