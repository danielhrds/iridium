<p align="center"><img src="docs/logo.png" width="110" alt="iridium"></p>

# iridium

Offline, non-destructive video editor for Windows 11 x64 written in Go and Dear ImGui. Built to open large recordings fast, trim or join clips, mix audio tracks, crop, and export with lossless stream copy, GPU encoding, or a target file size.

**Read in:** English · [Português (Brasil)](README-pt-BR.md)

<p align="center"><img src="docs/screenshots/main.png" alt="iridium main window with viewer, inspector and multi-track timeline"></p>

<sub>1440×900 window showing a two-track clip with an imported WAV file, active crop overlay, per-clip mute hatch, and a +4 dB gain badge.</sub>

## Features

- **Timeline:** split (`S`), range selection, remove (`Del` / `Backspace`), edge trim, clip reordering, and undo/redo (`Ctrl+Z` / `Ctrl+Y`). Projects save to `.irid` files and leave source media untouched.
- **Export modes:** lossless stream-copy cuts and joins on keyframes, frame-exact re-encoding for arbitrary cuts and visual edits, and hybrid exports that copy video while re-encoding edited audio.
- **Size and FPS limits:** target file size presets (20, 50, 200, 500 MB, or custom) using two-pass encoding with final byte verification, plus Source, 24, 30, 60, or 120 fps output.
- **GPU encoding:** AMD AMF (H.264, HEVC, AV1) and NVIDIA NVENC. Whenever preview decode or export encode falls back to CPU, the UI shows it.
- **Audio tracks:** separate embedded and imported tracks with per-track and per-clip gain, mute, solo, detach, negative start offsets, and GPU-batched Peak + RMS waveforms.
- **Transforms and PNG:** interactive crop overlay with rule-of-thirds guides, 90° rotation, horizontal/vertical flip, Fit/Fill/Stretch framing, and full-resolution PNG frame export. Preview and export share one geometry model and preserve source color matrix and range.
- **Preview proxies:** on-demand HEVC proxies (Balanced GOP 15 or Responsive GOP 8) in a bounded disk cache for smooth scrubbing and backward frame stepping on long-GOP clips. Exports always read the original file.
- **Workflow:** persistent export queue, reusable `.veprofile` presets, custom keyboard shortcuts, Windows Explorer **Send to** integration, and D3D11 device-loss recovery.

## Architecture notes

The preview (`libmpv` D3D11 render API), timeline thumbnails, waveforms, and Dear ImGui UI share a single D3D11 device and render in one pass, avoiding child HWNDs and CPU pixel copies. Fonts render through Windows DirectWrite (`dwrite.dll`) plugged into Dear ImGui 1.93's dynamic font atlas.

When nothing changes, the event loop waits indefinitely (0% CPU, zero periodic wake-ups) and suspends rendering while minimized or occluded by DWM. Presentation uses a flip-model waitable swap chain with frame latency 1. Thumbnails share one D3D11 atlas that starts at 32 cells (1.76 MiB) and grows on demand to 128, and all visible waveform bars submit in a single cgo call per frame.

During timeline scrubbing, pausing the pointer for 100 ms starts an exact seek in advance so mouse-up lands immediately on the target frame; resuming the drag cancels the in-flight exact seek. FFmpeg and ffprobe run as managed subprocesses with cancellation, Windows Job Object cleanup, and atomic output publishing.

## Hardware and limitations

Tested on a Ryzen 7 5800XT with an AMD Radeon RX 7600 on Windows 11.

| GPU | Preview decode | Export encode |
| --- | --- | --- |
| AMD | **Tested** (D3D11VA; RX 7600) | **Tested** (AMF H.264, HEVC, AV1) |
| NVIDIA | D3D11VA (unbenchmarked) | NVENC via FFmpeg probe (unbenchmarked) |
| CPU | Software fallback with `CPU` badge | `libx264` / `libx265` (used for strict size limits) |

Current limitations:

- Windows 11 x64 GUI only. The editing and export core packages build and test on Linux, with no Linux UI.
- Two-pass size-capped exports always run on `libx264` so output size stays verified under the requested MB limit.
- AV1 AMF with Source FPS is blocked on multi-segment exports because FFmpeg's filter graph drops nominal frame-rate metadata; pick an explicit FPS or another encoder.
- On long-GOP 1440p60 files, backward frame stepping and immediate mid-motion scrub release depend on decoding from the previous keyframe. Generating a preview proxy brings both under 100 ms p95.
- NVIDIA NVENC, Intel QSV, HDR / 10-bit pipelines, and mixed-DPI multi-monitor setups have not been verified on hardware.

## Performance

Measured on Ryzen 7 5800XT + Radeon RX 7600 (Windows 11, optimized build):

| Metric | Result |
| --- | --- |
| Start to interactive window | 110.6 ms p95 (empty), 112.9 ms p95 (with video) |
| Idle (empty, paused, minimized, or occluded) | 0% CPU, 0 periodic wake-ups |
| 1440p60 playback cadence | 60.00 fps, 0 drops; UI + D3D11 submit 465 µs p95 |
| Play / pause to displayed frame (PresentMon 320 Hz) | 41.2 ms / 43.4 ms p95 |
| Forward frame step | 47.9 ms p95 (1440p60), 47.7 ms p95 (OBS 1080p60) |
| Backward frame step (Balanced / Responsive proxy) | 47.5 ms / 29.8 ms p95 |
| Scrub release after aiming, no proxy (250 / 450 ms) | 212.4 / 4.1 ms p95 (1440p60), 94.1 / 4.2 ms p95 (OBS) |
| 1440p60 memory in playback | 355.7 MiB private, 188.7 MiB VRAM (371.7 / 244.8 MiB with full timeline atlas) |
| 10 cycles of open → play → export → close | handles flat from cycle 8 |

Full tables, A/B comparisons, and export quality matrices are in [docs/benchmarks.md](docs/benchmarks.md).

## Building

Requires Windows 11 x64, Go 1.27.3, w64devkit 2.10.1 (GCC 16.2.0), and local copies of the pinned `cimgui-go` sources, `libmpv` headers, and `libmpv-2.dll`. Expected versions and hashes live in `scripts/native-inputs.json`, `scripts/mpv-inputs.json`, and `internal/playback/runtime.json`.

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

This builds `bin\iridium.exe` (and `bin\media-tools.exe`) and copies `libmpv-2.dll` into `bin\`. Put `ffmpeg.exe` and `ffprobe.exe` in `bin\`, then run:

```powershell
.\bin\iridium.exe
.\bin\iridium.exe 'C:\Videos\clip.mp4'
```

Run tests with `.\scripts\check.ps1 @tools`, or pass `-Quick` for formatting, vet, and unit tests without media fixtures.

## License

Licensed under the [GNU General Public License v3.0](LICENSE).

Third-party components and licenses are documented in [`third_party/licenses/`](third_party/licenses/): `libmpv` (ISC headers, GPLv2+/GPLv3 runtime), `FFmpeg` / `ffprobe` (LGPLv2.1+ / GPLv3 when built with `libx264`/`libx265`), [Dear ImGui](https://github.com/ocornut/imgui) (MIT), [cimgui-go](https://github.com/AllenDang/cimgui-go) (MIT), [DM Sans](https://fonts.google.com/specimen/DM+Sans) and [DM Mono](https://fonts.google.com/specimen/DM+Mono) (SIL OFL 1.1), and [Lucide](https://lucide.dev/) icons (ISC). Binaries are not committed to this repository.
