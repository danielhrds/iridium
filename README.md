# Video Editor

Offline, non-destructive video editor for Windows 11 x64. Original media is preserved.

## Features

- Thumbnail timeline with range selection, cuts, joins and undo/redo.
- Separate embedded and imported audio tracks with mute and volume controls.
- Crop, resize, rotate, flip and full-resolution PNG frame extraction.
- Stream-copy, precise and hybrid export, selectable FPS, file-size limits and compatible GPU encoders.
- Project files, an export queue, remembered export settings and customizable keyboard shortcuts.

## Build and run

Requires Go 1.27.3, w64devkit 2.10.1 (GCC 16.2.0), and local copies of the pinned cimgui-go sources, libmpv headers and DLL. Use the versions recorded in `scripts/native-inputs.json`, `scripts/mpv-inputs.json` and `internal/playback/runtime.json`.

In PowerShell, from the repository root, replace the placeholder paths with your local files:

```powershell
$tools = @{
    GoExecutable = '<path-to-go.exe>'
    ToolchainDirectory = '<path-to-w64devkit>'
}
.\scripts\native-deps.ps1 -BindingSource '<path-to-pinned-cimgui-go>'
.\scripts\native-deps.ps1 -WithMpv -MpvHeaderSource '<path-to-include/mpv>'
.\scripts\dev.ps1 build @tools -MpvDLL '<path-to-pinned-libmpv-2.dll>'
```

The build creates `bin/video-editor.exe` and copies the supplied libmpv DLL into `bin`. Place `ffmpeg.exe` and `ffprobe.exe` in `bin`, then run:

```powershell
.\bin\video-editor.exe
```

To open a video on startup, append its path: `.\bin\video-editor.exe 'C:\Videos\clip.mp4'`.

## Run checks

Run `.\scripts\check.ps1 @tools` from the repository root. The standard suite requires FFmpeg, ffprobe and libmpv in `bin` and generated media fixtures. The script prints the generation command if fixtures are missing.

Use `-Quick` for formatting, vet and unit tests, or `-Full` to include configured opt-in tests.

## Use

1. Open a video with **File → Open Video** or drag-and-drop.
2. Export the whole video directly, or edit it: drag above the video track to mark a range, use **S** to split and **Backspace/Delete** to remove selected material.
3. Open **Export**, choose the mode and settings, prepare the video or kept ranges, then export or add the job to the queue. **Encoder support → Check encoders** finds compatible GPU encoders.
4. Use **File → Save Project** to keep an edit. Export options are remembered automatically; **Settings → Restore default export settings** resets them.
5. Use **Settings → Keyboard shortcuts** to change bindings or restore their defaults. Space plays/pauses, comma/period step backward/forward, and Ctrl+Z/Ctrl+Y undo/redo by default. Hold a frame-step key to repeat.
6. Use **View** to change text size, show or hide panels, or restore the default appearance.
7. Use **Settings → Export destination** to choose a default folder and how video exports handle a filename that already exists. **Rename** picks a free name by default.
8. In **Export**, use **Save as profile** to name the current export options and filename conflict policy, then **Apply profile** to reuse them. Use **Export profile** and **Import profile** to share individual `.veprofile` files.
9. In **Settings → Windows Send To**, install or remove an Explorer shortcut for the editor or a saved profile. Right-click one video in File Explorer and select **Show more options → Send to**. For paths containing literal environment variable names such as `%TEMP%`, use **File → Open Video** because Windows can expand them during shortcut launch.

Stream copy follows keyframes; use **Precise / Re-encode** for exact cuts. Maximum file-size exports currently use CPU encoding.

[Third-party notices](third_party/licenses/)
