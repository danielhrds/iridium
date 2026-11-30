package desktop

/*
#include <stdlib.h>
#include "native_windows.h"
*/
import "C"

import (
	"unsafe"

	"github.com/AllenDang/cimgui-go/imgui"
)

type themeFont int

const (
	themeFontUI      themeFont = C.HOST_FONT_UI
	themeFontUIBold  themeFont = C.HOST_FONT_UI_BOLD
	themeFontSmall   themeFont = C.HOST_FONT_SMALL
	themeFontMono    themeFont = C.HOST_FONT_MONO
	themeFontMonoBig themeFont = C.HOST_FONT_MONO_BIG
)

// Palette tokens matching iridium_theme_windows.h (0xRRGGBB).
const (
	themeColBg           uint32 = 0x121313
	themeColSurfaceDark  uint32 = 0x0E0F0F
	themeColCardBg       uint32 = 0x171918
	themeColCardSelected uint32 = 0x16221C
	themeColLine         uint32 = 0x232625
	themeColLineSoft     uint32 = 0x262928
	themeColField        uint32 = 0x1C1E1D
	themeColButton       uint32 = 0x1F2120
	themeColButtonHover  uint32 = 0x272A28
	themeColButtonActive uint32 = 0x2E3130
	themeColViewerBg     uint32 = 0x090A0A
	themeColSliderTrack  uint32 = 0x333634

	themeColText      uint32 = 0xECEEED
	themeColTextMuted uint32 = 0x9FA5A2
	themeColTextDim   uint32 = 0x7D8380
	themeColTextFaint uint32 = 0x6F7572
	themeColTick      uint32 = 0x4A4E4C

	themeColAccent       uint32 = 0x34C27A
	themeColAccentHover  uint32 = 0x45D08A
	themeColAccentActive uint32 = 0x2BA867
	themeColAccentText   uint32 = 0x06140C
	themeColAccentDark   uint32 = 0x1F7A4B
	themeColWarn         uint32 = 0xE0B43A

	themeColA1Wave  uint32 = 0x3FBF83
	themeColA1Body  uint32 = 0x163626
	themeColA2Wave  uint32 = 0x5AA9D4
	themeColA2Body  uint32 = 0x16303D
	themeColM1Wave  uint32 = 0x8B63C9
	themeColM1Body  uint32 = 0x2E2340
	themeColV1Chip  uint32 = 0x6F7572
	themeColPlayBg  uint32 = 0xECEEED
	themeColPlayFg  uint32 = 0x141515
	themeColWarnFg  uint32 = 0x1A1406
	themeColDanger  uint32 = 0xE5484D
	themeColOutline uint32 = 0x2E3130
)

var themeExtraTrackColors = [][2]uint32{
	{0x8B63C9, 0x2E2340},
	{0xC98A3F, 0x3A2918},
	{0x4FB3B0, 0x183433},
	{0xC9607A, 0x3A1D26},
	{0x7C8CE0, 0x222742},
}

func trackWaveAndBody(trackIndex int, imported bool) (wave, body uint32) {
	if imported {
		pair := themeExtraTrackColors[trackIndex%len(themeExtraTrackColors)]
		return pair[0], pair[1]
	}
	switch trackIndex {
	case 0:
		return themeColA1Wave, themeColA1Body
	case 1:
		return themeColA2Wave, themeColA2Body
	default:
		pair := themeExtraTrackColors[(trackIndex-2)%len(themeExtraTrackColors)]
		return pair[0], pair[1]
	}
}

// Lucide 1.84.0 icon codepoints merged into themeFontUI and themeFontUIBold.
const (
	iconChevronDown    = "\ue06d"
	iconFlipHorizontal = "\ue360"
	iconFlipVertical   = "\ue35e"
	iconPause          = "\ue12e"
	iconPlay           = "\ue13c"
	iconRedo           = "\ue2a0"
	iconRotateCCW      = "\ue148"
	iconRotateCW       = "\ue149"
	iconScissors       = "\ue14e"
	iconSearch         = "\ue151"
	iconSkipBack       = "\ue15f"
	iconSkipForward    = "\ue160"
	iconStepBack       = "\ue3e9"
	iconStepForward    = "\ue3ea"
	iconTrash          = "\ue18e"
	iconTriangleAlert  = "\ue193"
	iconUndo           = "\ue2a1"
	iconVolume         = "\ue1ab"
	iconVolumeMute     = "\ue1ac"
	iconZoomIn         = "\ue1b6"
)

func themeVec4(rgb uint32, alpha float32) imgui.Vec4 {
	return imgui.Vec4{
		X: float32((rgb>>16)&0xFF) / 255,
		Y: float32((rgb>>8)&0xFF) / 255,
		Z: float32(rgb&0xFF) / 255,
		W: alpha,
	}
}

func themeU32(rgb uint32, alpha float32) uint32 {
	a := uint32(max(0, min(255, int(alpha*255+0.5))))
	r := (rgb >> 16) & 0xFF
	g := (rgb >> 8) & 0xFF
	b := rgb & 0xFF
	return (a << 24) | (b << 16) | (g << 8) | r
}

func pushThemeFont(font themeFont, sizeBase float32) {
	C.host_push_font(C.int(font), C.float(sizeBase))
}

func popThemeFont() {
	C.host_pop_font()
}

func accentButton(label string, size imgui.Vec2) bool {
	cLabel := C.CString(label)
	defer C.free(unsafe.Pointer(cLabel))
	return C.host_accent_button(cLabel, C.float(size.X), C.float(size.Y)) != 0
}

func drawBrandLogo(pos imgui.Vec2, size float32, onGreen bool) {
	flag := C.int(0)
	if onGreen {
		flag = 1
	}
	C.host_draw_logo(C.float(pos.X), C.float(pos.Y), C.float(size), flag)
}

type fontAtlasStats struct {
	Fonts    int
	Textures int
	Width    int
	Height   int
	Bytes    uint64
}

func readFontAtlasStats() fontAtlasStats {
	var fc, tc, w, h C.int
	var bytes C.uint64_t
	C.host_font_atlas_stats(&fc, &tc, &w, &h, &bytes)
	return fontAtlasStats{
		Fonts:    int(fc),
		Textures: int(tc),
		Width:    int(w),
		Height:   int(h),
		Bytes:    uint64(bytes),
	}
}

func readFontLoaderName() string {
	return C.GoString(C.host_font_loader_name())
}

func hostWindowMinimize()              { C.host_window_minimize() }
func hostWindowToggleMaximize()        { C.host_window_toggle_maximize() }
func hostWindowIsMaximized() bool      { return C.host_window_is_maximized() != 0 }
func hostWindowClose()                 { C.host_window_close() }
func hostDockNodeHideTabBar(id uint32) { C.host_dock_node_hide_tab_bar(C.uint(id)) }

func hostSetTitlebarLayout(height float32, rects []float32) {
	if len(rects) == 0 {
		C.host_set_titlebar_layout(C.float(height), nil, 0)
		return
	}
	C.host_set_titlebar_layout(C.float(height), (*C.float)(unsafe.Pointer(&rects[0])), C.int(len(rects)/4))
}

var (
	_ [unsafe.Sizeof(waveformBatchRect{}) - unsafe.Sizeof(C.host_wave_rect{})]byte
	_ [unsafe.Sizeof(C.host_wave_rect{}) - unsafe.Sizeof(waveformBatchRect{})]byte
)

func drawWaveformBatch(originX, originY float32, rects []waveformBatchRect) {
	if len(rects) == 0 {
		return
	}
	C.host_draw_waveform_batch(C.float(originX), C.float(originY), (*C.host_wave_rect)(unsafe.Pointer(&rects[0])), C.int(len(rects)))
}

func uiScale() float32 {
	style := imgui.CurrentStyle()
	scale := style.FontScaleDpi() * style.FontScaleMain()
	if scale <= 0 {
		return 1
	}
	return scale
}

func dpiScale() float32 {
	scale := imgui.CurrentStyle().FontScaleDpi()
	if scale <= 0 {
		return 1
	}
	return scale
}
