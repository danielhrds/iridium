//go:build native_smoke

package desktop

import (
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AllenDang/cimgui-go/imgui"
)

func TestIridiumThemeDynamicFontsAndDeviceLoss(t *testing.T) {
	h := newPreviewHarnessOptions(t, VideoOptions{})
	h.editor = true
	v := h.v

	var (
		stats       fontAtlasStats
		windowBg    imgui.Vec4
		accent      imgui.Vec4
		winRound    float32
		frameRound  float32
		dockSep     float32
		fontBase    float32
		monoBigSize float32
		smallSize   float32
		iconWidth   float32
	)
	h.after = func() {
		style := imgui.CurrentStyle()
		windowBg = style.Colors()[imgui.ColWindowBg]
		accent = style.Colors()[imgui.ColCheckMark]
		winRound = style.WindowRounding()
		frameRound = style.FrameRounding()
		dockSep = style.DockingSeparatorSize()
		fontBase = style.FontSizeBase()

		// Exercise every embedded font family and Lucide glyphs on demand.
		pushThemeFont(themeFontMonoBig, 17)
		monoBigSize = imgui.FontSize()
		popThemeFont()
		pushThemeFont(themeFontSmall, 11)
		smallSize = imgui.FontSize()
		popThemeFont()
		pushThemeFont(themeFontUIBold, 13)
		iconWidth = imgui.CalcTextSize(iconUndo + iconRedo + iconPlay + " Export").X
		popThemeFont()
		pushThemeFont(themeFontMono, 11)
		_ = imgui.CalcTextSize("00:03:21.416 — orig. 00:07:45.200")
		popThemeFont()

		stats = readFontAtlasStats()
	}

	smokeDPI(96)
	smokeWindow(0, 1280, 720)
	h.wait(func() bool { return h.draws >= 3 })

	wantBg := themeVec4(themeColBg, 1)
	wantAccent := themeVec4(themeColAccent, 1)
	if math.Abs(float64(windowBg.X-wantBg.X)) > 0.01 || math.Abs(float64(windowBg.Y-wantBg.Y)) > 0.01 || math.Abs(float64(windowBg.Z-wantBg.Z)) > 0.01 {
		t.Fatalf("unexpected WindowBg color: got %+v, want %+v", windowBg, wantBg)
	}
	if math.Abs(float64(accent.X-wantAccent.X)) > 0.01 || math.Abs(float64(accent.Y-wantAccent.Y)) > 0.01 || math.Abs(float64(accent.Z-wantAccent.Z)) > 0.01 {
		t.Fatalf("unexpected Accent (CheckMark) color: got %+v, want %+v", accent, wantAccent)
	}
	if winRound != 0 || frameRound != 3 || dockSep != 1 {
		t.Fatalf("unexpected theme geometry: windowRounding=%v frameRounding=%v dockSep=%v", winRound, frameRound, dockSep)
	}
	const cssScale = float64(1302.0 / 1000.0)
	if loader := readFontLoaderName(); loader != "DirectWrite" {
		t.Fatalf("expected DirectWrite font loader, got %q", loader)
	}
	if math.Abs(float64(fontBase)-13*cssScale) > 0.05 || math.Abs(float64(monoBigSize)-17*cssScale) > 0.5 || math.Abs(float64(smallSize)-11*cssScale) > 0.5 {
		t.Fatalf("unexpected dynamic font sizes at 100%%: base=%v monoBig=%v small=%v", fontBase, monoBigSize, smallSize)
	}
	if iconWidth <= 0 {
		t.Fatalf("expected non-zero Lucide + SemiBold text width, got %v", iconWidth)
	}
	if stats.Fonts != 5 || stats.Textures < 1 || stats.Bytes == 0 {
		t.Fatalf("unexpected font atlas stats at 100%%: %+v", stats)
	}
	t.Logf("dynamic atlas at 100%% (loader=%s): %+v", readFontLoaderName(), stats)

	// Scale through 125% and 150% + DPI 144 via FontScaleMain/FontScaleDpi without rebuilding the font list.
	for _, percent := range []int{125, 150, 100} {
		v.setTextSize(percent)
		h.step()
		h.step()
		scale := float64(percent) / 100
		if math.Abs(float64(monoBigSize)-17*cssScale*scale) > 0.5 || math.Abs(float64(smallSize)-11*cssScale*scale) > 0.5 {
			t.Fatalf("dynamic font size did not scale at %d%%: monoBig=%v small=%v", percent, monoBigSize, smallSize)
		}
		if stats.Fonts != 5 || stats.Textures < 1 {
			t.Fatalf("font list or atlas texture broken at %d%%: %+v", percent, stats)
		}
	}
	smokeDPI(144)
	h.step()
	h.step()
	if math.Abs(float64(monoBigSize)-17*cssScale*1.5) > 0.5 {
		t.Fatalf("dynamic font did not compose with 144 DPI: monoBig=%v", monoBigSize)
	}
	smokeDPI(96)
	h.step()
	t.Logf("dynamic atlas after scaling + DPI: %+v", stats)

	// Inject D3D11 device loss and verify the dynamic font atlas texture is cleanly
	// destroyed on the old device and recreated on the recovered device.
	originalPrompt := showDeviceLoss
	defer func() { showDeviceLoss = originalPrompt }()
	showDeviceLoss = func(message string, _, _ bool) int {
		t.Errorf("unexpected device loss prompt: %s", message)
		return recoveryClose
	}
	smokeFailGraphics("Present")
	loss, ok := smokePresentDrawn().(deviceLostError)
	if !ok {
		t.Fatal("injected Present failure did not report device loss")
	}
	if !v.handleDeviceLoss(loss) || v.deviceRecovery == nil {
		t.Fatal("device loss recovery did not recreate graphics")
	}
	if smokeDevice() == 0 || !smokeMultithreadProtected() {
		t.Fatal("device loss recovery did not leave a protected D3D11 device")
	}
	h.step()
	v.presented()
	if v.deviceRecovery != nil {
		t.Fatal("device loss recovery did not finish after presenting")
	}
	if stats.Fonts != 5 || stats.Textures < 1 || stats.Bytes == 0 {
		t.Fatalf("dynamic font atlas did not recover after device loss: %+v", stats)
	}
	t.Logf("dynamic atlas after device loss recovery: %+v", stats)
}

func TestIridiumMainScreenLayoutAndCapture(t *testing.T) {
	media := os.Getenv("VIDEO_EDITOR_CAPTURE_MEDIA")
	captureDir := os.Getenv("VIDEO_EDITOR_CAPTURE_PNG")
	opts := VideoOptions{
		FFmpegPath:  os.Getenv("VIDEO_EDITOR_FFMPEG_PATH"),
		FFprobePath: os.Getenv("VIDEO_EDITOR_FFPROBE_PATH"),
	}
	if media != "" {
		opts.MediaPath = media
	}
	h := newPreviewHarnessOptions(t, opts)
	h.editor = true
	v := h.v
	v.project.startPaused = true

	smokeDPI(96)
	smokeWindow(0, 1440, 900)

	if media != "" {
		h.wait(func() bool {
			return v.controlsAvailable() && v.selection.rangeValue.ready() && v.state.Width > 0 && v.frames > 0
		})
		// Populate representative multi-clip / marked-range / gain / mute state when capturing showcase PNGs.
		if captureDir != "" && v.selection.rangeValue.duration >= 1500*time.Millisecond {
			dur := v.selection.rangeValue.duration
			_ = v.segments.list.Add(0, dur*40/100, dur)
			_ = v.segments.list.Add(dur*45/100, dur*78/100, dur)
			_ = v.segments.list.Add(dur*80/100, dur, dur)
			v.segments.selected = 0
			v.syncTimeline()
			tlDur := v.timelineDuration()
			v.timeline.mark = timelineMark{start: tlDur * 62 / 100, end: tlDur * 74 / 100}
			if len(v.timeline.audioTracks) >= 1 {
				v.setTimelineAudioGain(-1, v.timeline.audioTracks[0].stream, -3)
			}
			if len(v.timeline.audioTracks) >= 2 {
				v.setTimelineAudioGain(-1, v.timeline.audioTracks[1].stream, 4)
				v.toggleTimelineAudioMute(1, v.timeline.audioTracks[1].stream)
			}
			if extraAudio := os.Getenv("VIDEO_EDITOR_CAPTURE_AUDIO"); extraAudio != "" {
				v.inspectImportedAudio(extraAudio)
				h.wait(func() bool { return v.importedAudio.draft != nil || v.project.task == nil })
				if v.importedAudio.draft != nil {
					draft := *v.importedAudio.draft
					draft.Offset = 0
					draft.GainDB = -9
					v.addImportedAudio(draft)
					v.importedAudio.draft = nil
					v.importedAudio.dialog = false
				}
			}
			v.importedAudio.selected = 0
			v.segments.selected = 0
			v.timeline.mark = timelineMark{start: tlDur * 62 / 100, end: tlDur * 74 / 100}
			v.proxy.hintDismissed = true
			v.crop.enabled, v.crop.applied = true, true
			v.syncCrop()
			if v.crop.width > 0 && v.crop.height > 0 {
				margin := v.crop.width / 8
				v.crop.area = cropRect{Left: margin, Top: 0, Right: v.crop.width - margin, Bottom: v.crop.height}
			}
			v.seekTimelineAt(tlDur*66/100, false)
			// Let thumbnails and waveforms finish decoding before capturing.
			deadline := time.Now().Add(10 * time.Second)
			for time.Now().Before(deadline) {
				h.step()
				if len(v.thumbnails.textures) >= 3 && (len(v.timeline.audioTracks) == 0 || len(v.waveforms.cache) >= len(v.timeline.audioTracks)) {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			for range 15 {
				h.step()
				time.Sleep(30 * time.Millisecond)
			}
		}
	} else {
		h.wait(func() bool { return h.draws >= 4 })
	}

	var topRect, viewerRect, inspRect, tlRect [4]float32
	h.after = func() {
		readWin := func(name string, out *[4]float32) {
			if w := imgui.InternalFindWindowByName(name); w != nil && w.CData != nil {
				out[0], out[1], out[2], out[3] = w.Pos().X, w.Pos().Y, w.Size().X, w.Size().Y
			}
		}
		readWin(winTopBarID, &topRect)
		readWin(winViewerID, &viewerRect)
		readWin(winInspectorID, &inspRect)
		readWin(winTimelineID, &tlRect)
	}
	h.step()

	// Verify main window dock layout invariants:
	// 1. Top bar integrated at Y=0, height ~38 px.
	if topRect[1] != 0 || math.Abs(float64(topRect[3]-38)) > 2 {
		t.Fatalf("integrated top bar geometry wrong: %v", topRect)
	}
	// 2. Timeline spans full window width at the bottom (not cropped by Inspector!).
	if math.Abs(float64(tlRect[2]-topRect[2])) > 4 {
		t.Fatalf("timeline must span full window width: tl=%v top=%v", tlRect, topRect)
	}
	// 3. Inspector sits right of Viewer and stops at the top of Timeline (same height as Viewer).
	if math.Abs(float64(inspRect[3]-viewerRect[3])) > 4 || inspRect[0] < viewerRect[0]+viewerRect[2]-4 {
		t.Fatalf("inspector must share height with viewer above timeline: viewer=%v inspector=%v timeline=%v", viewerRect, inspRect, tlRect)
	}
	// 4. Inspector width ~280 px at 100% scale.
	if math.Abs(float64(inspRect[2]-280)) > 12 {
		t.Fatalf("inspector width should be ~280 px: got %v", inspRect[2])
	}

	if captureDir != "" {
		if err := os.MkdirAll(captureDir, 0755); err != nil {
			t.Fatal(err)
		}
		saveCapture := func(filename string) {
			var captured *image.RGBA
			var capErr error
			h.afterDraw = func() {
				captured, capErr = smokeCaptureBackbuffer()
			}
			h.step()
			h.afterDraw = nil
			if capErr != nil {
				t.Fatal(capErr)
			}
			f, err := os.Create(filepath.Join(captureDir, filename))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, captured); err != nil {
				t.Fatal(err)
			}
		}
		saveCapture("iridium_main_1440x900.png")

		smokeWindow(0, 1920, 1080)
		for range 6 {
			h.step()
			time.Sleep(20 * time.Millisecond)
		}
		saveCapture("iridium_main_1920x1080.png")
		smokeWindow(0, 1440, 900)
	}
}
