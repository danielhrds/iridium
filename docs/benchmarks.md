# iridium: benchmarks and measurements

**Read in:** English · [Português (Brasil)](benchmarks-pt-BR.md) · [Back to the README](../README.md)

Measured on a Ryzen 7 5800XT (16 threads) with a Radeon RX 7600, Windows 11, a 320 Hz main monitor and a 144 Hz second monitor, using optimized builds. Unless noted otherwise, tests use two 60 fps clips: a synthetic H.264/AAC 2560×1440 file (2.0 s GOP) and an OBS AV1/AAC 1920×1082 recording (4.17 s GOP), both decoded with D3D11VA. Comparisons run in alternating pairs on the same machine and build mode.

## Startup and idle

| Scenario | p50 | p95 | p99 | Notes |
| --- | ---: | ---: | ---: | --- |
| Start to interactive window (empty) | 108.1 ms | 110.6 ms | 112.9 ms | 20 runs |
| Start to interactive window (1080p60 video) | 108.3 ms | 112.9 ms | 114.6 ms | first video frame at 460.7 ms p95 |
| Open video in an already-open window | 371.6 ms | 383.3 ms | 386.6 ms | 20 runs |
| Idle: empty, paused, minimized or occluded (6 s) | 0% CPU | 0% CPU | 0% CPU | 0 frames, 0 Presents, 0 periodic wake-ups |
| Uncloak window to first Present | — | — | — | 2.07–2.54 ms |
| Text field focused, idle (wake-ups/s) | 16.0 → **1.5** | 16.0 → **1.5** | 16.0 → **1.5** | first key to Present 0.59 ms p50 |

While idle, the event loop waits with `INFINITE` timeout. When minimized or occluded by DWM, rendering pauses completely.

## Playback and presentation

1440p60 playback in a 1920×1080 window (3 runs of 5 s, 901 frames total):

| Stage | p50 | p95 | p99 |
| --- | ---: | ---: | ---: |
| UI (widgets, crop overlay, ImGui) | 267 µs | 414 µs | 524 µs |
| D3D11 submit | 40 µs | 67 µs | 196 µs |
| **UI + D3D11 submit** | **311 µs** | **465 µs** | **594 µs** |
| Present call | 210 µs | 321 µs | 410 µs |
| Interval between Presents | 16.66 ms | 17.92 ms | 18.63 ms |

Zero VO drops and zero decoder drops at 60.00 fps. Dragging the crop rectangle live during 1440p60 playback held 60.00 fps with 0 drops and 316 µs p95 for UI + submit.

### Waitable swap chain (frame latency 1)

Default swap chain against a flip-model waitable swap chain with maximum frame latency 1, in alternating pairs on 1440p60:

| Test | Before | After |
| --- | ---: | ---: |
| 1,000 play/resume cycles, VO drops | 19 | **0** |
| 1,000 play/resume cycles, play ack (p50 / p95) | 13.4 / 69.6 ms | **8.5 / 11.4 ms** |
| 36 full-queue replay cycles, VO drops | 30 | **0** |

Request to displayed frame measured with PresentMon (ETW) on the 320 Hz monitor (3 alternating pairs, 24 actions each):

| Action | Default (p50 / p95) | Waitable (p50 / p95) | Correlated |
| --- | ---: | ---: | ---: |
| Play | 37.0 / 81.6 ms | **21.9 / 41.2 ms** | 24/24 → 24/24 |
| Pause | 26.5 / 43.0 ms | 30.0 / 43.4 ms | 22/24 → 24/24 |
| Exact seek (1440p60, no proxy) | 213.4 / 216.2 ms | **183.4 / 202.1 ms** | 8/24 → 24/24 |

## Frame stepping and scrubbing

### Arrow-key frame steps (request to Present)

| Direction and media | Before (p50 / p95) | After (p50 / p95) |
| --- | ---: | ---: |
| Forward, H.264 1440p60 | 56.7 / 81.9 ms | **22.9 / 47.9 ms** |
| Forward, OBS AV1 1080p60 | 56.8 / 83.7 ms | **25.5 / 47.7 ms** |
| Backward, H.264 1440p60 (original) | — | 195.5 / 414.1 ms |
| Backward, OBS AV1 1080p60 (original) | — | 163.1 / 336.7 ms |
| Backward, OBS with Balanced proxy (GOP 15) | — | **37.1 / 47.5 ms** |
| Backward, OBS with Responsive proxy (GOP 8) | — | **29.8 ms p95** |

Forward stepping dropped below 50 ms p95 after removing mpv's scheduled presentation wait while paused. Backward stepping on long-GOP originals is bounded by decoding from the previous keyframe; an on-demand HEVC proxy brings it under 50 ms p95.

### Continuous scrubbing on the ruler

60 Hz mouse drag across slow aim (~2.5 s/s) and fast sweep (~20 s/s), 3 alternating pairs per source (9 passes per row):

| Source and mode | Speed | Distinct frames | Visual lag (p50 / p95) | Immediate release (p50 / p95) | UI frame interval p95 | Drops |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| H.264 1440p60 · Original | Slow | 23 | 374.5 / 771.6 ms | 337.8 / 350.5 ms | 7.8 ms | 0 |
| H.264 1440p60 · Proxy (GOP 15) | Slow | **211** | **69.3 / 127.9 ms** | **66.6 / 78.6 ms** | 9.4 ms | 0 |
| H.264 1440p60 · Original | Fast | 150 | 56.4 / 112.6 ms | 338.3 / 352.0 ms | 7.9 ms | 0 |
| H.264 1440p60 · Proxy (GOP 15) | Fast | **803** | **22.1 / 36.6 ms** | **56.2 / 77.5 ms** | 9.4 ms | 0 |
| OBS AV1 1080p60 · Original | Slow | 21 | 585.3 / 1,424.0 ms | 100.2 / 146.2 ms | 7.2 ms | 0 |
| OBS AV1 1080p60 · Proxy (GOP 15) | Slow | **208** | **72.5 / 128.4 ms** | **18.0 / 25.1 ms** | 7.0 ms | 0 |
| OBS AV1 1080p60 · Original | Fast | 90 | 101.8 / 210.3 ms | 154.3 / 185.2 ms | 7.3 ms | 0 |
| OBS AV1 1080p60 · Proxy (GOP 15) | Fast | **782** | **21.8 / 35.0 ms** | **16.8 / 21.6 ms** | 6.8 ms | 0 |

### Pre-release refinement and drag preemption

When the pointer pauses on the ruler for 100 ms, a single-shot timer triggers an exact seek in advance (without proxies, mid-GOP targets, 3 alternating pairs):

| Source (original) | Pause before release | Control (p50 / p95) | With refinement (p50 / p95) | Ready before release |
| --- | --- | ---: | ---: | ---: |
| H.264 1440p60 | 0 ms (moving) | 291.0 / 373.7 ms | 296.8 / 340.4 ms | 0/9 → 0/9 |
| H.264 1440p60 | 250 ms (short aim) | 278.5 / 325.1 ms | **137.4 / 212.4 ms** | 0/9 → 0/9 |
| H.264 1440p60 | 450 ms (settled aim) | 323.5 / 350.6 ms | **1.1 / 4.1 ms** | 0/9 → **9/9** |
| OBS AV1 1080p60 | 0 ms (moving) | 164.3 / 243.4 ms | 162.3 / 237.4 ms | 0/9 → 0/9 |
| OBS AV1 1080p60 | 250 ms (short aim) | 159.6 / 237.4 ms | **3.2 / 94.1 ms** | 0/9 → **6/9** |
| OBS AV1 1080p60 | 450 ms (settled aim) | 164.0 / 235.1 ms | **1.6 / 4.2 ms** | 0/9 → **9/9** |

If the user resumes dragging while a refinement seek is still in flight, the new approximate seek preempts it:

| Source (original) | First new frame (p50 / p95) | Visual lag on resume (p50 / p95) | Drops |
| --- | ---: | ---: | ---: |
| H.264 1440p60 · without preemption | 306.3 / 687.3 ms | 81.1 / 331.8 ms | 0 |
| **H.264 1440p60 · with preemption** | **179.9 / 262.5 ms** | **59.8 / 137.5 ms** | **0** |
| OBS AV1 1080p60 · without preemption | 153.7 / 221.9 ms | 139.1 / 236.5 ms | 0 |
| **OBS AV1 1080p60 · with preemption** | **92.6 / 167.5 ms** | **115.7 / 213.5 ms** | **0** |

## Memory and VRAM

| Scenario | Private commit | Dedicated VRAM | Notes |
| --- | ---: | ---: | --- |
| Empty window | 83.1 MiB | 11.6 MiB | — |
| 1440p60 playback (current UI) | **371.7 MiB** | **244.8 MiB** | D3D11VA, 0 drops |
| 1440p60 sustained 15 min mixed playback | 376.9 MiB p95 | 250.0 MiB p95 | 0.000 MiB/min growth after warm-up |
| OBS AV1 1080p60 playback | 285.5 MiB p95 | 145.6 MiB p95 | D3D11VA |
| Dynamic DirectWrite font atlas | — | 256 KiB | 5 fonts, 1 texture (512×128), no rebuild on scale/DPI |
| 10 cycles (open → play → export → close) | 267 → 279 MiB | — | handles flat from cycle 8 (1,419), 8 goroutines |

Individual memory optimizations, measured A/B:

| Change | Before | After |
| --- | ---: | ---: |
| DXGI `Trim()` on player close (1440p60 reopen peak) | 645.8 MiB | **494.6 MiB** |
| Force D3D11VA interop, drop D3D9 (1440p60 p95 / reopen peak) | 406.5 / 491.8 MiB | **375.7 / 459.8 MiB** |
| Force D3D11VA interop (OBS 1080p60 p95 / reopen peak) | 316.9 / 340.7 MiB | **285.5 / 309.4 MiB** |
| Tiered thumbnail atlas, 32 → 64 → 128 cells (1440p60 VRAM / commit) | 249.8 / 375.4 MiB | **244.8 / 371.7 MiB** |

### Imported audio sync

Continuous 5-minute playback with a separate imported audio track, measured via per-process WASAPI loopback capture (14/14 runs passed):

| Measure | Result |
| --- | --- |
| Initial offset | 5.28 ms |
| Worst \|drift\| (p95 / peak) | **5.29 / 6.00 ms** |
| Corrective re-seeks | **0** |

## Preview proxies

OBS AV1/AAC 1920×1082 at 60 fps (58.6 s, 3,518 frames) transcoded to HEVC AMF GOP 15, QP 32, original resolution:

| Measure | Result |
| --- | --- |
| Proxy size | 31.1 MiB (33.4 MB/min, 1.86 GiB/h) |
| Mean VMAF against original | 92.58 |
| Generation + packet validation (before → after validation speedup) | 29.54 s → **14.20 s** p50 (−51.9%) |
| Switch original → proxy at playhead | 125.7 ms p50 |
| Live playback while generating in background | 60 fps, 0 drops, unchanged VRAM (162.7 MiB) and commit (287.2 MiB) |

## Export quality and speed

### Target file size (50 MB preset)

Full clips encoded at source resolution and 60 fps, AAC 160 kb/s, calibrated to 48.5–50.0 MB decimal. Each cell is `size (MB) / mean VMAF / VMAF p05 / PSNR-Y (dB)`:

| Encoder | H.264 1440p60 (45 s) | OBS AV1 1080p60 (58.6 s) |
| --- | ---: | ---: |
| `libx264` medium (app 50 MB preset) | 49.41 / 90.41 / 87.83 / 38.59 | 49.47 / 96.70 / 93.94 / 45.51 |
| H.264 AMF balanced | 49.20 / 88.46 / 85.97 / 38.22 | 49.13 / 93.84 / 87.30 / 44.31 |
| H.264 AMF quality | 49.29 / 88.97 / 86.81 / 38.42 | 49.18 / 94.28 / 88.19 / 44.64 |
| HEVC AMF balanced | 49.47 / 90.12 / 88.04 / 38.89 | 49.25 / 96.60 / 93.12 / 46.75 |
| HEVC AMF quality | 49.28 / 90.24 / 88.16 / 38.93 | 49.22 / 96.69 / 93.15 / 46.88 |
| AV1 AMF balanced | 48.96 / 91.21 / 89.38 / 39.16 | 49.24 / 97.24 / 94.39 / 48.12 |
| **AV1 AMF quality** | **49.11 / 91.79 / 90.28 / 39.60** | **49.22 / 97.70 / 95.08 / 49.59** |

### Equal bitrate (6 Mbps video)

Each cell is `effective Mbps / mean VMAF / VMAF p05 / PSNR-Y (dB)`:

| Encoder | H.264 1440p60 | OBS AV1 1080p60 |
| --- | ---: | ---: |
| `libx264` medium | 6.00 / 87.57 / 84.23 / 37.07 | 6.01 / 95.41 / 91.67 / 45.20 |
| H.264 AMF balanced | 5.94 / 83.79 / 80.32 / 36.58 | 5.94 / 92.90 / 85.21 / 43.72 |
| H.264 AMF quality + 2 B-frames | 6.03 / 86.76 / 83.74 / 37.44 | 5.99 / 93.68 / 84.91 / 44.41 |
| HEVC AMF quality + pre-analysis | 6.00 / 87.57 / 85.14 / 37.73 | 6.00 / 96.24 / 92.25 / 46.37 |
| **AV1 AMF quality** | **5.97 / 89.90 / 88.10 / 38.41** | **5.99 / 97.37 / 94.68 / 48.82** |

### Exporting alongside live playback

15 s segment exported at source resolution, 60 fps and 6 Mbps while the full clip plays in the preview window (3 alternating runs per row; CPU is total across all 16 logical threads):

| Source | Encoder | Time (p50) | CPU (p50) | Preview VRAM | Combined VRAM | Preview drops |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| 1440p60 | H.264 AMF balanced | 8.12 s | 9.7% | 232.6 MiB | 280.1 MiB | 0 |
| 1440p60 | AV1 AMF balanced | 8.27 s | 10.8% | 233.1 MiB | 281.6 MiB | 0 |
| 1440p60 | AV1 AMF quality | 20.12 s | 4.2% | 233.1 MiB | 281.6 MiB | 0 |
| 1440p60 | HEVC AMF + pre-analysis (rejected) | 10.88 s | 8.8% | 233.1 MiB | 680.7 MiB | 1 |
| 1440p60 | `libx264` medium | 21.40 s | 20.8% | 233.1 MiB | 233.1 MiB | 0 |
| OBS 1080p60 | H.264 AMF balanced | 5.63 s | 10.5% | 147.7 MiB | 180.0 MiB | 0 |
| OBS 1080p60 | AV1 AMF balanced | 6.17 s | 12.0% | 147.7 MiB | 181.0 MiB | 0 |
| OBS 1080p60 | AV1 AMF quality | 11.83 s | 6.5% | 147.7 MiB | 177.7 MiB | 0 |
| OBS 1080p60 | HEVC AMF + pre-analysis (rejected) | 7.35 s | 11.3% | 147.7 MiB | 507.6 MiB | 4 |
| OBS 1080p60 | `libx264` medium | 18.65 s | 20.4% | 147.7 MiB | 147.7 MiB | 0 |

HEVC pre-analysis was dropped because it pushed combined VRAM above 500–680 MiB and caused 5 preview drops across the runs. Both AV1 AMF presets kept 0 drops.

### Opt-in diagnostics overhead

| Collection state (panel closed, 1440p60) | Present interval (p50 / p95) | Recording cost (p95) | Benchmark allocs | Idle CPU |
| --- | ---: | ---: | ---: | ---: |
| Off | 16.66 / 17.86 ms | 0 µs | 0.73 ns/op, 0 B | 0% |
| On | 16.66 / 17.86 ms | 1 µs | 55.66 ns/op, 0 B | 0% |
