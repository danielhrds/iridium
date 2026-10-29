package reencode

import (
	"errors"
	"fmt"
	"slices"
)

type Profile struct {
	Name         string
	VideoEncoder string
	PixelFormat  string
	CRF          int
	Speed        string
	AudioEncoder string
	AudioKbps    int
}

func BuiltinProfiles() []Profile {
	return []Profile{
		{Name: "High quality", VideoEncoder: "libx264", PixelFormat: "yuv420p", CRF: 18, Speed: "medium", AudioEncoder: "aac", AudioKbps: 192},
		{Name: "Balanced", VideoEncoder: "libx264", PixelFormat: "yuv420p", CRF: 23, Speed: "medium", AudioEncoder: "aac", AudioKbps: 160},
		{Name: "More compression", VideoEncoder: "libx264", PixelFormat: "yuv420p", CRF: 28, Speed: "medium", AudioEncoder: "aac", AudioKbps: 128},
	}
}

func (p Profile) Validate() error {
	if p.Name == "" {
		return errors.New("export profile needs a name")
	}
	if p.VideoEncoder != "libx264" || p.PixelFormat != "yuv420p" || p.AudioEncoder != "aac" {
		return errors.New("initial software profiles require libx264/yuv420p video and AAC audio")
	}
	if p.CRF < 0 || p.CRF > 51 {
		return errors.New("H.264 CRF must be between 0 and 51")
	}
	if !slices.Contains([]string{"ultrafast", "superfast", "veryfast", "faster", "fast", "medium", "slow", "slower", "veryslow", "placebo"}, p.Speed) {
		return errors.New("unsupported x264 speed preset")
	}
	if p.AudioKbps < 8 || p.AudioKbps > 512 {
		return errors.New("AAC bitrate must be between 8 and 512 kbit/s per stream")
	}
	return nil
}

func (p Profile) arguments(threads int) []string {
	return []string{"-enc_time_base:v", "filter", "-c:v", p.VideoEncoder, "-pix_fmt", p.PixelFormat, "-crf", fmt.Sprint(p.CRF), "-preset", p.Speed, "-threads:v", fmt.Sprint(threads), "-c:a", p.AudioEncoder, "-profile:a", "aac_low", "-b:a", fmt.Sprintf("%dk", p.AudioKbps)}
}
