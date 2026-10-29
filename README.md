# Video Editor

Offline, non-destructive video editor for Windows 11 x64, built with Go and Dear ImGui/D3D11.

## Build

Requires Go 1.27.3, w64devkit 2.10.1 (GCC 16.2.0), and the pinned cimgui-go/libmpv inputs. Run from the repository root:

```powershell
$tools = @{
    GoExecutable = '<path-to-go.exe>'
    ToolchainDirectory = '<path-to-w64devkit>'
}
.\scripts\native-deps.ps1 -BindingSource '<path-to-pinned-cimgui-go>'
.\scripts\native-deps.ps1 -WithMpv -MpvHeaderSource '<path-to-include/mpv>'
.\scripts\dev.ps1 check @tools
.\scripts\dev.ps1 cut-check @tools
.\scripts\dev.ps1 reencode-check @tools
.\scripts\dev.ps1 build @tools -MpvDLL '<path-to-pinned-libmpv-2.dll>'
```

Dependency versions and hashes are in `scripts/native-inputs.json`, `scripts/toolchain-inputs.json`, and `internal/playback/runtime.json`. Builds use locally retained inputs and `.cache/`.

## Run

Place `ffmpeg.exe` and `ffprobe.exe` beside the executable or in PATH. FFmpeg must provide the `trim` and `setts` bitstream filters.

```powershell
.\bin\video-editor.exe 'C:\Videos\clip.mp4'
```

Custom tool paths can be passed with `-mpv`, `-ffmpeg`, and `-ffprobe` before the video path.

- Open a video with **File → Open** or drag-and-drop.
- Mark In/Out and use **Add selection** to keep a segment; **New selection** starts another.
- In **Export**, prepare the selected range or all kept ranges, review adjustments, then export. Joining follows the list order.
- Choose **Precise / Re-encode** for quality presets or manual H.264/HEVC, CRF or average bitrate, output FPS, and resolution. Resizing preserves display proportions with Fit. Select audio streams independently; AAC works in MP4/MKV, PCM 16-bit requires MKV.

Stream copy requires supported keyframe boundaries; whole audio packets can extend cuts. MKV audio cuts must align to packet boundaries; use MP4 for partial audio packets. Exports never modify the source or replace existing files.

Software re-encoding currently supports 8-bit 4:2:0 SDR sources. FPS conversion repeats/drops frames and preserves the last selected source image. Average bitrate is a single-pass target, not a maximum file size. Quality presets are built in; saving custom profiles is not available yet.

Third-party notices: `third_party/licenses/`. libmpv redistribution requires review before packaging.
