package videofilter

import (
	"strings"

	"video-editor/internal/probe"
)

// RGBInputFilter supplies missing YUV tags before converting to RGB.
func RGBInputFilter(video probe.Video) string {
	format := video.PixelFormat
	if !unspecifiedColor(video.ColorSpace) || format == "" || format == "pal8" ||
		strings.Contains(format, "rgb") || strings.Contains(format, "bgr") || strings.Contains(format, "gbr") ||
		strings.HasPrefix(format, "gray") || strings.HasPrefix(format, "mono") || strings.HasPrefix(format, "ya") ||
		strings.HasPrefix(format, "xyz") || strings.HasPrefix(format, "bayer_") {
		return ""
	}
	// Match mpv's guess using the source dimensions, before cropping or scaling.
	matrix := "smpte170m"
	if video.Width >= 1280 || video.Height > 576 {
		matrix = "bt709"
	}
	filter := "setparams=colorspace=" + matrix
	// The yuvj formats already imply full range.
	if unspecifiedColor(video.ColorRange) && !strings.HasPrefix(format, "yuvj") {
		filter += ":range=limited"
	}
	return filter
}

func unspecifiedColor(value string) bool {
	return value == "" || value == "unknown" || value == "unspecified"
}
