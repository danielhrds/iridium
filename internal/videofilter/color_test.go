package videofilter

import (
	"testing"

	"video-editor/internal/probe"
)

func TestRGBInputFilter(t *testing.T) {
	for _, tt := range []struct {
		name  string
		video probe.Video
		want  string
	}{
		{"sd boundary", probe.Video{Width: 1279, Height: 576, PixelFormat: "yuv420p", ColorSpace: "unknown"}, "setparams=colorspace=smpte170m:range=limited"},
		{"hd width", probe.Video{Width: 1280, Height: 576, PixelFormat: "yuv420p"}, "setparams=colorspace=bt709:range=limited"},
		{"hd height", probe.Video{Width: 720, Height: 577, PixelFormat: "yuv420p", ColorSpace: "unspecified"}, "setparams=colorspace=bt709:range=limited"},
		{"tagged matrix", probe.Video{Width: 1920, Height: 1080, PixelFormat: "yuv420p", ColorSpace: "bt470bg"}, ""},
		{"tagged full range", probe.Video{Width: 1920, Height: 1080, PixelFormat: "yuv420p", ColorRange: "pc"}, "setparams=colorspace=bt709"},
		{"jpeg full range", probe.Video{Width: 1920, Height: 1080, PixelFormat: "yuvj420p"}, "setparams=colorspace=bt709"},
		{"rgb", probe.Video{Width: 1920, Height: 1080, PixelFormat: "gbrp"}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := RGBInputFilter(tt.video); got != tt.want {
				t.Fatalf("input filter %q, want %q", got, tt.want)
			}
		})
	}
}
