<p align="center"><img src="docs/logo.png" width="110" alt="iridium"></p>

# iridium

Offline, non-destructive video editor for Windows 11 x64, written in Go with Dear ImGui. Open a clip, trim or join segments, adjust audio tracks or crop, and export with lossless stream copy, hardware encoding or a target file size — without touching the original file.

> **Status:** active development. Built and measured on a Ryzen 7 5800XT with an AMD Radeon RX 7600 on Windows 11. NVIDIA NVENC is detected through FFmpeg but has not been benchmarked on this machine (see [Hardware](#hardware)).

**Read in:** English · [Português (Brasil)](README-pt-BR.md)

## Features

- **Non-destructive timeline.** Split clips (`S`), mark a range, remove sections (`Del` / `Backspace`), trim edges, reorder segments and undo/redo (`Ctrl+Z` / `Ctrl+Y`). Projects save to `.irid` files; source media is never modified.
- **Lossless, precise and hybrid export.** Stream-copy cuts and joins when keyframes allow it, re-encode for frame-exact cuts or transforms, or run hybrid exports (copied video with edited audio, labeled as such).
- **Target file size and frame rate.** Pick a decimal size limit (20, 50, 200, 500 MB or custom) with two-pass encoding and final byte verification. Output frame rate can stay at Source or target 24, 30, 60 or 120 fps.
- **Hardware encoding without silent fallbacks.** Detects and sample-validates AMD AMF (H.264, HEVC, AV1 balanced/quality) and NVIDIA NVENC. Whenever a preview decoder or export encoder runs on CPU instead of GPU, the UI says so explicitly.
- **Separate embedded and imported audio tracks.** Per-track and per-clip gain, mute, solo, track detach, negative offset support for imported files, and Peak + RMS waveforms drawn in a single GPU batch.
- **Crop, rotate, flip and PNG frames.** Interactive crop overlay with rule-of-thirds guides, 90° rotations, horizontal/vertical flips and full-resolution PNG frame extraction. Preview and export share one affine geometry model and respect source color matrix and range.
- **On-demand preview proxies.** Generates HEVC AMF proxies at original resolution (Balanced GOP 15 or Responsive GOP 8) in a bounded disk cache for smooth scrubbing and backward frame stepping on long-GOP footage. Exports always read the original file.
- **Export queue, profiles and Windows Send To.** Queue multiple jobs persistently, save and import/export `.veprofile` presets, customize keyboard shortcuts (`Space`, `←`/`→` or `,`/`.`, `S`, `Del`), and add Explorer **Send to** shortcuts.
- **Recovers from GPU device loss.** Detects `DXGI_ERROR_DEVICE_REMOVED/RESET`, recreates D3D11 resources and resumes at the playhead; if recovery fails, offers to save the project first.

## Screenshot

<p align="center"><img src="docs/screenshots/main.png" alt="iridium main window with viewer, inspector and multi-track timeline"></p>

<sub>Main window at 1440×900 showing a synthetic two-track test clip with an imported WAV track, active crop overlay, per-clip mute hatch and +4 dB gain badge.</sub>

## Hardware

| GPU | Preview decode | Export encode |
| --- | --- | --- |
| AMD | **Tested** (D3D11VA; RX 7600) | **Tested** (AMF H.264, HEVC, AV1) |
| NVIDIA | D3D11VA (not benchmarked here) | NVENC via FFmpeg probe (not benchmarked here) |
| CPU | Software fallback with visible `CPU` badge | `libx264` / `libx265` (always used for strict target file size) |

## Known limitations

- **Windows 11 x64 GUI only.** The editing and export core packages build and test on Linux, but there is no Linux UI.
- **Strict target file size uses CPU encoding.** Two-pass size-capped exports run on `libx264` so output size stays verified under the requested MB limit.
- **AV1 AMF with Source FPS on multi-segment exports.** Blocked when a filter graph joins multiple video inputs because the filter drops nominal frame-rate metadata; pick an explicit FPS or another encoder.
- **Long-GOP backward stepping and immediate scrub release.** Without a proxy, backward frame steps and mid-motion scrub release on 1440p60 long-GOP files are limited by decoding from the previous keyframe; generating a preview proxy brings both under 100 ms p95.
- **Not yet verified:** NVIDIA NVENC and Intel QSV benchmarks, HDR / 10-bit pipelines, and mixed-DPI multi-monitor layouts.

## Key decisions

- **Go + Dear ImGui on one D3D11 device.** The video preview (`libmpv` D3D11 render API), timeline thumbnails, waveforms and UI share one D3D11 device and render in the same frame — no child HWND and no pixel copies through RAM.
- **Native Windows DirectWrite font loader.** Plugged into Dear ImGui 1.93's dynamic font atlas (`ImFontLoader`) using `dwrite.dll` directly: grid-fitted hinting and exact CSS em-square sizing without bundling FreeType.
- **Flip-model swap chain with frame latency 1 and waitable object.** Dropped preview VO frame drops from 19 to 0 across 1,000 play/resume cycles and cut play latency from 81.6 to 41.2 ms p95 (PresentMon at 320 Hz).
- **Event-driven loop.** Sleeps with an infinite timeout when nothing changes (0% CPU, 0 periodic wake-ups) and pauses drawing when minimized or occluded by DWM.
- **Single tiered thumbnail atlas and batched waveforms.** Thumbnails share one D3D11 texture starting at 32 cells (1.76 MiB) and growing on demand to 128 cells via `CopySubresourceRegion`, saving ~5 MiB VRAM during playback. All visible Peak + RMS waveform bars submit in one cgo call per frame.
- **On-demand HEVC proxies instead of reverse decode.** Reverse playback mode timed out and fell back to software decode; a GOP-15 HEVC AMF proxy runs at 47.5 ms p95 backward step at ~1.86 GiB/h without touching playback cadence while generating.
- **Pre-release scrub refinement with preemption.** Pausing the pointer on the ruler for 100 ms starts an exact seek before mouse-up (cutting settled release on 1440p60 from 350.6 to 4.1 ms p95 without proxies); resuming the drag cancels the in-flight exact seek immediately.
- **FFmpeg / ffprobe as managed subprocesses.** Structured arguments, cancellation, Windows Job Object cleanup, bounded caches and atomic temp-file output publishing.

## Performance at a glance

Measured on a Ryzen 7 5800XT with a Radeon RX 7600 (Windows 11, optimized build):

| | Result |
| --- | --- |
| Start to interactive window | 110.6 ms p95 (empty), 112.9 ms p95 (with video) |
| Idle (empty, paused, minimized or occluded) | 0% CPU, 0 periodic wake-ups |
| 1440p60 playback cadence | 60.00 fps, 0 drops; UI + D3D11 submit 465 µs p95 |
| Play / pause to displayed frame (PresentMon 320 Hz) | 41.2 ms / 43.4 ms p95 |
| Forward frame step | 47.9 ms p95 (1440p60), 47.7 ms p95 (OBS 1080p60) |
| Backward frame step (with Balanced proxy) | 47.5 ms p95 (29.8 ms p95 with Responsive proxy) |
| Scrub release after aiming, no proxy (250 / 450 ms) | 212.4 / 4.1 ms p95 (1440p60), 94.1 / 4.2 ms p95 (OBS) |
| 1440p60 memory in playback | 371.7 MiB private commit, 244.8 MiB dedicated VRAM |
| 10 cycles of open → play → export → close | handles flat from cycle 8 (no leak) |

Full tables, A/B comparisons and export quality matrices are in [**the benchmarks page**](docs/benchmarks.md).

## Building

Requires Windows 11 x64, Go 1.27.3, w64devkit 2.10.1 (GCC 16.2.0), and local copies of the pinned `cimgui-go` sources, `libmpv` headers and `libmpv-2.dll` (versions and hashes in `scripts/native-inputs.json`, `scripts/mpv-inputs.json` and `internal/playback/runtime.json`).

From the repository root in PowerShell:

```powershell
$tools = @{
    GoExecutable       = '<path-to-go.exe>'
    ToolchainDirectory = '<path-to-w64devkit>'
}
.\scripts\native-deps.ps1 -BindingSource '<path-to-pinned-cimgui-go>'
.\scripts\native-deps.ps1 -WithMpv -MpvHeaderSource '<path-to-include/mpv>'
.\scripts\dev.ps1 build @tools -MpvDLL '<path-to-pinned-libmpv-2.dll>'
```

The build writes `bin\iridium.exe` (and `bin\media-tools.exe`) and copies `libmpv-2.dll` into `bin\`. Place `ffmpeg.exe` and `ffprobe.exe` in `bin\`, then run:

```powershell
.\bin\iridium.exe
.\bin\iridium.exe 'C:\Videos\clip.mp4'
```

Run checks with `.\scripts\check.ps1 @tools` (use `-Quick` for formatting, vet and unit tests without media fixtures).

## License & third-party notices

iridium is licensed under the [GNU General Public License v3.0](LICENSE).

- **Preview & media tooling:** `libmpv` (`client.h`/`render.h`/`render_d3d11.h` headers ISC, runtime GPLv2+/GPLv3) and `FFmpeg` / `ffprobe` (LGPLv2.1+ / GPLv3 when built with `libx264`/`libx265`). Binaries are not committed to this repository; see [`third_party/licenses/`](third_party/licenses/).
- **UI & embedded assets:** [Dear ImGui](https://github.com/ocornut/imgui) (MIT), [cimgui-go](https://github.com/AllenDang/cimgui-go) (MIT), [DM Sans](https://fonts.google.com/specimen/DM+Sans) and [DM Mono](https://fonts.google.com/specimen/DM+Mono) (SIL OFL 1.1), and [Lucide](https://lucide.dev/) icons (ISC). Full texts live in [`third_party/licenses/`](third_party/licenses/).
