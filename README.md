# Video Editor

Offline video editor for Windows 11 x64, written in Go, with a Dear ImGui/D3D11 video preview.

## Build

Requires Go 1.27.3 and w64devkit 2.10.1 (GCC 16.2.0). From the repository root, adjust the paths to your retained tools and dependency snapshot:

```powershell
$tools = @{
    GoExecutable = '<path-to-go.exe>'
    ToolchainDirectory = '<path-to-w64devkit>'
}
.\scripts\native-deps.ps1 -BindingSource '<path-to-pinned-cimgui-go>'
.\scripts\native-deps.ps1 -WithMpv -MpvHeaderSource '<path-to-include/mpv>'
.\scripts\dev.ps1 check @tools
.\scripts\dev.ps1 build @tools -MpvDLL '<path-to-pinned-libmpv-2.dll>'
.\bin\video-editor.exe 'C:\Videos\clip.mp4'
```

Versions and SHA256 hashes are recorded in `scripts/native-inputs.json` and `scripts/toolchain-inputs.json`. Dependencies are copied into `.cache/`; the build runs offline.

The first build copies the verified runtime beside the executable. Later builds reuse it. To use a different location, pass `-mpv '<DLL path>'` before the video path.

Use **File → Open** or drop one video onto the window. The **Source** panel shows its path and streams. Metadata inspection uses `ffprobe.exe` beside the application or in PATH; pass `-ffprobe '<EXE path>'` to select it explicitly. Preview still works if ffprobe is missing.

In **Preview**, use Play/Pause or **Space**. Holding the position slider pauses playback and requests precise previews; release resumes only if it was playing before, after the final seek finishes. Use **,** / **.** for the previous/next frame. Stepping pauses playback; backward stepping may be slow. Play restarts at the beginning after EOF. Timecodes use `HH:MM:SS.mmm`.

Drag the yellow In/Out markers below the position slider to select a range, or edit its timecodes and press Enter or leave the field. **Set In/Out** marks the current frame; **Go In/Out** seeks to that boundary. **Selected** shows the interval duration; **Reset range** selects the whole video. **Play selection** plays the interval once and pauses at its end; editing the range cancels that playback. Normal playback can continue outside the selection.

In **Segments**, use **Add selection** to keep multiple non-overlapping ranges. Click a row to load its In/Out into Preview; **Update selected** applies changes to that row. **Up/Down**, **Remove** and **Undo/Redo** edit the output order and total duration. The list and its last 100 edits stay in memory and reset when opening another source.

In **Stream copy**, choose MP4/MKV and **Analyze kept ranges** to check the first video stream and all audio streams. The report shows verified video boundaries, unverified keyframes, audio packet conflicts and container errors without changing the selection. It is a preflight; exporting is not implemented yet. Analysis needs FFmpeg and ffprobe beside the executable or in PATH; use `-ffmpeg '<EXE path>'` and `-ffprobe '<EXE path>'` to select them explicitly. H.264 IDR and shown AV1 key packets are checked conservatively; other reference structures remain inconclusive.

`go mod tidy` currently fails on the upstream `rquired` build tag because the selected snapshot omits its packaging files. The build and checks use the verified subset directly.

## Media smoke test

Requires the pinned libmpv v0.41.0-1227-ge471496c5 runtime and matching headers:

```powershell
.\scripts\native-deps.ps1 -WithMpv -MpvHeaderSource '<path-to-include/mpv>'
$env:VIDEO_EDITOR_MPV_DLL = '<absolute-path-to-libmpv-2.dll>'
$env:VIDEO_EDITOR_SMOKE_VIDEO = '<absolute-path-to-local-video>'
.\scripts\dev.ps1 native-check @tools
```

Third-party notices are in `third_party/licenses/`. libmpv redistribution still requires review before packaging.
